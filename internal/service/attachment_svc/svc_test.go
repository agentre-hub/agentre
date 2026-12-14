package attachment_svc_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre/internal/service/attachment_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// fakeAttachmentRepo 是内存版 AttachmentRepo，用于驱动服务层全链路单测（含并发、重启与清理边界）。
type fakeAttachmentRepo struct {
	mu           sync.Mutex
	nextID       int64
	rows         map[string]*attachment_repo.Attachment
	syncable     map[int64]map[string]struct{}
	originByHash map[string]string
}

func newFakeAttachmentRepo() *fakeAttachmentRepo {
	return &fakeAttachmentRepo{
		nextID:       1,
		rows:         make(map[string]*attachment_repo.Attachment),
		syncable:     make(map[int64]map[string]struct{}),
		originByHash: make(map[string]string),
	}
}

func (f *fakeAttachmentRepo) clone(r *attachment_repo.Attachment) *attachment_repo.Attachment {
	if r == nil {
		return nil
	}
	cp := *r
	return &cp
}

func (f *fakeAttachmentRepo) FindBySHA256(_ context.Context, h string) (*attachment_repo.Attachment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clone(f.rows[h]), nil
}

func (f *fakeAttachmentRepo) ListByPrefix(_ context.Context, prefix string, limit int) ([]*attachment_repo.Attachment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*attachment_repo.Attachment
	for h, row := range f.rows {
		if len(h) >= len(prefix) && h[:len(prefix)] == prefix {
			out = append(out, f.clone(row))
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (f *fakeAttachmentRepo) Create(_ context.Context, row *attachment_repo.Attachment) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.rows[row.SHA256]; exists {
		return errors.New("UNIQUE constraint failed: review_attachments.sha256")
	}
	cp := *row
	cp.ID = f.nextID
	f.nextID++
	row.ID = cp.ID
	f.rows[cp.SHA256] = &cp
	return nil
}

func (f *fakeAttachmentRepo) Update(_ context.Context, row *attachment_repo.Attachment) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *row
	f.rows[cp.SHA256] = &cp
	return nil
}

func (f *fakeAttachmentRepo) DeleteBySHA256(_ context.Context, h string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.rows, h)
	return nil
}

func (f *fakeAttachmentRepo) MarkPending(_ context.Context, hashes []string, nowMs int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, h := range hashes {
		if row, ok := f.rows[h]; ok && row.State == attachment_repo.StateLocal {
			row.State = attachment_repo.StatePending
			row.NextRetryAt = 0
			row.Updatetime = nowMs
		}
	}
	return nil
}

func (f *fakeAttachmentRepo) ListPendingUploads(_ context.Context) ([]*attachment_repo.Attachment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*attachment_repo.Attachment
	for _, row := range f.rows {
		if row.State == attachment_repo.StatePending {
			out = append(out, f.clone(row))
		}
	}
	return out, nil
}

func (f *fakeAttachmentRepo) ResetStuckUploading(_ context.Context, nowMs int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.rows {
		if row.State == attachment_repo.StateUploading {
			row.State = attachment_repo.StatePending
			row.NextRetryAt = 0
			row.Updatetime = nowMs
		}
	}
	return nil
}

func (f *fakeAttachmentRepo) ResetQuotaRetries(_ context.Context, nowMs int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.rows {
		if row.State == attachment_repo.StateQuota {
			row.State = attachment_repo.StatePending
			row.Attempts = 0
			row.NextRetryAt = 0
			row.UploadError = ""
			row.Updatetime = nowMs
		}
	}
	return nil
}

func (f *fakeAttachmentRepo) TouchReferenced(_ context.Context, hashes []string, nowMs int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, h := range hashes {
		if row, ok := f.rows[h]; ok {
			row.LastReferencedAt = nowMs
			row.Updatetime = nowMs
		}
	}
	return nil
}

func (f *fakeAttachmentRepo) ListUnreferencedBefore(_ context.Context, cutoffMs int64) ([]*attachment_repo.Attachment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*attachment_repo.Attachment
	for _, row := range f.rows {
		if row.LastReferencedAt < cutoffMs && row.Createtime < cutoffMs && row.State != attachment_repo.StateUploading {
			out = append(out, f.clone(row))
		}
	}
	return out, nil
}

