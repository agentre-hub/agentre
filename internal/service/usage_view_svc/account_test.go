package usage_view_svc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/model_price_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/model_price_repo"
	"github.com/agentre-hub/agentre/internal/repository/model_price_repo/mock_model_price_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo/mock_usage_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/syncwiretest"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// fakeAccount 顶账号 server:按契约样例作答,记下问了什么。
type fakeAccount struct {
	asked    []string
	overview string
	bill     string
	err      error
}

func (f *fakeAccount) FetchUsageOverview(_ context.Context, usageRange string) (*syncwire.UsageOverviewAnswer, error) {
	f.asked = append(f.asked, "overview "+usageRange)
	return decodeAnswer[syncwire.UsageOverviewAnswer](f.overview, f.err)
}

func (f *fakeAccount) FetchUsageBill(_ context.Context, month string) (*syncwire.UsageBillAnswer, error) {
	f.asked = append(f.asked, "bill "+month)
	return decodeAnswer[syncwire.UsageBillAnswer](f.bill, f.err)
}

func decodeAnswer[T any](golden string, err error) (*T, error) {
	if err != nil {
		return nil, err
	}
	var out T
	if err := json.Unmarshal([]byte(golden), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// caseWorld 把契约的共用样例(syncwiretest.UsageCase)摆成这台桌面端的账本、对象、官方价与自定义
// 单价,就像全部用量都在本机记下。
func caseWorld(t *testing.T) (*usageViewSvc, syncwiretest.UsageCaseInput) {
	t.Helper()
	in, err := decodeAnswer[syncwiretest.UsageCaseInput](syncwiretest.UsageCase, nil)
	require.NoError(t, err)
	var catalog usagekit.Catalog
	require.NoError(t, json.Unmarshal(in.Catalog, &catalog))
	at := func(day string) time.Time {
		d, err := time.ParseInLocation(time.DateOnly, day, shanghai)
		require.NoError(t, err)
		return d.Add(15 * time.Hour)
	}

	ctrl := gomock.NewController(t)
	stats, agents, projects := mock_usage_repo.NewMockStatsRepo(ctrl), mock_agent_repo.NewMockAgentRepo(ctrl), mock_project_repo.NewMockProjectRepo(ctrl)
	llm, prices := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl), mock_model_price_repo.NewMockModelPriceRepo(ctrl)
	usage_repo.RegisterStats(stats)
	agent_repo.RegisterAgent(agents)
	project_repo.RegisterProject(projects)
	llm_provider_repo.RegisterLLMProvider(llm)
	model_price_repo.RegisterModelPrice(prices)

	agentRows := make([]*agent_entity.Agent, 0, len(in.Agents))
	for _, a := range in.Agents {
		avatar := ""
		if a.AvatarHash != "" {
			avatar = "data:image/png;base64,AAAA"
		}
		agentRows = append(agentRows, &agent_entity.Agent{Name: a.Name, AvatarColor: a.AvatarColor, AvatarIcon: a.AvatarIcon, AvatarDataURL: avatar, SyncMeta: syncmeta_entity.SyncMeta{SyncID: a.Key}})
	}
	projectIDs := map[string]int64{"": 0, "p-old": 99}
	projectRows := make([]*project_entity.Project, 0, len(in.Projects))
	for i, p := range in.Projects {
		projectIDs[p.Key] = int64(i + 1)
		projectRows = append(projectRows, &project_entity.Project{ID: int64(i + 1), Name: p.Name})
	}
	providerRows := make([]llm_provider_repo.ProviderName, 0, len(in.Providers))
	for i, p := range in.Providers {
		providerRows = append(providerRows, llm_provider_repo.ProviderName{ID: int64(i + 1), ProviderKey: p.Key, Name: p.Name})
	}
	priceRows := make([]*model_price_entity.ModelPrice, 0, len(catalog.Custom))
	for _, p := range catalog.Custom {
		priceRows = append(priceRows, &model_price_entity.ModelPrice{
			ProviderKey: p.ProviderKey, Name: p.Name, NameKey: usagekit.Normalize(p.Name), InputRate: p.Price.Input, OutputRate: p.Price.Output,
			CacheReadRate: p.Price.CacheRead, CacheWrite5mRate: p.Price.CacheWrite5m, CacheWrite1hRate: p.Price.CacheWrite1h, Status: 1,
		})
	}
	ledger := make([]usage_entity.Record, 0, len(in.Usage))
	for i, u := range in.Usage {
		projectID, known := projectIDs[u.ProjectSync]
		require.True(t, known, u.ProjectSync)
		ledger = append(ledger, usage_entity.Record{
			ID: int64(i + 1), Createtime: at(u.Day).UnixMilli(), AgentSyncID: u.AgentSyncID, ProjectID: projectID,
			ProviderKey: u.ProviderKey, Model: u.Model, Subagent: u.Subagent, InputTokens: u.Input, OutputTokens: u.Output,
			CacheReadTokens: u.CacheRead, CacheWrite5mTokens: u.CacheWrite5m, CacheWrite1hTokens: u.CacheWrite1h,
		})
	}
	stats.EXPECT().ListForStats(gomock.Any(), int64(0), gomock.Any()).Return(ledger, nil).AnyTimes()
	stats.EXPECT().ListForStats(gomock.Any(), gomock.Not(int64(0)), gomock.Any()).Return(nil, nil).AnyTimes()
	agents.EXPECT().List(gomock.Any()).Return(agentRows, nil).AnyTimes()
	projects.EXPECT().List(gomock.Any()).Return(projectRows, nil).AnyTimes()
	llm.EXPECT().ListNames(gomock.Any()).Return(providerRows, nil).AnyTimes()
	prices.EXPECT().List(gomock.Any()).Return(priceRows, nil).AnyTimes()
	return &usageViewSvc{
		now:      func() time.Time { return at(in.Today) },
		official: func() usagekit.Catalog { return usagekit.Catalog{Models: catalog.Models} },
	}, *in
}

func useAccount(t *testing.T, f AccountClient) {
	t.Helper()
	SetAccountClient(f)
	t.Cleanup(func() { SetAccountClient(nil) })
}

// Given 同一批用量, When 一边在本机算、一边读 server 按契约答的, Then 数字、金额、名字、折叠与
// 次序全都相同:账号的多一个设备排行,项目的键各用各的。
func TestAccount_SameUsageGivesTheSameFiguresAsThisMachine(t *testing.T) {
	svc, in := caseWorld(t)
	useAccount(t, &fakeAccount{overview: syncwiretest.UsageOverview, bill: syncwiretest.UsageBill})
	ctx := context.Background()

	local, err := svc.Overview(ctx, &OverviewRequest{Range: Range30Days})
	require.NoError(t, err)
	account, err := svc.AccountOverview(ctx, &OverviewRequest{Range: Range30Days})
	require.NoError(t, err)
	assert.False(t, account.NotEnabled)
	assert.Nil(t, local.Devices, "本机没有设备排行")
	devices := make([]string, 0, len(account.Overview.Devices))
	for _, d := range account.Overview.Devices {
		require.NotNil(t, d.Device)
		devices = append(devices, d.Name)
		if d.Key == "d-home" {
			assert.Equal(t, &DeviceReport{Kind: "desktop", Online: false, ReportedThrough: "2026-12-20"}, d.Device)
		}
	}
	assert.ElementsMatch(t, []string{"示例笔记本", "构建服务器", "家里的台式机"}, devices)
	assert.Equal(t, sumRanks(account.Overview.Agents), sumRanks(account.Overview.Devices))
	account.Overview.Devices = nil
	keyProjects(in, local.Projects, func(r *Rank) (*string, Kind) { return &r.Key, r.Kind })
	assert.Equal(t, local, account.Overview)

	localBill, err := svc.Bill(ctx, &BillRequest{})
	require.NoError(t, err)
	accountBill, err := svc.AccountBill(ctx, &BillRequest{})
	require.NoError(t, err)
	assert.Nil(t, localBill.Devices)
	assert.Len(t, accountBill.Bill.Devices, 3)
	accountBill.Bill.Devices = nil
	keyProjects(in, localBill.Projects, func(r *CostRank) (*string, Kind) { return &r.Key, r.Kind })
	assert.Equal(t, localBill, accountBill.Bill)
}

// keyProjects 把本机项目主键换成样例里的同步标识。
func keyProjects[T any](in syncwiretest.UsageCaseInput, rows []T, at func(*T) (*string, Kind)) {
	for i := range rows {
		if key, kind := at(&rows[i]); kind == "" {
			*key = in.Projects[(*key)[0]-'1'].Key
		}
	}
}

func TestAccount_AsksForWhatIsShownAndSaysNotEnabledExplicitly(t *testing.T) {
	svc, _ := caseWorld(t)
	f := &fakeAccount{overview: syncwiretest.UsageNotEnabled, bill: syncwiretest.UsageNotEnabled}
	useAccount(t, f)
	overview, err := svc.AccountOverview(context.Background(), &OverviewRequest{Range: RangeAll})
	require.NoError(t, err)
	assert.Equal(t, &AccountOverview{NotEnabled: true}, overview)
	bill, err := svc.AccountBill(context.Background(), &BillRequest{Month: "2026-11"})
	require.NoError(t, err)
	assert.Equal(t, &AccountBill{NotEnabled: true}, bill)
	assert.Equal(t, []string{"overview all", "bill 2026-11"}, f.asked)
}

func TestAccount_FailuresAreErrorsNotZeros(t *testing.T) {
	svc, _ := caseWorld(t)
	ctx := context.Background()
	useAccount(t, &fakeAccount{err: errors.New("server unreachable")})
	_, err := svc.AccountOverview(ctx, &OverviewRequest{Range: Range7Days})
	require.ErrorContains(t, err, "unreachable")
	_, err = svc.AccountBill(ctx, &BillRequest{})
	require.ErrorContains(t, err, "unreachable")

	SetAccountClient(nil)
	_, err = svc.AccountOverview(ctx, &OverviewRequest{Range: Range7Days})
	require.Error(t, err, "没装配账号客户端")
	_, err = svc.AccountBill(ctx, &BillRequest{})
	require.Error(t, err)
	_, err = svc.AccountOverview(ctx, nil)
	require.Error(t, err)
	_, err = svc.AccountBill(ctx, nil)
	require.Error(t, err)
}
