package ctl_svc

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
)

// 资源读写（`POST /ctl/v1/resources`，契约见 pkg/wire 的 Ctl* 消息）：执行者只接受按
// id 的操作；名字 / 路径解析、输出格式都在 agrctl 里。读经下面四个网关落到现有服务层。

// OrgResources 读 Agent 与部门（department_svc 的组织视图）。
type OrgResources interface {
	ListAgents(ctx context.Context) ([]*agentrewire.CtlAgent, error)
	ListDepartments(ctx context.Context) ([]*agentrewire.CtlDepartment, error)
}

// ProjectResources 读项目（含直接成员与各设备路径）。
type ProjectResources interface {
	ListProjects(ctx context.Context) ([]*agentrewire.CtlProject, error)
}

// ProviderResources 读 LLM 提供方与其下的模型（含被后端引用的次数）。
type ProviderResources interface {
	ListProviders(ctx context.Context) ([]*agentrewire.CtlProvider, error)
	ListModels(ctx context.Context) ([]*agentrewire.CtlModel, error)
}

// EngineResources 读引擎配置。
type EngineResources interface {
	ListEngines(ctx context.Context) ([]*agentrewire.CtlEngine, error)
}

// AutomationResources 读自动化定义。列表是扫一眼的视图（不带脚本正文、提示词与环境变量的
// 值）；get 是完整定义（密钥已脱敏，带最近若干条运行记录）。
type AutomationResources interface {
	ListAutomations(ctx context.Context) ([]*agentrewire.CtlAutomation, error)
	// GetAutomation 按 id 取完整定义；不存在时交回 (nil, nil)，由执行者写成 404。
	GetAutomation(ctx context.Context, id int64) (*agentrewire.CtlAutomation, error)
}

// DeviceCatalog 是两张设备清单：会话设备是参与派发的全部设备（本机、账号里的桌面端，以及
// 被派发到的 agentred），执行设备是账号里的桌面端（自动化在哪台机器上跑）。同一份清单既是
// 「名字 / local → 指纹」的解析依据，也是「指纹 → 显示名」的依据，写与读共用。
type DeviceCatalog interface {
	SessionDevices(ctx context.Context) ([]ctldoc.DeviceRef, error)
	ExecutionDevices(ctx context.Context) ([]ctldoc.DeviceRef, error)
}

// Write 是执行者合并好的一次按 id 写入，交给该类资源的 KindWriter 经服务层落库。
type Write struct {
	// Cur 是 update / delete 目标的当前文档（与 get 同形：密钥已脱敏）；create 时为 nil。
	Cur *agentrewire.CtlResource
	// Next 是 create / update 写入后的完整文档：Cur 叠加本次字段。密钥字段只有本次写入时
	// 才非空（明文），否则为空——网关据此沿用原值。delete 时为 nil。
	Next *agentrewire.CtlResource
	// Fields 是本次写入的字段（文档字段的 JSON 名）；create 时没列出的字段取服务层默认值。
	Fields map[string]bool
	// Cascade / Force 是 delete 的选项（部门级联；提供方 / 模型仍被引用时也删）。
	Cascade, Force bool
}

// KindWriter 按 id 写入一类资源，只经现有服务层（不绕过校验与同步通知）；服务层的错误
// 原样返回。
type KindWriter interface {
	Create(ctx context.Context, w Write) (int64, error)
	Update(ctx context.Context, w Write) error
	Delete(ctx context.Context, w Write) error
}

// CascadeCounter 统计级联删除一个部门会连带删除的子部门与 Agent 数（给审批卡）。
type CascadeCounter interface {
	CascadeImpact(ctx context.Context, departmentID int64) (departments, agents int, err error)
}

