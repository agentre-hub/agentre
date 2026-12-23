package protowire

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"

	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func RunRequestToProto(value wire.RunParams) (*agentrewire.RuntimeRunRequest, error) {
	backend, err := decodeBackendJSON(value.Backend)
	if err != nil {
		return nil, err
	}
	out := &agentrewire.RuntimeRunRequest{AgentId: value.AgentID, ConversationId: value.ConversationID, PeerFingerprint: string(value.PeerFingerprint), Cwd: value.Cwd, Title: value.Title, AgentSyncId: value.AgentSyncID, ProjectSyncId: value.ProjectSyncID, SystemPrompt: value.SystemPrompt, ProviderSessionId: value.ProviderSessionID, FreshSession: value.FreshSession, UserText: value.UserText, Compact: value.Compact, ForkAnchor: value.ForkAnchor, ForkSession: value.ForkSession, PermissionMode: value.PermissionMode, CollaborationMode: value.CollaborationMode, EnabledPlugins: value.EnabledPlugins, LlmProviderKey: value.LLMProviderKey, LlmModelKey: value.LLMModelKey, ReasoningEffort: value.ReasoningEffort, CliModelMode: value.CLIModelMode, CliModel: value.CLIModel, SourceDevice: string(value.SourceDevice), SourceDeviceName: value.SourceDeviceName, DesktopCtlToken: value.DesktopCtlToken, DesktopSessionId: value.DesktopSessionID, EngineProfileSyncId: value.EngineProfileSyncID, OriginatorServerUrl: value.OriginatorServerURL, OriginatorAccountId: value.OriginatorAccountID, ContextWindow: int32(value.ContextWindow)}
	if value.Origin != nil {
		out.Origin = &agentrewire.TurnOrigin{Kind: value.Origin.Kind, Name: value.Origin.Name, Person: value.Origin.Person}
	}
	out.SurfaceReplies = SurfaceRepliesToProto(value.SurfaceReplies)
	out.UserBlocks = blocksToProto(value.UserBlocks)
	for _, message := range value.History {
		out.History = append(out.History, &agentrewire.HistoryMessage{Role: message.Role, Blocks: blocksToProto(message.Blocks)})
	}
	for _, server := range value.MCPServers {
		out.McpServers = append(out.McpServers, &agentrewire.MCPServer{Name: server.Name, Url: server.URL, Headers: server.Headers, Tools: append([]string(nil), server.Tools...)})
	}
	out.EngineProfile, out.CliPath = engineProfileToProto(value.EngineProfileID, backend)
	return out, nil
}

// engineProfileToProto 把一条会话的引擎配置视图（配置摊成的后端，设置是本轮有效值）翻成线上
// 的引擎配置：不带设备，CLI 路径单列在请求上。没有视图就两样都没有。run 与 goal 共用这一份。
func engineProfileToProto(id int64, v *engine_profile_entity.Backend) (*agentrewire.EngineProfile, string) {
	if v == nil {
		return nil, ""
	}
	return &agentrewire.EngineProfile{Id: id, SyncId: v.SyncID, Type: v.Type, Name: v.Name, LlmProviderKey: v.LLMProviderKey, LlmModelKey: v.LLMModelKey, ModelRoutes: v.ModelRoutes, Sandbox: v.Sandbox, Approval: v.Approval, EnvJson: v.EnvJSON, ReasoningEffort: v.ReasoningEffort, DefaultPermissionMode: v.DefaultPermissionMode, DefaultModel: v.DefaultModel, AcpCommand: v.ACPCommand, AcpArgs: v.ACPArgs}, v.CLIPath
}

