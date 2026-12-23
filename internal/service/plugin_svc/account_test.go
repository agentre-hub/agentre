package plugin_svc_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// ── 走哪条路 ────────────────────────────────────────────────────────────────

// Given 登录着账号，When 安装没有界面的插件与本地目录里的界面插件，Then 照旧在本机完成，一个
// server 请求都没有；本地目录插件只在这台设备上。
func TestAccount_PluginsWithoutUIAndLocalDirectoriesStayLocal(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	h.account.down = server_svc.ErrServerUnreachable

	plainRepo, _ := createGitPluginRepo(t, "plain-tool", "1.0.0", []string{"network"})
	plain, err := h.svc.AddPlugin(ctx, gitInput(plainRepo))
	require.NoError(t, err)
	assert.Equal(t, "plain-tool", plain.Key)

	dir := t.TempDir()
	writeUIPluginDir(t, dir, quillSpec("quill-dev", "0.1.0"))
	local, err := h.svc.AddPlugin(ctx, plugin_svc.AddPluginInput{Type: plugin_entity.SourceDirectory, Path: dir})
	require.NoError(t, err)
	assert.True(t, local.LocalOnly)
	assert.Zero(t, h.account.requests())
	assert.Equal(t, []string{syncwire.KindPlugin}, h.notify.created, "只有不带界面的那个上行")
}

// Given 上次登录留下的记录还在、实际已经没有登录（凭据被收回时就是这样），Then 按没有登录处理；
// 登录状态读不出来时报错，不当成没有登录去装一个只在本机的。
func TestAccount_RoutesByTheLiveSignInState(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	h.svc.OnAccountLogin(ctx, "https://hub.example#42")
	h.account.signedIn = 0
	repoDir, _ := createGitUIPluginRepo(t, quillSpec("quill-one", "1.0.0"))

	_, err := h.svc.AddPlugin(ctx, gitInput(repoDir))
	require.NoError(t, err)
	assert.Zero(t, h.account.requests())

	h = newAccountHarness(t)
	h.account.accountErr = errors.New("database is locked")
	_, err = h.svc.AddPlugin(ctx, gitInput(repoDir))
	require.Error(t, err)
	all, err := h.svc.ListPlugins(ctx)
	require.NoError(t, err)
	assert.Empty(t, all)
}

// ── 安装 ────────────────────────────────────────────────────────────────────

// Given 登录着账号，When 预览一个界面插件、来源随后又有了新提交、再确认安装，
// Then 装的是预览过的那个提交与那些文件；本机的行带着 server 给的标识与内容，立即可用，
// 不当成新行上行。
func TestAccount_InstallsExactlyWhatWasPreviewedThroughTheServer(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	repoDir, commit := createGitUIPluginRepo(t, quillSpec("quill-one", "1.0.0"))

	preview, err := h.svc.InspectPluginSource(ctx, plugin_svc.InspectPluginSourceInput{
		Type: syncwire.PluginSourceGit, URL: "file://" + repoDir,
	})
	require.NoError(t, err)
	assert.Equal(t, commit, preview.Commit)
	require.Len(t, h.account.previews, 1)
	assert.Equal(t, commit, h.account.previews[0].Source.Commit)
	commitUIPlugin(t, repoDir, quillSpec("quill-one", "2.0.0"))

	in := gitInput(repoDir)
	in.Commit = preview.Commit
	view, err := h.svc.AddPlugin(ctx, in)
	require.NoError(t, err)

	require.Len(t, h.account.installs, 1)
	sent := h.account.installs[0]
	assert.Equal(t, commit, sent.Source.Commit)
	assert.Equal(t, sha256Hex("<html>quill-one 1.0.0</html>"), sent.Files[0].SHA256)
	assert.Empty(t, sent.SyncID)

	assert.Equal(t, "srv-1", view.SyncID)
	assert.Equal(t, "1.0.0", view.Version)
	assert.Empty(t, h.notify.created)
	assert.Empty(t, h.notify.updated)
	all, err := h.svc.ListPlugins(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 1)
	surfaces, err := h.svc.ListEffectiveSurfaces(ctx)
	require.NoError(t, err)
	require.Len(t, surfaces, 1)
	body, err := h.svc.ReadPluginUIFile(ctx, "quill-one", surfaces[0].EntryHash)
	require.NoError(t, err)
	assert.Equal(t, "<html>quill-one 1.0.0</html>", string(body))
}