// Resources 是资源接口依赖的全部网关；读网关任一为 nil 视为未就绪（503）。
type Resources struct {
	Org       OrgResources
	Projects  ProjectResources
	Providers ProviderResources
	Engines   EngineResources
	// Automations 读自动化；缺席时自动化请求 503。
	Automations AutomationResources
	// Runs 立即运行 / 试运行自动化；缺席时 automation-run 请求 503。
	Runs AutomationRuns
	// Devices 是设备清单；缺席时自动化的设备字段只认指纹，卡上也写指纹。
	Devices DeviceCatalog
	// Writers 按资源类型写入；某类缺席时该类的写请求 503。
	Writers map[agentrewire.CtlKind]KindWriter
	Cascade CascadeCounter
	// Memory 是会话里 agent 的记忆读写；缺席时记忆请求 503。
	Memory MemoryService
	// Probes 是供应商测试 / 模型发现；缺席时这两个端点 503（不影响 ready）。
	Probes ProviderProbes
	// CLIModels 是 get agent 解析「跟随 CLI 默认」实际型号用的本机 CLI 目录；缺席时只写原因。
	CLIModels CLIModelCatalog
	// Reviews / Attachments 是审阅与附件读写网关；缺席时对应请求 503（不影响 ready）。
	Reviews     ReviewService
	Attachments AttachmentService
	// Apps 是本机程序应用管理器；缺席时 app 资源请求 503（不影响 ready）。
	Apps AppGateway
}

func (r Resources) ready() bool {
	return r.Org != nil && r.Projects != nil && r.Providers != nil && r.Engines != nil
}

// kindNames 是错误消息里的资源名，与 agrctl 的资源名一致（与 agentred 的审批卡同一份）。
var kindNames = blocks.CtlKindNames

// errUnknownKind 是请求里的资源类型不认识（含未指定）。
type errUnknownKind agentrewire.CtlKind

func (e errUnknownKind) Error() string {
	return fmt.Sprintf("unknown resource kind %s", agentrewire.CtlKind(e))
}

func (h *ctlHandler) serveResources(w http.ResponseWriter, r *http.Request, cred credential) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "resources requires POST")
		return
	}
	if !h.resources.ready() {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read request body failed")
		return
	}
	var req agentrewire.CtlRequest
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if bindReq := req.GetBind(); bindReq != nil {
		h.serveBind(w, r, cred, bindReq)
		return
	}
	if requestKind(&req) == agentrewire.CtlKind_CTL_KIND_MEMORY {
		if cred.ext {
			writeExtErr(w, extidentity.ErrNotAllowed)
			return
		}
		h.serveMemory(w, r, cred, &req)
		return
	}
	if requestKind(&req) == agentrewire.CtlKind_CTL_KIND_APP {
		h.serveApp(w, r, cred, &req)
		return
	}
	switch op := req.GetOp().(type) {
	case *agentrewire.CtlRequest_List:
		if cred.ext {
			resource := ""
			if op.List.GetKind() == agentrewire.CtlKind_CTL_KIND_AGENT {
				resource = extidentity.ResourceAgents
			}
			if h.ext == nil || h.ext.gate == nil {
				writeExtErr(w, extidentity.ErrNotAllowed)
				return
			}
			if err := h.ext.gate.AllowResourceList(cred.subject, resource); err != nil {
				writeExtErr(w, err)
				return
			}
		}
		if op.List.GetKind() == agentrewire.CtlKind_CTL_KIND_REVIEW {
			h.serveListReviews(w, r, cred, op.List)
			return
		}
		items, err := h.listResources(r.Context(), op.List.GetKind())
		if err != nil {
			h.writeResourceErr(w, r, err)
			return
		}
		if cred.ext && op.List.GetKind() == agentrewire.CtlKind_CTL_KIND_AGENT {
			allowed := h.allowedAgentSyncIDs(cred.subject)
			filtered := make([]*agentrewire.CtlResource, 0, len(items))
			for _, it := range items {
				if allowed[it.GetAgent().GetSyncId()] {
					filtered = append(filtered, it)
				}
			}
			items = filtered
		}
		writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_List{List: &agentrewire.CtlListResponse{Items: items}}})
	case *agentrewire.CtlRequest_Get:
		if cred.ext {
			writeExtErr(w, extidentity.ErrNotAllowed)
			return
		}
		if op.Get.GetKind() == agentrewire.CtlKind_CTL_KIND_REVIEW {
			h.serveGetReview(w, r, cred, op.Get)
			return
		}
		res, err := h.getResource(r.Context(), op.Get.GetKind(), op.Get.GetId())
		if err != nil {
			h.writeResourceErr(w, r, err)
			return
		}
		if a := res.GetAgent(); a != nil {
			h.resolveCLIDefault(r.Context(), a)
		}
		writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_Get{Get: &agentrewire.CtlGetResponse{Resource: res}}})
	case *agentrewire.CtlRequest_Write:
		if cred.ext {
			writeExtErr(w, extidentity.ErrNotAllowed)
			return
		}
		h.serveWrite(w, r, cred, op.Write)
	case *agentrewire.CtlRequest_ReviewAction:
		if cred.ext {
			writeExtErr(w, extidentity.ErrNotAllowed)
			return
		}
		h.serveReviewAction(w, r, cred, op.ReviewAction)
	case *agentrewire.CtlRequest_AttachmentPut:
		if cred.ext {
			writeExtErr(w, extidentity.ErrNotAllowed)
			return
		}
		h.serveAttachmentPut(w, r, op.AttachmentPut)
	case *agentrewire.CtlRequest_AttachmentGet:
		if cred.ext {
			writeExtErr(w, extidentity.ErrNotAllowed)
			return
		}
		h.serveAttachmentGet(w, r, op.AttachmentGet)
	default:
		writeErr(w, http.StatusBadRequest, "empty request: one of list, get, write, bind, review_action, attachment_put, attachment_get is required")
	}
}

