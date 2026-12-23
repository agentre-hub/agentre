package builtin

import "github.com/agentre-hub/agentre/internal/pkg/agentruntime"

// UsageReporting 实现 agentruntime.UsageReporter。
func (*Runtime) UsageReporting() agentruntime.UsageReporting {
	return agentruntime.UsageReporting{
		Main:     agentruntime.UsageLane{State: agentruntime.UsageLaneReported},
		Subagent: agentruntime.UsageLane{State: agentruntime.UsageLaneReported},
	}
}
