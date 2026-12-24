package plugingate

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func TestSkillsRoute_SystemPromptVsMCPVsNone(t *testing.T) {
	ctx := context.Background()
	setupGate := func() (*Gate, *fakeHost, *fakeGrants) {
		host := newFakeHost()
		host.statuses["plg-b"] = pluginhost.Status{
			SyncID: "plg-b", Key: "beta", State: pluginhost.StateReady,
			Tools: []pluginhost.Tool{{Name: "run_b"}},
		}
		host.skills["plg-b"] = []pluginhost.Skill{
			{Name: "z-skill", Description: "Zebra helper"},
			{Name: "a-skill", Description: "Alpha helper"},
		}
		host.skillText["plg-b/a-skill/SKILL.md"] = "# Alpha full text"

		host.statuses["plg-a"] = pluginhost.Status{SyncID: "plg-a", Key: "alpha", State: pluginhost.StateReady}
		host.skills["plg-a"] = []pluginhost.Skill{
			{Name: "guide", Description: "Primary guide"},
		}
		host.skillText["plg-a/guide/SKILL.md"] = "# Primary guide full text"

		grants := newFakeGrants(
			PluginGrant{SyncID: "plg-b", Key: "beta", Name: "Beta", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
			PluginGrant{SyncID: "plg-a", Key: "alpha", Name: "Alpha", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
		)
		g := New(Options{Host: host, Grants: grants})
		g.SetGatewayBaseURL("http://127.0.0.1:9000")
		return g, host, grants
	}

	t.Run("Given system prompt route, Then SkillsPrompt lists skills in stable order and MCP initialize instructions are empty", func(t *testing.T) {
		g, _, _ := setupGate()
		sess := Session{
			AgentSyncID:        "ag-1",
			AgentID:            1,
			SessionID:          10,
			ConversationID:     "conv-sys",
			BackendSupportsMCP: true,
			SkillsRoute:        capability.PluginSkillsRouteSystemPrompt,
		}

		specs, _ := g.BuildTurnMCP(ctx, sess)
		prompt := g.SkillsPrompt(ctx, sess)

		require.NotEmpty(t, prompt)
		assert.Contains(t, prompt, SkillsToolName)
		assert.Contains(t, prompt, "alpha/guide: Primary guide")
		assert.Contains(t, prompt, "beta/a-skill: Alpha helper")
		assert.Contains(t, prompt, "beta/z-skill: Zebra helper")
		// 稳定顺序：先插件 key (alpha < beta)，再技能名 (a-skill < z-skill)。
		assert.Less(t, strings.Index(prompt, "alpha/guide"), strings.Index(prompt, "beta/a-skill"))
		assert.Less(t, strings.Index(prompt, "beta/a-skill"), strings.Index(prompt, "beta/z-skill"))

		// 仍注入 plugin-skills MCP 以便调用 read_plugin_skill，但 initialize.instructions 与工具描述不再重复列清单。
		var skillsSpec *struct{ tok string }
		for _, sp := range specs {
			if sp.Name == SkillsServerName {
				skillsSpec = &struct{ tok string }{tok: strings.TrimPrefix(sp.Headers["Authorization"], "Bearer ")}
			}
		}
		require.NotNil(t, skillsSpec, "system prompt engine still needs read_plugin_skill MCP server")

		initW := rpcPost(t, g.Handler(), SkillsPath, skillsSpec.tok, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "initialize",
			"params": map[string]any{"protocolVersion": "2025-06-18"},
		})
		require.Equal(t, http.StatusOK, initW.Code)
		var initResp struct {
			Result map[string]any `json:"result"`
		}
		require.NoError(t, json.Unmarshal(initW.Body.Bytes(), &initResp))
		assert.Empty(t, initResp.Result["instructions"], "system prompt engines must not receive skills list in MCP initialize instructions")

		listW := rpcPost(t, g.Handler(), SkillsPath, skillsSpec.tok, map[string]any{
			"jsonrpc": "2.0", "id": 2, "method": "tools/list",
		})
		require.Equal(t, http.StatusOK, listW.Code)
		var listResp struct {
			Result struct {
				Tools []mcpToolSchema `json:"tools"`
			} `json:"result"`
		}
		require.NoError(t, json.Unmarshal(listW.Body.Bytes(), &listResp))
		require.Len(t, listResp.Result.Tools, 1)
		assert.Equal(t, SkillsToolName, listResp.Result.Tools[0].Name)
		assert.NotContains(t, listResp.Result.Tools[0].Description, "alpha/guide", "system prompt engines must not receive skills list in MCP tool description")

		// read_plugin_skill 按需取全文仍正常工作。
		callEnv := decodeCallEnvelope(t, rpcPost(t, g.Handler(), SkillsPath, skillsSpec.tok, map[string]any{
			"jsonrpc": "2.0", "id": 3, "method": "tools/call",
			"params": map[string]any{"name": SkillsToolName, "arguments": map[string]any{"plugin": "alpha", "skill": "guide"}},
		}))
		assert.False(t, callEnv.Result.IsError)
		assert.Equal(t, "# Primary guide full text", callEnv.Result.Content[0].Text)
	})

	t.Run("Given MCP skills route (ACP), Then SkillsPrompt is empty and MCP initialize instructions + tool description carry the list", func(t *testing.T) {
		g, _, _ := setupGate()
		sess := Session{
			AgentSyncID:        "ag-1",
			AgentID:            1,
			SessionID:          11,
			ConversationID:     "conv-acp",
			BackendSupportsMCP: true,
			SkillsRoute:        capability.PluginSkillsRouteMCP,
		}

		specs, _ := g.BuildTurnMCP(ctx, sess)
		assert.Empty(t, g.SkillsPrompt(ctx, sess), "ACP engine must not receive skills list via system prompt")

		var tok string
		for _, sp := range specs {
			if sp.Name == SkillsServerName {
				tok = strings.TrimPrefix(sp.Headers["Authorization"], "Bearer ")
			}
		}
		require.NotEmpty(t, tok)

		initW := rpcPost(t, g.Handler(), SkillsPath, tok, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "initialize",
			"params": map[string]any{"protocolVersion": "2025-06-18"},
		})
		var initResp struct {
			Result struct {
				Instructions string `json:"instructions"`
			} `json:"result"`
		}
		require.NoError(t, json.Unmarshal(initW.Body.Bytes(), &initResp))
		assert.Contains(t, initResp.Result.Instructions, "alpha/guide: Primary guide")
		assert.Contains(t, initResp.Result.Instructions, "beta/a-skill: Alpha helper")

		listW := rpcPost(t, g.Handler(), SkillsPath, tok, map[string]any{
			"jsonrpc": "2.0", "id": 2, "method": "tools/list",
		})
		var listResp struct {
			Result struct {
				Tools []mcpToolSchema `json:"tools"`
			} `json:"result"`
		}
		require.NoError(t, json.Unmarshal(listW.Body.Bytes(), &listResp))
		require.Len(t, listResp.Result.Tools, 1)
		assert.Contains(t, listResp.Result.Tools[0].Description, "alpha/guide: Primary guide")
		assert.Contains(t, listResp.Result.Tools[0].Description, "beta/a-skill: Alpha helper")
	})

	t.Run("Given no skills route, Then SkillsPrompt is empty and plugin-skills MCP server is omitted", func(t *testing.T) {
		g, _, _ := setupGate()
		sess := Session{
			AgentSyncID:        "ag-1",
			AgentID:            1,
			SessionID:          12,
			ConversationID:     "conv-none",
			BackendSupportsMCP: true,
			SkillsRoute:        capability.PluginSkillsRouteNone,
		}

		specs, _ := g.BuildTurnMCP(ctx, sess)
		assert.Empty(t, g.SkillsPrompt(ctx, sess))
		for _, sp := range specs {
			assert.NotEqual(t, SkillsServerName, sp.Name)
		}
	})
}