// errNotFound 是按 id 取不到资源。
type errNotFound struct {
	kind agentrewire.CtlKind
	id   int64
}

func (e errNotFound) Error() string {
	return fmt.Sprintf("%s id %d not found", kindNames[e.kind], e.id)
}

func (h *ctlHandler) writeResourceErr(w http.ResponseWriter, r *http.Request, err error) {
	switch err.(type) {
	case errUnknownKind:
		writeErr(w, http.StatusBadRequest, err.Error())
	case errNotFound:
		writeErr(w, http.StatusNotFound, err.Error())
	case errBadRequest:
		writeErr(w, http.StatusBadRequest, err.Error())
	case errNotReady:
		writeErr(w, http.StatusServiceUnavailable, err.Error())
	case errInvalidDevice:
		// 设备名对不上 / 对上多台：调用方给的值不对，消息里已经列着可选的设备。
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
	case errDeviceInventoryUnavailable:
		// 账号服务不可达、执行设备清单读不到：不是调用方的写法错了，此刻就是解析不了一台别的
		// 设备（本机、当前那台的指纹、不点名都不需要清单）。
		writeErr(w, http.StatusServiceUnavailable, err.Error())
	default:
		// 服务层的拒绝原样透出（spec「Command surface」）。
		logger.Ctx(r.Context()).Warn("ctl_svc.serveResources: request failed", zap.Error(err))
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}

// listResources 取某类资源的全部条目，并在出口统一去掉密钥明文。
func (h *ctlHandler) listResources(ctx context.Context, kind agentrewire.CtlKind) ([]*agentrewire.CtlResource, error) {
	var out []*agentrewire.CtlResource
	switch kind {
	case agentrewire.CtlKind_CTL_KIND_AGENT:
		items, err := h.resources.Org.ListAgents(ctx)
		for _, it := range items {
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Agent{Agent: it}})
		}
		return out, err
	case agentrewire.CtlKind_CTL_KIND_DEPARTMENT:
		items, err := h.resources.Org.ListDepartments(ctx)
		for _, it := range items {
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Department{Department: it}})
		}
		return out, err
	case agentrewire.CtlKind_CTL_KIND_PROJECT:
		items, err := h.resources.Projects.ListProjects(ctx)
		for _, it := range items {
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Project{Project: it}})
		}
		return out, err
	case agentrewire.CtlKind_CTL_KIND_PROVIDER:
		items, err := h.resources.Providers.ListProviders(ctx)
		for _, it := range items {
			it.ApiKey = "" // 只写字段：响应里永不带 key，连掩码也不给；是否已设置看 api_key_set。
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Provider{Provider: it}})
		}
		return out, err
	case agentrewire.CtlKind_CTL_KIND_MODEL:
		items, err := h.resources.Providers.ListModels(ctx)
		for _, it := range items {
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Model{Model: it}})
		}
		return out, err
	case agentrewire.CtlKind_CTL_KIND_ENGINE:
		items, err := h.resources.Engines.ListEngines(ctx)
		for _, it := range items {
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: it}})
		}
		return out, err
	case agentrewire.CtlKind_CTL_KIND_AUTOMATION:
		if h.resources.Automations == nil {
			return nil, errNotReady("control service not ready")
		}
		items, err := h.resources.Automations.ListAutomations(ctx)
		for _, it := range items {
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: automationListDoc(it)}})
		}
		return out, err
	default:
		// 不认识的资源类型。
		return nil, errUnknownKind(kind)
	}
}

