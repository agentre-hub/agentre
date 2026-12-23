package engine_profile_svc

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/backendcred"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/department_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// EngineProfileSvc 引擎配置应用服务（spec 2026-11-25 决策 2）：配置的读写、账号默认、
// 引用回落与删除。配置不属于某台设备；同步走 syncwire.KindEngineProfile，在哪台设备上跑
// 由 dispatch_svc 派发，Hermes / OpenClaw 凭据存在设备本机（按 serve 地址 / 配置 sync_id）。
type EngineProfileSvc interface {
	List(ctx context.Context, req *ListEngineProfilesRequest) (*ListEngineProfilesResponse, error)
	// Get 不看状态：已钉在被删配置上的会话按它最后的设置继续，界面也要读得到它。
	Get(ctx context.Context, req *GetEngineProfileRequest) (*GetEngineProfileResponse, error)
	Create(ctx context.Context, req *CreateEngineProfileRequest) (*CreateEngineProfileResponse, error)
	// CreateOpenClaw 新建 OpenClaw 引擎配置，token 作为一次性参数单独传入（从不进配置与
	// 同步载荷），配置落库后写进本机 keychain 里这份配置的槽位；写不进去就撤回新建。
	CreateOpenClaw(ctx context.Context, req *CreateEngineProfileRequest, token string) (*CreateEngineProfileResponse, error)
	Update(ctx context.Context, req *UpdateEngineProfileRequest) (*UpdateEngineProfileResponse, error)
	// UpdateOpenClaw 更新 OpenClaw 引擎配置并落一次显式的 token 意图：token 空且
	// clearToken=false 保留已存的；写不进去就把配置回滚成保存前的样子。
	UpdateOpenClaw(ctx context.Context, req *UpdateEngineProfileRequest, token string, clearToken bool) (*UpdateEngineProfileResponse, error)
	// TestOpenClaw 测试一份 OpenClaw 引擎配置（id=0 为还没保存的草稿）：草稿设置覆盖保存的
	// 设置，token 留空时用这份配置在本机存着的 token。
	TestOpenClaw(ctx context.Context, engineProfileID int64, req *TestEngineProfileRequest, token string) (*TestEngineProfileResponse, error)
	// ListReferences 直接引用这份配置的成员与部门（删除确认里列出）。
	ListReferences(ctx context.Context, req *ListEngineProfileReferencesRequest) (*EngineProfileReferences, error)
	// Delete 软删；直接引用它的成员与部门改为跟随上一级。账号默认那一份不能删。
	Delete(ctx context.Context, req *DeleteEngineProfileRequest) (*DeleteEngineProfileResponse, error)
	SetAccountDefault(ctx context.Context, req *SetAccountDefaultEngineProfileRequest) (*SetAccountDefaultEngineProfileResponse, error)
}

// TxRunner 把一次删除的全部写入收进一个原子单元。抽成端口是因为服务单测不连库——真实现
// 走 db.Ctx(ctx).Transaction，单测顶一个直接调用回调的假实现（同 agent_svc）。
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
}

type dbTxRunner struct{}

func (dbTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(db.WithContextDB(ctx, tx))
	})
}

type engineProfileSvc struct {
	now func() int64
	tx  TxRunner
	// device 提供与「一份引擎配置在某台设备上」共用的那几条规则：供应商 / 模型 /
	// 分级路由的保存校验与展示投影。
	device *engineDeviceSvc
}

var defaultEngineProfile EngineProfileSvc = &engineProfileSvc{
	now:    func() int64 { return time.Now().UnixMilli() },
	tx:     dbTxRunner{},
	device: defaultEngineDevice.(*engineDeviceSvc),
}

// EngineProfile 取默认服务单例。
func EngineProfile() EngineProfileSvc { return defaultEngineProfile }

