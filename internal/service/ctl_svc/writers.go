package ctl_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/service/agent_svc"
	"github.com/agentre-hub/agentre/internal/service/department_svc"
	"github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
	"github.com/agentre-hub/agentre/internal/service/llm_provider_svc"
	"github.com/agentre-hub/agentre/internal/service/project_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 生产写网关：把执行者合并好的文档翻译成现有服务的请求，一个字段只经它在编辑器里走的
// 那个服务方法写入（改父级走 Move、置顶走 SetPinned、默认模型走 SetModelDefault…）。
// update 只调用值真的变了的那几个方法；服务层的错误原样上抛（引擎配置的网关地址被拒时补上
// --config 字段名，见 explainEngineErr）。

func productionWriters(p servicePorts) map[agentrewire.CtlKind]KindWriter {
	return map[agentrewire.CtlKind]KindWriter{
		agentrewire.CtlKind_CTL_KIND_AGENT:      agentWriter{p},
		agentrewire.CtlKind_CTL_KIND_DEPARTMENT: departmentWriter{p},
		agentrewire.CtlKind_CTL_KIND_PROJECT:    projectWriter{p},
		agentrewire.CtlKind_CTL_KIND_PROVIDER:   providerWriter{p},
		agentrewire.CtlKind_CTL_KIND_MODEL:      modelWriter{p},
		agentrewire.CtlKind_CTL_KIND_ENGINE:     engineWriter{p},
		agentrewire.CtlKind_CTL_KIND_AUTOMATION: automationWriter{p},
	}
}

// ---- agents ----

type agentWriter struct{ p servicePorts }

func (w agentWriter) Create(ctx context.Context, wr Write) (int64, error) {
	a := wr.Next.GetAgent()
	resp, err := w.p.agents().Create(ctx, &agent_svc.CreateAgentRequest{
		Name: a.GetName(), Description: a.GetDescription(), AvatarColor: a.GetAvatarColor(), AvatarIcon: a.GetAvatarIcon(),
		DepartmentID: a.GetDepartmentId(),
	})
	if err != nil {
		return 0, err
	}
	// 置顶不在创建请求里，按 update 的路径补上。
	return resp.Item.ID, w.apply(ctx, resp.Item, a)
}

func (w agentWriter) Update(ctx context.Context, wr Write) error {
	id := wr.Cur.GetAgent().GetId()
	org, err := w.p.departments().Load(ctx, &department_svc.LoadOrgRequest{})
	if err != nil {
		return err
	}
	for _, item := range org.Agents {
		if item.ID == id {
			if err := w.apply(ctx, item, wr.Next.GetAgent()); err != nil {
				return err
			}
			return w.applyOverrides(ctx, id, wr.Cur.GetAgent(), wr.Next.GetAgent())
		}
	}
	return errNotFound{kind: agentrewire.CtlKind_CTL_KIND_AGENT, id: id}
}

// applyOverrides 写成员的模型 / 力度覆盖（只有 update 会改它们），各走成员服务自己的写口：
// 覆盖是否落在生效引擎配置的模型来源里、运行时支不支持，都由那里按共享规则判定。
func (w agentWriter) applyOverrides(ctx context.Context, id int64, cur, next *agentrewire.CtlAgent) error {
	if !proto.Equal(cur.GetModelOverride(), next.GetModelOverride()) {
		model, err := w.modelOverrideDTO(ctx, next.GetModelOverride())
		if err != nil {
			return err
		}
		if _, err := w.p.agents().SetMemberModelOverride(ctx, &agent_svc.SetMemberModelOverrideRequest{AgentID: id, Model: model}); err != nil {
			return err
		}
	}
	if cur.GetReasoningEffortOverride() != next.GetReasoningEffortOverride() {
		if _, err := w.p.agents().SetMemberReasoningEffortOverride(ctx, &agent_svc.SetMemberReasoningEffortOverrideRequest{
			AgentID: id, ReasoningEffort: next.GetReasoningEffortOverride(),
		}); err != nil {
			return err
		}
	}
	return nil
}