// backendFromEngineProfile 是执行端按线上引擎配置（加单列的 CLI 路径）建后端的唯一一份：视图
// 不是 engine_profiles 的一行、没有设备（就在执行它的这台上）。没有引擎配置就建不出后端。
func backendFromEngineProfile(engine *agentrewire.EngineProfile, cliPath string) *engine_profile_entity.Backend {
	if engine == nil {
		return nil
	}
	return &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:                  engine.GetType(),
			Name:                  engine.GetName(),
			LLMProviderKey:        engine.GetLlmProviderKey(),
			LLMModelKey:           engine.GetLlmModelKey(),
			ModelRoutes:           engine.GetModelRoutes(),
			Sandbox:               engine.GetSandbox(),
			Approval:              engine.GetApproval(),
			EnvJSON:               engine.GetEnvJson(),
			ReasoningEffort:       engine.GetReasoningEffort(),
			DefaultPermissionMode: engine.GetDefaultPermissionMode(),
			DefaultModel:          engine.GetDefaultModel(),
			ACPCommand:            engine.GetAcpCommand(),
			ACPArgs:               engine.GetAcpArgs(),
			SyncMeta:              syncmeta_entity.SyncMeta{SyncID: engine.GetSyncId()},
		},
		CLIPath: cliPath,
	}
}

// RunBackendFromProto 是执行端建这一轮后端的唯一入口：按请求带的引擎配置（加单列的 CLI 路径）
// 建；账号侧派发与浏览器续话送的是只有类型（与已知同步身份）的空壳，设置由执行端的账号快照
// 补。请求不带引擎配置时返回 nil。
func RunBackendFromProto(request *agentrewire.RuntimeRunRequest) *engine_profile_entity.Backend {
	if request == nil {
		return nil
	}
	return backendFromEngineProfile(request.GetEngineProfile(), request.GetCliPath())
}

func RunRequestFromProto(value *agentrewire.RuntimeRunRequest) (wire.RunParams, error) {
	if value == nil {
		return wire.RunParams{}, fmt.Errorf("protowire: nil runtime run request")
	}
	backend, err := json.Marshal(RunBackendFromProto(value))
	if err != nil {
		return wire.RunParams{}, err
	}
	out := wire.RunParams{Backend: backend, AgentID: value.GetAgentId(), ConversationID: value.GetConversationId(), PeerFingerprint: devicefp.Initiator(value.GetPeerFingerprint()), Cwd: value.GetCwd(), Title: value.GetTitle(), AgentSyncID: value.GetAgentSyncId(), ProjectSyncID: value.GetProjectSyncId(), SystemPrompt: value.GetSystemPrompt(), ProviderSessionID: value.GetProviderSessionId(), FreshSession: value.GetFreshSession(), UserText: value.GetUserText(), UserBlocks: blocksFromProto(value.GetUserBlocks()), Compact: value.GetCompact(), ForkAnchor: value.GetForkAnchor(), ForkSession: value.GetForkSession(), PermissionMode: value.GetPermissionMode(), CollaborationMode: value.GetCollaborationMode(), EnabledPlugins: value.GetEnabledPlugins(), LLMProviderKey: value.GetLlmProviderKey(), LLMModelKey: value.GetLlmModelKey(), ReasoningEffort: value.GetReasoningEffort(), CLIModelMode: value.GetCliModelMode(), CLIModel: value.GetCliModel(), SourceDevice: devicefp.Initiator(value.GetSourceDevice()), SourceDeviceName: value.GetSourceDeviceName(), DesktopCtlToken: value.GetDesktopCtlToken(), DesktopSessionID: value.GetDesktopSessionId(), EngineProfileID: value.GetEngineProfile().GetId(), EngineProfileSyncID: value.GetEngineProfileSyncId(), OriginatorServerURL: value.GetOriginatorServerUrl(), OriginatorAccountID: value.GetOriginatorAccountId(), ContextWindow: int(value.GetContextWindow())}
	if o := value.GetOrigin(); o != nil {
		out.Origin = &agentruntime.TurnOrigin{Kind: o.GetKind(), Name: o.GetName(), Person: o.GetPerson()}
	}
	out.SurfaceReplies = SurfaceRepliesFromProto(value.GetSurfaceReplies())
	for _, message := range value.GetHistory() {
		out.History = append(out.History, wire.HistoryMessageWire{Role: message.GetRole(), Blocks: blocksFromProto(message.GetBlocks())})
	}
	for _, server := range value.GetMcpServers() {
		out.MCPServers = append(out.MCPServers, agentruntime.MCPServerSpec{Name: server.GetName(), URL: server.GetUrl(), Headers: server.GetHeaders(), Tools: append([]string(nil), server.GetTools()...)})
	}
	return out, nil
}

