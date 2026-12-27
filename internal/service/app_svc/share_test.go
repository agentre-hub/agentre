package app_svc_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

type fakeShareClient struct {
	mu        sync.Mutex
	listErr   error
	getErr    error
	openErr   error
	updateErr error
	shares    map[int64]server_svc.AppShare
	nextID    int64
	lastOpen  server_svc.AppShareOpenRequest
	lastUpd   server_svc.AppShareUpdateRequest
	lastHTML  string
	deleted   []int64
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func newFakeShareClient() *fakeShareClient {
	return &fakeShareClient{shares: map[int64]server_svc.AppShare{}, nextID: 100}
}

func (f *fakeShareClient) ListAppShares(context.Context) ([]server_svc.AppShare, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]server_svc.AppShare, 0, len(f.shares))
	for _, s := range f.shares {
		out = append(out, s)
	}
	return out, nil
}

func (f *fakeShareClient) GetAppShareByRef(_ context.Context, kind, ref, fp string) (*server_svc.AppShare, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return nil, f.getErr
	}
	for _, s := range f.shares {
		if s.Kind == kind && s.Ref == ref && s.DeviceFingerprint == fp {
			cp := s
			return &cp, nil
		}
	}
	return nil, server_svc.ErrAppShareNotFound
}

func (f *fakeShareClient) OpenAppShare(_ context.Context, req server_svc.AppShareOpenRequest) (*server_svc.AppShare, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastOpen = req
	if f.openErr != nil {
		return nil, f.openErr
	}
	f.nextID++
	sh := server_svc.AppShare{
		ID:                f.nextID,
		Kind:              req.Kind,
		Ref:               req.Ref,
		DeviceFingerprint: req.DeviceFingerprint,
		MappingID:         req.MappingID,
		Prefix:            "s-fixed123",
		URL:               "https://s-fixed123.apps.test",
		Status:            "on",
		HasPassword:       req.Password != "",
		Title:             req.Title,
		VisitorAware:      req.VisitorAware,
		UsesAgents:        req.UsesAgents,
		AgentAck:          req.AgentAck,
	}
	if req.Kind == syncwire.AppKindWeb && req.HTML != "" {
		sh.ContentSHA256 = sha256Hex(req.HTML)
	}
	f.shares[sh.ID] = sh
	f.lastHTML = req.HTML
	return &sh, nil
}

func (f *fakeShareClient) UpdateAppShare(_ context.Context, id int64, req server_svc.AppShareUpdateRequest) (*server_svc.AppShare, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastUpd = req
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	sh, ok := f.shares[id]
	if !ok {
		return nil, server_svc.ErrAppShareNotFound
	}
	if req.Status != nil {
		sh.Status = *req.Status
	}
	if req.RotatePrefix {
		sh.Prefix = "s-rotated99"
		sh.URL = "https://s-rotated99.apps.test"
	}
	if req.Password != nil {
		sh.HasPassword = *req.Password != ""
	}
	if req.HTML != nil {
		f.lastHTML = *req.HTML
		if sh.Kind == syncwire.AppKindWeb {
			sh.ContentSHA256 = sha256Hex(*req.HTML)
		}
	}
	f.shares[id] = sh
	return &sh, nil
}

func (f *fakeShareClient) UpdateAppShareContent(_ context.Context, id int64, html string) (*server_svc.AppShare, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sh, ok := f.shares[id]
	if !ok {
		return nil, server_svc.ErrAppShareNotFound
	}
	f.lastHTML = html
	if sh.Kind == syncwire.AppKindWeb {
		sh.ContentSHA256 = sha256Hex(html)
	}
	f.shares[id] = sh
	return &sh, nil
}

func (f *fakeShareClient) DeleteAppShare(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, id)
	delete(f.shares, id)
	return nil
}

var _ = syncwire.AppKindWeb