func (s *engineProfileSvc) List(ctx context.Context, _ *ListEngineProfilesRequest) (*ListEngineProfilesResponse, error) {
	rows, err := engine_profile_repo.EngineProfile().List(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	views := make([]*engine_profile_entity.Backend, 0, len(rows))
	providerKeys := map[string]struct{}{}
	for _, p := range rows {
		ids = append(ids, p.ID)
		views = append(views, engine_profile_entity.NewBackend(p, ""))
		if p.LLMProviderKey != "" {
			providerKeys[p.LLMProviderKey] = struct{}{}
		}
	}
	counts, err := agent_repo.Agent().CountByEngineProfiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	// 软删的供应商仍显示名字、Active=false，与后端列表同口径。
	providers := map[string]*llm_provider_entity.LLMProvider{}
	if len(providerKeys) > 0 {
		providers, err = llm_provider_repo.LLMProvider().ListByKeysAnyStatus(ctx, slices.Collect(maps.Keys(providerKeys)))
		if err != nil {
			return nil, err
		}
	}
	lookup := prefetchItemLookup(ctx, views, providers)
	items := make([]*EngineProfileItem, 0, len(rows))
	for i, p := range rows {
		item := toEngineProfileItem(p, s.device.buildItem(views[i], providers[p.LLMProviderKey], lookup))
		item.AgentCount = counts[p.ID]
		items = append(items, item)
	}
	return &ListEngineProfilesResponse{Items: items}, nil
}

func (s *engineProfileSvc) Get(ctx context.Context, req *GetEngineProfileRequest) (*GetEngineProfileResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	p, err := engine_profile_repo.EngineProfile().FindAnyStatus(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileNotFound)
	}
	return &GetEngineProfileResponse{Item: s.item(ctx, p)}, nil
}

func (s *engineProfileSvc) Create(ctx context.Context, req *CreateEngineProfileRequest) (*CreateEngineProfileResponse, error) {
	return s.create(ctx, req, "", false)
}

func (s *engineProfileSvc) CreateOpenClaw(ctx context.Context, req *CreateEngineProfileRequest, token string) (*CreateEngineProfileResponse, error) {
	return s.create(ctx, req, token, true)
}

func (s *engineProfileSvc) create(ctx context.Context, req *CreateEngineProfileRequest, token string, requireOpenClaw bool) (*CreateEngineProfileResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	routes, err := marshalRouteTargets(req.ModelRoutes)
	if err != nil {
		return nil, i18n.NewError(ctx, code.EngineProfileUnknownAlias)
	}
	now := s.now()
	p := &engine_profile_entity.EngineProfile{
		Type:       strings.TrimSpace(req.Type),
		Name:       strings.TrimSpace(req.Name),
		Status:     consts.ACTIVE,
		Createtime: now,
		Updatetime: now,
	}
	applyEngineSettings(p, engineSettings{
		LLMProviderKey: req.LLMProviderKey, LLMModelKey: req.LLMModelKey, ModelRoutes: routes,
		Sandbox: req.Sandbox, Approval: req.Approval, EnvJSON: req.EnvJSON, ReasoningEffort: req.ReasoningEffort,
		DefaultPermissionMode: req.DefaultPermissionMode, DefaultModel: req.DefaultModel,
		OpenClawGatewayURL: req.OpenClawGatewayURL, OpenClawAgentID: req.OpenClawAgentID,
		OpenClawDefaultModel: req.OpenClawDefaultModel, OpenClawSessionMode: req.OpenClawSessionMode,
		HermesURL: req.HermesURL, HermesAuthProvider: req.HermesAuthProvider, HermesUserID: req.HermesUserID,
		ACPCommand: req.ACPCommand, ACPArgs: req.ACPArgs,
	})
	if requireOpenClaw && p.Type != string(engine_profile_entity.TypeOpenClaw) {
		return nil, i18n.NewError(ctx, code.EngineProfileInvalidType)
	}
	// 新建时默认名称为运行时名；同名允许存在（不查重）。
	if p.Name == "" {
		p.Name = engine_profile_entity.DefaultEngineProfileName(p.Type)
	}
	if err := s.validate(ctx, p); err != nil {
		return nil, err
	}
	// 账号默认永远有一份：第一份配置就是它。
	def, err := engine_profile_repo.EngineProfile().FindAccountDefault(ctx)
	if err != nil {
		return nil, err
	}
	p.IsAccountDefault = def == nil
	if err := engine_profile_repo.EngineProfile().Create(ctx, p); err != nil {
		return nil, err
	}
	if token != "" {
		// 配置与凭据一起成立：「配置在、凭据不在」只会在下一次对话时才暴露。
		if err := s.saveOpenClawToken(p, token, false); err != nil {
			return nil, errors.Join(err, engine_profile_repo.EngineProfile().Delete(ctx, p.ID))
		}
	}
	sync_svc.Notify(ctx, sync_svc.LocalChange{
		Kind: syncwire.KindEngineProfile, LocalID: p.ID, Op: sync_svc.OpCreate, Meta: p.SyncMeta,
		Provisional: req.AutoAdded,
	})
	sync_svc.NotifyConfigChanged(syncwire.KindEngineProfile)
	return &CreateEngineProfileResponse{Item: s.item(ctx, p)}, nil
}