// automationListDoc 是列表里的一条自动化：脚本正文、提示词、环境变量与运行记录都去掉
// （列表是扫一眼的视图）。在出口再裁一次，网关忘了裁也不会把定义整份泄出去。
func automationListDoc(a *agentrewire.CtlAutomation) *agentrewire.CtlAutomation {
	if a == nil {
		return nil
	}
	out := proto.Clone(a).(*agentrewire.CtlAutomation)
	out.Script, out.Prompt, out.Env, out.RecentRuns = "", "", nil, nil
	return out
}

// getResource 按 id 取一条。列表本身已带齐关联信息，详情就是其中那一条；自动化的详情比列表
// 多（脚本、提示词、环境变量与最近运行记录），单独取。
func (h *ctlHandler) getResource(ctx context.Context, kind agentrewire.CtlKind, id int64) (*agentrewire.CtlResource, error) {
	if kind == agentrewire.CtlKind_CTL_KIND_AUTOMATION {
		if h.resources.Automations == nil {
			return nil, errNotReady("control service not ready")
		}
		doc, err := h.resources.Automations.GetAutomation(ctx, id)
		if err != nil {
			return nil, err
		}
		if doc == nil {
			return nil, errNotFound{kind: kind, id: id}
		}
		return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: doc}}, nil
	}
	items, err := h.listResources(ctx, kind)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		if resourceID(it) == id {
			return it, nil
		}
	}
	return nil, errNotFound{kind: kind, id: id}
}

func resourceID(r *agentrewire.CtlResource) int64 {
	switch d := r.GetDoc().(type) {
	case *agentrewire.CtlResource_Agent:
		return d.Agent.GetId()
	case *agentrewire.CtlResource_Department:
		return d.Department.GetId()
	case *agentrewire.CtlResource_Project:
		return d.Project.GetId()
	case *agentrewire.CtlResource_Provider:
		return d.Provider.GetId()
	case *agentrewire.CtlResource_Model:
		return d.Model.GetId()
	case *agentrewire.CtlResource_Engine:
		return d.Engine.GetId()
	case *agentrewire.CtlResource_Automation:
		return d.Automation.GetId()
	}
	return 0
}

// writeCtl 以 protojson 写成功响应。
func writeCtl(w http.ResponseWriter, resp *agentrewire.CtlResponse) {
	body, err := protojson.Marshal(resp)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "encode response failed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}