// Given 清单要求固定在一台设备上，When 安装，Then 请求带着运行位置：选了就用选的，没选用本机。
func TestAccount_InstallNamesTheDeviceWhenThePluginNeedsOne(t *testing.T) {
	h := newAccountHarness(t)
	spec := quillSpec("quill-hook", "1.0.0")
	spec.HasServer, spec.Events = true, []string{"turn.ended"}
	repoDir, _ := createGitUIPluginRepo(t, spec)
	h.install(t, repoDir)
	assert.Equal(t, &syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "sha256:self"},
		h.account.installs[0].Placement)

	h = newAccountHarness(t)
	in := gitInput(repoDir)
	in.Placement = &plugin_svc.PluginPlacementView{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "sha256:other"}
	_, err := h.svc.AddPlugin(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, "sha256:other", h.account.installs[0].Placement.DeviceFingerprint)
}

// Given 市场里的一个界面插件，When 登录着账号从市场安装，Then 同样经 server，并保留它来自哪个市场。
func TestAccount_MarketInstallGoesThroughTheServer(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	repoDir, commit := createGitUIPluginRepo(t, quillSpec("quill-one", "1.0.0"))
	item := plugin_svc.MarketCatalogItemView{
		Kind: "plugin", Key: "quill-one", SourceSyncID: "src-9", UI: shownQuill,
		SourceSpec: plugin_svc.PluginOriginView{Type: syncwire.PluginSourceGit, URL: "file://" + repoDir, Commit: commit},
	}
	res, err := h.svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{Item: item})
	require.NoError(t, err)
	assert.Equal(t, "srv-1", res.SyncID)
	assert.Equal(t, "src-9", h.account.installs[0].Source.SourceSyncID)
	assert.Empty(t, h.notify.created)

	_, err = h.svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{Item: item})
	require.ErrorIs(t, err, plugin_svc.ErrPluginKeyExists)
	assert.Len(t, h.account.installs, 1, "本机已经有这个标识时不去改账号")
}

// Given 应答回来之前换了账号，When 落地，Then 报告登录状态变了，本机什么都不留。
func TestAccount_InstallAfterSwitchingAccountLeavesNothingBehind(t *testing.T) {
	h := newAccountHarness(t)
	repoDir, _ := createGitUIPluginRepo(t, quillSpec("quill-one", "1.0.0"))
	h.account.onPreview = func() { h.account.signedIn = 8 }
	_, err := h.svc.AddPlugin(context.Background(), gitInput(repoDir))
	require.ErrorIs(t, err, plugin_svc.ErrAccountChanged)
	assert.Empty(t, h.repo.rows)
}

// ── 撞上已有插件 ────────────────────────────────────────────────────────────

