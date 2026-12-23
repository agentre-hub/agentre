package model_catalog_svc

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/usagekit/builtin"
)

const (
	// interval 是两次取资料的间隔;抖动只往早了偏,保证「最迟一小时」。
	interval = time.Hour
	// jitterShare 是抖动占间隔的最大份额的倒数(1/10)。
	jitterShare = 10
	// retryInitial 是失败后第一次重试的间隔,之后翻倍,封顶 interval。
	retryInitial = time.Minute
)

// Options 是宿主注入的部分。
type Options struct {
	// Server 是此刻登录着的 server 地址,空串 = 未登录。出错时保持现状。它在本服务的锁里
	// 被调用,不能反过来调本服务。
	Server func(ctx context.Context) (string, error)
	// Fetch 用本设备的账号凭据读 syncwire.PathModelCatalog,交回信封里的 data。revision
	// 为空表示要整份。
	Fetch func(ctx context.Context, revision string) (json.RawMessage, error)
	Store Store
	// Apply 换上要用的资料;内容没变也会调到。
	Apply func(usagekit.Catalog)
	// After 与 Jitter 是时钟与随机数接缝,nil 用 time.After 与 rand.Float64。
	After  func(time.Duration) <-chan time.Time
	Jitter func() float64
}

// Syncer 按「启动时、之后每小时、账号变了、宿主要求时」取模型资料。同时只有一个请求在路上。
type Syncer struct {
	opts Options
	kick chan struct{}
	wg   sync.WaitGroup

	mu      sync.Mutex // 护住下面的字段,并让「认账号 → 换资料」不被别人插进来
	ctx     context.Context
	cancel  context.CancelFunc
	stopped bool
	started bool
	loaded  bool
	saved   saved
	flight  *flight
}

// saved 是手里这份来自 server 的资料。
type saved struct {
	server string
	answer Answer
}

// stored 是落盘的样子:资料按收到的原样存,读回来过同一套校验。
type stored struct {
	Server  string          `json:"server"`
	Catalog json.RawMessage `json:"catalog"`
}

type flight struct {
	done chan struct{}
	err  error
	// superseded 表示请求途中账号换了,结果丢掉了。
	superseded bool
}

// New 构造一个尚未启动的 Syncer。
func New(opts Options) *Syncer {
	if opts.After == nil {
		opts.After = time.After
	}
	if opts.Jitter == nil {
		opts.Jitter = rand.Float64
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Syncer{opts: opts, kick: make(chan struct{}, 1), ctx: ctx, cancel: cancel}
}

var defaultSyncer atomic.Pointer[Syncer]

// Default 是本进程装配的那一个,没装配时为 nil。
func Default() *Syncer { return defaultSyncer.Load() }

// SetDefault 由 bootstrap 装配。
func SetDefault(s *Syncer) { defaultSyncer.Store(s) }

// Start 换上本机存下的那一份(只读本地,返回时已生效),然后在后台按时取。
func (s *Syncer) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.stopped {
		return
	}
	s.started = true
	s.cancel()
	s.ctx, s.cancel = context.WithCancel(ctx)
	_, _ = s.reconcileLocked(s.ctx) // 读账号失败已记日志,后台那次会再认。
	s.wg.Add(1)
	go s.loop(s.ctx)
}

// Stop 取消在路上的请求并结束定时,返回时后台已经收干净。
func (s *Syncer) Stop() {
	s.mu.Lock()
	s.stopped = true
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
}

// AccountChanged 在登录、登出、换账号之后调用:立刻按新账号换上该用的那一份,并让后台马上
// 取一次。
func (s *Syncer) AccountChanged(ctx context.Context) {
	s.mu.Lock()
	_, _ = s.reconcileLocked(ctx) // 读账号失败已记日志,后台那次会再认。
	s.mu.Unlock()
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Refresh 现在就取一次;已经有请求在路上时等它的结果。未登录时什么也不做。ctx 只管等多久,
// 请求本身随 Stop 结束。
func (s *Syncer) Refresh(ctx context.Context) error {
	for {
		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			return nil
		}
		f := s.flight
		if f == nil {
			f = &flight{done: make(chan struct{})}
			s.flight = f
			s.wg.Add(1)
			go s.run(s.ctx, f)
		}
		s.mu.Unlock()
		select {
		case <-f.done:
		case <-ctx.Done():
			return ctx.Err()
		}
		if !f.superseded {
			return f.err
		}
	}
}

