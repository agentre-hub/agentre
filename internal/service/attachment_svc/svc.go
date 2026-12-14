// Package attachment_svc 负责桌面端审阅附件的本机存取、后台上传与续传、按需下载缓存
// 以及 30 天未引用清理。
//
// 约束：
//   - 未登录时本机读写完全可用，不产生任何网络请求。
//   - 日志中绝不输出文件名、用户文件路径或附件正文，仅记录内容哈希、体积与状态。
//   - 后台上传逐个进行，并按当前登录账号过滤可同步审阅引用，切换账号绝不跨账号泄露。
package attachment_svc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/paths"
	"github.com/agentre-hub/agentre/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

//go:generate mockgen -source svc.go -destination mock_attachment_svc/mock_attachment.go

const (
	defaultBackoffBase    = 2 * time.Second
	defaultBackoffCap     = 30 * time.Minute
	defaultSweepStartWait = 5 * time.Minute
	defaultSweepInterval  = 24 * time.Hour
	defaultRetention      = 30 * 24 * time.Hour
	defaultOrphanTempAge  = 24 * time.Hour
)

// 领域哨兵错误，供上层（review_svc / ctl_svc / Wails 绑定）映射业务码。
var (
	ErrTooLarge     = errors.New("attachment: exceeds 25 MiB limit")
	ErrNotFound     = errors.New("attachment: not found")
	ErrAmbiguousID  = errors.New("attachment: ambiguous id prefix")
	ErrInvalidHash  = errors.New("attachment: invalid sha256")
	ErrNotText      = errors.New("attachment: not a readable UTF-8 text within 1 MiB")
	ErrHashMismatch = errors.New("attachment: content hash mismatch")
	ErrTruncated    = errors.New("attachment: download truncated")
)

// UnavailableState 描述远端附件不可用时的具体原因。
type UnavailableState string

const (
	UnavailableNotUploaded UnavailableState = "not_uploaded"
	UnavailableQuota       UnavailableState = "quota"
	UnavailableOffline     UnavailableState = "offline"
	UnavailableErrorState  UnavailableState = "error"
)

// UnavailableError 在 Open/ReadText 需要从服务端下载但失败时返回，携带可供界面展示的
// 分类状态与来源设备指纹（404 not_uploaded 时若已知）。
type UnavailableError struct {
	State        UnavailableState
	OriginDevice string
	Err          error
}

func (e *UnavailableError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("attachment unavailable (%s): %v", e.State, e.Err)
	}
	return fmt.Sprintf("attachment unavailable (%s)", e.State)
}

func (e *UnavailableError) Unwrap() error { return e.Err }

// StatInfo 是单份附件的本机与上传状态摘要。
type StatInfo struct {
	SHA256           string
	Size             int64
	MIME             string
	Local            bool
	State            string
	UploadError      string
	Attempts         int
	NextRetryAt      int64
	LastReferencedAt int64
	QuotaBlocked     bool
}

// SweepResult 记录一次清理实际移除的行数、数据文件数与孤立临时文件数。
type SweepResult struct {
	DeletedRows        int
	DeletedFiles       int
	DeletedOrphanTemps int
}

