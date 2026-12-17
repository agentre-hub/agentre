package attachment_svc_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre/internal/service/attachment_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
)

// putPending 落盘一份附件并直接置为待上传，登记给指定账号。
func putPending(t *testing.T, svc attachment_svc.AttachmentSvc, repo *fakeAttachmentRepo, account int64, content string) string {
	t.Helper()
	ref, err := svc.Put(context.Background(), bytes.NewReader([]byte(content)), "", "text/plain")
	require.NoError(t, err)
	repo.setSyncable(account, ref.SHA256)
	require.NoError(t, repo.MarkPending(context.Background(), []string{ref.SHA256}, 1))
	return ref.SHA256
}

func startedSvc(t *testing.T, opts attachment_svc.Options) attachment_svc.AttachmentSvc {
	t.Helper()
	opts.Dir = t.TempDir()
	opts.SweepStartWait = time.Hour
	if opts.AccountID == nil {
		opts.AccountID = func(context.Context) (int64, bool) { return 2, true }
	}
	svc := attachment_svc.New(opts)
	t.Cleanup(svc.Stop)
	return svc
}

// 账号 A 留下的待上传附件一直到期，不能让账号 B 失败的那份等不到退避重试。
func TestUploadWorker_RetriesWhileAnotherAccountsUploadsStayPending(t *testing.T) {
	repo := newFakeAttachmentRepo()
	var calls atomic.Int32
	svc := startedSvc(t, attachment_svc.Options{
		Repo: repo, BackoffBase: 5 * time.Millisecond, BackoffCap: 20 * time.Millisecond,
		Server: &fakeServerClient{putFn: func(context.Context, string, io.ReadSeeker, int64) error {
			if calls.Add(1) == 1 {
				return fmt.Errorf("server: 500")
			}
			return nil
		}},
	})
	putPending(t, svc, repo, 1, "account A")
	mine := putPending(t, svc, repo, 2, "account B")

	svc.Start(context.Background())

	require.Eventually(t, func() bool {
		st, _ := svc.Stat(context.Background(), mine)
		return st != nil && st.State == attachment_repo.StateUploaded
	}, 2*time.Second, 5*time.Millisecond)
}

// 账号 A 的积压再多，也不能挡住账号 B；B 自己超过一批时也要一次传完。
func TestUploadWorker_DrainsEveryDueUploadOfTheCurrentAccount(t *testing.T) {
	repo := newFakeAttachmentRepo()
	var mu sync.Mutex
	uploaded := map[string]bool{}
	svc := startedSvc(t, attachment_svc.Options{
		Repo: repo,
		Server: &fakeServerClient{putFn: func(_ context.Context, h string, _ io.ReadSeeker, _ int64) error {
			mu.Lock()
			defer mu.Unlock()
			uploaded[h] = true
			return nil
		}},
	})
	for i := range 40 {
		putPending(t, svc, repo, 1, fmt.Sprintf("A-%d", i))
	}
	for i := range 40 {
		putPending(t, svc, repo, 2, fmt.Sprintf("B-%d", i))
	}

	svc.Start(context.Background())

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(uploaded) == 40
	}, 2*time.Second, 5*time.Millisecond)
}

// 离线时一份失败就停下整批，按退避等待，不逐份空转。
func TestUploadWorker_OfflineStopsTheBatchUntilTheBackoffExpires(t *testing.T) {
	repo := newFakeAttachmentRepo()
	var calls atomic.Int32
	svc := startedSvc(t, attachment_svc.Options{
		Repo: repo, BackoffBase: time.Minute, BackoffCap: time.Hour,
		Server: &fakeServerClient{putFn: func(context.Context, string, io.ReadSeeker, int64) error {
			calls.Add(1)
			return server_svc.ErrServerUnreachable
		}},
	})
	for i := range 5 {
		putPending(t, svc, repo, 2, fmt.Sprintf("offline-%d", i))
	}

	svc.Start(context.Background())

	require.Eventually(t, func() bool { return calls.Load() >= 1 }, 2*time.Second, 5*time.Millisecond)
	time.Sleep(80 * time.Millisecond)
	// Put 与 Start 的唤醒信号最多各触发一轮。
	require.LessOrEqual(t, calls.Load(), int32(2))
}