// Given 账号里已有插件接管同一内容，When 安装，Then 先列出占用者且什么都不改；确认时占用者已经换了
// 一个就再问一次；确认对了才替换，本机随即只剩新的那个生效。
func TestAccount_InstallConflictsAskUntilTheActualOccupantIsConfirmed(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	firstRepo, _ := createGitUIPluginRepo(t, quillSpec("alpha", "1.0.0"))
	first := h.install(t, firstRepo)
	repoDir, _ := createGitUIPluginRepo(t, quillSpec("beta", "1.0.0"))

	preview, err := h.svc.InspectPluginSource(ctx, plugin_svc.InspectPluginSourceInput{
		Type: syncwire.PluginSourceGit, URL: "file://" + repoDir,
	})
	require.NoError(t, err)
	require.Len(t, preview.Conflicts, 1)
	assert.Equal(t, plugin_svc.PluginClaimConflictView{
		SyncID: first.SyncID, Name: "Alpha", Claims: []plugin_svc.PluginUIClaimView{{Placement: "tag", Name: "quill"}},
	}, preview.Conflicts[0])

	// 另一台设备把占用者换成了 gamma，本机还不知道。
	gammaRepo, gammaCommit := createGitUIPluginRepo(t, quillSpec("gamma", "1.0.0"))
	h.account.plugins[first.SyncID].payload.Enabled = false
	gamma := h.account.plugins[first.SyncID].payload
	gamma.Key, gamma.Name, gamma.Enabled = "gamma", "Gamma", true
	gamma.Source.URL, gamma.Source.Commit = "file://"+gammaRepo, gammaCommit
	h.account.add("srv-gamma", gamma)

	in := gitInput(repoDir)
	in.ReplaceSyncIDs = []string{first.SyncID}
	_, err = h.svc.AddPlugin(ctx, in)
	var conflict *plugin_svc.ClaimConflictError
	require.ErrorAs(t, err, &conflict)
	require.Len(t, conflict.Conflicts, 1)
	assert.Equal(t, "srv-gamma", conflict.Conflicts[0].SyncID)
	assert.Nil(t, h.repo.rows["srv-3"])

	in.ReplaceSyncIDs = []string{first.SyncID, "srv-gamma"}
	view, err := h.svc.AddPlugin(ctx, in)
	require.NoError(t, err)
	surfaces, err := h.svc.ListEffectiveSurfaces(ctx)
	require.NoError(t, err)
	require.Len(t, surfaces, 1)
	assert.Equal(t, view.SyncID, surfaces[0].SyncID)
	assert.False(t, h.repo.rows[first.SyncID].Enabled, "被替换的在同一步里停用，不等下一次同步")
}

// Given 本机有一个本地目录插件接管同一内容，When 装账号插件，Then 也要确认它，且它的标识不发给
// server；server 那边另有占用者时两个一起列出，一次就能确认完。
func TestAccount_InstallAlsoConfirmsTheLocalDirectoryPlugin(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	dir := t.TempDir()
	writeUIPluginDir(t, dir, quillSpec("quill-dev", "0.1.0"))
	local, err := h.svc.AddPlugin(ctx, plugin_svc.AddPluginInput{Type: plugin_entity.SourceDirectory, Path: dir})
	require.NoError(t, err)
	otherRepo, otherCommit := createGitUIPluginRepo(t, quillSpec("other", "1.0.0"))
	plugin, _, err := h.account.read(syncwire.PluginSourceRef{Type: "git", URL: "file://" + otherRepo, Commit: otherCommit})
	require.NoError(t, err)
	h.account.add("srv-other", syncwire.PluginPayload{
		Key: "other", Name: "Other", Version: "1.0.0", Enabled: true,
		Manifest: syncwire.PluginManifest{UI: plugin.Agentre.UI},
	})

	repoDir, _ := createGitUIPluginRepo(t, quillSpec("beta", "1.0.0"))
	in := gitInput(repoDir)
	_, err = h.svc.AddPlugin(ctx, in)
	var conflict *plugin_svc.ClaimConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Empty(t, h.account.installs, "本机这一个没有同意之前不去改账号")

	in.ReplaceSyncIDs = []string{local.SyncID}
	_, err = h.svc.AddPlugin(ctx, in)
	require.ErrorAs(t, err, &conflict)
	ids := []string{conflict.Conflicts[0].SyncID, conflict.Conflicts[1].SyncID}
	assert.ElementsMatch(t, []string{local.SyncID, "srv-other"}, ids)
	assert.Empty(t, h.account.installs[0].ReplaceSyncIDs)

	in.ReplaceSyncIDs = ids
	_, err = h.svc.AddPlugin(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, []string{"srv-other"}, h.account.installs[1].ReplaceSyncIDs)
	assert.False(t, h.repo.rows[local.SyncID].Enabled)
	assert.Empty(t, h.notify.updated, "本地目录插件的启停不进账号")
}