// modelOverrideDTO 把 ctl 的模型覆盖（数字 id）换成成员服务的形状（提供方 / 模型 key）；nil = 清除。
func (w agentWriter) modelOverrideDTO(ctx context.Context, o *agentrewire.CtlModelOverride) (*agent_svc.MemberModelOverrideDTO, error) {
	if o == nil {
		return nil, nil
	}
	dto := &agent_svc.MemberModelOverrideDTO{Source: o.GetSource(), Runtime: o.GetRuntime(), CLIModel: o.GetCliModel()}
	var err error
	if dto.ProviderKey, err = w.p.providerKey(ctx, o.GetProviderId()); err != nil {
		return nil, err
	}
	if dto.ModelKey, err = w.p.modelKey(ctx, o.GetModelId()); err != nil {
		return nil, err
	}
	return dto, nil
}

// apply 把 item（当前数据）改成 next。Update 是整份快照写入，提示词与工具授权原样带回。
func (w agentWriter) apply(ctx context.Context, item *department_svc.AgentItem, next *agentrewire.CtlAgent) error {
	cur := agentDocFrom(item)
	if cur.GetName() != next.GetName() || cur.GetDescription() != next.GetDescription() ||
		cur.GetAvatarColor() != next.GetAvatarColor() || cur.GetAvatarIcon() != next.GetAvatarIcon() {
		if _, err := w.p.agents().Update(ctx, &agent_svc.UpdateAgentRequest{
			ID: item.ID, Name: next.GetName(), Description: next.GetDescription(),
			AvatarColor: next.GetAvatarColor(), AvatarIcon: next.GetAvatarIcon(),
			Prompt: item.Prompt, Tools: item.Tools,
		}); err != nil {
			return err
		}
	}
	if cur.GetDepartmentId() != next.GetDepartmentId() {
		if _, err := w.p.agents().Move(ctx, &agent_svc.MoveAgentRequest{ID: item.ID, NewDepartmentID: next.GetDepartmentId()}); err != nil {
			return err
		}
	}
	if cur.GetPinned() != next.GetPinned() {
		if _, err := w.p.agents().SetPinned(ctx, &agent_svc.SetPinnedRequest{ID: item.ID, Pinned: next.GetPinned()}); err != nil {
			return err
		}
	}
	return nil
}

func (w agentWriter) Delete(ctx context.Context, wr Write) error {
	_, err := w.p.agents().Delete(ctx, &agent_svc.DeleteAgentRequest{ID: wr.Cur.GetAgent().GetId()})
	return err
}

// ---- departments ----

type departmentWriter struct{ p servicePorts }

func (w departmentWriter) Create(ctx context.Context, wr Write) (int64, error) {
	d := wr.Next.GetDepartment()
	resp, err := w.p.departments().Create(ctx, &department_svc.CreateDepartmentRequest{
		Name: d.GetName(), Description: d.GetDescription(), Icon: d.GetIcon(), AccentColor: d.GetAccentColor(), ParentID: d.GetParentId(),
	})
	if err != nil {
		return 0, err
	}
	if d.GetLeadAgentId() != 0 { // 创建不收负责人，按 update 补上
		if err := w.update(ctx, resp.Item.ID, d); err != nil {
			return resp.Item.ID, err
		}
	}
	return resp.Item.ID, nil
}

func (w departmentWriter) update(ctx context.Context, id int64, d *agentrewire.CtlDepartment) error {
	_, err := w.p.departments().Update(ctx, &department_svc.UpdateDepartmentRequest{
		ID: id, Name: d.GetName(), Description: d.GetDescription(), Icon: d.GetIcon(), AccentColor: d.GetAccentColor(),
		LeadAgentID: d.GetLeadAgentId(),
	})
	return err
}

func (w departmentWriter) Update(ctx context.Context, wr Write) error {
	cur, next := wr.Cur.GetDepartment(), wr.Next.GetDepartment()
	if cur.GetName() != next.GetName() || cur.GetDescription() != next.GetDescription() || cur.GetIcon() != next.GetIcon() ||
		cur.GetAccentColor() != next.GetAccentColor() || cur.GetLeadAgentId() != next.GetLeadAgentId() {
		if err := w.update(ctx, cur.GetId(), next); err != nil {
			return err
		}
	}
	if cur.GetParentId() != next.GetParentId() {
		if _, err := w.p.departments().Move(ctx, &department_svc.MoveDepartmentRequest{ID: cur.GetId(), NewParentID: next.GetParentId()}); err != nil {
			return err
		}
	}
	return nil
}