func (s *Syncer) run(ctx context.Context, f *flight) {
	defer s.wg.Done()
	f.superseded, f.err = s.fetch(ctx)
	s.mu.Lock()
	s.flight = nil
	s.mu.Unlock()
	close(f.done)
}

func (s *Syncer) fetch(ctx context.Context) (superseded bool, err error) {
	s.mu.Lock()
	server, err := s.reconcileLocked(ctx)
	revision := ""
	if server == s.saved.server {
		revision = s.saved.answer.Revision
	}
	s.mu.Unlock()
	if err != nil || server == "" {
		return false, err
	}

	data, err := s.opts.Fetch(ctx, revision)
	if err != nil {
		return false, err
	}
	answer, err := Decode(data)
	if err != nil {
		return false, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now, err := s.opts.Server(ctx)
	if err != nil {
		return false, err
	}
	if now != server {
		return true, nil
	}
	if answer.Unchanged {
		if revision == "" || answer.Revision != revision {
			return false, errors.New("model catalog: unchanged answer for a revision that was not asked")
		}
		return false, nil
	}
	s.saved = saved{server: server, answer: answer}
	s.opts.Apply(answer.Catalog)
	b, err := json.Marshal(stored{Server: server, Catalog: data})
	if err == nil {
		err = s.opts.Store.Save(b)
	}
	if err != nil {
		// 这一次照样用上,重启后再取。
		logger.Ctx(ctx).Warn("model_catalog_svc: saving the model catalog failed", zap.Error(err))
	}
	return false, nil
}

// reconcileLocked 按此刻的账号换上该用的那一份,交回那台 server 的地址。
func (s *Syncer) reconcileLocked(ctx context.Context) (string, error) {
	s.loadLocked(ctx)
	server, err := s.opts.Server(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("model_catalog_svc: reading the account failed", zap.Error(err))
		return "", err
	}
	if server != "" && server == s.saved.server {
		s.opts.Apply(s.saved.answer.Catalog)
	} else {
		s.opts.Apply(builtin.BuiltinCatalog())
	}
	return server, nil
}

// loadLocked 第一次用到时读本机存下的那一份;读不出来就当没有。
func (s *Syncer) loadLocked(ctx context.Context) {
	if s.loaded {
		return
	}
	s.loaded = true
	b, err := s.opts.Store.Load()
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var file stored
	var answer Answer
	if err == nil {
		err = json.Unmarshal(b, &file)
	}
	if err == nil {
		answer, err = Decode(file.Catalog)
	}
	if err != nil || answer.Unchanged {
		logger.Ctx(ctx).Warn("model_catalog_svc: the saved model catalog is unusable, using the built-in one", zap.Error(err))
		return
	}
	s.saved = saved{server: file.Server, answer: answer}
}

func (s *Syncer) loop(ctx context.Context) {
	defer s.wg.Done()
	var retry time.Duration
	for ctx.Err() == nil {
		delay := interval
		if err := s.Refresh(ctx); err != nil && ctx.Err() == nil {
			retry = min(max(retry*2, retryInitial), interval)
			delay = retry
			logger.Ctx(ctx).Warn("model_catalog_svc: fetching the model catalog failed",
				zap.Duration("retryIn", delay), zap.Error(err))
		} else {
			retry = 0
		}
		delay -= time.Duration(s.opts.Jitter() * float64(delay/jitterShare))
		select {
		case <-ctx.Done():
			return
		case <-s.opts.After(delay):
		case <-s.kick:
		}
	}
}