// Given 本地目录插件覆盖着账号插件，When 确认安装它，Then 账号里的插件照旧启用，只在这台设备上由
// 本地目录显示。
func TestAccount_LocalDirectoryOverridesOnThisDeviceOnly(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	repoDir, _ := createGitUIPluginRepo(t, quillSpec("alpha", "1.0.0"))
	installed := h.install(t, repoDir)
	requests := h.account.requests()

	dir := t.TempDir()
	writeUIPluginDir(t, dir, quillSpec("quill-dev", "0.1.0"))
	_, err := h.svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: plugin_entity.SourceDirectory, Path: dir, ReplaceSyncIDs: []string{installed.SyncID},
	})
	require.NoError(t, err)
	assert.Equal(t, requests, h.account.requests())
	assert.True(t, h.repo.rows[installed.SyncID].Enabled)
	surfaces, err := h.svc.ListEffectiveSurfaces(ctx)
	require.NoError(t, err)
	require.Len(t, surfaces, 1)
	assert.Equal(t, "quill-dev", surfaces[0].Key)
}

// ── server 连不上 ───────────────────────────────────────────────────────────

// Given 登录着但 server 连不上，When 预览、安装、更新或启用界面插件，Then 以「server 连不上」失败，
// 不改成只装在本机；停用与卸载照常完成并留给同步。
func TestAccount_WhenTheServerIsUnreachable(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	repoDir, commit := createGitUIPluginRepo(t, quillSpec("alpha", "1.0.0"))
	installed := h.install(t, repoDir)
	disable, enable := false, true
	h.account.down = server_svc.ErrServerUnreachable
	unreachable := func(err error) {
		t.Helper()
		require.ErrorIs(t, err, plugin_svc.ErrAccountServerUnreachable)
		assert.Equal(t, plugin_svc.ReasonAccountServerUnreachable, plugin_svc.ReasonCodeOf(err))
	}

	otherRepo, otherCommit := createGitUIPluginRepo(t, quillSpec("beta", "1.0.0"))
	_, err := h.svc.InspectPluginSource(ctx, plugin_svc.InspectPluginSourceInput{Type: "git", URL: "file://" + otherRepo})
	unreachable(err)
	_, err = h.svc.AddPlugin(ctx, gitInput(otherRepo))
	unreachable(err)
	_, err = h.svc.InstallFromMarket(ctx, plugin_svc.InstallMarketInput{Item: plugin_svc.MarketCatalogItemView{
		Key: "beta", UI: shownQuill, SourceSpec: plugin_svc.PluginOriginView{Type: "git", URL: "file://" + otherRepo, Commit: otherCommit},
	}})
	unreachable(err)

	commitUIPlugin(t, repoDir, quillSpec("alpha", "2.0.0"))
	_, err = h.svc.PreviewUpdate(ctx, installed.SyncID)
	unreachable(err)
	_, err = h.svc.UpdatePlugin(ctx, installed.SyncID, "")
	unreachable(err)
	src, _ := h.repo.rows[installed.SyncID].GetSource()
	assert.Equal(t, commit, src.Commit)

	view, err := h.svc.PatchPlugin(ctx, installed.SyncID, plugin_svc.PluginPatchInput{Enabled: &disable})
	require.NoError(t, err)
	assert.False(t, view.Enabled)
	assert.Equal(t, []string{syncwire.KindPlugin}, h.notify.updated)

	_, err = h.svc.PatchPlugin(ctx, installed.SyncID, plugin_svc.PluginPatchInput{Enabled: &enable})
	unreachable(err)
	assert.False(t, h.repo.rows[installed.SyncID].Enabled)

	require.NoError(t, h.svc.UninstallPlugin(ctx, installed.SyncID))
	assert.Equal(t, []string{syncwire.KindPlugin}, h.notify.deleted)
	assert.Empty(t, h.repo.rows)
}

// ── 启用 ────────────────────────────────────────────────────────────────────