func (w departmentWriter) Delete(ctx context.Context, wr Write) error {
	strategy := department_svc.StrategyReparent
	if wr.Cascade {
		strategy = department_svc.StrategyCascade
	}
	_, err := w.p.departments().Delete(ctx, &department_svc.DeleteDepartmentRequest{ID: wr.Cur.GetDepartment().GetId(), Strategy: strategy})
	return err
}

// CascadeImpact 交给服务层按级联删除的同一口径计数（审批卡上的数量就是真删掉的数量）。
func (w departmentWriter) CascadeImpact(ctx context.Context, departmentID int64) (int, int, error) {
	return w.p.departments().CascadeImpact(ctx, departmentID)
}

// ---- projects ----

type projectWriter struct{ p servicePorts }

func (w projectWriter) Create(ctx context.Context, wr Write) (int64, error) {
	p := wr.Next.GetProject()
	created, err := w.p.projects().Create(ctx, &project_svc.CreateProjectRequest{
		ParentID: p.GetParentId(), Name: p.GetName(), Icon: p.GetIcon(), Color: p.GetColor(),
		Description: p.GetDescription(), Path: p.GetPath(), InitialAgentIDs: p.GetMemberAgentIds(),
	})
	if err != nil {
		return 0, err
	}
	return created.ID, nil
}

func (w projectWriter) Update(ctx context.Context, wr Write) error {
	cur, next := wr.Cur.GetProject(), wr.Next.GetProject()
	id := cur.GetId()
	svc := w.p.projects()
	if cur.GetName() != next.GetName() || cur.GetIcon() != next.GetIcon() || cur.GetColor() != next.GetColor() ||
		cur.GetDescription() != next.GetDescription() {
		if _, err := svc.Update(ctx, &project_svc.UpdateProjectRequest{
			ID: id, Name: next.GetName(), Icon: next.GetIcon(), Color: next.GetColor(), Description: next.GetDescription(),
		}); err != nil {
			return err
		}
	}
	if cur.GetParentId() != next.GetParentId() {
		if _, err := svc.Move(ctx, &project_svc.MoveProjectRequest{ID: id, NewParentID: next.GetParentId()}); err != nil {
			return err
		}
	}
	if cur.GetPath() != next.GetPath() {
		var err error
		if strings.TrimSpace(next.GetPath()) == "" {
			_, err = svc.ClearLocalPath(ctx, id)
		} else {
			_, err = svc.SetLocalPath(ctx, id, next.GetPath())
		}
		if err != nil {
			return err
		}
	}
	for _, agentID := range next.GetMemberAgentIds() {
		if !slices.Contains(cur.GetMemberAgentIds(), agentID) {
			if err := svc.AddMember(ctx, id, agentID); err != nil {
				return err
			}
		}
	}
	for _, agentID := range cur.GetMemberAgentIds() {
		if !slices.Contains(next.GetMemberAgentIds(), agentID) {
			if err := svc.RemoveMember(ctx, id, agentID); err != nil {
				return err
			}
		}
	}
	return nil
}

// Delete 走不级联的 DeleteLeaf：带子项目的项目沿用服务层的拒绝，错误原样透出（审批卡
// 上只写得出被删的这一个项目，server 侧执行者判的也是同一条）。
func (w projectWriter) Delete(ctx context.Context, wr Write) error {
	return w.p.projects().DeleteLeaf(ctx, wr.Cur.GetProject().GetId())
}

// ---- providers ----

type providerWriter struct{ p servicePorts }

func (w providerWriter) Create(ctx context.Context, wr Write) (int64, error) {
	p := wr.Next.GetProvider()
	resp, err := w.p.providers().Create(ctx, &llm_provider_svc.CreateProviderRequest{
		Type: p.GetType(), Name: p.GetName(), APIKey: p.GetApiKey(), BaseURL: p.GetBaseUrl(),
	})
	if err != nil {
		return 0, err
	}
	// 服务层以停用态创建（还没有默认模型）；创建时要求启用已在 planWrite 里拒绝。
	return resp.Item.ID, nil
}