// AttachmentSvc 桌面端审阅附件服务接口。
type AttachmentSvc interface {
	// Put 从 reader 边读边算 sha256，校验 25 MiB 上限与图片尺寸，原子落盘并登记。
	Put(ctx context.Context, r io.Reader, name, mimeType string) (sharedreview.Attachment, error)
	// PutFile 从本机路径导入附件，语义同 Put。
	PutFile(ctx context.Context, filePath, name, mimeType string) (sharedreview.Attachment, error)
	// Open 打开一份附件：本机存在则直接读取，否则按需从服务端下载进缓存并校验哈希。
	Open(ctx context.Context, sha256Hex string) (io.ReadCloser, *StatInfo, error)
	// Stat 查询一份附件的本机存在性与上传状态。
	Stat(ctx context.Context, sha256Hex string) (*StatInfo, error)
	// ResolveID 把精确哈希或不少于 8 位的唯一前缀解析为完整 64 位小写 sha256。
	ResolveID(ctx context.Context, ref string) (string, error)
	// ReadText 读取可按行评论的 UTF-8 文本（≤ 1 MiB）。
	ReadText(ctx context.Context, sha256Hex string) (string, error)
	// HTTPHandler 返回直接从磁盘流式提供附件的 http.Handler，供宿主按需挂载，避免
	// 25 MiB 图片走 IPC base64 膨胀。
	HTTPHandler() http.Handler
	// EnsureUploaded 把给定哈希排入后台上传队列，永不阻塞调用方。
	EnsureUploaded(ctx context.Context, hashes []string)
	// RetryNow 立即重试单个哈希（空串表示全部配额暂停/等待退避的条目）；too_large 永不重试。
	RetryNow(ctx context.Context, sha256Hex string) error
	// Sweep 刷新存活引用时间，删除超过 30 天未引用的文件与记录，并清理超 1 天的孤立临时文件。
	Sweep(ctx context.Context) (SweepResult, error)
	// Start 启动后台上传循环与每日清理调度，并把上次崩溃遗留的 uploading 行复位。
	Start(ctx context.Context)
	// Stop 停止后台 goroutine 并等待退出；幂等。
	Stop()
	// OnLogin 在账号登录成功时调用：清除配额暂停并唤醒后台上传。
	OnLogin(ctx context.Context)
	// OnNetworkRecovery 在服务端恢复可达时调用：立即唤醒后台上传跳过剩余退避。
	OnNetworkRecovery(ctx context.Context)
}

// Options 配置 attachment_svc 的依赖与调度参数。
type Options struct {
	// Dir 附件根目录；为空时回退 paths.ReviewAttachmentsDir()。
	Dir string
	// Repo 附件状态仓储；为空时回退 attachment_repo.AttachmentStore()。
	Repo attachment_repo.AttachmentRepo
	// Server 账号服务端附件上传/下载客户端；为 nil 时仅工作在离线/未登录模式。
	Server server_svc.AttachmentClient
	// AccountID 返回当前登录账号的本机 sync_account_id；未登录返回 (0, false)。
	AccountID func(ctx context.Context) (int64, bool)
	// ReferencedHashes 返回本机所有存活审阅引用的全部附件哈希集合（用于 Sweep）。
	ReferencedHashes func(ctx context.Context) (map[string]struct{}, error)
	// Now 可注入时钟；为空时使用 time.Now。
	Now func() time.Time

	BackoffBase    time.Duration
	BackoffCap     time.Duration
	SweepStartWait time.Duration
	SweepInterval  time.Duration
	Retention      time.Duration
	OrphanTempAge  time.Duration
}

var defaultSvc AttachmentSvc

// Default 返回默认附件服务单例。
func Default() AttachmentSvc { return defaultSvc }

// Register 由 bootstrap 注入默认实现。
func Register(impl AttachmentSvc) { defaultSvc = impl }

type dlFlight struct {
	done    chan struct{}
	err     error // done 关闭后只读
	waiters int   // 由 dlMu 保护
	cancel  context.CancelFunc
}

type service struct {
	opts Options

	// activeMu 护着正在写入/上传/下载中的哈希与临时文件名集合，Sweep 据此绝不误删。
	activeMu      sync.Mutex
	activeWrites  map[string]int
	activeUploads map[string]int
	activeTemps   map[string]struct{}

	// hashMu 护着按哈希分片的锁，保证并发 Put 同一份内容时 DB 写入不撞 UNIQUE 约束。
	hashMu    sync.Mutex
	hashLocks map[string]*sync.Mutex

	// dlMu 护着按哈希去重的在途下载表（并发 Open 同一个远端哈希只发一次 GET）。
	dlMu      sync.Mutex
	downloads map[string]*dlFlight

	wakeCh     chan struct{}
	forceDue   atomic.Bool
	loginReset atomic.Bool

	stopCh    chan struct{}
	startOnce sync.Once
	stopOnce  sync.Once
	wg        sync.WaitGroup
}