// Given 一个停用着的界面插件，When 启用，Then 经 server 并在同步之间进行；撞上时先问；同一次补丁里的
// 其他设置照样保存。
func TestAccount_EnableGoesThroughTheServer(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	alphaRepo, _ := createGitUIPluginRepo(t, quillSpec("alpha", "1.0.0"))
	alpha := h.install(t, alphaRepo)
	betaRepo, _ := createGitUIPluginRepo(t, quillSpec("beta", "1.0.0"))
	beta := h.install(t, betaRepo, alpha.SyncID)
	enable, grant := true, true

	_, err := h.svc.PatchPlugin(ctx, alpha.SyncID, plugin_svc.PluginPatchInput{Enabled: &enable})
	var conflict *plugin_svc.ClaimConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, beta.SyncID, conflict.Conflicts[0].SyncID)
	assert.False(t, h.repo.rows[alpha.SyncID].Enabled)

	view, err := h.svc.PatchPlugin(ctx, alpha.SyncID, plugin_svc.PluginPatchInput{
		Enabled: &enable, ReplaceSyncIDs: []string{beta.SyncID},
	})
	require.NoError(t, err)
	assert.True(t, view.Enabled)
	assert.False(t, h.repo.rows[beta.SyncID].Enabled)
	assert.Empty(t, h.notify.updated, "启停的结果来自 server，不再整份上行")

	view, err = h.svc.PatchPlugin(ctx, beta.SyncID, plugin_svc.PluginPatchInput{
		Enabled: &enable, ReplaceSyncIDs: []string{alpha.SyncID}, AutoGrant: &grant,
	})
	require.NoError(t, err)
	assert.True(t, view.Enabled)
	assert.True(t, view.AutoGrant)
	assert.Equal(t, []string{syncwire.KindPlugin}, h.notify.updated)
}

// ── 更新 ────────────────────────────────────────────────────────────────────

// Given 新版本增加了动作，When 更新，Then 先列出差异；确认后经 server 更新到预览的那个版本，更新前先
// 把本机还没送出的改动同步出去。
func TestAccount_UpdateConfirmsTheDiffThenUpdatesThroughTheServer(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	repoDir, _ := createGitUIPluginRepo(t, quillSpec("alpha", "1.0.0"))
	installed := h.install(t, repoDir)
	next := quillSpec("alpha", "2.0.0")
	next.Actions = []string{"message"}
	commit := commitUIPlugin(t, repoDir, next)

	preview, err := h.svc.PreviewUpdate(ctx, installed.SyncID)
	require.NoError(t, err)
	assert.True(t, preview.HasUpdate)
	assert.Equal(t, []plugin_svc.PluginUpdateDiffChange{{Kind: "action", Action: "added", Label: "message"}}, preview.Changes)
	assert.Equal(t, installed.SyncID, h.account.previews[len(h.account.previews)-1].SyncID)

	_, err = h.svc.UpdatePlugin(ctx, installed.SyncID, "")
	var confirm *plugin_svc.UpdateConfirmRequiredError
	require.ErrorAs(t, err, &confirm)
	assert.Equal(t, preview.ConfirmToken, confirm.ConfirmToken)
	assert.Equal(t, "1.0.0", h.repo.rows[installed.SyncID].Version)

	syncs := h.account.syncs
	view, err := h.svc.UpdatePlugin(ctx, installed.SyncID, preview.ConfirmToken)
	require.NoError(t, err)
	assert.Greater(t, h.account.syncs, syncs)
	assert.Equal(t, "2.0.0", view.Version)
	assert.Equal(t, installed.SyncID, view.SyncID)
	sent := h.account.installs[len(h.account.installs)-1]
	assert.Equal(t, installed.SyncID, sent.SyncID)
	assert.Equal(t, commit, sent.Source.Commit)
	assert.Nil(t, sent.Placement, "没有新的要求时运行位置保持原样")
	assert.Empty(t, h.notify.updated)
	assert.Len(t, h.repo.rows, 1)
}

