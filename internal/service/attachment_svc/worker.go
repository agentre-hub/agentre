package attachment_svc

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
)

func (s *service) EnsureUploaded(ctx context.Context, hashes []string) {
	if len(hashes) == 0 {
		return
	}
	repo := s.repo()
	if repo == nil {
		return
	}
	if err := repo.MarkPending(ctx, hashes, s.now().UnixMilli()); err != nil {
		logger.Ctx(ctx).Warn("attachment_svc.EnsureUploaded: mark pending failed", zap.Error(err))
		return
	}
	s.wakeWorker()
}

func (s *service) RetryNow(ctx context.Context, sha256Hex string) error {
	repo := s.repo()
	if repo == nil {
		return nil
	}
	nowMs := s.now().UnixMilli()
	if strings.TrimSpace(sha256Hex) == "" {
		if err := repo.ResetQuotaRetries(ctx, nowMs); err != nil {
			return err
		}
		s.forceDue.Store(true)
		s.wakeWorker()
		return nil
	}
	hash, err := normalizeValidHash(sha256Hex)
	if err != nil {
		return err
	}
	row, err := repo.FindBySHA256(ctx, hash)
	if err != nil {
		return err
	}
	if row == nil {
		return ErrNotFound
	}
	// 413 too_large 永不重试；已上传也不必重传。
	if row.State == attachment_repo.StateTooLarge || row.State == attachment_repo.StateUploaded {
		return nil
	}
	row.State = attachment_repo.StatePending
	row.Attempts = 0
	row.NextRetryAt = 0
	row.UploadError = ""
	row.Updatetime = nowMs
	if err := repo.Update(ctx, row); err != nil {
		return err
	}
	s.wakeWorker()
	return nil
}

func (s *service) OnLogin(_ context.Context) {
	// 只立原子标记并唤醒后台工作协程，绝不在事件回调里起无主 goroutine 或碰仓储：
	// 服务未启动或已停止时是安全空操作。
	s.loginReset.Store(true)
	s.forceDue.Store(true)
	s.wakeWorker()
}

func (s *service) OnNetworkRecovery(_ context.Context) {
	s.forceDue.Store(true)
	s.wakeWorker()
}

func (s *service) Start(ctx context.Context) {
	s.startOnce.Do(func() {
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		go func() {
			select {
			case <-s.stopCh:
			case <-ctx.Done():
			}
			cancel()
		}()

		if repo := s.repo(); repo != nil {
			if err := repo.ResetStuckUploading(runCtx, s.now().UnixMilli()); err != nil {
				logger.Ctx(runCtx).Warn("attachment_svc.Start: reset stuck uploading failed", zap.Error(err))
			}
		}

		s.wg.Add(2)
		go func() {
			defer s.wg.Done()
			s.uploadLoop(runCtx)
		}()
		go func() {
			defer s.wg.Done()
			s.sweepLoop(runCtx)
		}()
		s.wakeWorker()
	})
}

func (s *service) Stop() {
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.wg.Wait()
}

func (s *service) wakeWorker() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *service) currentAccount(ctx context.Context) (int64, bool) {
	if s.opts.AccountID == nil {
		return 0, false
	}
	id, ok := s.opts.AccountID(ctx)
	if !ok || id <= 0 {
		return 0, false
	}
	return id, true
}

