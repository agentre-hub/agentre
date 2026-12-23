package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
)

// 本文件给「先请 server 改、再把它的结果落到本机」的那类写入用（今天只有带界面的插件：它的
// 来源、版本、清单与启用只能经 server 的接口修改）。结果与同步下行是同一行的同一串版本，所以
// 与下行共用一把锁、一道版本守卫。

// ErrAccountChanged 表示登录的账号已经不是发请求时的那一个，结果没有落到本机。
var ErrAccountChanged = errors.New("sync: the signed-in account changed")

// ServerRow 是 server 接口直接给出的一行最终结果。
type ServerRow struct {
	// AccountID 是发请求之前 CurrentAccount 交回的账号键。
	AccountID int64
	Kind      string
	SyncID    string
	Version   int64
	Payload   json.RawMessage
}

// ServerWriter 是上面那类写入的口子，本包的引擎实现满足它。刻意不并进 SyncSvc：那是一张
// 宽接口，别处有逐方法的测试替身。
type ServerWriter interface {
	// CurrentAccount 交回此刻登录的账号键，0 = 没有登录。读不出登录状态时返回错误，不当成
	// 没有登录。
	CurrentAccount(ctx context.Context) (int64, error)
	// LandServerRow 把 server 给出的一行落到本机。本机已经有同一版或更新的版本、或用户在等
	// 结果期间删掉了它，就不落。
	//
	// also 与落地在同一个事务里执行，landed 说明这一行有没有因此改变；lock 在事务期间持有，
	// 由调用方用来挡住它自己对同一张表的读改写。之后另起一次同步，收下 server 同时改动的别的行。
	LandServerRow(ctx context.Context, row ServerRow, lock sync.Locker, also func(ctx context.Context, landed bool) error) error
	// SyncAround 先完整同步一次，再执行 call，再拉取一次，期间不让别的同步插进来。任何一步
	// 失败都返回错误，同步失败时不执行 call。
	//
	// 先上行是必须的：本机还没送出的旧改动要是晚于 call 到达，会把它的结果盖掉。
	SyncAround(ctx context.Context, accountID int64, call func(ctx context.Context) error) error
}

func (s *service) CurrentAccount(ctx context.Context) (int64, error) {
	who, err := s.readAccount(ctx)
	return who.accountID, err
}

func (s *service) requireAccount(ctx context.Context, accountID int64) error {
	current, err := s.CurrentAccount(ctx)
	if err != nil {
		return err
	}
	if current == 0 || current != accountID {
		return ErrAccountChanged
	}
	return nil
}

func (s *service) LandServerRow(
	ctx context.Context, row ServerRow, lock sync.Locker, also func(ctx context.Context, landed bool) error,
) error {
	if err := s.landServerRow(ctx, row, lock, also); err != nil {
		return err
	}
	bgCtx := context.WithoutCancel(ctx)
	s.background(func() {
		if err := s.syncOnce(bgCtx, false); err != nil {
			logger.Ctx(bgCtx).Debug("sync_svc.LandServerRow: follow-up sync failed, the poll will retry",
				zap.String("kind", row.Kind), zap.Error(err))
		}
	})
	return nil
}

func (s *service) landServerRow(
	ctx context.Context, row ServerRow, lock sync.Locker, also func(ctx context.Context, landed bool) error,
) error {
	s.syncing.Lock()
	defer s.syncing.Unlock()
	if err := s.requireAccount(ctx, row.AccountID); err != nil {
		return err
	}
	deleting, err := s.deletePending(ctx, row)
	if err != nil || deleting {
		return err
	}
	lock.Lock()
	defer lock.Unlock()
	return s.tx.RunInTx(ctx, func(ctx context.Context) error {
		outcome, _, err := s.land(ctx, row.AccountID, &inbound{
			Kind: row.Kind, SyncID: row.SyncID, Version: row.Version, Payload: row.Payload, UpdatedAt: s.now(),
		})
		if err != nil {
			return err
		}
		return also(ctx, outcome == landingApplied)
	})
}

// deletePending 报告这一行在本机有没有一条还没上行的删除。
func (s *service) deletePending(ctx context.Context, row ServerRow) (bool, error) {
	queued, err := syncqueue_repo.OutboundQueue().ListByAccount(ctx, row.AccountID)
	if err != nil {
		return false, err
	}
	for _, p := range collapseQueue(queued) {
		if p.kind == row.Kind && p.syncID == row.SyncID {
			return p.op == OpDelete, nil
		}
	}
	return false, nil
}

func (s *service) SyncAround(ctx context.Context, accountID int64, call func(ctx context.Context) error) error {
	s.syncing.Lock()
	defer s.syncing.Unlock()
	if _, err := s.syncLocked(ctx, true); err != nil {
		return err
	}
	if err := s.requireAccount(ctx, accountID); err != nil {
		return err
	}
	if err := call(ctx); err != nil {
		return err
	}
	_, err := s.pull(ctx, accountID)
	return err
}