func GoalRequestToProto(value wire.GoalParams) (*agentrewire.RuntimeGoalRequest, error) {
	backend, err := decodeBackendJSON(value.Backend)
	if err != nil {
		return nil, err
	}
	engine, cliPath := engineProfileToProto(0, backend)
	return &agentrewire.RuntimeGoalRequest{EngineProfile: engine, CliPath: cliPath, ConversationId: value.ConversationID, PeerFingerprint: string(value.PeerFingerprint), AgentId: value.AgentID, AgentSyncId: value.AgentSyncID, ProviderSessionId: value.ProviderSessionID, Cwd: value.Cwd, Objective: value.Objective, Status: value.Status, TokenBudget: intPtrTo32(value.TokenBudget), LlmProviderKey: value.LLMProviderKey, LlmModelKey: value.LLMModelKey}, nil
}

func GoalRequestFromProto(value *agentrewire.RuntimeGoalRequest) (wire.GoalParams, error) {
	if value == nil {
		return wire.GoalParams{}, fmt.Errorf("protowire: nil runtime goal request")
	}
	var backend json.RawMessage
	if b := backendFromEngineProfile(value.GetEngineProfile(), value.GetCliPath()); b != nil {
		encoded, err := json.Marshal(b)
		if err != nil {
			return wire.GoalParams{}, err
		}
		backend = encoded
	}
	return wire.GoalParams{Backend: backend, ConversationID: value.GetConversationId(), PeerFingerprint: devicefp.Initiator(value.GetPeerFingerprint()), AgentID: value.GetAgentId(), AgentSyncID: value.GetAgentSyncId(), ProviderSessionID: value.GetProviderSessionId(), Cwd: value.GetCwd(), Objective: value.Objective, Status: value.Status, TokenBudget: int32PtrToInt(value.TokenBudget), LLMProviderKey: value.GetLlmProviderKey(), LLMModelKey: value.GetLlmModelKey()}, nil
}

func GoalResponseFromProto(value *agentrewire.RuntimeGoalResponse) *agentruntime.Goal {
	if value == nil || value.Goal == nil {
		return nil
	}
	goal := value.Goal
	return &agentruntime.Goal{ThreadID: goal.GetThreadId(), Objective: goal.GetObjective(), Status: goal.GetStatus(), TokenBudget: int32PtrToInt(goal.TokenBudget), TokensUsed: int(goal.GetTokensUsed()), TimeUsedSeconds: int(goal.GetTimeUsedSeconds()), CreatedAt: goal.GetCreatedAt(), UpdatedAt: goal.GetUpdatedAt()}
}

func decodeBackendJSON(data []byte) (*engine_profile_entity.Backend, error) {
	if len(data) == 0 {
		return nil, nil
	}
	var out engine_profile_entity.Backend
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("protowire: decode backend: %w", err)
	}
	return &out, nil
}
func blocksToProto(values []blocks.StoredBlock) []*agentrewire.StoredBlock {
	out := make([]*agentrewire.StoredBlock, 0, len(values))
	for _, v := range values {
		out = append(out, &agentrewire.StoredBlock{Type: v.Type, Data: append([]byte(nil), v.Data...)})
	}
	return out
}
func blocksFromProto(values []*agentrewire.StoredBlock) []blocks.StoredBlock {
	out := make([]blocks.StoredBlock, 0, len(values))
	for _, v := range values {
		out = append(out, blocks.StoredBlock{Type: v.GetType(), Data: append(json.RawMessage(nil), v.GetData()...)})
	}
	return out
}
func intPtrTo32(v *int) *int32 {
	if v == nil {
		return nil
	}
	x := int32(*v)
	return &x
}
func int32PtrToInt(v *int32) *int {
	if v == nil {
		return nil
	}
	x := int(*v)
	return &x
}