func (s *service) uploadLoop(ctx context.Context) {
	lastDay := s.now().Format("2006-01-02")
	var timer *time.Timer
	stopTimer := func() {
		if timer == nil {
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer = nil
	}
	defer stopTimer()

	for {
		stopTimer()

		// 新登录：清除旧账号或旧周期留下的配额暂停，并把当前账号可同步的 local 附件排入队列。
		if s.loginReset.Swap(false) {
			s.handleLoginReset(ctx)
		}

		// 跨日自动解除配额暂停（spec：配额拒绝直到次日、手动重试或新登录）。
		if today := s.now().Format("2006-01-02"); today != lastDay {
			lastDay = today
			if repo := s.repo(); repo != nil {
				_ = repo.ResetQuotaRetries(ctx, s.now().UnixMilli())
			}
		}

		wait := s.drainUploads(ctx)
		if ctx.Err() != nil {
			return
		}
		// 最晚在下一个本地零点醒来：配额暂停到次日要自动解除，不能指望别的事件来唤醒。
		if day := s.untilNextDay(); wait <= 0 || wait > day {
			wait = day
		}
		timer = time.NewTimer(wait)

		select {
		case <-ctx.Done():
			return
		case <-s.wakeCh:
		case <-timer.C:
		}
	}
}

func (s *service) untilNextDay() time.Duration {
	now := s.now()
	next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
	return max(next.Sub(now), time.Millisecond)
}

func (s *service) handleLoginReset(ctx context.Context) {
	repo := s.repo()
	if repo == nil {
		return
	}
	nowMs := s.now().UnixMilli()
	if err := repo.ResetQuotaRetries(ctx, nowMs); err != nil {
		logger.Ctx(ctx).Warn("attachment_svc.handleLoginReset: reset quota retries failed", zap.Error(err))
	}
	if accountID, ok := s.currentAccount(ctx); ok {
		if syncable, err := repo.SyncableAttachmentHashes(ctx, accountID); err == nil && len(syncable) > 0 {
			hashes := make([]string, 0, len(syncable))
			for h := range syncable {
				hashes = append(hashes, h)
			}
			_ = repo.MarkPending(ctx, hashes, nowMs)
		}
	}
}

// drainUploads 顺序逐个上传当前账号下到期且仍被可同步审阅引用的附件；返回当前账号
// 最近一次退避重试还要等多久（0 表示没有要等的重试）。
func (s *service) drainUploads(ctx context.Context) time.Duration {
	if s.opts.Server == nil {
		return 0
	}
	repo := s.repo()
	if repo == nil {
		return 0
	}
	accountID, loggedIn := s.currentAccount(ctx)
	if !loggedIn {
		return 0
	}

	syncable, err := repo.SyncableAttachmentHashes(ctx, accountID)
	if err != nil {
		logger.Ctx(ctx).Warn("attachment_svc.drainUploads: list syncable hashes failed", zap.Error(err))
		return s.opts.BackoffBase
	}
	pending, err := repo.ListPendingUploads(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("attachment_svc.drainUploads: list pending uploads failed", zap.Error(err))
		return s.opts.BackoffBase
	}

	cutoff := s.now().UnixMilli()
	if s.forceDue.Swap(false) {
		cutoff = math.MaxInt64
	}
	var nextAt int64
	for _, row := range pending {
		if ctx.Err() != nil {
			return 0
		}
		// 账号隔离：只上传属于当前账号（或未认领）的存活审阅所引用的附件；属于其他账号的
		// 原样留在队列里，既不发给当前账号，也不参与当前账号的重试计时。
		if _, ok := syncable[row.SHA256]; !ok {
			continue
		}
		stopBatch := false
		if row.NextRetryAt <= cutoff {
			stopBatch = s.uploadOne(ctx, row)
		}
		if row.State == attachment_repo.StatePending && row.NextRetryAt > 0 &&
			(stopBatch || nextAt == 0 || row.NextRetryAt < nextAt) {
			nextAt = row.NextRetryAt
		}
		if stopBatch {
			break
		}
	}
	if nextAt == 0 {
		return 0
	}
	return max(time.Duration(nextAt-s.now().UnixMilli())*time.Millisecond, time.Millisecond)
}

// uploadOne 上传单份附件。返回 true 表示本轮应立即中止（例如配额已满或离线）。
func (s *service) uploadOne(ctx context.Context, row *attachment_repo.Attachment) bool {
	repo := s.repo()
	root, err := s.rootDir()
	if err != nil {
		return true
	}

	untrack := s.trackUpload(row.SHA256)
	defer untrack()

	f, err := os.Open(s.blobPath(root, row.SHA256))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// 本机已无文件，退回 local 避免无限重试。
			row.State = attachment_repo.StateLocal
			row.Updatetime = s.now().UnixMilli()
			_ = repo.Update(ctx, row)
		}
		return false
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return false
	}

	row.State = attachment_repo.StateUploading
	row.Updatetime = s.now().UnixMilli()
	if err := repo.Update(ctx, row); err != nil {
		return false
	}

	err = s.opts.Server.PutAttachment(ctx, row.SHA256, f, fi.Size())
	nowMs := s.now().UnixMilli()
	switch {
	case err == nil:
		row.State = attachment_repo.StateUploaded
		row.UploadError = ""
		row.NextRetryAt = 0
		row.Updatetime = nowMs
		_ = repo.Update(ctx, row)
		logger.Ctx(ctx).Debug("attachment_svc.uploadOne: uploaded",
			zap.String("sha256", row.SHA256[:12]), zap.Int64("size", fi.Size()))
		return false

	case errors.Is(err, server_svc.ErrAttachmentTooLarge):
		row.State = attachment_repo.StateTooLarge
		row.UploadError = "too_large"
		row.NextRetryAt = 0
		row.Updatetime = nowMs
		_ = repo.Update(ctx, row)
		logger.Ctx(ctx).Warn("attachment_svc.uploadOne: rejected as too_large",
			zap.String("sha256", row.SHA256[:12]), zap.Int64("size", fi.Size()))
		return false

	case errors.Is(err, server_svc.ErrAttachmentQuotaExceeded):
		row.State = attachment_repo.StateQuota
		row.UploadError = "quota"
		row.NextRetryAt = 0
		row.Updatetime = nowMs
		_ = repo.Update(ctx, row)
		logger.Ctx(ctx).Warn("attachment_svc.uploadOne: paused due to quota",
			zap.String("sha256", row.SHA256[:12]))
		return true

	case errors.Is(err, server_svc.ErrNotLoggedIn):
		row.State = attachment_repo.StatePending
		row.NextRetryAt = 0
		row.Updatetime = nowMs
		_ = repo.Update(ctx, row)
		return true

	default:
		row.Attempts++
		delay := s.backoffDuration(row.Attempts)
		row.State = attachment_repo.StatePending
		row.UploadError = err.Error()
		row.NextRetryAt = nowMs + delay.Milliseconds()
		row.Updatetime = nowMs
		_ = repo.Update(ctx, row)
		logger.Ctx(ctx).Debug("attachment_svc.uploadOne: upload failed, scheduled backoff",
			zap.String("sha256", row.SHA256[:12]), zap.Int("attempts", row.Attempts),
			zap.Duration("retryIn", delay))
		return errors.Is(err, server_svc.ErrServerUnreachable)
	}
}

