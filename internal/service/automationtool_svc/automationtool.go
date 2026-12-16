package automationtool_svc

import (
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
)

type automationtoolSvc struct {
	*agenttool.Mount

	automations AutomationService
	agentLookup AgentLookup
	approval    ApprovalGateway
}

var defaultAutomationtool = newAutomationtoolSvc()

func newAutomationtoolSvc() *automationtoolSvc {
	s := &automationtoolSvc{}
	s.Mount = agenttool.NewMount(agenttool.KeyHook, s.newMCPServer)
	return s
}

// Default 取默认服务单例。
func Default() *automationtoolSvc { return defaultAutomationtool }

// RegisterDeps bootstrap 接线(生产传 automation_svc.Automation()/agent_repo.Agent()/
// chat_svc.Chat());测试注 mock。
func (s *automationtoolSvc) RegisterDeps(a AutomationService, l AgentLookup, ap ApprovalGateway) {
	s.automations, s.agentLookup, s.approval = a, l, ap
}