func (s *engineProfileSvc) Update(ctx context.Context, req *UpdateEngineProfileRequest) (*UpdateEngineProfileResponse, error) {
	return s.update(ctx, req, "", false, false)
}

func (s *engineProfileSvc) UpdateOpenClaw(ctx context.Context, req *UpdateEngineProfileRequest, token string, clearToken bool) (*UpdateEngineProfileResponse, error) {
	return s.update(ctx, req, token, clearToken, true)
}

func (s *engineProfileSvc) update(ctx context.Context, req *UpdateEngineProfileRequest, token string, clearToken, requireOpenClaw bool) (*UpdateEngineProfileResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	p, err := engine_profile_repo.EngineProfile().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileNotFound)
	}
	if requireOpenClaw && p.Type != string(engine_profile_entity.TypeOpenClaw) {
		return nil, i18n.NewError(ctx, code.EngineProfileInvalidType)
	}
	before := *p
	routes, err := marshalRouteTargets(req.ModelRoutes)
	if err != nil {
		return nil, i18n.NewError(ctx, code.EngineProfileUnknownAlias)
	}
	p.Name = strings.TrimSpace(req.Name)
	applyEngineSettings(p, engineSettings{
		LLMProviderKey: req.LLMProviderKey, LLMModelKey: req.LLMModelKey, ModelRoutes: routes,
		Sandbox: req.Sandbox, Approval: req.Approval, EnvJSON: req.EnvJSON, ReasoningEffort: req.ReasoningEffort,
		DefaultPermissionMode: req.DefaultPermissionMode, DefaultModel: req.DefaultModel,
		OpenClawGatewayURL: req.OpenClawGatewayURL, OpenClawAgentID: req.OpenClawAgentID,
		OpenClawDefaultModel: req.OpenClawDefaultModel, OpenClawSessionMode: req.OpenClawSessionMode,
		HermesURL: req.HermesURL, HermesAuthProvider: req.HermesAuthProvider, HermesUserID: req.HermesUserID,
		ACPCommand: req.ACPCommand, ACPArgs: req.ACPArgs,
	})
	p.Updatetime = s.now()
	if err := s.validate(ctx, p); err != nil {
		return nil, err
	}
	if err := engine_profile_repo.EngineProfile().Update(ctx, p); err != nil {
		return nil, err
	}
	if token != "" || clearToken {
		if err := s.saveOpenClawToken(p, token, clearToken); err != nil {
			return nil, errors.Join(err, engine_profile_repo.EngineProfile().Update(ctx, &before))
		}
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindEngineProfile, p.ID, p.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindEngineProfile)
	return &UpdateEngineProfileResponse{Item: s.item(ctx, p)}, nil
}