func (f *fakeAttachmentRepo) SyncableAttachmentHashes(_ context.Context, accountID int64) (map[string]struct{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]struct{})
	for h := range f.syncable[accountID] {
		out[h] = struct{}{}
	}
	return out, nil
}

func (f *fakeAttachmentRepo) FindOriginDevice(_ context.Context, sha256 string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.originByHash[sha256], nil
}

func (f *fakeAttachmentRepo) setSyncable(accountID int64, hashes ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.syncable[accountID]
	if m == nil {
		m = make(map[string]struct{})
		f.syncable[accountID] = m
	}
	for _, h := range hashes {
		m[h] = struct{}{}
	}
}

type fakeServerClient struct {
	putFn func(ctx context.Context, sha256Hex string, body io.ReadSeeker, size int64) error
	getFn func(ctx context.Context, sha256Hex string) (io.ReadCloser, int64, error)
}

func (c *fakeServerClient) PutAttachment(ctx context.Context, sha256Hex string, body io.ReadSeeker, size int64) error {
	if c.putFn == nil {
		return server_svc.ErrNotLoggedIn
	}
	return c.putFn(ctx, sha256Hex, body, size)
}

func (c *fakeServerClient) GetAttachment(ctx context.Context, sha256Hex string) (io.ReadCloser, int64, error) {
	if c.getFn == nil {
		return nil, 0, server_svc.ErrNotLoggedIn
	}
	return c.getFn(ctx, sha256Hex)
}

func makePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

// makeMinimalWebPVPX 构造一个合法的 VP8X WebP 头用于验证无外部依赖的宽高解析。
func makeMinimalWebPVPX(w, h int) []byte {
	buf := make([]byte, 30)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], 22)
	copy(buf[8:12], "WEBP")
	copy(buf[12:16], "VP8X")
	binary.LittleEndian.PutUint32(buf[16:20], 10)
	// buf[20:24] flags
	wm1 := uint32(w - 1)
	hm1 := uint32(h - 1)
	buf[24] = byte(wm1)
	buf[25] = byte(wm1 >> 8)
	buf[26] = byte(wm1 >> 16)
	buf[27] = byte(hm1)
	buf[28] = byte(hm1 >> 8)
	buf[29] = byte(hm1 >> 16)
	return buf
}

func sha256Of(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestAttachmentSvc_PutAndConcurrentDedupe(t *testing.T) {
	Convey("Put 本机存取、图片尺寸、大小上限与并发去重", t, func() {
		dir := t.TempDir()
		repo := newFakeAttachmentRepo()
		svc := attachment_svc.New(attachment_svc.Options{
			Dir:  dir,
			Repo: repo,
		})

		Convey("未登录时 Put PNG 落盘到 <root>/<hash[:2]>/<hash> 并解析宽高", func() {
			data := makePNG(t, 17, 9)
			ref, err := svc.Put(context.Background(), bytes.NewReader(data), "shot.png", "")
			So(err, ShouldBeNil)
			So(ref.SHA256, ShouldEqual, sha256Of(data))
			So(ref.Size, ShouldEqual, int64(len(data)))
			So(ref.MIME, ShouldEqual, "image/png")
			So(ref.Width, ShouldEqual, 17)
			So(ref.Height, ShouldEqual, 9)

			stored, err := os.ReadFile(filepath.Join(dir, ref.SHA256[:2], ref.SHA256)) //nolint:gosec // G304: 测试读取 t.TempDir() 下刚写入的临时附件文件
			So(err, ShouldBeNil)
			So(stored, ShouldResemble, data)
		})

		Convey("Put 解析 WebP 图片尺寸", func() {
			data := makeMinimalWebPVPX(320, 240)
			ref, err := svc.Put(context.Background(), bytes.NewReader(data), "pic.webp", "image/webp")
			So(err, ShouldBeNil)
			So(ref.Width, ShouldEqual, 320)
			So(ref.Height, ShouldEqual, 240)
		})

		Convey("超过 25 MiB 时拒绝写入且不留临时文件", func() {
			over := io.LimitReader(bytes.NewReader(bytes.Repeat([]byte("x"), 1024)), 0)
			_ = over
			big := io.LimitReader(zeroReader{}, sharedreview.MaxAttachmentBytes+1)
			_, err := svc.Put(context.Background(), big, "huge.bin", "application/octet-stream")
			So(errors.Is(err, attachment_svc.ErrTooLarge), ShouldBeTrue)

			tmpEntries, _ := os.ReadDir(filepath.Join(dir, ".tmp"))
			So(len(tmpEntries), ShouldEqual, 0)
		})

		Convey("多个 goroutine 并发 Put 相同内容全部成功且不冲突", func() {
			payload := []byte("concurrent identical attachment content")
			wantHash := sha256Of(payload)
			const workers = 10
			var wg sync.WaitGroup
			errs := make([]error, workers)
			hashes := make([]string, workers)
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					ref, err := svc.Put(context.Background(), bytes.NewReader(payload), "same.txt", "text/plain")
					errs[idx] = err
					hashes[idx] = ref.SHA256
				}(i)
			}
			wg.Wait()
			for i := 0; i < workers; i++ {
				So(errs[i], ShouldBeNil)
				So(hashes[i], ShouldEqual, wantHash)
			}
		})

		Convey("ResolveID 支持精确哈希、唯一前缀并拒绝歧义前缀", func() {
			h1 := "12345678aaaa" + "0000000000000000000000000000000000000000000000000000"
			h2 := "12345678bbbb" + "0000000000000000000000000000000000000000000000000000"
			_ = repo.Create(context.Background(), &attachment_repo.Attachment{SHA256: h1, State: attachment_repo.StateLocal})
			_ = repo.Create(context.Background(), &attachment_repo.Attachment{SHA256: h2, State: attachment_repo.StateLocal})

			got, err := svc.ResolveID(context.Background(), "12345678aaaa")
			So(err, ShouldBeNil)
			So(got, ShouldEqual, h1)

			_, err = svc.ResolveID(context.Background(), "12345678")
			So(errors.Is(err, attachment_svc.ErrAmbiguousID), ShouldBeTrue)

			_, err = svc.ResolveID(context.Background(), "1234567")
			So(errors.Is(err, attachment_svc.ErrNotFound), ShouldBeTrue)
		})
	})
}

