package project_svc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/service/project_svc"
)

// mergeUsageTable 顶替用量账本：projectIDs 是每一笔记在哪个项目上，movedTo 是改记时给的同步标识。
type mergeUsageTable struct {
	tx                *fakeTx
	projectIDs        []int64
	movedTo           string
	err               error
	reassignedInTx    bool
	reloads           int
	reloadAfterCommit bool
}

func (u *mergeUsageTable) ReassignProject(ctx context.Context, from, to int64, toSyncID string) error {
	if u.err != nil {
		return u.err
	}
	u.movedTo = toSyncID
	u.reassignedInTx = ctx.Value(txMarkerKey{}) != nil
	for i, id := range u.projectIDs {
		if id == from {
			u.projectIDs[i] = to
		}
	}
	return nil
}

func (u *mergeUsageTable) Reload() {
	u.reloads++
	u.reloadAfterCommit = u.tx != nil && u.tx.committed
}

// spec 2026-12-22-token-usage「Token」：合并项目后，看「本机」时被并入项目的用量算在保留的
// 项目上，上报账号的也是保留的那个。改挂与合并同一个事务；用量页在提交之后重新读账本。
func TestProjectSvcMerge_MovesUsageToTheKeptProject(t *testing.T) {
	_, m, svc := setupMergeTest(t)
	m.tx.txCtx = context.WithValue(context.Background(), txMarkerKey{}, true)
	m.usage.projectIDs = []int64{5, 6, 7, 6}
	expectBareMerge(m.tx.txCtx, m)

	_, err := svc.Merge(context.Background(), &project_svc.MergeProjectsRequest{SourceID: 6, TargetID: 5})

	require.NoError(t, err)
	assert.Equal(t, []int64{5, 5, 7, 5}, m.usage.projectIDs)
	assert.Equal(t, "sync-older", m.usage.movedTo)
	assert.True(t, m.usage.reassignedInTx)
	assert.Equal(t, 1, m.usage.reloads)
	assert.True(t, m.usage.reloadAfterCommit)
}

// Given 账本改不动, When 合并, Then 整体回滚，用量页也不必重读。
func TestProjectSvcMerge_GivenUsageCannotBeMoved_ThenRollsBack(t *testing.T) {
	ctx, m, svc := setupMergeTest(t)
	m.usage.err = errors.New("database is locked")
	expectBareMerge(ctx, m)

	_, err := svc.Merge(ctx, &project_svc.MergeProjectsRequest{SourceID: 6, TargetID: 5})

	require.ErrorIs(t, err, m.usage.err)
	assert.False(t, m.tx.committed)
	assert.Zero(t, m.usage.reloads)
}

// expectBareMerge 桩住「6 并入 5、两边都没有别的引用」的一次合并；中途失败时后面几步不会走到。
func expectBareMerge(ctx context.Context, m *mergeMocks) {
	keep := &project_entity.Project{ID: 5, Name: "older", Createtime: 100, Path: "/p1"}
	keep.SyncID = "sync-older"
	drop := &project_entity.Project{ID: 6, Name: "newer", Createtime: 200, Path: "/p2"}
	drop.SyncID = "sync-newer"
	m.project.EXPECT().Find(ctx, int64(5)).Return(keep, nil).AnyTimes()
	m.project.EXPECT().Find(ctx, int64(6)).Return(drop, nil).AnyTimes()
	m.project.EXPECT().Update(ctx, gomock.Any()).Return(nil).AnyTimes()
	m.project.EXPECT().ListByParent(ctx, int64(6)).Return(nil, nil).AnyTimes()
	m.project.EXPECT().ReassignParent(ctx, int64(6), int64(5)).Return(nil).AnyTimes()
	m.project.EXPECT().HasActiveChildren(ctx, int64(6)).Return(false, nil).AnyTimes()
	m.project.EXPECT().Delete(ctx, int64(6)).Return(nil).AnyTimes()
	m.pa.EXPECT().ListByProject(ctx, gomock.Any()).Return(nil, nil).AnyTimes()
	m.issue.EXPECT().ReassignProject(ctx, int64(6), int64(5)).Return(nil).AnyTimes()
	m.location.EXPECT().ListByProject(ctx, int64(6)).Return(nil, nil).AnyTimes()
	m.location.EXPECT().ReassignProject(ctx, int64(6), int64(5)).Return(nil).AnyTimes()
	m.session.EXPECT().ReassignProject(ctx, int64(6), gomock.Any()).Return(nil).AnyTimes()
	m.session.EXPECT().CountActiveByProject(ctx, int64(6), gomock.Any()).Return(int64(0), nil).AnyTimes()
}