func (s *engineProfileSvc) TestOpenClaw(ctx context.Context, engineProfileID int64, req *TestEngineProfileRequest, token string) (*TestEngineProfileResponse, error) {
	if req == nil || engineProfileID < 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	var saved *engine_profile_entity.Backend
	if engineProfileID > 0 {
		p, err := engine_profile_repo.EngineProfile().FindAnyStatus(ctx, engineProfileID)
		if err != nil {
			return nil, err
		}
		if p == nil {
			return nil, i18n.NewError(ctx, code.EngineProfileNotFound)
		}
		// 配置的执行视图带着它自己的 sync_id，token 槽位就从这里来；没有设备即本机。
		saved = engine_profile_entity.NewBackend(p, "")
		saved.ID = p.ID
	}
	// 编辑框里的草稿叠在保存的设置上（没保存过时整份来自草稿）。
	backend, err := applyTestDraft(saved, req)
	if err != nil {
		return nil, err
	}
	return s.device.testResolved(ctx, req, backend, token, true)
}

// saveOpenClawToken 把 token 意图落到本机 keychain 里这份配置的槽位（按 sync_id）。
// OpenClaw 只在桌面端跑、配置不属于某台设备：token 只属于录入它的这台桌面端，从不进
// 配置行与同步载荷。
func (s *engineProfileSvc) saveOpenClawToken(p *engine_profile_entity.EngineProfile, token string, clearToken bool) error {
	return s.device.writeLocalOpenClawToken(backendcred.OpenClawTokenAccount(p.SyncID), token, clearToken)
}

func (s *engineProfileSvc) ListReferences(ctx context.Context, req *ListEngineProfileReferencesRequest) (*EngineProfileReferences, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	return s.references(ctx, req.ID)
}

func (s *engineProfileSvc) Delete(ctx context.Context, req *DeleteEngineProfileRequest) (*DeleteEngineProfileResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	p, err := engine_profile_repo.EngineProfile().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileNotFound)
	}
	if p.IsAccountDefault {
		return nil, i18n.NewError(ctx, code.EngineProfileAccountDefaultUndeletable)
	}
	agents, depts, err := s.referencingRows(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	refs := toEngineProfileReferences(agents, depts)
	// 引用与配置同生共死：只删了配置、引用还指着它，成员就会停在一份选不中的配置上。
	// 钉在它上面的会话不动——它们按这份配置最后的设置继续（FindAnyStatus 读得到）。
	err = s.tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := agent_repo.Agent().ClearEngineProfile(ctx, p.ID); err != nil {
			return err
		}
		if err := department_repo.Department().ClearDefaultEngineProfile(ctx, p.ID); err != nil {
			return err
		}
		return engine_profile_repo.EngineProfile().Delete(ctx, p.ID)
	})
	if err != nil {
		return nil, err
	}
	if p.Type == string(engine_profile_entity.TypeOpenClaw) {
		// 尽力而为：残留的 token 不再被任何配置引用，清不掉也不挡删除。
		if err := s.saveOpenClawToken(p, "", true); err != nil {
			logger.Ctx(ctx).Warn("engine_profile_svc.engineProfileSvc.Delete: openclaw token clear failed",
				zap.Int64("id", p.ID), zap.Error(err))
		}
	}
	s.device.clearHermesLoginOnDelete(ctx, p)
	// 墓碑之外，回落了的成员与部门各自的引擎引用也变了，它们的新值要一起上行。
	sync_svc.NotifyDelete(ctx, syncwire.KindEngineProfile, p.ID, p.SyncMeta)
	for _, a := range agents {
		sync_svc.NotifyUpdate(ctx, syncwire.KindAgent, a.ID, a.SyncMeta)
	}
	for _, d := range depts {
		sync_svc.NotifyUpdate(ctx, syncwire.KindDepartment, d.ID, d.SyncMeta)
	}
	// 一次删除只刷一次界面；回落了的成员与部门只在真的变了时才带上。
	kinds := []string{syncwire.KindEngineProfile}
	if len(agents) > 0 {
		kinds = append(kinds, syncwire.KindAgent)
	}
	if len(depts) > 0 {
		kinds = append(kinds, syncwire.KindDepartment)
	}
	sync_svc.NotifyConfigChanged(kinds...)
	return &DeleteEngineProfileResponse{References: *refs}, nil
}