// 配额暂停到次日自动解除，期间没有任何别的事件唤醒。
func TestUploadWorker_QuotaPauseEndsAtTheNextDayWithoutAnyOtherEvent(t *testing.T) {
	repo := newFakeAttachmentRepo()
	started := time.Now()
	midnight := time.Date(2026, 12, 15, 0, 0, 0, 0, time.Local)
	now := func() time.Time { return midnight.Add(time.Since(started) - 300*time.Millisecond) }
	svc := startedSvc(t, attachment_svc.Options{
		Repo: repo, Now: now,
		Server: &fakeServerClient{putFn: func(context.Context, string, io.ReadSeeker, int64) error {
			if now().Before(midnight) {
				return server_svc.ErrAttachmentQuotaExceeded
			}
			return nil
		}},
	})
	hash := putPending(t, svc, repo, 2, "quota")

	svc.Start(context.Background())

	require.Eventually(t, func() bool {
		st, _ := svc.Stat(context.Background(), hash)
		return st != nil && st.State == attachment_repo.StateUploaded
	}, 3*time.Second, 10*time.Millisecond)
}

// 同一份远端附件被两处同时打开，先来的那处关掉不能让另一处跟着失败。
func TestOpen_CancelledCallerDoesNotFailTheOtherWaiters(t *testing.T) {
	body := []byte("shared download")
	hash := sha256Of(body)
	entered, release := make(chan struct{}), make(chan struct{})
	svc := attachment_svc.New(attachment_svc.Options{
		Dir: t.TempDir(), Repo: newFakeAttachmentRepo(),
		Server: &fakeServerClient{getFn: func(ctx context.Context, _ string) (io.ReadCloser, int64, error) {
			close(entered)
			select {
			case <-release:
				return io.NopCloser(bytes.NewReader(body)), int64(len(body)), nil
			case <-ctx.Done():
				return nil, 0, ctx.Err()
			}
		}},
	})

	firstCtx, cancelFirst := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	go func() {
		_, _, err := svc.Open(firstCtx, hash)
		firstErr <- err
	}()
	<-entered
	secondErr := make(chan error, 1)
	go func() {
		rc, _, err := svc.Open(context.Background(), hash)
		if err == nil {
			_ = rc.Close()
		}
		secondErr <- err
	}()
	time.Sleep(20 * time.Millisecond) // 让第二处挂到同一次下载上
	cancelFirst()
	require.Error(t, <-firstErr)
	close(release)
	require.NoError(t, <-secondErr)
}

// 清理列出候选之后，同一份内容又被贴进来：文件和记录都必须留下。
func TestSweep_KeepsAnAttachmentAddedAgainAfterTheCandidatesWereListed(t *testing.T) {
	repo := &putDuringSweepRepo{fakeAttachmentRepo: newFakeAttachmentRepo()}
	now := time.Now()
	svc := attachment_svc.New(attachment_svc.Options{Dir: t.TempDir(), Repo: repo, Now: func() time.Time { return now }})
	ref, err := svc.Put(context.Background(), bytes.NewReader([]byte("again")), "", "text/plain")
	require.NoError(t, err)
	repo.mu.Lock()
	old := now.Add(-40 * 24 * time.Hour).UnixMilli()
	repo.rows[ref.SHA256].LastReferencedAt = old
	repo.rows[ref.SHA256].Createtime = old
	repo.mu.Unlock()
	repo.afterList = func() {
		_, err := svc.Put(context.Background(), bytes.NewReader([]byte("again")), "", "text/plain")
		require.NoError(t, err)
	}

	res, err := svc.Sweep(context.Background())

	require.NoError(t, err)
	require.Zero(t, res.DeletedRows)
	rc, _, err := svc.Open(context.Background(), ref.SHA256)
	require.NoError(t, err)
	_ = rc.Close()
}

type putDuringSweepRepo struct {
	*fakeAttachmentRepo
	afterList func()
}

func (r *putDuringSweepRepo) ListUnreferencedBefore(ctx context.Context, cutoffMs int64) ([]*attachment_repo.Attachment, error) {
	rows, err := r.fakeAttachmentRepo.ListUnreferencedBefore(ctx, cutoffMs)
	r.afterList()
	return rows, err
}