func TestAttachmentSvc_OpenAndOnDemandDownload(t *testing.T) {
	Convey("Open 按需下载、去重、校验与错误分类", t, func() {
		dir := t.TempDir()
		repo := newFakeAttachmentRepo()

		Convey("并发 Open 同一个远端附件只触发一次下载并写入本地缓存", func() {
			payload := []byte("remote attachment content")
			hash := sha256Of(payload)
			var calls atomic.Int32
			gate := make(chan struct{})
			client := &fakeServerClient{
				getFn: func(_ context.Context, h string) (io.ReadCloser, int64, error) {
					calls.Add(1)
					<-gate
					return io.NopCloser(bytes.NewReader(payload)), int64(len(payload)), nil
				},
			}
			svc := attachment_svc.New(attachment_svc.Options{Dir: dir, Repo: repo, Server: client})

			const readers = 5
			var wg sync.WaitGroup
			results := make([][]byte, readers)
			errs := make([]error, readers)
			for i := 0; i < readers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					rc, _, err := svc.Open(context.Background(), hash)
					if err != nil {
						errs[idx] = err
						return
					}
					defer func() { _ = rc.Close() }()
					results[idx], errs[idx] = io.ReadAll(rc)
				}(i)
			}
			time.Sleep(20 * time.Millisecond)
			close(gate)
			wg.Wait()

			So(calls.Load(), ShouldEqual, int32(1))
			for i := 0; i < readers; i++ {
				So(errs[i], ShouldBeNil)
				So(results[i], ShouldResemble, payload)
			}
		})

		Convey("下载内容与哈希不匹配时拒绝且不落缓存", func() {
			wantHash := sha256Of([]byte("expected"))
			client := &fakeServerClient{
				getFn: func(_ context.Context, _ string) (io.ReadCloser, int64, error) {
					bad := []byte("tampered")
					return io.NopCloser(bytes.NewReader(bad)), int64(len(bad)), nil
				},
			}
			svc := attachment_svc.New(attachment_svc.Options{Dir: dir, Repo: repo, Server: client})

			_, _, err := svc.Open(context.Background(), wantHash)
			So(errors.Is(err, attachment_svc.ErrHashMismatch), ShouldBeTrue)
			_, statErr := os.Stat(filepath.Join(dir, wantHash[:2], wantHash))
			So(os.IsNotExist(statErr), ShouldBeTrue)
		})

		Convey("下载被截断（实际字节少于 Content-Length）时拒绝且不落缓存", func() {
			body := []byte("short")
			wantHash := sha256Of(body)
			client := &fakeServerClient{
				getFn: func(_ context.Context, _ string) (io.ReadCloser, int64, error) {
					return io.NopCloser(bytes.NewReader(body)), 100, nil
				},
			}
			svc := attachment_svc.New(attachment_svc.Options{Dir: dir, Repo: repo, Server: client})

			_, _, err := svc.Open(context.Background(), wantHash)
			So(err, ShouldNotBeNil)
			var uerr *attachment_svc.UnavailableError
			So(errors.As(err, &uerr), ShouldBeTrue)
			So(uerr.State, ShouldEqual, attachment_svc.UnavailableErrorState)
			_, statErr := os.Stat(filepath.Join(dir, wantHash[:2], wantHash))
			So(os.IsNotExist(statErr), ShouldBeTrue)
		})

		Convey("404 / 507 / 离线分别映射为 not_uploaded（带来源设备）、quota、offline", func() {
			h := sha256Of([]byte("missing-on-server"))
			repo.originByHash[h] = "sha256:laptop-a"

			// 404 → not_uploaded + origin device
			svc404 := attachment_svc.New(attachment_svc.Options{
				Dir:  dir,
				Repo: repo,
				Server: &fakeServerClient{
					getFn: func(context.Context, string) (io.ReadCloser, int64, error) {
						return nil, 0, server_svc.ErrAttachmentNotFound
					},
				},
			})
			_, _, err := svc404.Open(context.Background(), h)
			var uerr *attachment_svc.UnavailableError
			So(errors.As(err, &uerr), ShouldBeTrue)
			So(uerr.State, ShouldEqual, attachment_svc.UnavailableNotUploaded)
			So(uerr.OriginDevice, ShouldEqual, "sha256:laptop-a")

			// 507 → quota
			svc507 := attachment_svc.New(attachment_svc.Options{
				Dir:  dir,
				Repo: repo,
				Server: &fakeServerClient{
					getFn: func(context.Context, string) (io.ReadCloser, int64, error) {
						return nil, 0, server_svc.ErrAttachmentQuotaExceeded
					},
				},
			})
			_, _, err = svc507.Open(context.Background(), h)
			uerr = nil
			So(errors.As(err, &uerr), ShouldBeTrue)
			So(uerr.State, ShouldEqual, attachment_svc.UnavailableQuota)

			// unreachable → offline
			svcOff := attachment_svc.New(attachment_svc.Options{
				Dir:  dir,
				Repo: repo,
				Server: &fakeServerClient{
					getFn: func(context.Context, string) (io.ReadCloser, int64, error) {
						return nil, 0, server_svc.ErrServerUnreachable
					},
				},
			})
			_, _, err = svcOff.Open(context.Background(), h)
			uerr = nil
			So(errors.As(err, &uerr), ShouldBeTrue)
			So(uerr.State, ShouldEqual, attachment_svc.UnavailableOffline)
		})
	})
}