func (s *engineProfileSvc) SetAccountDefault(ctx context.Context, req *SetAccountDefaultEngineProfileRequest) (*SetAccountDefaultEngineProfileResponse, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	p, err := engine_profile_repo.EngineProfile().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileNotFound)
	}
	// 标记从上一份默认挪到这一份：两行的 is_account_default 都变了，都要上行。
	previous, err := engine_profile_repo.EngineProfile().FindAccountDefault(ctx)
	if err != nil {
		return nil, err
	}
	if err := engine_profile_repo.EngineProfile().SetAccountDefault(ctx, p.ID); err != nil {
		return nil, err
	}
	p.IsAccountDefault = true
	sync_svc.NotifyUpdate(ctx, syncwire.KindEngineProfile, p.ID, p.SyncMeta)
	if previous != nil && previous.ID != p.ID {
		sync_svc.NotifyUpdate(ctx, syncwire.KindEngineProfile, previous.ID, previous.SyncMeta)
	}
	// 两次上行、一条通知：界面按次重拉，不按行数刷两遍。
	sync_svc.NotifyConfigChanged(syncwire.KindEngineProfile)
	return &SetAccountDefaultEngineProfileResponse{Item: s.item(ctx, p)}, nil
}

func (s *engineProfileSvc) references(ctx context.Context, id int64) (*EngineProfileReferences, error) {
	agents, depts, err := s.referencingRows(ctx, id)
	if err != nil {
		return nil, err
	}
	return toEngineProfileReferences(agents, depts), nil
}