func (w providerWriter) Update(ctx context.Context, wr Write) error {
	cur, next := wr.Cur.GetProvider(), wr.Next.GetProvider()
	id := cur.GetId()
	svc := w.p.providers()
	// api key 空 = 沿用原值（服务层规则）；非空才是本次写入的明文。
	if cur.GetName() != next.GetName() || cur.GetBaseUrl() != next.GetBaseUrl() || next.GetApiKey() != "" {
		if _, err := svc.Update(ctx, &llm_provider_svc.UpdateProviderRequest{
			ID: id, Name: next.GetName(), APIKey: next.GetApiKey(), BaseURL: next.GetBaseUrl(),
		}); err != nil {
			return err
		}
	}
	if next.GetDefaultModelKey() != "" && cur.GetDefaultModelKey() != next.GetDefaultModelKey() {
		if _, err := svc.SetModelDefault(ctx, &llm_provider_svc.SetModelDefaultRequest{ProviderID: id, ModelKey: next.GetDefaultModelKey()}); err != nil {
			return err
		}
	}
	if cur.GetEnabled() != next.GetEnabled() {
		if _, err := svc.SetProviderEnabled(ctx, &llm_provider_svc.SetProviderEnabledRequest{ID: id, Enabled: next.GetEnabled()}); err != nil {
			return err
		}
	}
	return nil
}

func (w providerWriter) Delete(ctx context.Context, wr Write) error {
	_, err := w.p.providers().Delete(ctx, &llm_provider_svc.DeleteProviderRequest{ID: wr.Cur.GetProvider().GetId(), ConfirmReference: wr.Force})
	return err
}

// ---- models ----

type modelWriter struct{ p servicePorts }

func (w modelWriter) Create(ctx context.Context, wr Write) (int64, error) {
	m := wr.Next.GetModel()
	svc := w.p.providers()
	existing, err := svc.ListModels(ctx, &llm_provider_svc.ListModelsRequest{ID: m.GetProviderId()})
	if err != nil {
		return 0, err
	}
	// ImportModels 对已有的 ModelID 是「补齐」而不是新建；create 不能悄悄改掉已有模型。
	for _, it := range existing.Items {
		if it.ModelID == strings.TrimSpace(m.GetModelId()) {
			return 0, fmt.Errorf("model %q already exists under this provider (id %d)", it.ModelID, it.ID)
		}
	}
	resp, err := svc.ImportModels(ctx, &llm_provider_svc.ImportModelsRequest{
		ProviderID: m.GetProviderId(),
		Models: []*llm_provider_svc.ModelInput{{
			ModelID: m.GetModelId(), Name: m.GetName(), ContextWindow: int(m.GetContextWindow()), MaxOutput: int(m.GetMaxOutput()),
			TextOnly: m.GetTextOnly(),
		}},
	})
	if err != nil {
		return 0, err
	}
	var created *llm_provider_svc.ModelItem
	for _, it := range resp.Items {
		if it.ModelID == strings.TrimSpace(m.GetModelId()) {
			created = it
		}
	}
	if created == nil {
		return 0, fmt.Errorf("model %q was not created", m.GetModelId())
	}
	cur := modelDocFrom(created, 0)
	next := modelDocFrom(created, 0)
	if wr.Fields["enabled"] {
		next.Enabled = m.GetEnabled()
	}
	if wr.Fields["isDefault"] {
		next.IsDefault = m.GetIsDefault()
	}
	return created.ID, w.applyFlags(ctx, cur, next)
}

func (w modelWriter) Update(ctx context.Context, wr Write) error {
	cur, next := wr.Cur.GetModel(), wr.Next.GetModel()
	if cur.GetModelId() != next.GetModelId() || cur.GetName() != next.GetName() ||
		cur.GetContextWindow() != next.GetContextWindow() || cur.GetMaxOutput() != next.GetMaxOutput() ||
		cur.GetTextOnly() != next.GetTextOnly() {
		req := &llm_provider_svc.UpdateModelRequest{
			ID: cur.GetId(), ModelID: next.GetModelId(), Name: next.GetName(),
			ContextWindow: int(next.GetContextWindow()), MaxOutput: int(next.GetMaxOutput()),
		}
		// 图片能力只在真的变了时才交下去：nil 表示保留已存的值（「不支持」不会被别的编辑改回去）。
		if cur.GetTextOnly() != next.GetTextOnly() {
			textOnly := next.GetTextOnly()
			req.TextOnly = &textOnly
		}
		if _, err := w.p.providers().UpdateModel(ctx, req); err != nil {
			return err
		}
	}
	return w.applyFlags(ctx, cur, next)
}