func TestAttachmentSvc_ReadTextAndHTTPHandler(t *testing.T) {
	Convey("ReadText 与 HTTPHandler 安全响应头", t, func() {
		dir := t.TempDir()
		repo := newFakeAttachmentRepo()
		svc := attachment_svc.New(attachment_svc.Options{Dir: dir, Repo: repo})

		txtRef, err := svc.Put(context.Background(), bytes.NewReader([]byte("# 标题\n正文")), "doc.md", "text/markdown")
		So(err, ShouldBeNil)
		gotText, err := svc.ReadText(context.Background(), txtRef.SHA256)
		So(err, ShouldBeNil)
		So(gotText, ShouldEqual, "# 标题\n正文")

		pngData := makePNG(t, 4, 4)
		pngRef, err := svc.Put(context.Background(), bytes.NewReader(pngData), "img.png", "image/png")
		So(err, ShouldBeNil)
		_, err = svc.ReadText(context.Background(), pngRef.SHA256)
		So(errors.Is(err, attachment_svc.ErrNotText), ShouldBeTrue)

		// HTTPHandler: PNG 允许 inline，HTML 强制 attachment，均带 nosniff 与 sandbox CSP。
		h := svc.HTTPHandler()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/"+pngRef.SHA256, nil))
		So(rec.Code, ShouldEqual, http.StatusOK)
		So(rec.Header().Get("X-Content-Type-Options"), ShouldEqual, "nosniff")
		So(rec.Header().Get("Content-Security-Policy"), ShouldContainSubstring, "sandbox")
		So(rec.Header().Get("Content-Disposition"), ShouldStartWith, "inline")
		So(rec.Body.Bytes(), ShouldResemble, pngData)

		htmlRef, err := svc.Put(context.Background(), bytes.NewReader([]byte("<script>alert(1)</script>")), "evil.html", "text/html")
		So(err, ShouldBeNil)
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/"+htmlRef.SHA256+"?name=evil.html", nil))
		So(rec2.Code, ShouldEqual, http.StatusOK)
		So(rec2.Header().Get("Content-Disposition"), ShouldStartWith, "attachment")
	})
}

