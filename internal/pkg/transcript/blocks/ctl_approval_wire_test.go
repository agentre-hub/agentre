package blocks

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

func TestCtlResultText(t *testing.T) {
	change := func(op agentrewire.CtlOp) *agentrewire.CtlChange {
		return &agentrewire.CtlChange{Op: op, Kind: agentrewire.CtlKind_CTL_KIND_AGENT, Id: 12, Name: "reviewer"}
	}
	assert.Equal(t, "已创建 agent reviewer（id 12）", CtlResultText(change(agentrewire.CtlOp_CTL_OP_CREATE)))
	assert.Equal(t, "已更新 agent reviewer", CtlResultText(change(agentrewire.CtlOp_CTL_OP_UPDATE)))
	assert.Equal(t, "已删除 agent reviewer", CtlResultText(change(agentrewire.CtlOp_CTL_OP_DELETE)))
	assert.Equal(t, "", CtlResultText(nil))
}

func TestRedactCtlCommand_GivenSecretInCommandThenMasked(t *testing.T) {
	req := &agentrewire.CtlWriteRequest{
		Command:  "agrctl update provider x --api-key=sk-live-123 --token=gw-456",
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Provider{Provider: &agentrewire.CtlProvider{ApiKey: "sk-live-123"}}},
	}
	assert.Equal(t, "agrctl update provider x --api-key=… --token=gw-456", RedactCtlCommand(req))
}

// 自动化的密钥环境变量值也不许留在卡上的命令行里：它是另一种只写字段，和供应商 API key
// 一样由执行端再抹一遍。
func TestRedactCtlCommand_GivenSecretEnvValueInCommandThenMasked(t *testing.T) {
	req := &agentrewire.CtlWriteRequest{
		Command: "agrctl update automation daily --secret-env TOKEN=hunter2 --env BRANCH=main",
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: &agentrewire.CtlAutomation{
			Env: []*agentrewire.CtlAutomationEnv{
				{Key: "TOKEN", Value: "hunter2", Secret: true},
				{Key: "BRANCH", Value: "main"},
			},
		}}},
	}
	assert.Equal(t, "agrctl update automation daily --secret-env TOKEN=… --env BRANCH=main", RedactCtlCommand(req))
}

func TestNewCtlApprovalChange(t *testing.T) {
	after := "qa"
	got := NewCtlApprovalChange(&agentrewire.CtlChange{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_AGENT, Id: 12, Name: "reviewer",
		Fields: []*agentrewire.CtlFieldChange{{Field: "departmentId", After: &after}, {Field: "token", Secret: true}},
	}, nil)
	assert.Equal(t, CtlApprovalChange{Op: "update", Kind: "agent", ID: 12, Name: "reviewer", Fields: []CtlApprovalField{
		{Field: "departmentId", After: &after}, {Field: "token", Secret: true},
	}}, got)
}

func TestCtlKindNames_GivenEveryResourceKind_ThenEachHasAName(t *testing.T) {
	for _, kind := range []agentrewire.CtlKind{
		agentrewire.CtlKind_CTL_KIND_AGENT, agentrewire.CtlKind_CTL_KIND_DEPARTMENT, agentrewire.CtlKind_CTL_KIND_PROJECT,
		agentrewire.CtlKind_CTL_KIND_PROVIDER, agentrewire.CtlKind_CTL_KIND_MODEL,
		agentrewire.CtlKind_CTL_KIND_ENGINE, agentrewire.CtlKind_CTL_KIND_MEMORY,
		agentrewire.CtlKind_CTL_KIND_APP,
		agentrewire.CtlKind_CTL_KIND_AUTOMATION,
	} {
		assert.NotEmpty(t, CtlKindNames[kind], kind.String())
	}
	assert.Equal(t, "engine", CtlKindNames[agentrewire.CtlKind_CTL_KIND_ENGINE])
	assert.Equal(t, "app", CtlKindNames[agentrewire.CtlKind_CTL_KIND_APP])
	assert.Equal(t, "automation", CtlKindNames[agentrewire.CtlKind_CTL_KIND_AUTOMATION])
}
