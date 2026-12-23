package chat_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/activityrollup"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo/mock_usage_repo"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type accountDeviceList struct {
	server_svc.ServerSvc
	devices []server_svc.Device
	err     error
	calls   *int
}

func (l accountDeviceList) ListDevices(context.Context) ([]server_svc.Device, error) {
	*l.calls++
	return l.devices, l.err
}

func setupRollupReporter(t *testing.T, list accountDeviceList) (*peerSessionTestDeps, *mock_usage_repo.MockReportRepo) {
	t.Helper()
	deps := setupPeerSessionTest(t)
	repo := mock_usage_repo.NewMockReportRepo(gomock.NewController(t))
	oldReport, oldServer := usage_repo.Report(), server_svc.Server()
	usage_repo.RegisterReport(repo)
	server_svc.SetDefault(list)
	t.Cleanup(func() {
		usage_repo.RegisterReport(oldReport)
		server_svc.SetDefault(oldServer)
	})
	deps.agent.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{{ID: 7, Status: consts.ACTIVE}}, nil)
	deps.engine.EXPECT().List(gomock.Any()).Return(nil, nil)
	return deps, repo
}

func rollupSession(n int64, device devicefp.Carrier, model string) *chat_entity.Session {
	return &chat_entity.Session{
		ID: n, ConversationID: convID(n), AgentID: 7, ModelKey: model, ExecDeviceFingerprint: device,
		EngineProfileID: 3, Createtime: 1787875200000, LastMessageAt: 1787875200000, Status: consts.ACTIVE,
	}
}

func countedModels(buckets []activityrollup.Bucket) []string {
	out := make([]string, 0, len(buckets))
	for _, b := range buckets {
		out = append(out, b.ModelKey)
	}
	return out
}

// Given 本机跑的与派到别的机器跑的会话, When 取会话数, Then 谁执行谁上报:账本上有记录的按
// 第一笔记下的归属,没记录的按那台 agentred 此刻在不在账号里。
func TestActivityRollup_CountsOnlyTheSessionsThisDesktopReports(t *testing.T) {
	calls := 0
	deps, repo := setupRollupReporter(t, accountDeviceList{
		devices: []server_svc.Device{{Fingerprint: "sha256:in-account"}}, calls: &calls,
	})
	deps.session.EXPECT().ListForRollup(gomock.Any(), int64(0)).Return([]*chat_entity.Session{
		rollupSession(1, "", "local"),
		rollupSession(2, testDesktopFingerprint, "pinned-here"),
		rollupSession(3, "sha256:in-account", "booked-for-desktop"),
		rollupSession(4, "sha256:elsewhere", "booked-by-agentred"),
		rollupSession(5, "sha256:in-account", "no-usage-in-account"),
		rollupSession(6, "sha256:outside", "no-usage-outside-account"),
	}, nil)
	repo.EXPECT().FirstReporters(gomock.Any(), []string{convID(3), convID(4), convID(5), convID(6)}).
		Return(map[string]devicefp.Carrier{convID(3): "", convID(4): "sha256:elsewhere"}, nil)

	got, err := deps.svc.ActivityRollup(context.Background(), "", "UTC")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"local", "pinned-here", "booked-for-desktop", "no-usage-outside-account"}, countedModels(got))
	assert.Equal(t, 1, calls, "账号设备清单一次上报只读一遍")
}

// Given 判不出归属(读不到账号设备清单或账本), When 取会话数, Then 整份失败,不交缺斤少两的数。
func TestActivityRollup_FailsWhenOwnershipCannotBeDecided(t *testing.T) {
	for name, tc := range map[string]struct{ devicesErr, ledgerErr error }{
		"设备清单读不到": {devicesErr: errors.New("unreachable")},
		"账本读不到":   {ledgerErr: errors.New("locked")},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			deps, repo := setupRollupReporter(t, accountDeviceList{err: tc.devicesErr, calls: &calls})
			deps.session.EXPECT().ListForRollup(gomock.Any(), int64(0)).
				Return([]*chat_entity.Session{rollupSession(1, "sha256:box", "m")}, nil)
			repo.EXPECT().FirstReporters(gomock.Any(), gomock.Any()).Return(nil, tc.ledgerErr)

			got, err := deps.svc.ActivityRollup(context.Background(), "", "UTC")
			require.Error(t, err)
			assert.Nil(t, got)
		})
	}
}