func TestAttachmentSvc_BackgroundUploadLifecycle(t *testing.T) {
	Convey("后台上传：离线恢复、配额暂停与恢复、超限不重试、重启恢复与跨账号隔离", t, func() {
		Convey("离线退避后在网络恢复时立即上传成功", func() {
			dir := t.TempDir()
			repo := newFakeAttachmentRepo()
			var offline atomic.Bool
			offline.Store(true)
			var attempts atomic.Int32
			uploaded := make(chan string, 1)

			svc := attachment_svc.New(attachment_svc.Options{
				Dir:            dir,
				Repo:           repo,
				AccountID:      func(context.Context) (int64, bool) { return 1, true },
				BackoffBase:    10 * time.Second, // 足够长，证明是 OnNetworkRecovery 立刻唤醒而非自然到期
				BackoffCap:     time.Minute,
				SweepStartWait: time.Hour,
				Server: &fakeServerClient{
					putFn: func(_ context.Context, h string, _ io.ReadSeeker, _ int64) error {
						attempts.Add(1)
						if offline.Load() {
							return server_svc.ErrServerUnreachable
						}
						select {
						case uploaded <- h:
						default:
						}
						return nil
					},
				},
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			svc.Start(ctx)
			defer svc.Stop()

			ref, err := svc.Put(ctx, bytes.NewReader([]byte("offline then online")), "note.txt", "text/plain")
			So(err, ShouldBeNil)
			repo.setSyncable(1, ref.SHA256)
			svc.EnsureUploaded(ctx, []string{ref.SHA256})

			// 等待首次失败落库
			require.Eventually(t, func() bool {
				return attempts.Load() >= 1
			}, 2*time.Second, 10*time.Millisecond)

			offline.Store(false)
			svc.OnNetworkRecovery(ctx)

			select {
			case got := <-uploaded:
				So(got, ShouldEqual, ref.SHA256)
			case <-time.After(2 * time.Second):
				t.Fatal("expected upload after network recovery")
			}

			require.Eventually(t, func() bool {
				st, _ := svc.Stat(ctx, ref.SHA256)
				return st != nil && st.State == attachment_repo.StateUploaded
			}, 2*time.Second, 10*time.Millisecond)
		})

		Convey("507 配额拒绝停止重试并暴露为 quota 状态，直到 RetryNow 或新登录", func() {
			dir := t.TempDir()
			repo := newFakeAttachmentRepo()
			var quotaFull atomic.Bool
			quotaFull.Store(true)
			var attempts atomic.Int32
			uploaded := make(chan string, 1)

			svc := attachment_svc.New(attachment_svc.Options{
				Dir:            dir,
				Repo:           repo,
				AccountID:      func(context.Context) (int64, bool) { return 1, true },
				BackoffBase:    5 * time.Millisecond,
				BackoffCap:     20 * time.Millisecond,
				SweepStartWait: time.Hour,
				Server: &fakeServerClient{
					putFn: func(_ context.Context, h string, _ io.ReadSeeker, _ int64) error {
						attempts.Add(1)
						if quotaFull.Load() {
							return server_svc.ErrAttachmentQuotaExceeded
						}
						uploaded <- h
						return nil
					},
				},
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			svc.Start(ctx)
			defer svc.Stop()

			ref, err := svc.Put(ctx, bytes.NewReader([]byte("quota test")), "q.txt", "text/plain")
			So(err, ShouldBeNil)
			repo.setSyncable(1, ref.SHA256)
			svc.EnsureUploaded(ctx, []string{ref.SHA256})

			require.Eventually(t, func() bool {
				st, _ := svc.Stat(ctx, ref.SHA256)
				return st != nil && st.State == attachment_repo.StateQuota && st.QuotaBlocked
			}, 2*time.Second, 10*time.Millisecond)

			// 短暂等待确认不再自动重试
			before := attempts.Load()
			time.Sleep(60 * time.Millisecond)
			So(attempts.Load(), ShouldEqual, before)

			// 释放配额后 RetryNow 立即恢复上传
			quotaFull.Store(false)
			So(svc.RetryNow(ctx, ref.SHA256), ShouldBeNil)
			select {
			case got := <-uploaded:
				So(got, ShouldEqual, ref.SHA256)
			case <-time.After(2 * time.Second):
				t.Fatal("expected upload after RetryNow")
			}
		})

		Convey("413 too_large 永不重试；重启时把遗留的 uploading 行恢复上传", func() {
			dir := t.TempDir()
			repo := newFakeAttachmentRepo()
			data1 := []byte("too large on server")
			h1 := sha256Of(data1)
			data2 := []byte("stuck uploading before crash")
			h2 := sha256Of(data2)

			// 预先落盘两个文件与两行状态（其中 h2 为上次崩溃留下的 uploading）
			for _, pair := range []struct {
				h string
				b []byte
				s string
			}{
				{h1, data1, attachment_repo.StatePending},
				{h2, data2, attachment_repo.StateUploading},
			} {
				p := filepath.Join(dir, pair.h[:2], pair.h)
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, pair.b, 0o600))
				require.NoError(t, repo.Create(context.Background(), &attachment_repo.Attachment{
					SHA256: pair.h, Size: int64(len(pair.b)), State: pair.s,
				}))
				repo.setSyncable(1, pair.h)
			}

			var h1Calls atomic.Int32
			h2Done := make(chan struct{}, 1)
			svc := attachment_svc.New(attachment_svc.Options{
				Dir:            dir,
				Repo:           repo,
				AccountID:      func(context.Context) (int64, bool) { return 1, true },
				BackoffBase:    5 * time.Millisecond,
				BackoffCap:     20 * time.Millisecond,
				SweepStartWait: time.Hour,
				Server: &fakeServerClient{
					putFn: func(_ context.Context, h string, _ io.ReadSeeker, _ int64) error {
						if h == h1 {
							h1Calls.Add(1)
							return server_svc.ErrAttachmentTooLarge
						}
						if h == h2 {
							select {
							case h2Done <- struct{}{}:
							default:
							}
							return nil
						}
						return nil
					},
				},
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			svc.Start(ctx)
			defer svc.Stop()

			select {
			case <-h2Done:
			case <-time.After(2 * time.Second):
				t.Fatal("expected stuck uploading row to resume on Start")
			}
			require.Eventually(t, func() bool {
				st, _ := svc.Stat(ctx, h1)
				return st != nil && st.State == attachment_repo.StateTooLarge
			}, 2*time.Second, 10*time.Millisecond)

			// 即使调用 RetryNow，too_large 也不得再次上传
			_ = svc.RetryNow(ctx, h1)
			time.Sleep(50 * time.Millisecond)
			So(h1Calls.Load(), ShouldEqual, int32(1))
		})

		Convey("切换账号后，属于账号 A 的附件绝不上传到账号 B", func() {
			dir := t.TempDir()
			repo := newFakeAttachmentRepo()
			var currentAccount atomic.Int64
			currentAccount.Store(2) // 当前登录的是账号 B

			var uploadedHashes sync.Map
			svc := attachment_svc.New(attachment_svc.Options{
				Dir:            dir,
				Repo:           repo,
				AccountID:      func(context.Context) (int64, bool) { return currentAccount.Load(), true },
				BackoffBase:    5 * time.Millisecond,
				BackoffCap:     20 * time.Millisecond,
				SweepStartWait: time.Hour,
				Server: &fakeServerClient{
					putFn: func(_ context.Context, h string, _ io.ReadSeeker, _ int64) error {
						uploadedHashes.Store(h, currentAccount.Load())
						return nil
					},
				},
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			svc.Start(ctx)
			defer svc.Stop()

			refA, err := svc.Put(ctx, bytes.NewReader([]byte("secret of account A")), "a.txt", "text/plain")
			So(err, ShouldBeNil)
			refB, err := svc.Put(ctx, bytes.NewReader([]byte("file of account B")), "b.txt", "text/plain")
			So(err, ShouldBeNil)
			repo.setSyncable(1, refA.SHA256) // 仅属于账号 A
			repo.setSyncable(2, refB.SHA256) // 属于账号 B

			svc.EnsureUploaded(ctx, []string{refA.SHA256, refB.SHA256})

			require.Eventually(t, func() bool {
				_, ok := uploadedHashes.Load(refB.SHA256)
				return ok
			}, 2*time.Second, 10*time.Millisecond)

			time.Sleep(50 * time.Millisecond)
			_, leaked := uploadedHashes.Load(refA.SHA256)
			So(leaked, ShouldBeFalse)
		})
	})
}

func TestAttachmentSvc_SweepBoundaries(t *testing.T) {
	Convey("Sweep 30 天未引用清理、保护正在写入/上传的文件并清理超 1 天孤立临时文件", t, func() {
		dir := t.TempDir()
		repo := newFakeAttachmentRepo()
		now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

		writeLocal := func(content string, state string, lastRef time.Time) string {
			b := []byte(content)
			h := sha256Of(b)
			p := filepath.Join(dir, h[:2], h)
			require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
			require.NoError(t, os.WriteFile(p, b, 0o600))
			require.NoError(t, repo.Create(context.Background(), &attachment_repo.Attachment{
				SHA256:           h,
				Size:             int64(len(b)),
				State:            state,
				LastReferencedAt: lastRef.UnixMilli(),
				Createtime:       lastRef.UnixMilli(),
				Updatetime:       lastRef.UnixMilli(),
			}))
			return h
		}

		hOldUnref := writeLocal("old unreferenced", attachment_repo.StateUploaded, now.Add(-31*24*time.Hour))
		hRecentUnref := writeLocal("recent unreferenced", attachment_repo.StateUploaded, now.Add(-29*24*time.Hour))
		hLiveRef := writeLocal("still referenced", attachment_repo.StateUploaded, now.Add(-40*24*time.Hour))
		hUploading := writeLocal("currently uploading", attachment_repo.StateUploading, now.Add(-40*24*time.Hour))

		// 孤立临时文件：一个 25 小时前（应删），一个 1 小时前（应保留）
		tmpDir := filepath.Join(dir, ".tmp")
		require.NoError(t, os.MkdirAll(tmpDir, 0o755))
		oldTmp := filepath.Join(tmpDir, "orphan-old.tmp")
		newTmp := filepath.Join(tmpDir, "fresh.tmp")
		require.NoError(t, os.WriteFile(oldTmp, []byte("old"), 0o600))
		require.NoError(t, os.WriteFile(newTmp, []byte("new"), 0o600))
		oldTime := now.Add(-25 * time.Hour)
		newTime := now.Add(-1 * time.Hour)
		require.NoError(t, os.Chtimes(oldTmp, oldTime, oldTime))
		require.NoError(t, os.Chtimes(newTmp, newTime, newTime))

		svc := attachment_svc.New(attachment_svc.Options{
			Dir:  dir,
			Repo: repo,
			Now:  func() time.Time { return now },
			ReferencedHashes: func(context.Context) (map[string]struct{}, error) {
				return map[string]struct{}{hLiveRef: {}}, nil
			},
		})

		res, err := svc.Sweep(context.Background())
		So(err, ShouldBeNil)
		So(res.DeletedRows, ShouldEqual, 1)
		So(res.DeletedFiles, ShouldEqual, 1)
		So(res.DeletedOrphanTemps, ShouldEqual, 1)

		// hOldUnref 已被删除
		_, err = os.Stat(filepath.Join(dir, hOldUnref[:2], hOldUnref))
		So(os.IsNotExist(err), ShouldBeTrue)
		row, _ := repo.FindBySHA256(context.Background(), hOldUnref)
		So(row, ShouldBeNil)

		// 其余三个必须保留
		for _, keep := range []string{hRecentUnref, hLiveRef, hUploading} {
			_, err := os.Stat(filepath.Join(dir, keep[:2], keep))
			So(err, ShouldBeNil)
			r, _ := repo.FindBySHA256(context.Background(), keep)
			So(r, ShouldNotBeNil)
		}

		// 临时文件边界
		_, err = os.Stat(oldTmp)
		So(os.IsNotExist(err), ShouldBeTrue)
		_, err = os.Stat(newTmp)
		So(err, ShouldBeNil)
	})
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