func TestSkillsPrompt_EmptyWhenNothingUsable(t *testing.T) {
	ctx := context.Background()
	host := newFakeHost()
	host.statuses["plg-down"] = pluginhost.Status{SyncID: "plg-down", Key: "down", State: pluginhost.StateFailed, Reason: "boom"}
	host.skills["plg-down"] = []pluginhost.Skill{{Name: "s1", Description: "broken"}}
	host.statuses["plg-off"] = pluginhost.Status{SyncID: "plg-off", Key: "off", State: pluginhost.StateReady}
	host.skills["plg-off"] = []pluginhost.Skill{{Name: "s2", Description: "disabled"}}

	grants := newFakeGrants(
		PluginGrant{SyncID: "plg-down", Key: "down", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
		PluginGrant{SyncID: "plg-off", Key: "off", Enabled: false, AgentSyncIDs: []string{"ag-1"}},
	)
	g := New(Options{Host: host, Grants: grants})
	g.SetGatewayBaseURL("http://127.0.0.1:9000")

	sess := Session{
		AgentSyncID:        "ag-1",
		ConversationID:     "conv-empty",
		BackendSupportsMCP: true,
		SkillsRoute:        capability.PluginSkillsRouteSystemPrompt,
	}
	assert.Empty(t, g.SkillsPrompt(ctx, sess))
	specs, _ := g.BuildTurnMCP(ctx, sess)
	assert.Empty(t, specs)
}

func TestSkillsPrompt_CapCutsAtPluginBoundaryAndLogs(t *testing.T) {
	core, logs := observer.New(zapcore.WarnLevel)
	ctx := logger.WithContextLogger(context.Background(), zap.New(core))

	host := newFakeHost()
	host.statuses["p1"] = pluginhost.Status{SyncID: "p1", Key: "alpha", State: pluginhost.StateReady}
	host.skills["p1"] = []pluginhost.Skill{
		{Name: "one", Description: strings.Repeat("a", 60)},
		{Name: "two", Description: strings.Repeat("b", 60)},
	}
	host.statuses["p2"] = pluginhost.Status{SyncID: "p2", Key: "beta", State: pluginhost.StateReady}
	host.skills["p2"] = []pluginhost.Skill{
		{Name: "one", Description: strings.Repeat("c", 80)},
		{Name: "two", Description: strings.Repeat("d", 80)},
	}
	host.statuses["p3"] = pluginhost.Status{SyncID: "p3", Key: "gamma", State: pluginhost.StateReady}
	host.skills["p3"] = []pluginhost.Skill{
		{Name: "one", Description: strings.Repeat("e", 80)},
	}

	grants := newFakeGrants(
		PluginGrant{SyncID: "p3", Key: "gamma", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
		PluginGrant{SyncID: "p1", Key: "alpha", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
		PluginGrant{SyncID: "p2", Key: "beta", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
	)
	// 容量放得下 header + alpha 全部两个技能 + 截断提示，放不下整个 beta（不能半截切开 beta）。
	const capBytes = 380
	g := New(Options{
		Host:                       host,
		Grants:                     grants,
		MaxSkillsInstructionsBytes: capBytes,
	})

	sess := Session{
		AgentSyncID:        "ag-1",
		ConversationID:     "conv-cap",
		BackendSupportsMCP: true,
		SkillsRoute:        capability.PluginSkillsRouteSystemPrompt,
	}
	prompt := g.SkillsPrompt(ctx, sess)
	require.NotEmpty(t, prompt)
	assert.LessOrEqual(t, len(prompt), capBytes)
	assert.True(t, utf8.ValidString(prompt))

	// alpha 的两个技能都完整保留；beta 与 gamma 在插件边界整块省略。
	assert.Contains(t, prompt, "alpha/one")
	assert.Contains(t, prompt, "alpha/two")
	assert.NotContains(t, prompt, "beta/one")
	assert.NotContains(t, prompt, "beta/two")
	assert.NotContains(t, prompt, "gamma/one")

	// 记录截断日志。
	warnEntries := logs.FilterMessage("plugingate.formatSkillsList: truncated at plugin boundary").All()
	require.Len(t, warnEntries, 1)
	fields := warnEntries[0].ContextMap()
	assert.Equal(t, int64(1), fields["includedPlugins"])
	assert.Equal(t, int64(2), fields["omittedPlugins"])
}

func TestSkillsPrompt_SuppressesUIRequiringSkillsAndRefusesReading(t *testing.T) {
	ctx := context.Background()
	host := newFakeHost()
	host.statuses["plg-vis"] = pluginhost.Status{SyncID: "plg-vis", Key: "visual", State: pluginhost.StateReady}
	host.skills["plg-vis"] = []pluginhost.Skill{
		{Name: "draw-widget", Description: "Render visual widget", RequiresClaims: []syncwire.PluginUIClaim{quillTag}},
		{Name: "plain-help", Description: "Text only helper"},
	}
	host.skillText["plg-vis/draw-widget/SKILL.md"] = "# Widget syntax"
	host.skillText["plg-vis/plain-help/SKILL.md"] = "# Plain help"

	host.statuses["plg-ui-only"] = pluginhost.Status{SyncID: "plg-ui-only", Key: "canvas", State: pluginhost.StateReady}
	host.skills["plg-ui-only"] = []pluginhost.Skill{
		{Name: "draw-canvas", Description: "Canvas only", RequiresClaims: []syncwire.PluginUIClaim{quillTag}},
	}
	host.skillText["plg-ui-only/draw-canvas/SKILL.md"] = "# Canvas syntax"

	grants := newFakeGrants(
		PluginGrant{SyncID: "plg-vis", Key: "visual", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
		PluginGrant{SyncID: "plg-ui-only", Key: "canvas", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
	)
	g := New(Options{Host: host, Grants: grants})
	g.SetGatewayBaseURL("http://127.0.0.1:9000")

	t.Run("Given desktop/console session (SuppressUISkills=false), Then UI skills are listed and readable", func(t *testing.T) {
		sess := Session{
			AgentSyncID:        "ag-1",
			ConversationID:     "conv-desktop",
			BackendSupportsMCP: true,
			SkillsRoute:        capability.PluginSkillsRouteSystemPrompt,
			SuppressUISkills:   false,
		}
		specs, _ := g.BuildTurnMCP(ctx, sess)
		prompt := g.SkillsPrompt(ctx, sess)
		assert.Contains(t, prompt, "visual/draw-widget")
		assert.Contains(t, prompt, "visual/plain-help")
		assert.Contains(t, prompt, "canvas/draw-canvas")

		tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")
		res := decodeCallEnvelope(t, rpcPost(t, g.Handler(), SkillsPath, tok, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": SkillsToolName, "arguments": map[string]any{"plugin": "visual", "skill": "draw-widget"}},
		}))
		assert.False(t, res.Result.IsError)
		assert.Equal(t, "# Widget syntax", res.Result.Content[0].Text)
	})

	t.Run("Given messaging plugin or app session (SuppressUISkills=true), Then UI skills are omitted and reading them is refused", func(t *testing.T) {
		sess := Session{
			AgentSyncID:        "ag-1",
			ConversationID:     "conv-msg-plugin",
			BackendSupportsMCP: true,
			SkillsRoute:        capability.PluginSkillsRouteSystemPrompt,
			SuppressUISkills:   true,
		}
		specs, _ := g.BuildTurnMCP(ctx, sess)
		prompt := g.SkillsPrompt(ctx, sess)
		assert.NotContains(t, prompt, "visual/draw-widget")
		assert.NotContains(t, prompt, "canvas/draw-canvas")
		assert.Contains(t, prompt, "visual/plain-help")

		require.Len(t, specs, 1)
		tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

		// 普通技能照常可读。
		okRes := decodeCallEnvelope(t, rpcPost(t, g.Handler(), SkillsPath, tok, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": SkillsToolName, "arguments": map[string]any{"plugin": "visual", "skill": "plain-help"}},
		}))
		assert.False(t, okRes.Result.IsError)
		assert.Equal(t, "# Plain help", okRes.Result.Content[0].Text)

		// 同插件里依赖界面的技能被拒绝读取。
		refusedSame := decodeCallEnvelope(t, rpcPost(t, g.Handler(), SkillsPath, tok, map[string]any{
			"jsonrpc": "2.0", "id": 2, "method": "tools/call",
			"params": map[string]any{"name": SkillsToolName, "arguments": map[string]any{"plugin": "visual", "skill": "draw-widget"}},
		}))
		assert.True(t, refusedSame.Result.IsError)

		// 仅含界面技能的插件同样拒绝读取。
		refusedOther := decodeCallEnvelope(t, rpcPost(t, g.Handler(), SkillsPath, tok, map[string]any{
			"jsonrpc": "2.0", "id": 3, "method": "tools/call",
			"params": map[string]any{"name": SkillsToolName, "arguments": map[string]any{"plugin": "canvas", "skill": "draw-canvas"}},
		}))
		assert.True(t, refusedOther.Result.IsError)

		// 会话中途插件更新把原本普通技能改成依赖界面：实时拒读。
		host.mu.Lock()
		host.skills["plg-vis"] = []pluginhost.Skill{
			{Name: "draw-widget", Description: "Render visual widget", RequiresClaims: []syncwire.PluginUIClaim{quillTag}},
			{Name: "plain-help", Description: "Now requires UI", RequiresClaims: []syncwire.PluginUIClaim{quillTag}},
		}
		host.mu.Unlock()
		refusedAfterUpdate := decodeCallEnvelope(t, rpcPost(t, g.Handler(), SkillsPath, tok, map[string]any{
			"jsonrpc": "2.0", "id": 4, "method": "tools/call",
			"params": map[string]any{"name": SkillsToolName, "arguments": map[string]any{"plugin": "visual", "skill": "plain-help"}},
		}))
		assert.True(t, refusedAfterUpdate.Result.IsError)
	})
}

// 插件的界面此刻什么也没接管（接口版本过高、内容由别的插件显示）时，照技能写出来的内容没人能显示。
func TestSkillsPrompt_OmitsUISkillsWhenInterfaceShowsNothing(t *testing.T) {
	newer := surfaceUI(quillTag)
	newer.API++
	for name, tc := range map[string]struct {
		surfaces []syncwire.PluginUIHolder
		offered  bool
	}{
		"界面接管着内容":           {[]syncwire.PluginUIHolder{{SyncID: "plg-vis", UI: surfaceUI(quillTag)}}, true},
		"别的内容被接走，这个技能教的还归它": {[]syncwire.PluginUIHolder{{SyncID: "plg-other", ClaimedAt: 1, UI: surfaceUI(sketchCMD)}, {SyncID: "plg-vis", UI: surfaceUI(quillTag, sketchCMD)}}, true},
		"这个技能教的被接走，别的还归它":   {[]syncwire.PluginUIHolder{{SyncID: "plg-other", ClaimedAt: 1, UI: surfaceUI(quillTag)}, {SyncID: "plg-vis", UI: surfaceUI(quillTag, sketchCMD)}}, false},
		"接口版本高于当前支持的":       {[]syncwire.PluginUIHolder{{SyncID: "plg-vis", UI: newer}}, false},
		"内容都由别的插件显示":        {[]syncwire.PluginUIHolder{{SyncID: "plg-other", UI: surfaceUI(quillTag)}, {SyncID: "plg-vis", UI: surfaceUI(quillTag)}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			host := newFakeHost()
			host.statuses["plg-vis"] = pluginhost.Status{SyncID: "plg-vis", Key: "visual", State: pluginhost.StateReady}
			host.skills["plg-vis"] = []pluginhost.Skill{
				{Name: "draw-widget", Description: "Render visual widget", RequiresClaims: []syncwire.PluginUIClaim{quillTag}},
				{Name: "plain-help", Description: "Text only helper"},
			}
			host.skillText["plg-vis/draw-widget/SKILL.md"] = "# Widget syntax"
			surfaces := &fakeSurfaces{plugins: []syncwire.PluginUIHolder{{SyncID: "plg-vis", UI: surfaceUI(quillTag)}}}
			g := New(Options{Host: host, Surfaces: surfaces, Grants: newFakeGrants(
				PluginGrant{SyncID: "plg-vis", Key: "visual", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
			)})
			g.SetGatewayBaseURL("http://127.0.0.1:9000")
			session := func(conv string) Session {
				return Session{AgentSyncID: "ag-1", ConversationID: conv, BackendSupportsMCP: true, SkillsRoute: capability.PluginSkillsRouteSystemPrompt}
			}
			read := func(specs []agentruntime.MCPServerSpec) bool {
				tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")
				return !decodeCallEnvelope(t, rpcPost(t, g.Handler(), SkillsPath, tok, map[string]any{
					"jsonrpc": "2.0", "id": 1, "method": "tools/call",
					"params": map[string]any{"name": SkillsToolName, "arguments": map[string]any{"plugin": "visual", "skill": "draw-widget"}},
				})).Result.IsError
			}

			before := session("conv-before")
			specsBefore, _ := g.BuildTurnMCP(ctx, before)
			require.Contains(t, g.SkillsPrompt(ctx, before), "visual/draw-widget")

			surfaces.mu.Lock()
			surfaces.plugins = tc.surfaces
			surfaces.mu.Unlock()

			// 已经开始的会话在读取时按此刻的情形判断，新会话的清单里直接没有。
			assert.Equal(t, tc.offered, read(specsBefore))
			after := session("conv-after")
			specsAfter, _ := g.BuildTurnMCP(ctx, after)
			prompt := g.SkillsPrompt(ctx, after)
			assert.Equal(t, tc.offered, strings.Contains(prompt, "visual/draw-widget"))
			assert.Contains(t, prompt, "visual/plain-help")
			assert.Equal(t, tc.offered, read(specsAfter))
		})
	}
}

func TestSkillsPrompt_StableAcrossRestartsAndGrantLifecycle(t *testing.T) {
	ctx := context.Background()
	makeGate := func(orderReversed bool) (*Gate, *fakeGrants) {
		host := newFakeHost()
		host.statuses["p1"] = pluginhost.Status{SyncID: "p1", Key: "alpha", State: pluginhost.StateReady}
		host.statuses["p2"] = pluginhost.Status{SyncID: "p2", Key: "beta", State: pluginhost.StateReady}
		if orderReversed {
			host.skills["p1"] = []pluginhost.Skill{{Name: "s2", Description: "Two"}, {Name: "s1", Description: "One"}}
			host.skills["p2"] = []pluginhost.Skill{{Name: "b", Description: "B"}, {Name: "a", Description: "A"}}
		} else {
			host.skills["p1"] = []pluginhost.Skill{{Name: "s1", Description: "One"}, {Name: "s2", Description: "Two"}}
			host.skills["p2"] = []pluginhost.Skill{{Name: "a", Description: "A"}, {Name: "b", Description: "B"}}
		}
		host.skillText["p1/s1/SKILL.md"] = "p1-s1"

		var gs []PluginGrant
		if orderReversed {
			gs = []PluginGrant{
				{SyncID: "p2", Key: "beta", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
				{SyncID: "p1", Key: "alpha", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
			}
		} else {
			gs = []PluginGrant{
				{SyncID: "p1", Key: "alpha", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
				{SyncID: "p2", Key: "beta", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
			}
		}
		grants := newFakeGrants(gs...)
		g := New(Options{Host: host, Grants: grants})
		g.SetGatewayBaseURL("http://127.0.0.1:9000")
		return g, grants
	}

	g1, grants1 := makeGate(false)
	g2, _ := makeGate(true)

	sess := Session{
		AgentSyncID:        "ag-1",
		ConversationID:     "conv-stable",
		BackendSupportsMCP: true,
		SkillsRoute:        capability.PluginSkillsRouteSystemPrompt,
	}
	p1 := g1.SkillsPrompt(ctx, sess)
	p2 := g2.SkillsPrompt(ctx, sess)
	require.NotEmpty(t, p1)
	assert.Equal(t, p1, p2, "SkillsPrompt must be byte-for-byte identical across restarts regardless of input order")

	// 会话中途新增授权：当前会话不变，下一会话生效。
	g1.host.(*fakeHost).statuses["p3"] = pluginhost.Status{SyncID: "p3", Key: "gamma", State: pluginhost.StateReady}
	g1.host.(*fakeHost).skills["p3"] = []pluginhost.Skill{{Name: "new-sk", Description: "New"}}
	grants1.Set(PluginGrant{SyncID: "p3", Key: "gamma", Enabled: true, AgentSyncIDs: []string{"ag-1"}})

	assert.Equal(t, p1, g1.SkillsPrompt(ctx, sess), "new grant must not mutate current session snapshot")
	nextSess := sess
	nextSess.ConversationID = "conv-next"
	assert.Contains(t, g1.SkillsPrompt(ctx, nextSess), "gamma/new-sk", "new grant applies from next session")

	// 会话中途撤销授权：立即拒绝读取。
	specs, _ := g1.BuildTurnMCP(ctx, sess)
	tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")
	grants1.Set(PluginGrant{SyncID: "p1", Key: "alpha", Enabled: true, AgentSyncIDs: []string{"other-agent"}})
	revoked := decodeCallEnvelope(t, rpcPost(t, g1.Handler(), SkillsPath, tok, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": SkillsToolName, "arguments": map[string]any{"plugin": "alpha", "skill": "s1"}},
	}))
	assert.True(t, revoked.Result.IsError)
}
