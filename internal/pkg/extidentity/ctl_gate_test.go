package extidentity

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCtlGate_AllowRoute(t *testing.T) {
	gate := NewCtlGate(NewPolicy(&stubGrants{}, &stubSessions{}))

	t.Run("app route allow-list", func(t *testing.T) {
		for _, route := range []string{"agents", "resources", "conversations", "conversation", "messages", "wait", "tail", "send", "stop", "pending", "answer"} {
			assert.NoError(t, gate.AllowRoute(KindApp, route), "app should be allowed on %s", route)
		}
		assert.ErrorIs(t, gate.AllowRoute(KindApp, "answer-permission"), ErrApprovalForbidden, "app must be forbidden on answer-permission")
		for _, route := range []string{"projects", "sessions", "stream", "provider-test", "provider-discover", "unknown"} {
			assert.ErrorIs(t, gate.AllowRoute(KindApp, route), ErrNotAllowed, "app must be denied on %s", route)
		}
	})

	t.Run("plugin route allow-list", func(t *testing.T) {
		for _, route := range []string{"resources", "send", "stop", "pending", "answer"} {
			assert.NoError(t, gate.AllowRoute(KindPlugin, route), "plugin should be allowed on %s", route)
		}
		for _, route := range []string{"agents", "projects", "conversations", "conversation", "messages", "wait", "tail", "sessions", "stream", "answer-permission", "provider-test", "provider-discover"} {
			assert.ErrorIs(t, gate.AllowRoute(KindPlugin, route), ErrNotAllowed, "plugin must be denied on %s", route)
		}
	})
}

func TestCtlGate_AppAndPluginChecks(t *testing.T) {
	app := Subject{Kind: KindApp, ID: "status-panel"}
	plugin := Subject{Kind: KindPlugin, ID: "plug-tg"}

	grants := &stubGrants{
		apps: map[string]AppGrant{
			"status-panel": {Enabled: true, AgentSyncIDs: []string{"agent-1"}},
		},
		plugins: map[string]PluginGrant{
			"plug-tg": {
				Enabled:            true,
				CanReply:           true,
				CanApprove:         true,
				CanCreate:          true,
				CreateAgentSyncIDs: []string{"agent-1"},
				People:             []Person{{ExternalID: "tg:42", Name: "Alice"}},
			},
		},
	}
	sessions := &stubSessions{
		owners: map[string]Subject{
			"conv-app":    app,
			"conv-plugin": plugin,
		},
		notified: map[string]map[string]bool{
			"plug-tg": {"conv-notified": true},
		},
	}
	gate := NewCtlGate(NewPolicy(grants, sessions))

	t.Run("bind is only for plugins", func(t *testing.T) {
		assert.NoError(t, gate.AllowBind(plugin))
		assert.ErrorIs(t, gate.AllowBind(app), ErrNotAllowed)
	})

	t.Run("resource listing obeys policy", func(t *testing.T) {
		assert.NoError(t, gate.AllowResourceList(app, ResourceAgents))
		assert.ErrorIs(t, gate.AllowResourceList(app, "projects"), ErrNotAllowed)
		assert.ErrorIs(t, gate.AllowResourceList(plugin, ResourceAgents), ErrNotAllowed)
	})

	t.Run("create inputs reject forbidden overrides before agent lookup", func(t *testing.T) {
		assert.NoError(t, gate.ValidateCreateInputs(app, "", "", ""))
		assert.ErrorIs(t, gate.ValidateCreateInputs(app, "tg:42", "", ""), ErrNotAllowed)
		assert.ErrorIs(t, gate.ValidateCreateInputs(app, "", "bypassPermissions", ""), ErrNotAllowed)

		assert.NoError(t, gate.ValidateCreateInputs(plugin, "tg:42", "", ""))
		assert.ErrorIs(t, gate.ValidateCreateInputs(plugin, "", "", ""), ErrNotBound)
		assert.ErrorIs(t, gate.ValidateCreateInputs(plugin, "tg:999", "", ""), ErrNotBound)
		assert.ErrorIs(t, gate.ValidateCreateInputs(plugin, "tg:42", "plan", ""), ErrNotAllowed)
		assert.ErrorIs(t, gate.ValidateCreateInputs(plugin, "tg:42", "", "box-1"), ErrNotAllowed)
	})

	t.Run("check create enforces agent allowlist and capacity", func(t *testing.T) {
		assert.NoError(t, gate.CheckCreate(app, "agent-1", "", "", ""))
		assert.ErrorIs(t, gate.CheckCreate(app, "agent-2", "", "", ""), ErrAgentNotAllowed)
		assert.NoError(t, gate.CheckCreate(plugin, "agent-1", "tg:42", "", ""))
		assert.ErrorIs(t, gate.CheckCreate(plugin, "agent-2", "tg:42", "", ""), ErrAgentNotAllowed)
		assert.ErrorIs(t, gate.CheckCreate(plugin, "agent-1", "tg:other", "", ""), ErrNotBound)
	})

	t.Run("check continue forbids permissionMode override", func(t *testing.T) {
		assert.NoError(t, gate.CheckContinue(app, "conv-app", "", ""))
		assert.ErrorIs(t, gate.CheckContinue(app, "conv-app", "", "plan"), ErrNotAllowed)
		assert.ErrorIs(t, gate.CheckContinue(app, "conv-plugin", "", ""), ErrNotYourSession)
		assert.NoError(t, gate.CheckContinue(plugin, "conv-notified", "tg:42", ""))
		assert.ErrorIs(t, gate.CheckContinue(plugin, "conv-notified", "tg:42", "plan"), ErrNotAllowed)
	})

	t.Run("check answer enforces once/deny for plugin and forbids approval for app", func(t *testing.T) {
		assert.NoError(t, gate.CheckAnswer(plugin, "conv-notified", "tg:42", true, DecisionOnce))
		assert.NoError(t, gate.CheckAnswer(plugin, "conv-notified", "tg:42", true, DecisionDeny))
		assert.ErrorIs(t, gate.CheckAnswer(plugin, "conv-notified", "tg:42", true, DecisionSession), ErrApprovalForbidden)
		assert.ErrorIs(t, gate.CheckAnswer(plugin, "conv-notified", "tg:42", true, DecisionAlways), ErrApprovalForbidden)
		assert.ErrorIs(t, gate.CheckAnswer(plugin, "conv-notified", "", true, DecisionOnce), ErrNotBound)
		assert.NoError(t, gate.CheckAnswer(plugin, "conv-notified", "tg:42", false, ""))

		assert.ErrorIs(t, gate.CheckAnswer(app, "conv-app", "", true, DecisionOnce), ErrApprovalForbidden)
		assert.NoError(t, gate.CheckAnswer(app, "conv-app", "", false, ""))
		assert.ErrorIs(t, gate.CheckAnswer(app, "conv-app", "tg:42", false, ""), ErrNotAllowed)
	})

	t.Run("check pending all validates binding and grant", func(t *testing.T) {
		assert.NoError(t, gate.CheckPendingAll(app, ""))
		assert.ErrorIs(t, gate.CheckPendingAll(app, "tg:42"), ErrNotAllowed)
		assert.NoError(t, gate.CheckPendingAll(plugin, "tg:42"))
		assert.ErrorIs(t, gate.CheckPendingAll(plugin, ""), ErrNotBound)
	})

	t.Run("stop on plugin requires ownership not merely notification", func(t *testing.T) {
		assert.NoError(t, gate.CheckSession(plugin, "conv-plugin", "tg:42", OpStop))
		assert.ErrorIs(t, gate.CheckSession(plugin, "conv-notified", "tg:42", OpStop), ErrNotYourSession)
	})
}