// GoalRequestToDomain 把线上的 goal 请求翻成领域请求。SessionID 由宿主按自己的
// 会话键规则补上 —— 那是宿主的进程内约定,不是线上契约。
//
// 它替掉的是「proto → wire.GoalParams(backend 存成 JSON)→ 领域请求(再 unmarshal
// 回来)」那条两跳路径:同一行 backend 在一次调用里被 marshal 又 unmarshal 一遍,
// 而两端本来就都是同一个实体类型。
func GoalRequestToDomain(value *agentrewire.RuntimeGoalRequest) (agentruntime.GoalRequest, error) {
	if value == nil {
		return agentruntime.GoalRequest{}, fmt.Errorf("protowire: nil runtime goal request")
	}
	return agentruntime.GoalRequest{
		AgentID:           value.GetAgentId(),
		AgentSyncID:       value.GetAgentSyncId(),
		ConversationID:    value.GetConversationId(),
		ProviderSessionID: value.GetProviderSessionId(),
		Backend:           backendFromEngineProfile(value.GetEngineProfile(), value.GetCliPath()),
		Cwd:               value.GetCwd(),
		Objective:         value.Objective,
		Status:            value.Status,
		TokenBudget:       int32PtrToInt(value.TokenBudget),
	}, nil
}

// GoalToProto 把一条目标翻上线。nil 目标(还没设过)照样是 nil,不是空目标。
func GoalToProto(goal *agentruntime.Goal) *agentrewire.Goal {
	if goal == nil {
		return nil
	}
	return &agentrewire.Goal{ThreadId: goal.ThreadID, Objective: goal.Objective, Status: goal.Status, TokenBudget: intPtrTo32(goal.TokenBudget), TokensUsed: int32(goal.TokensUsed), TimeUsedSeconds: int32(goal.TimeUsedSeconds), CreatedAt: goal.CreatedAt, UpdatedAt: goal.UpdatedAt}
}

// StoredBlocksFromProto 把线上块列表翻回持久化块。
func StoredBlocksFromProto(values []*agentrewire.StoredBlock) []blocks.StoredBlock {
	return blocksFromProto(values)
}

// HistoryMessagesFromProto 把线上历史消息翻回它们的 wire 镜像形态(块仍是持久化
// envelope,由调用方按自己的需要解码)。
func HistoryMessagesFromProto(values []*agentrewire.HistoryMessage) []wire.HistoryMessageWire {
	if len(values) == 0 {
		return nil
	}
	out := make([]wire.HistoryMessageWire, 0, len(values))
	for _, message := range values {
		out = append(out, wire.HistoryMessageWire{Role: message.GetRole(), Blocks: blocksFromProto(message.GetBlocks())})
	}
	return out
}

// SurfaceRepliesToProto 把用户消息带的 SurfaceReply 翻上线。
func SurfaceRepliesToProto(values []agentruntime.SurfaceReply) []*agentrewire.SurfaceReply {
	if len(values) == 0 {
		return nil
	}
	out := make([]*agentrewire.SurfaceReply, 0, len(values))
	for _, value := range values {
		out = append(out, &agentrewire.SurfaceReply{
			Message: int32(value.Message),
			Surface: value.Surface,
			Index:   int32(value.Index),
			Digest:  value.Digest,
			Values:  slices.Clone(value.Values),
			Text:    value.Text,
		})
	}
	return out
}

// SurfaceRepliesFromProto 把线上的 SurfaceReply 翻回领域值。
func SurfaceRepliesFromProto(values []*agentrewire.SurfaceReply) []agentruntime.SurfaceReply {
	if len(values) == 0 {
		return nil
	}
	out := make([]agentruntime.SurfaceReply, 0, len(values))
	for _, value := range values {
		out = append(out, agentruntime.SurfaceReply{
			Message: int(value.GetMessage()),
			Surface: value.GetSurface(),
			Index:   int(value.GetIndex()),
			Digest:  value.GetDigest(),
			Values:  slices.Clone(value.GetValues()),
			Text:    value.GetText(),
		})
	}
	return out
}

// MCPServersFromProto 把线上 MCP server 声明翻回领域值。
func MCPServersFromProto(values []*agentrewire.MCPServer) []agentruntime.MCPServerSpec {
	if len(values) == 0 {
		return nil
	}
	out := make([]agentruntime.MCPServerSpec, 0, len(values))
	for _, server := range values {
		out = append(out, agentruntime.MCPServerSpec{Name: server.GetName(), URL: server.GetUrl(), Headers: server.GetHeaders(), Tools: append([]string(nil), server.GetTools()...)})
	}
	return out
}