func TestAppShare_NotLoggedInAndDomainNotConfiguredReasons(t *testing.T) {
	ctx := context.Background()
	webRepo := newMemWebAppRepo()
	shareClient := newFakeShareClient()
	shareClient.getErr = server_svc.ErrNotLoggedIn
	shareClient.openErr = server_svc.ErrNotLoggedIn

	svc := newTestAppService(t, app_svc.Deps{
		WebApps:     webRepo,
		ShareClient: shareClient,
	})
	created, err := svc.CreateWebApp(ctx, app_svc.CreateWebAppInput{Name: "Calc", HTML: "<h1>1</h1>"})
	require.NoError(t, err)

	// 未登录：GetAppShare 返回明确 unavailableReason，不报错；尝试开启返回带稳定 reasonCode 的错误。
	sh, err := svc.GetAppShare(ctx, created.ID, "")
	require.NoError(t, err)
	assert.False(t, sh.Enabled)
	assert.Equal(t, app_svc.ShareUnavailableNotLoggedIn, sh.UnavailableReason)

	_, err = svc.UpdateAppShare(ctx, created.ID, "", app_svc.AppShareUpdateInput{Enabled: true})
	require.Error(t, err)
	assert.Equal(t, app_svc.ReasonShareNotLoggedIn, app_svc.ReasonCodeOf(err))

	// 已登录但服务端未配置应用域名。
	shareClient.getErr = server_svc.ErrAppShareDomainNotConfigured
	shareClient.openErr = server_svc.ErrAppShareDomainNotConfigured
	sh, err = svc.GetAppShare(ctx, created.ID, "")
	require.NoError(t, err)
	assert.Equal(t, app_svc.ShareUnavailableDomainNotConfigured, sh.UnavailableReason)

	_, err = svc.UpdateAppShare(ctx, created.ID, "", app_svc.AppShareUpdateInput{Enabled: true})
	require.Error(t, err)
	assert.Equal(t, app_svc.ReasonShareDomainNotConfigured, app_svc.ReasonCodeOf(err))
	assert.Equal(t, app_svc.ReasonShareNotAllowed, app_svc.ReasonCodeOf(server_svc.ErrAppShareNotAllowed))
}

func TestAppShare_WebAppOpenRotateRefreshAndOutdatedFlag(t *testing.T) {
	ctx := context.Background()
	webRepo := newMemWebAppRepo()
	shareClient := newFakeShareClient()
	svc := newTestAppService(t, app_svc.Deps{
		WebApps:     webRepo,
		ShareClient: shareClient,
	})

	created, err := svc.CreateWebApp(ctx, app_svc.CreateWebAppInput{Name: "Calc", HTML: "<h1>v1</h1>"})
	require.NoError(t, err)

	// 开启分享：never 映射为服务端 forever，并随请求携带 HTML 快照。
	sh, err := svc.UpdateAppShare(ctx, created.ID, "", app_svc.AppShareUpdateInput{
		Enabled: true,
		Expiry:  "never",
	})
	require.NoError(t, err)
	assert.True(t, sh.Enabled)
	assert.Equal(t, "https://s-fixed123.apps.test", sh.URL)
	assert.Equal(t, "forever", shareClient.lastOpen.Expiry)
	assert.Equal(t, "<h1>v1</h1>", shareClient.lastOpen.HTML)
	assert.False(t, sh.ContentOutdated)

	// 更新网页应用正文后，分享视图标记 contentOutdated=true。
	_, err = svc.UpdateWebApp(ctx, created.ID, app_svc.UpdateWebAppInput{HTML: strPtr("<h1>v2</h1>")})
	require.NoError(t, err)
	sh, err = svc.GetAppShare(ctx, created.ID, "")
	require.NoError(t, err)
	assert.True(t, sh.ContentOutdated)

	// 点「更新分享内容」推送新 HTML，地址不变，contentOutdated 清除。
	sh, err = svc.RefreshWebAppShare(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, "<h1>v2</h1>", shareClient.lastHTML)
	assert.False(t, sh.ContentOutdated)

	// 换地址。
	sh, err = svc.RotateAppShare(ctx, created.ID, "")
	require.NoError(t, err)
	assert.Equal(t, "https://s-rotated99.apps.test", sh.URL)
}

func TestAppShare_ProgramAppRequiresVisitorAckAndPassesMappingID(t *testing.T) {
	ctx := context.Background()
	appDir := writeHelperProgramAppDir(t, "agent-board", "Agent Board", "serve", false, "")
	shareClient := newFakeShareClient()
	svc := newTestAppService(t, app_svc.Deps{ShareClient: shareClient})

	_, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{Path: appDir})
	require.NoError(t, err)

	// usesAgents=true 且 visitorAware=false：未勾选风险确认必须被拒。
	_, err = svc.UpdateAppShare(ctx, "agent-board", "", app_svc.AppShareUpdateInput{
		Enabled:                 true,
		VisitorRiskAcknowledged: false,
	})
	require.Error(t, err)
	assert.Equal(t, app_svc.ReasonShareAgentAckRequired, app_svc.ReasonCodeOf(err))

	// 勾选风险确认后：先打开端口转发映射并把 mapping_id + device_fingerprint 发给 server。
	sh, err := svc.UpdateAppShare(ctx, "agent-board", "", app_svc.AppShareUpdateInput{
		Enabled:                 true,
		VisitorRiskAcknowledged: true,
	})
	require.NoError(t, err)
	assert.True(t, sh.Enabled)
	assert.Equal(t, "program", shareClient.lastOpen.Kind)
	assert.Equal(t, "agent-board", shareClient.lastOpen.Ref)
	assert.Equal(t, "sha256:self-desktop", shareClient.lastOpen.DeviceFingerprint)
	assert.Greater(t, shareClient.lastOpen.MappingID, int64(0))
	assert.True(t, shareClient.lastOpen.AgentAck)
}

func strPtr(s string) *string { return &s }