// applyFlags 写启用与默认：先启用、再设默认、最后停用（服务层不许停用默认模型）。
func (w modelWriter) applyFlags(ctx context.Context, cur, next *agentrewire.CtlModel) error {
	svc := w.p.providers()
	setEnabled := func(v bool) error {
		_, err := svc.SetModelEnabled(ctx, &llm_provider_svc.SetModelEnabledRequest{ID: cur.GetId(), Enabled: v})
		return err
	}
	if !cur.GetEnabled() && next.GetEnabled() {
		if err := setEnabled(true); err != nil {
			return err
		}
	}
	if cur.GetIsDefault() != next.GetIsDefault() {
		if !next.GetIsDefault() {
			return fmt.Errorf("a provider's default model cannot be unset; make another model the default instead")
		}
		if _, err := svc.SetModelDefault(ctx, &llm_provider_svc.SetModelDefaultRequest{ProviderID: cur.GetProviderId(), ModelKey: cur.GetKey()}); err != nil {
			return err
		}
	}
	if cur.GetEnabled() && !next.GetEnabled() {
		return setEnabled(false)
	}
	return nil
}

func (w modelWriter) Delete(ctx context.Context, wr Write) error {
	_, err := w.p.providers().DeleteModel(ctx, &llm_provider_svc.DeleteModelRequest{ID: wr.Cur.GetModel().GetId(), ConfirmReference: wr.Force})
	return err
}

// ---- engines ----

type engineWriter struct{ p servicePorts }

// engineRequest 是 Create/UpdateEngineProfileRequest 共有的字段。
type engineRequest struct {
	providerKey, modelKey string
	envJSON               string
	cfg                   syncwire.EngineProfileConfig
	routes                map[string]engine_profile_svc.RouteTarget
}

func (w engineWriter) Create(ctx context.Context, wr Write) (int64, error) {
	e := wr.Next.GetEngine()
	r, err := w.request(ctx, e, nil, wr.Fields)
	if err != nil {
		return 0, err
	}
	resp, err := w.p.engines().Create(ctx, &engine_profile_svc.CreateEngineProfileRequest{
		Type: e.GetType(), Name: e.GetName(), LLMProviderKey: r.providerKey, LLMModelKey: r.modelKey, ModelRoutes: r.routes,
		Sandbox: r.cfg.Sandbox, Approval: r.cfg.Approval, EnvJSON: r.envJSON, ReasoningEffort: e.GetReasoningEffort(),
		DefaultPermissionMode: r.cfg.DefaultPermissionMode, DefaultModel: r.cfg.DefaultModel,
		OpenClawGatewayURL: r.cfg.OpenClawGatewayURL, OpenClawAgentID: r.cfg.OpenClawAgentID,
		OpenClawDefaultModel: r.cfg.OpenClawDefaultModel, OpenClawSessionMode: r.cfg.OpenClawSessionMode,
		HermesURL: r.cfg.HermesURL, HermesAuthProvider: r.cfg.HermesAuthProvider, HermesUserID: r.cfg.HermesUserID,
		ACPCommand: r.cfg.ACPCommand, ACPArgs: r.cfg.ACPArgs,
	})
	if err != nil {
		return 0, explainEngineErr(err)
	}
	return resp.Item.ID, nil
}

func (w engineWriter) Update(ctx context.Context, wr Write) error {
	id := wr.Cur.GetEngine().GetId()
	got, err := w.p.engines().Get(ctx, &engine_profile_svc.GetEngineProfileRequest{ID: id})
	if err != nil {
		return err
	}
	e := wr.Next.GetEngine()
	r, err := w.request(ctx, e, got.Item, wr.Fields)
	if err != nil {
		return err
	}
	_, err = w.p.engines().Update(ctx, &engine_profile_svc.UpdateEngineProfileRequest{
		ID: id, Name: e.GetName(), LLMProviderKey: r.providerKey, LLMModelKey: r.modelKey, ModelRoutes: r.routes,
		Sandbox: r.cfg.Sandbox, Approval: r.cfg.Approval, EnvJSON: r.envJSON, ReasoningEffort: e.GetReasoningEffort(),
		DefaultPermissionMode: r.cfg.DefaultPermissionMode, DefaultModel: r.cfg.DefaultModel,
		OpenClawGatewayURL: r.cfg.OpenClawGatewayURL, OpenClawAgentID: r.cfg.OpenClawAgentID,
		OpenClawDefaultModel: r.cfg.OpenClawDefaultModel, OpenClawSessionMode: r.cfg.OpenClawSessionMode,
		HermesURL: r.cfg.HermesURL, HermesAuthProvider: r.cfg.HermesAuthProvider, HermesUserID: r.cfg.HermesUserID,
		ACPCommand: r.cfg.ACPCommand, ACPArgs: r.cfg.ACPArgs,
	})
	return explainEngineErr(err)
}