// New 构造一个 AttachmentSvc 实例。
func New(opts Options) AttachmentSvc {
	if opts.BackoffBase <= 0 {
		opts.BackoffBase = defaultBackoffBase
	}
	if opts.BackoffCap <= 0 {
		opts.BackoffCap = defaultBackoffCap
	}
	if opts.SweepStartWait <= 0 {
		opts.SweepStartWait = defaultSweepStartWait
	}
	if opts.SweepInterval <= 0 {
		opts.SweepInterval = defaultSweepInterval
	}
	if opts.Retention <= 0 {
		opts.Retention = defaultRetention
	}
	if opts.OrphanTempAge <= 0 {
		opts.OrphanTempAge = defaultOrphanTempAge
	}
	return &service{
		opts:          opts,
		activeWrites:  make(map[string]int),
		activeUploads: make(map[string]int),
		activeTemps:   make(map[string]struct{}),
		hashLocks:     make(map[string]*sync.Mutex),
		downloads:     make(map[string]*dlFlight),
		wakeCh:        make(chan struct{}, 1),
		stopCh:        make(chan struct{}),
	}
}

func (s *service) now() time.Time {
	if s.opts.Now != nil {
		return s.opts.Now()
	}
	return time.Now()
}

func (s *service) repo() attachment_repo.AttachmentRepo {
	if s.opts.Repo != nil {
		return s.opts.Repo
	}
	return attachment_repo.AttachmentStore()
}

func (s *service) rootDir() (string, error) {
	if s.opts.Dir != "" {
		return s.opts.Dir, nil
	}
	return paths.ReviewAttachmentsDir()
}

func (s *service) blobPath(root, hash string) string {
	return filepath.Join(root, hash[:2], hash)
}

func (s *service) tmpDir(root string) string {
	return filepath.Join(root, ".tmp")
}

func (s *service) lockHash(hash string) func() {
	s.hashMu.Lock()
	mu, ok := s.hashLocks[hash]
	if !ok {
		mu = &sync.Mutex{}
		s.hashLocks[hash] = mu
	}
	s.hashMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func (s *service) trackTemp(name string) func() {
	s.activeMu.Lock()
	s.activeTemps[name] = struct{}{}
	s.activeMu.Unlock()
	return func() {
		s.activeMu.Lock()
		delete(s.activeTemps, name)
		s.activeMu.Unlock()
	}
}

func (s *service) isTempActive(name string) bool {
	s.activeMu.Lock()
	_, ok := s.activeTemps[name]
	s.activeMu.Unlock()
	return ok
}

func (s *service) trackWrite(hash string) func() {
	s.activeMu.Lock()
	s.activeWrites[hash]++
	s.activeMu.Unlock()
	return func() {
		s.activeMu.Lock()
		if n := s.activeWrites[hash] - 1; n <= 0 {
			delete(s.activeWrites, hash)
		} else {
			s.activeWrites[hash] = n
		}
		s.activeMu.Unlock()
	}
}

func (s *service) trackUpload(hash string) func() {
	s.activeMu.Lock()
	s.activeUploads[hash]++
	s.activeMu.Unlock()
	return func() {
		s.activeMu.Lock()
		if n := s.activeUploads[hash] - 1; n <= 0 {
			delete(s.activeUploads, hash)
		} else {
			s.activeUploads[hash] = n
		}
		s.activeMu.Unlock()
	}
}

func (s *service) isHashActive(hash string) bool {
	s.activeMu.Lock()
	busy := s.activeWrites[hash] > 0 || s.activeUploads[hash] > 0
	s.activeMu.Unlock()
	return busy
}