// Given 用户确认的是 2.0.0，确认之前来源又到了 3.0.0，When 更新，Then 要求重新确认，不装没看过的版本。
func TestAccount_UpdateRefusesAVersionTheUserHasNotSeen(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	repoDir, _ := createGitUIPluginRepo(t, quillSpec("alpha", "1.0.0"))
	installed := h.install(t, repoDir)
	commitUIPlugin(t, repoDir, quillSpec("alpha", "2.0.0"))
	preview, err := h.svc.PreviewUpdate(ctx, installed.SyncID)
	require.NoError(t, err)
	assert.Empty(t, preview.Changes)
	commitUIPlugin(t, repoDir, quillSpec("alpha", "3.0.0"))

	_, err = h.svc.UpdatePlugin(ctx, installed.SyncID, preview.ConfirmToken)
	var confirm *plugin_svc.UpdateConfirmRequiredError
	require.ErrorAs(t, err, &confirm)
	assert.Equal(t, "3.0.0", confirm.Version)
	assert.Equal(t, "1.0.0", h.repo.rows[installed.SyncID].Version)

	// 界面显示的可用更新随之换成 3.0.0，用户能就着它再确认一次。
	view, err := h.svc.GetPlugin(ctx, installed.SyncID)
	require.NoError(t, err)
	require.NotNil(t, view.UpdateAvailable)
	assert.Equal(t, confirm.ConfirmToken, view.UpdateAvailable.ConfirmToken)
	_, err = h.svc.UpdatePlugin(ctx, installed.SyncID, view.UpdateAvailable.ConfirmToken)
	require.NoError(t, err)
	assert.Equal(t, "3.0.0", h.repo.rows[installed.SyncID].Version)
}

// Given server 读不了来源（内网或需要凭据），Then 新的界面插件装不上；原来没有界面、新版本才带界面的
// 已装插件更新失败并停在旧版本；没有界面的更新照旧由本机读取。
func TestAccount_WhenTheServerCannotReadTheSource(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	h.account.refuse = &server_svc.PluginUIError{Code: syncwire.CodePluginSourceRefused}

	uiRepo, _ := createGitUIPluginRepo(t, quillSpec("alpha", "1.0.0"))
	_, err := h.svc.InspectPluginSource(ctx, plugin_svc.InspectPluginSourceInput{Type: "git", URL: "file://" + uiRepo})
	require.ErrorIs(t, err, plugin_svc.ErrServerSourceRefused)
	_, err = h.svc.AddPlugin(ctx, gitInput(uiRepo))
	require.ErrorIs(t, err, plugin_svc.ErrServerSourceRefused)
	assert.Empty(t, h.repo.rows)

	repoDir, _ := createGitPluginRepo(t, "plain-tool", "1.0.0", nil)
	plain, err := h.svc.AddPlugin(ctx, gitInput(repoDir))
	require.NoError(t, err)
	writePluginFiles(t, repoDir, "plain-tool", "2.0.0", nil, nil)
	runGit(t, repoDir, "commit", "-am", "v2")
	plain, err = h.svc.UpdatePlugin(ctx, plain.SyncID, "")
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", plain.Version)

	next := quillSpec("plain-tool", "3.0.0")
	next.HasServer = true
	commitUIPlugin(t, repoDir, next)
	_, err = h.svc.PreviewUpdate(ctx, plain.SyncID)
	require.ErrorIs(t, err, plugin_svc.ErrServerSourceRefused)
	_, err = h.svc.UpdatePlugin(ctx, plain.SyncID, "")
	require.ErrorIs(t, err, plugin_svc.ErrServerSourceRefused)
	assert.Equal(t, "2.0.0", h.repo.rows[plain.SyncID].Version)
	assert.True(t, h.repo.rows[plain.SyncID].Enabled)
}

// ── 原因码 ──────────────────────────────────────────────────────────────────