func (s *engineProfileSvc) referencingRows(ctx context.Context, id int64) ([]*agent_entity.Agent, []*department_entity.Department, error) {
	agents, err := agent_repo.Agent().ListByEngineProfile(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	depts, err := department_repo.Department().ListByDefaultEngineProfile(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return agents, depts, nil
}

func toEngineProfileReferences(agents []*agent_entity.Agent, depts []*department_entity.Department) *EngineProfileReferences {
	out := &EngineProfileReferences{Agents: []EngineProfileRef{}, Departments: []EngineProfileRef{}}
	for _, a := range agents {
		out.Agents = append(out.Agents, EngineProfileRef{ID: a.ID, Name: a.Name})
	}
	for _, d := range depts {
		out.Departments = append(out.Departments, EngineProfileRef{ID: d.ID, Name: d.Name})
	}
	return out
}

// validate 走与后端同一套保存规则：地址规范化、实体校验、供应商 / 固定模型 / 分级路由。
// 规范化写回配置本身，校验在执行视图上做（规则只有 Backend 那一份）。
func (s *engineProfileSvc) validate(ctx context.Context, p *engine_profile_entity.EngineProfile) error {
	// 规范化直接改配置本身（它只动设置），再用配置的视图做供应商 / 路由校验。
	if err := normalizeTypeSettings(ctx, p); err != nil {
		return err
	}
	if err := p.Check(ctx); err != nil {
		return err
	}
	view := engine_profile_entity.NewBackend(p, "")
	if _, err := s.device.resolveProviderForSave(ctx, view); err != nil {
		return err
	}
	return s.device.validateRouteProviders(ctx, view)
}

func (s *engineProfileSvc) item(ctx context.Context, p *engine_profile_entity.EngineProfile) *EngineProfileItem {
	view := engine_profile_entity.NewBackend(p, "")
	var provider *llm_provider_entity.LLMProvider
	if p.LLMProviderKey != "" {
		// 展示口径尽力而为：查不到只让供应商摘要留空。
		provider, _ = llm_provider_repo.LLMProvider().FindByKey(ctx, p.LLMProviderKey)
	}
	return toEngineProfileItem(p, s.device.toItem(ctx, view, provider))
}

// engineSettings 是新建与更新共用的那组可编辑设置（类型与名称之外的全部）。
type engineSettings struct {
	LLMProviderKey, LLMModelKey, ModelRoutes    string
	Sandbox, Approval, EnvJSON, ReasoningEffort string
	DefaultPermissionMode, DefaultModel         string
	OpenClawGatewayURL, OpenClawAgentID         string
	OpenClawDefaultModel, OpenClawSessionMode   string
	HermesURL, HermesAuthProvider, HermesUserID string
	ACPCommand                                  string
	ACPArgs                                     []string
}

func applyEngineSettings(p *engine_profile_entity.EngineProfile, in engineSettings) {
	p.LLMProviderKey = strings.TrimSpace(in.LLMProviderKey)
	p.LLMModelKey = strings.TrimSpace(in.LLMModelKey)
	p.ModelRoutes = in.ModelRoutes
	p.Sandbox = strings.TrimSpace(in.Sandbox)
	p.Approval = strings.TrimSpace(in.Approval)
	p.EnvJSON = strings.TrimSpace(in.EnvJSON)
	p.ReasoningEffort = strings.TrimSpace(in.ReasoningEffort)
	p.DefaultPermissionMode = strings.TrimSpace(in.DefaultPermissionMode)
	p.DefaultModel = strings.TrimSpace(in.DefaultModel)
	p.OpenClawGatewayURL = strings.TrimSpace(in.OpenClawGatewayURL)
	p.OpenClawAgentID = strings.TrimSpace(in.OpenClawAgentID)
	p.OpenClawDefaultModel = strings.TrimSpace(in.OpenClawDefaultModel)
	p.OpenClawSessionMode = strings.TrimSpace(in.OpenClawSessionMode)
	p.HermesURL = strings.TrimSpace(in.HermesURL)
	p.HermesAuthProvider = strings.TrimSpace(in.HermesAuthProvider)
	p.HermesUserID = strings.TrimSpace(in.HermesUserID)
	p.ACPCommand = strings.TrimSpace(in.ACPCommand)
	p.ACPArgs = append([]string(nil), in.ACPArgs...)
}

// toEngineProfileItem 把后端展示投影（供应商摘要、模型名、token 状态都已解析好）收成
// 引擎配置的 DTO，补上配置自己的几格。
func toEngineProfileItem(p *engine_profile_entity.EngineProfile, b *engineSettingsItem) *EngineProfileItem {
	return &EngineProfileItem{
		ID:                    p.ID,
		SyncID:                p.SyncID,
		Type:                  b.Type,
		Name:                  b.Name,
		LLMProviderKey:        b.LLMProviderKey,
		LLMProviderName:       b.LLMProviderName,
		LLMProviderType:       b.LLMProviderType,
		LLMProviderModel:      b.LLMProviderModel,
		LLMProviderActive:     b.LLMProviderActive,
		LLMModelKey:           b.LLMModelKey,
		ModelRoutes:           b.ModelRoutes,
		Sandbox:               b.Sandbox,
		Approval:              b.Approval,
		EnvJSON:               b.EnvJSON,
		ReasoningEffort:       b.ReasoningEffort,
		DefaultPermissionMode: b.DefaultPermissionMode,
		DefaultModel:          b.DefaultModel,
		OpenClawGatewayURL:    b.OpenClawGatewayURL,
		OpenClawAgentID:       b.OpenClawAgentID,
		OpenClawDefaultModel:  b.OpenClawDefaultModel,
		OpenClawSessionMode:   b.OpenClawSessionMode,
		HermesURL:             b.HermesURL,
		HermesAuthProvider:    b.HermesAuthProvider,
		HermesUserID:          b.HermesUserID,
		ACPCommand:            b.ACPCommand,
		ACPArgs:               b.ACPArgs,
		HasToken:              b.HasToken,
		IsAccountDefault:      p.IsAccountDefault,
		Active:                p.IsActive(),
		Createtime:            p.Createtime,
		Updatetime:            p.Updatetime,
	}
}