// Delete 软删：直接引用它的成员与部门由服务层改为跟随上一级；账号默认那份服务层拒绝。
func (w engineWriter) Delete(ctx context.Context, wr Write) error {
	_, err := w.p.engines().Delete(ctx, &engine_profile_svc.DeleteEngineProfileRequest{ID: wr.Cur.GetEngine().GetId()})
	return err
}

// request 算出服务请求里的引用与设置；update 时没写的引用沿用服务层的原始 key，不经过
// id 往返——悬空的引用也不会被改写。
func (w engineWriter) request(ctx context.Context, e *agentrewire.CtlEngine, item *engine_profile_svc.EngineProfileItem, fields map[string]bool) (engineRequest, error) {
	var r engineRequest
	if item != nil {
		r.providerKey, r.modelKey = item.LLMProviderKey, item.LLMModelKey
	}
	var err error
	if item == nil || fields["providerId"] {
		if r.providerKey, err = w.p.providerKey(ctx, e.GetProviderId()); err != nil {
			return r, err
		}
	}
	if item == nil || fields["modelId"] {
		if r.modelKey, err = w.p.modelKey(ctx, e.GetModelId()); err != nil {
			return r, err
		}
	}
	if len(e.GetEnv()) > 0 {
		raw, err := json.Marshal(e.GetEnv())
		if err != nil {
			return r, err
		}
		r.envJSON = string(raw)
	}
	if e.GetConfigJson() != "" {
		if err := json.Unmarshal([]byte(e.GetConfigJson()), &r.cfg); err != nil {
			return r, errBadRequest("configJson: " + err.Error())
		}
	}
	if len(r.cfg.ModelRoutes) > 0 && string(r.cfg.ModelRoutes) != "null" {
		if err := json.Unmarshal(r.cfg.ModelRoutes, &r.routes); err != nil {
			return r, errBadRequest("configJson.modelRoutes: " + err.Error())
		}
	}
	return r, nil
}

// explainEngineErr 把服务层对 OpenClaw 网关地址的拒绝（原因只说错在哪，它也答 GUI）补上 agrctl
// 该改的 --config 字段名，并作为调用方输入错误（400）回给 agrctl；其它错误原样上抛。
func explainEngineErr(err error) error {
	var urlErr *engine_profile_svc.OpenClawGatewayURLError
	if errors.As(err, &urlErr) {
		return errBadRequest(urlErr.Error() + " (--config openclawGatewayUrl)")
	}
	return err
}

// providerKey / modelKey 把 ctl 的数字 id 换回服务层的 key；0 = 没有引用。
func (p servicePorts) providerKey(ctx context.Context, id int64) (string, error) {
	if id == 0 {
		return "", nil
	}
	resp, err := p.providers().List(ctx, &llm_provider_svc.ListProvidersRequest{})
	if err != nil {
		return "", err
	}
	for _, item := range resp.Items {
		if item.ID == id {
			return item.ProviderKey, nil
		}
	}
	return "", errNotFound{kind: agentrewire.CtlKind_CTL_KIND_PROVIDER, id: id}
}

func (p servicePorts) modelKey(ctx context.Context, id int64) (string, error) {
	if id == 0 {
		return "", nil
	}
	svc := p.providers()
	providers, err := svc.List(ctx, &llm_provider_svc.ListProvidersRequest{})
	if err != nil {
		return "", err
	}
	for _, item := range providers.Items {
		models, err := svc.ListModels(ctx, &llm_provider_svc.ListModelsRequest{ID: item.ID})
		if err != nil {
			return "", err
		}
		for _, m := range models.Items {
			if m.ID == id {
				return m.ModelKey, nil
			}
		}
	}
	return "", errNotFound{kind: agentrewire.CtlKind_CTL_KIND_MODEL, id: id}
}