// Given server 的每一种拒绝，Then 都有稳定的原因码，且错误文字不带 server 的原文。
func TestAccount_ServerRefusalsMapToStableReasons(t *testing.T) {
	repoDir, _ := createGitUIPluginRepo(t, quillSpec("alpha", "1.0.0"))
	reasonOf := func(refuse error) (string, error) {
		h := newAccountHarness(t)
		h.account.refuse = refuse
		_, err := h.svc.AddPlugin(context.Background(), gitInput(repoDir))
		require.Error(t, err)
		return plugin_svc.ReasonCodeOf(err), err
	}
	for code, want := range map[int]string{
		syncwire.CodePluginSourceRefused:     "plugin_source_refused",
		syncwire.CodePluginSourceUnavailable: "plugin_source_unavailable",
		syncwire.CodePluginSourceTooLarge:    "plugin_source_too_large",
		syncwire.CodePluginChecksumMismatch:  plugin_svc.ReasonCatalogChecksumMismatch,
		syncwire.CodePluginManifestInvalid:   pluginrpc.ReasonAppInvalidManifest,
		syncwire.CodePluginPreviewStale:      "plugin_preview_stale",
		syncwire.CodePluginStorageFull:       "plugin_storage_full",
		31600:                                plugin_svc.ReasonPluginKeyExists,
		30801:                                pluginrpc.ReasonPluginNotFound,
		30802:                                pluginrpc.ReasonPluginNotFound,
	} {
		got, _ := reasonOf(&server_svc.PluginUIError{Code: code})
		assert.Equal(t, want, got, "code %d", code)
	}

	_, err := reasonOf(&server_svc.PluginUIError{Code: syncwire.CodePluginManifestInvalid, Problem: &syncwire.PluginManifestProblem{
		Path: "plugin.json", Field: "ui.entry", Detail: "file does not exist",
	}})
	assert.Equal(t, "plugin.json: ui.entry: file does not exist", err.Error())

	got, _ := reasonOf(&syncwire.VersionMismatchError{})
	assert.Equal(t, "account_version_mismatch", got)
	got, _ = reasonOf(server_svc.ErrNotLoggedIn)
	assert.Equal(t, "account_changed", got)
	got, _ = reasonOf(sync_svc.ErrAccountChanged)
	assert.Equal(t, "account_changed", got)
	got, _ = reasonOf(server_svc.ErrRefreshFailed)
	assert.Equal(t, "account_server_unreachable", got)
}

// ── 界面文件 ────────────────────────────────────────────────────────────────

func uiCacheFiles(t *testing.T, h *accountHarness) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(h.dataDir, "plugins", "ui-files"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// syncedQuill 让账号里有一个来源已经不可达的界面插件，并同步到本机。
func syncedQuill(t *testing.T, h *accountHarness, syncID, key string, bodies ...string) syncwire.PluginPayload {
	t.Helper()
	ui := &syncwire.PluginManifestUI{API: 1, Claims: []syncwire.PluginUIClaim{{Placement: "tag", Name: key}}}
	for i, body := range bodies {
		file := syncwire.PluginUIFile{Path: "f" + string(rune('0'+i)) + ".html", SHA256: sha256Hex(body), Size: int64(len(body))}
		h.account.files[file.SHA256] = []byte(body)
		if i == 0 {
			ui.Entry = file
		} else {
			ui.Assets = append(ui.Assets, file)
		}
	}
	payload := syncwire.PluginPayload{
		Key: key, Name: key, Version: "1.0.0", Enabled: true,
		Source:    syncwire.PluginSourceRef{Type: "git", URL: "file:///nonexistent/" + key, Commit: "1111111111111111111111111111111111111111"},
		Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
		Manifest:  syncwire.PluginManifest{UI: ui},
	}
	h.account.add(syncID, payload)
	require.NoError(t, h.account.pull(context.Background()))
	return payload
}

// Given 同步来的插件、来源取不到，When 显示它，Then 文件凭账号从 server 取一次，此后断网也能用；
// 两个插件引用同一内容时只存一份、只取一次。
func TestAccount_UIFilesComeFromTheServerAndAreStoredOncePerHash(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	syncedQuill(t, h, "p-1", "quill", "<html>one</html>", "shared")
	syncedQuill(t, h, "p-2", "spark", "<html>two</html>", "shared")

	body, err := h.svc.ReadPluginUIFile(ctx, "quill", sha256Hex("shared"))
	require.NoError(t, err)
	assert.Equal(t, "shared", string(body))

	h.account.down = server_svc.ErrServerUnreachable
	body, err = h.svc.ReadPluginUIFile(ctx, "spark", sha256Hex("shared"))
	require.NoError(t, err)
	assert.Equal(t, "shared", string(body))
	assert.Equal(t, []string{sha256Hex("shared")}, h.account.fileReads)
	assert.Equal(t, []string{sha256Hex("shared")}, uiCacheFiles(t, h))

	_, err = h.svc.ReadPluginUIFile(ctx, "quill", sha256Hex("<html>one</html>"))
	require.ErrorIs(t, err, plugin_svc.ErrAccountServerUnreachable)
}

// Given 缓存里的文件坏了或 server 给的内容不对，Then 坏的重新取；不对的不交给界面，也不留下。
func TestAccount_UIFilesAreVerifiedBeforeUse(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	syncedQuill(t, h, "p-1", "quill", "<html>one</html>")
	hash := sha256Hex("<html>one</html>")

	h.account.files[hash] = []byte("<html>two</html>")
	_, err := h.svc.ReadPluginUIFile(ctx, "quill", hash)
	require.Error(t, err)
	assert.Empty(t, uiCacheFiles(t, h))

	h.account.files[hash] = []byte("<html>one</html>")
	_, err = h.svc.ReadPluginUIFile(ctx, "quill", hash)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(h.dataDir, "plugins", "ui-files", hash), []byte("<html>bad</html>"), 0o600))
	body, err := h.svc.ReadPluginUIFile(ctx, "quill", hash)
	require.NoError(t, err)
	assert.Equal(t, "<html>one</html>", string(body))
	assert.Len(t, h.account.fileReads, 3)
	h.account.down = server_svc.ErrServerUnreachable
	_, err = h.svc.ReadPluginUIFile(ctx, "quill", hash)
	require.NoError(t, err, "重新取回的那份已经换掉坏的")
}