func TestCtlGate_ErrorMappingAndAnsweredBy(t *testing.T) {
	assert.Equal(t, http.StatusTooManyRequests, HTTPStatus(ErrBusy))
	assert.Equal(t, http.StatusBadRequest, HTTPStatus(ErrCodeInvalid))
	assert.Equal(t, http.StatusGone, HTTPStatus(ErrCodeExpired))
	assert.Equal(t, http.StatusForbidden, HTTPStatus(ErrNotBound))
	assert.Equal(t, http.StatusForbidden, HTTPStatus(ErrNotGranted))
	assert.Equal(t, http.StatusForbidden, HTTPStatus(ErrAgentNotAllowed))
	assert.Equal(t, http.StatusForbidden, HTTPStatus(ErrNotAllowed))
	assert.Equal(t, http.StatusForbidden, HTTPStatus(ErrNotYourSession))
	assert.Equal(t, http.StatusForbidden, HTTPStatus(ErrApprovalForbidden))

	// Distinct messages for busy, not_granted, agent_not_allowed, not_bound.
	msgs := map[string]bool{}
	for _, err := range []error{ErrBusy, ErrNotGranted, ErrAgentNotAllowed, ErrNotBound, ErrNotAllowed, ErrNotYourSession, ErrApprovalForbidden, ErrCodeInvalid, ErrCodeExpired} {
		msg := ErrorMessage(err)
		assert.NotEmpty(t, msg)
		assert.False(t, msgs[msg], "duplicate error message %q for %v", msg, err)
		msgs[msg] = true
	}

	assert.Equal(t, "Telegram · Alice", FormatAnsweredBy("Telegram", "Alice", "tg:42"))
	assert.Equal(t, "Telegram · tg:42", FormatAnsweredBy("Telegram", "", "tg:42"))
	assert.Equal(t, "Alice", FormatAnsweredBy("", "Alice", "tg:42"))
}