func (s *service) backoffDuration(attempts int) time.Duration {
	if attempts <= 1 {
		return s.opts.BackoffBase
	}
	shift := attempts - 1
	if shift > 20 {
		shift = 20
	}
	d := s.opts.BackoffBase * time.Duration(1<<shift)
	if d > s.opts.BackoffCap || d <= 0 {
		return s.opts.BackoffCap
	}
	return d
}

func (s *service) sweepLoop(ctx context.Context) {
	startTimer := time.NewTimer(s.opts.SweepStartWait)
	defer startTimer.Stop()

	select {
	case <-ctx.Done():
		return
	case <-startTimer.C:
		if _, err := s.Sweep(ctx); err != nil {
			logger.Ctx(ctx).Warn("attachment_svc.sweepLoop: initial sweep failed", zap.Error(err))
		}
	}

	ticker := time.NewTicker(s.opts.SweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := s.Sweep(ctx); err != nil {
				logger.Ctx(ctx).Warn("attachment_svc.sweepLoop: daily sweep failed", zap.Error(err))
			}
		}
	}
}

func (s *service) Sweep(ctx context.Context) (SweepResult, error) {
	var res SweepResult
	root, err := s.rootDir()
	if err != nil {
		return res, err
	}
	now := s.now()
	nowMs := now.UnixMilli()

	// 1. 清理超 1 天的孤立临时文件（跳过当前正在写入的临时文件）。
	res.DeletedOrphanTemps = s.sweepOrphanTemps(root, now)

	repo := s.repo()
	if repo == nil {
		return res, nil
	}

	// 2. 刷新全部存活审阅引用的 last_referenced_at。
	var referenced map[string]struct{}
	if s.opts.ReferencedHashes != nil {
		referenced, err = s.opts.ReferencedHashes(ctx)
		if err != nil {
			return res, err
		}
		if len(referenced) > 0 {
			hashes := make([]string, 0, len(referenced))
			for h := range referenced {
				hashes = append(hashes, h)
			}
			if err := repo.TouchReferenced(ctx, hashes, nowMs); err != nil {
				return res, err
			}
		}
	}

	// 3. 删除超过 30 天未引用且不在写入/上传中的文件与数据库行。
	cutoffMs := now.Add(-s.opts.Retention).UnixMilli()
	candidates, err := repo.ListUnreferencedBefore(ctx, cutoffMs)
	if err != nil {
		return res, err
	}
	for _, row := range candidates {
		if _, live := referenced[row.SHA256]; live {
			continue
		}
		if s.isHashActive(row.SHA256) {
			continue
		}
		file, record := s.sweepOne(ctx, root, row.SHA256, cutoffMs)
		if file {
			res.DeletedFiles++
		}
		if record {
			res.DeletedRows++
		}
	}
	return res, nil
}

// sweepOne 删一份过期附件。持着这份内容的写锁再读一次记录：列出候选之后它可能又被贴进来，
// 那时 Put 已经刷新了引用时刻，文件和记录都要留下。
func (s *service) sweepOne(ctx context.Context, root, hash string, cutoffMs int64) (file, record bool) {
	unlock := s.lockHash(hash)
	defer unlock()
	row, err := s.repo().FindBySHA256(ctx, hash)
	if err != nil || row == nil || row.LastReferencedAt >= cutoffMs {
		return false, false
	}
	switch rmErr := os.Remove(s.blobPath(root, hash)); {
	case rmErr == nil:
		file = true
	case !errors.Is(rmErr, os.ErrNotExist):
		return false, false
	}
	return file, s.repo().DeleteBySHA256(ctx, hash) == nil
}

func (s *service) sweepOrphanTemps(root string, now time.Time) int {
	tmpDir := s.tmpDir(root)
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return 0
	}
	cutoff := now.Add(-s.opts.OrphanTempAge)
	deleted := 0
	for _, e := range entries {
		if e.IsDir() || s.isTempActive(e.Name()) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		if fi.ModTime().Before(cutoff) {
			if os.Remove(filepath.Join(tmpDir, e.Name())) == nil {
				deleted++
			}
		}
	}
	return deleted
}