// Given 插件卸载或换到不再引用某个文件的版本，When 重新收敛，Then 没有任何插件引用的文件被清掉；
// 停用着的插件的文件留着。
func TestAccount_UnreferencedUIFilesAreSwept(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	syncedQuill(t, h, "p-1", "quill", "one")
	syncedQuill(t, h, "p-2", "spark", "two")
	for key, body := range map[string]string{"quill": "one", "spark": "two"} {
		_, err := h.svc.ReadPluginUIFile(ctx, key, sha256Hex(body))
		require.NoError(t, err)
	}
	disable := false
	_, err := h.svc.PatchPlugin(ctx, "p-1", plugin_svc.PluginPatchInput{Enabled: &disable})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{sha256Hex("one"), sha256Hex("two")}, uiCacheFiles(t, h))

	require.NoError(t, h.svc.UninstallPlugin(ctx, "p-2"))
	assert.Equal(t, []string{sha256Hex("one")}, uiCacheFiles(t, h))
}

// Given 账号里的插件在别的设备上换过内容，本机算出的差异与 server 的不同，When 更新，Then 令牌对的是
// server 的差异：拿本机差异得来的不算数；看过 server 的差异再确认才更新。
func TestAccount_UpdateTokenCoversTheServersDiff(t *testing.T) {
	ctx := context.Background()
	h := newAccountHarness(t)
	first := quillSpec("alpha", "1.0.0")
	first.Actions = []string{"message"}
	repoDir, _ := createGitUIPluginRepo(t, first)
	installed := h.install(t, repoDir)
	next := quillSpec("alpha", "2.0.0")
	next.Actions = []string{"message"}
	commitUIPlugin(t, repoDir, next)
	h.svc.CheckUpdates(ctx)
	view, err := h.svc.GetPlugin(ctx, installed.SyncID)
	require.NoError(t, err)
	require.Empty(t, view.UpdateAvailable.Changes)

	// 预览之后，账号里换成了一个不带动作的版本。
	_, err = h.svc.PreviewUpdate(ctx, installed.SyncID)
	require.NoError(t, err)
	older := h.account.plugins[installed.SyncID].payload
	ui := *older.Manifest.UI
	ui.Actions = nil
	older.Manifest.UI = &ui
	h.account.add(installed.SyncID, older)

	_, err = h.svc.UpdatePlugin(ctx, installed.SyncID, view.UpdateAvailable.ConfirmToken)
	var confirm *plugin_svc.UpdateConfirmRequiredError
	require.ErrorAs(t, err, &confirm)
	assert.Equal(t, []plugin_svc.PluginUpdateDiffChange{{Kind: "action", Action: "added", Label: "message"}}, confirm.Changes)
	assert.Equal(t, "1.0.0", h.repo.rows[installed.SyncID].Version)

	_, err = h.svc.UpdatePlugin(ctx, installed.SyncID, confirm.ConfirmToken)
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", h.repo.rows[installed.SyncID].Version)
}
