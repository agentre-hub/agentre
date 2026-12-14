package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/ctlaccount"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

const ctlRoutePrefix = "/ctl/v1/"

// CtlExtVerifier 校验 agx_… 专用身份令牌（*extidentity.Issuer 直接满足）。
type CtlExtVerifier interface {
	Verify(token string) (extidentity.Subject, bool)
}

// CtlExtHost 是 agentred 为专用身份提供的宿主端口：展示名、应用首次授权等待、
// 会话归属登记、插件绑定码兑换以及插件触发轮次标记（用于 owned/startedBy 事件）。
type CtlExtHost interface {
	SubjectName(ctx context.Context, sub extidentity.Subject) string
	RequestAppAccess(ctx context.Context, appID string) error
	RecordSessionOwner(ctx context.Context, conversationID string, sub extidentity.Subject, person string) error
	RedeemBind(ctx context.Context, pluginSyncID, code, externalID, name string) error
	NotePluginTurn(conversationID, pluginSyncID, externalID string) func()
}

// CtlExtIdentity 装配 agentred ctlproxy 所需的专用身份验签、策略与宿主端口。
type CtlExtIdentity struct {
	Verifier CtlExtVerifier
	Gate     *extidentity.CtlGate
	Grants   extidentity.Grants
	Sessions extidentity.Sessions
	Host     CtlExtHost
}

func writeCtlExtErr(w http.ResponseWriter, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		writeCtlErr(w, http.StatusRequestTimeout, "canceled")
		return
	}
	writeCtlErrCode(w, extidentity.HTTPStatus(err), extidentity.CodeOf(err), extidentity.ErrorMessage(err))
}

// serveExt 按与桌面端 ctl_svc/handler.go 一致的顺序执行专用身份策略校验，再以账号拥有会话路径执行。
func (p *ctlProxy) serveExt(w http.ResponseWriter, r *http.Request, sub extidentity.Subject) {
	if p.deps.Ext == nil || p.deps.Ext.Gate == nil {
		writeCtlExtErr(w, extidentity.ErrNotAllowed)
		return
	}
	route := strings.TrimPrefix(r.URL.Path, ctlRoutePrefix)
	if err := p.deps.Ext.Gate.AllowRoute(sub.Kind, route); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	if route == "tail" {
		if r.Method != http.MethodGet {
			writeCtlErr(w, http.StatusMethodNotAllowed, "tail requires GET")
			return
		}
		p.serveExtTail(w, r, sub)
		return
	}
	if r.Method != http.MethodPost {
		writeCtlErr(w, http.StatusMethodNotAllowed, "ctl requires POST")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, ctlMaxBody))
	if err != nil {
		writeCtlErr(w, http.StatusBadRequest, "read request body failed")
		return
	}
	switch route {
	case "resources":
		p.serveExtResources(w, r, sub, body)
	case "agents":
		p.serveExtAgents(w, r, sub)
	case "send":
		p.serveExtSend(w, r, sub, body)
	case "stop":
		p.serveExtStop(w, r, sub, body)
	case "conversations":
		p.serveExtConversations(w, r, sub, body)
	case "conversation":
		p.serveExtConversation(w, r, sub, body)
	case "messages":
		p.serveExtMessages(w, r, sub, body)
	case "wait":
		p.serveExtWait(w, r, sub, body)
	case "pending":
		p.serveExtPending(w, r, sub, body)
	case "answer":
		p.serveExtAnswer(w, r, sub, body)
	default:
		writeCtlErr(w, http.StatusNotFound, "unknown control endpoint")
	}
}

func (p *ctlProxy) extOrigin(ctx context.Context, sub extidentity.Subject, as string) *agentrewire.TurnOrigin {
	name := sub.ID
	if p.deps.Ext != nil && p.deps.Ext.Host != nil {
		if n := strings.TrimSpace(p.deps.Ext.Host.SubjectName(ctx, sub)); n != "" {
			name = n
		}
	}
	origin := &agentrewire.TurnOrigin{Kind: string(sub.Kind), Name: name}
	if sub.Kind == extidentity.KindPlugin {
		person := strings.TrimSpace(as)
		if p.deps.Ext != nil && p.deps.Ext.Gate != nil && p.deps.Ext.Gate.Policy() != nil {
			if bound, ok := p.deps.Ext.Gate.Policy().BoundPerson(sub.ID, as); ok && strings.TrimSpace(bound.Name) != "" {
				person = bound.Name
			}
		}
		origin.Person = person
	}
	return origin
}

func (p *ctlProxy) extAnsweredBy(ctx context.Context, sub extidentity.Subject, as string) string {
	if sub.Kind != extidentity.KindPlugin {
		return ""
	}
	pluginName := sub.ID
	if p.deps.Ext != nil && p.deps.Ext.Host != nil {
		if n := strings.TrimSpace(p.deps.Ext.Host.SubjectName(ctx, sub)); n != "" {
			pluginName = n
		}
	}
	personName := ""
	if p.deps.Ext != nil && p.deps.Ext.Gate != nil && p.deps.Ext.Gate.Policy() != nil {
		if bound, ok := p.deps.Ext.Gate.Policy().BoundPerson(sub.ID, as); ok {
			personName = bound.Name
		}
	}
	return extidentity.FormatAnsweredBy(pluginName, personName, as)
}

func (p *ctlProxy) extAllowedAgentSyncIDs(sub extidentity.Subject) map[string]bool {
	if p.deps.Ext == nil || p.deps.Ext.Grants == nil || sub.Kind != extidentity.KindApp {
		return nil
	}
	grant, ok := p.deps.Ext.Grants.App(sub.ID)
	if !ok || !grant.Enabled {
		return nil
	}
	out := make(map[string]bool, len(grant.AgentSyncIDs))
	for _, id := range grant.AgentSyncIDs {
		if id != "" {
			out[id] = true
		}
	}
	return out
}

func (p *ctlProxy) extCanSeeSession(sub extidentity.Subject, conversationID string, includeNotified bool) bool {
	if p.deps.Ext == nil || p.deps.Ext.Sessions == nil || conversationID == "" {
		return false
	}
	if owner, ok := p.deps.Ext.Sessions.Owner(conversationID); ok && owner == sub {
		return true
	}
	if includeNotified && sub.Kind == extidentity.KindPlugin {
		return p.deps.Ext.Sessions.Notified(sub.ID, conversationID)
	}
	return false
}

func (p *ctlProxy) ensureExtAppAccess(ctx context.Context, sub extidentity.Subject) error {
	if sub.Kind != extidentity.KindApp {
		return nil
	}
	if p.deps.Ext == nil || p.deps.Ext.Grants == nil {
		return extidentity.ErrNotGranted
	}
	if grant, ok := p.deps.Ext.Grants.App(sub.ID); ok && grant.Enabled {
		return nil
	}
	if p.deps.Ext.Host == nil {
		return extidentity.ErrNotGranted
	}
	return p.deps.Ext.Host.RequestAppAccess(ctx, sub.ID)
}

func (p *ctlProxy) fetchAccountAgents(ctx context.Context) ([]*agentrewire.CtlAgent, int, []byte, error) {
	reqBody, err := protojson.Marshal(&agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_List{List: &agentrewire.CtlListRequest{Kind: agentrewire.CtlKind_CTL_KIND_AGENT}},
	})
	if err != nil {
		return nil, http.StatusInternalServerError, nil, err
	}
	status, raw, err := p.postServer(ctx, serverResourcesPath, reqBody)
	if err != nil {
		return nil, 0, nil, err
	}
	if status != http.StatusOK {
		return nil, status, raw, nil
	}
	var resp agentrewire.CtlResponse
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, &resp); err != nil {
		return nil, http.StatusBadGateway, nil, err
	}
	items := resp.GetList().GetItems()
	out := make([]*agentrewire.CtlAgent, 0, len(items))
	for _, it := range items {
		if a := it.GetAgent(); a != nil {
			out = append(out, a)
		}
	}
	return out, http.StatusOK, nil, nil
}

func (p *ctlProxy) resolveExtAgent(ctx context.Context, ref string, id int64) (*agentrewire.CtlAgent, error) {
	agents, status, raw, err := p.fetchAccountAgents(ctx)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, errors.New(ctlErrMessage(raw))
	}
	if id > 0 {
		for _, a := range agents {
			if a.GetId() == id {
				return a, nil
			}
		}
		return nil, fmt.Errorf("agent %d not found", id)
	}
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return nil, errors.New("agent is required")
	}
	if parsedID, err := strconv.ParseInt(trimmed, 10, 64); err == nil && parsedID > 0 {
		for _, a := range agents {
			if a.GetId() == parsedID {
				return a, nil
			}
		}
	}
	for _, a := range agents {
		if a.GetSyncId() == trimmed {
			return a, nil
		}
	}
	var matched []*agentrewire.CtlAgent
	for _, a := range agents {
		if strings.EqualFold(strings.TrimSpace(a.GetName()), trimmed) {
			matched = append(matched, a)
		}
	}
	if len(matched) == 1 {
		return matched[0], nil
	}
	if len(matched) > 1 {
		return nil, fmt.Errorf("agent %q is ambiguous", trimmed)
	}
	return nil, fmt.Errorf("agent %q not found", trimmed)
}

func (p *ctlProxy) serveExtResources(w http.ResponseWriter, r *http.Request, sub extidentity.Subject, body []byte) {
	var req agentrewire.CtlRequest
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, &req); err != nil {
		writeCtlErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if bindReq := req.GetBind(); bindReq != nil {
		p.serveExtBind(w, r, sub, bindReq)
		return
	}
	list := req.GetList()
	if list == nil {
		writeCtlExtErr(w, extidentity.ErrNotAllowed)
		return
	}
	resource := ""
	if list.GetKind() == agentrewire.CtlKind_CTL_KIND_AGENT {
		resource = extidentity.ResourceAgents
	}
	if err := p.deps.Ext.Gate.AllowResourceList(sub, resource); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	agents, status, raw, err := p.fetchAccountAgents(r.Context())
	if err != nil {
		p.writeServerErr(w, r.Context(), ctlSession{}, err)
		return
	}
	if status != http.StatusOK {
		writeCtlRaw(w, status, raw)
		return
	}
	allowed := p.extAllowedAgentSyncIDs(sub)
	items := make([]*agentrewire.CtlResource, 0, len(agents))
	for _, a := range agents {
		if allowed[a.GetSyncId()] {
			items = append(items, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Agent{Agent: a}})
		}
	}
	outRaw, err := protojson.Marshal(&agentrewire.CtlResponse{
		Result: &agentrewire.CtlResponse_List{List: &agentrewire.CtlListResponse{Items: items}},
	})
	if err != nil {
		writeCtlErr(w, http.StatusInternalServerError, "encode response failed")
		return
	}
	writeCtlRaw(w, http.StatusOK, outRaw)
}

func (p *ctlProxy) serveExtBind(w http.ResponseWriter, r *http.Request, sub extidentity.Subject, req *agentrewire.CtlBindRequest) {
	if err := p.deps.Ext.Gate.AllowBind(sub); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	if p.deps.Ext.Host == nil {
		writeCtlErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	code := strings.TrimSpace(req.GetCode())
	extID := strings.TrimSpace(req.GetExternalId())
	name := strings.TrimSpace(req.GetName())
	if code == "" {
		writeCtlExtErr(w, extidentity.ErrCodeInvalid)
		return
	}
	if extID == "" {
		writeCtlExtErr(w, extidentity.ErrNotBound)
		return
	}
	if name == "" {
		name = extID
	}
	if err := p.deps.Ext.Host.RedeemBind(r.Context(), sub.ID, code, extID, name); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	raw, err := protojson.Marshal(&agentrewire.CtlResponse{
		Result: &agentrewire.CtlResponse_Bind{Bind: &agentrewire.CtlBindResponse{
			State:      string(extidentity.BindStateClaimed),
			ExternalId: extID,
			Name:       name,
		}},
	})
	if err != nil {
		writeCtlErr(w, http.StatusInternalServerError, "encode response failed")
		return
	}
	writeCtlRaw(w, http.StatusOK, raw)
}

func (p *ctlProxy) serveExtAgents(w http.ResponseWriter, r *http.Request, sub extidentity.Subject) {
	if err := p.deps.Ext.Gate.AllowResourceList(sub, extidentity.ResourceAgents); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	agents, status, raw, err := p.fetchAccountAgents(r.Context())
	if err != nil {
		p.writeServerErr(w, r.Context(), ctlSession{}, err)
		return
	}
	if status != http.StatusOK {
		writeCtlRaw(w, status, raw)
		return
	}
	allowed := p.extAllowedAgentSyncIDs(sub)
	type extAgentDTO struct {
		ID           int64  `json:"id"`
		Name         string `json:"name"`
		Description  string `json:"description,omitempty"`
		DepartmentID int64  `json:"departmentId,omitempty"`
	}
	out := make([]extAgentDTO, 0, len(agents))
	for _, a := range agents {
		if !allowed[a.GetSyncId()] {
			continue
		}
		out = append(out, extAgentDTO{
			ID:           a.GetId(),
			Name:         a.GetName(),
			Description:  a.GetDescription(),
			DepartmentID: a.GetDepartmentId(),
		})
	}
	writeCtlJSON(w, http.StatusOK, map[string]any{"agents": out})
}

func (p *ctlProxy) serveExtSend(w http.ResponseWriter, r *http.Request, sub extidentity.Subject, body []byte) {
	ctx := r.Context()
	var req ctlSendBody
	if err := json.Unmarshal(body, &req); err != nil {
		writeCtlErr(w, http.StatusBadRequest, "invalid json body")
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeCtlErr(w, http.StatusBadRequest, "text is required")
		return
	}
	if req.continuing() && (req.Agent != "" || req.AgentID > 0 || req.ProjectID > 0 || req.Isolated || req.Title != "" ||
		req.Device != "" || req.Engine != "") {
		writeCtlErr(w, http.StatusBadRequest, "a session (conversationId) cannot be combined with agent, project, isolated, title, device or engine")
		return
	}
	if req.Steer && len(req.Images) > 0 {
		writeCtlErr(w, http.StatusBadRequest, "--steer cannot carry images")
		return
	}
	if err := p.deps.Ext.Gate.CheckSendOptions(sub, extidentity.SendOptions{
		Isolated: req.Isolated, ProjectID: req.ProjectID, Engine: req.Engine,
		Model: req.Model, CLIModel: req.CLIModel, Effort: req.Effort,
	}); err != nil {
		writeCtlExtErr(w, err)
		return
	}

	if req.continuing() {
		convID := strings.TrimSpace(req.ConversationID)
		if err := p.deps.Ext.Gate.CheckContinue(sub, convID, req.As, req.PermissionMode); err != nil {
			writeCtlExtErr(w, err)
			return
		}
		acct, err := p.account()
		if err != nil {
			p.writeAccountErr(w, ctx, ctlSession{conversationID: convID}, err)
			return
		}
		defer acct.Close()
		undoTurn := func() {}
		if sub.Kind == extidentity.KindPlugin && p.deps.Ext.Host != nil {
			if u := p.deps.Ext.Host.NotePluginTurn(convID, sub.ID, strings.TrimSpace(req.As)); u != nil {
				undoTurn = u
			}
		}
		in := req.input()
		// 插件回复运行中的会话时按规格自动排队，不要求插件显式传 --steer。
		if sub.Kind == extidentity.KindPlugin && len(req.Images) == 0 {
			in.Steer = true
		}
		in.Origin = p.extOrigin(ctx, sub, req.As)
		reply, err := acct.Send(ctx, in)
		if err != nil {
			undoTurn()
			p.writeAccountErr(w, ctx, ctlSession{conversationID: convID}, err)
			return
		}
		if req.Wait {
			res, werr := acct.Wait(ctx, convID, millis(req.TimeoutMs))
			if werr != nil {
				p.writeAccountErr(w, ctx, ctlSession{conversationID: convID}, werr)
				return
			}
			res.Agent, res.Device, res.Steered = reply.Agent, reply.Device, reply.Steered
			writeCtlJSON(w, http.StatusOK, res)
			return
		}
		writeCtlJSON(w, http.StatusOK, reply)
		return
	}

	// 严格按 ctl_svc/handler.go 顺序校验：ValidateCreateInputs → ensureExtAppAccess → resolveAgent → CheckCreate → Reserve。
	if err := p.deps.Ext.Gate.ValidateCreateInputs(sub, req.As, req.PermissionMode, req.Device); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	if err := p.ensureExtAppAccess(ctx, sub); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	agent, err := p.resolveExtAgent(ctx, req.Agent, req.AgentID)
	if err != nil {
		if isCtlServerUnavailable(err) {
			p.writeServerErr(w, ctx, ctlSession{}, err)
			return
		}
		writeCtlErrCode(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if err := p.deps.Ext.Gate.CheckCreate(sub, agent.GetSyncId(), req.As, req.PermissionMode, req.Device); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	release, err := p.deps.Ext.Gate.Policy().Reserve(sub)
	if err != nil {
		writeCtlExtErr(w, err)
		return
	}
	defer release()

	acct, err := p.account()
	if err != nil {
		p.writeAccountErr(w, ctx, ctlSession{}, err)
		return
	}
	defer acct.Close()

	in := req.input()
	in.Wait = false
	in.Origin = p.extOrigin(ctx, sub, req.As)
	reply, err := acct.Send(ctx, in)
	if err != nil {
		p.writeAccountErr(w, ctx, ctlSession{}, err)
		return
	}
	if p.deps.Ext.Host != nil && reply.ConversationID != "" {
		person := ""
		if sub.Kind == extidentity.KindPlugin {
			person = strings.TrimSpace(req.As)
			p.deps.Ext.Host.NotePluginTurn(reply.ConversationID, sub.ID, person)
		}
		if rerr := p.deps.Ext.Host.RecordSessionOwner(ctx, reply.ConversationID, sub, person); rerr != nil {
			logger.Ctx(ctx).Warn("handlers.ctlProxy.serveExtSend: record session owner failed",
				zap.String("conversationId", reply.ConversationID), zap.Error(rerr))
		}
	}
	// 会话已创建并登记归属、开始计入 Sessions.Running，立即归还在途预留名额，避免 Wait 期间重复计数。
	release()
	if !req.Wait {
		writeCtlJSON(w, http.StatusOK, reply)
		return
	}
	res, err := acct.Wait(ctx, reply.ConversationID, millis(req.TimeoutMs))
	if err != nil {
		p.writeAccountErr(w, ctx, ctlSession{conversationID: reply.ConversationID}, err)
		return
	}
	res.Agent, res.Device, res.Steered = reply.Agent, reply.Device, reply.Steered
	writeCtlJSON(w, http.StatusOK, res)
}

func (p *ctlProxy) serveExtStop(w http.ResponseWriter, r *http.Request, sub extidentity.Subject, body []byte) {
	var req struct {
		ConversationID string `json:"conversationId"`
		As             string `json:"as,omitempty"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeCtlErr(w, http.StatusBadRequest, "invalid json body")
		return
	}
	convID := strings.TrimSpace(req.ConversationID)
	if err := p.deps.Ext.Gate.CheckSession(sub, convID, req.As, extidentity.OpStop); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	acct, err := p.account()
	if err != nil {
		p.writeAccountErr(w, r.Context(), ctlSession{conversationID: convID}, err)
		return
	}
	defer acct.Close()
	res, err := acct.Stop(r.Context(), convID)
	if err != nil {
		p.writeAccountErr(w, r.Context(), ctlSession{conversationID: convID}, err)
		return
	}
	writeCtlJSON(w, http.StatusOK, res)
}

func (p *ctlProxy) serveExtConversations(w http.ResponseWriter, r *http.Request, sub extidentity.Subject, body []byte) {
	if err := p.deps.Ext.Gate.AllowResourceList(sub, extidentity.ResourceConversations); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	var req struct {
		Agent     string `json:"agent,omitempty"`
		AgentID   int64  `json:"agentId,omitempty"`
		ProjectID int64  `json:"projectId,omitempty"`
		Device    string `json:"device,omitempty"`
		Status    string `json:"status,omitempty"`
		Limit     int    `json:"limit,omitempty"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeCtlErr(w, http.StatusBadRequest, "invalid json body")
		return
	}
	acct, err := p.account()
	if err != nil {
		p.writeAccountErr(w, r.Context(), ctlSession{}, err)
		return
	}
	defer acct.Close()
	limit := req.Limit
	if limit <= 0 {
		limit = ctlDefaultSessionLimit
	}
	// 先按归属过滤再截断 limit：不传 Limit 给 ListSessions，避免其他人的会话占满一页导致返回空列表。
	filter := ctlaccount.SessionFilter{
		Agent:  strings.TrimSpace(req.Agent),
		Device: strings.TrimSpace(req.Device),
		Status: strings.TrimSpace(req.Status),
	}
	if filter.Agent == "" && req.AgentID > 0 {
		filter.Agent = strconv.FormatInt(req.AgentID, 10)
	}
	if req.ProjectID > 0 {
		filter.Project = strconv.FormatInt(req.ProjectID, 10)
	}
	rows, err := acct.ListSessions(r.Context(), filter)
	if err != nil {
		p.writeAccountErr(w, r.Context(), ctlSession{}, err)
		return
	}
	out := make([]ctlaccount.SessionRow, 0, min(limit, len(rows)))
	for _, row := range rows {
		if !p.extCanSeeSession(sub, row.ID, false) {
			continue
		}
		out = append(out, row)
		if len(out) >= limit {
			break
		}
	}
	writeCtlJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

func (p *ctlProxy) serveExtConversation(w http.ResponseWriter, r *http.Request, sub extidentity.Subject, body []byte) {
	var req struct {
		ConversationID string `json:"conversationId"`
		As             string `json:"as,omitempty"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeCtlErr(w, http.StatusBadRequest, "invalid json body")
		return
	}
	convID := strings.TrimSpace(req.ConversationID)
	if err := p.deps.Ext.Gate.CheckSession(sub, convID, req.As, extidentity.OpRead); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	acct, err := p.account()
	if err != nil {
		p.writeAccountErr(w, r.Context(), ctlSession{conversationID: convID}, err)
		return
	}
	defer acct.Close()
	detail, err := acct.GetSession(r.Context(), convID)
	if err != nil {
		p.writeAccountErr(w, r.Context(), ctlSession{conversationID: convID}, err)
		return
	}
	writeCtlJSON(w, http.StatusOK, detail)
}

func (p *ctlProxy) serveExtMessages(w http.ResponseWriter, r *http.Request, sub extidentity.Subject, body []byte) {
	var req struct {
		ConversationID string `json:"conversationId"`
		Last           int    `json:"last,omitempty"`
		Before         string `json:"before,omitempty"`
		Full           bool   `json:"full,omitempty"`
		As             string `json:"as,omitempty"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeCtlErr(w, http.StatusBadRequest, "invalid json body")
		return
	}
	convID := strings.TrimSpace(req.ConversationID)
	if err := p.deps.Ext.Gate.CheckSession(sub, convID, req.As, extidentity.OpRead); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	var before int64
	if b := strings.TrimSpace(req.Before); b != "" {
		v, err := strconv.ParseInt(b, 10, 64)
		if err != nil || v <= 0 {
			writeCtlErr(w, http.StatusBadRequest, "invalid --before cursor "+strconv.Quote(b))
			return
		}
		before = v
	}
	acct, err := p.account()
	if err != nil {
		p.writeAccountErr(w, r.Context(), ctlSession{conversationID: convID}, err)
		return
	}
	defer acct.Close()
	page, err := acct.Messages(r.Context(), convID, req.Last, before, req.Full)
	if err != nil {
		p.writeAccountErr(w, r.Context(), ctlSession{conversationID: convID}, err)
		return
	}
	if page.Messages == nil {
		page.Messages = []ctlaccount.MessageRow{}
	}
	writeCtlJSON(w, http.StatusOK, page)
}

func (p *ctlProxy) serveExtWait(w http.ResponseWriter, r *http.Request, sub extidentity.Subject, body []byte) {
	var req struct {
		ConversationID string `json:"conversationId"`
		TimeoutMs      int64  `json:"timeoutMs,omitempty"`
		As             string `json:"as,omitempty"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeCtlErr(w, http.StatusBadRequest, "invalid json body")
		return
	}
	convID := strings.TrimSpace(req.ConversationID)
	if err := p.deps.Ext.Gate.CheckSession(sub, convID, req.As, extidentity.OpWait); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	acct, err := p.account()
	if err != nil {
		p.writeAccountErr(w, r.Context(), ctlSession{conversationID: convID}, err)
		return
	}
	defer acct.Close()
	res, err := acct.Wait(r.Context(), convID, millis(req.TimeoutMs))
	if err != nil {
		p.writeAccountErr(w, r.Context(), ctlSession{conversationID: convID}, err)
		return
	}
	writeCtlJSON(w, http.StatusOK, ctlWaitReply{
		ConversationID: convID, Status: res.Status, Text: res.Text, Error: res.Error, Pending: res.Pending,
	})
}

func (p *ctlProxy) serveExtTail(w http.ResponseWriter, r *http.Request, sub extidentity.Subject) {
	q := r.URL.Query()
	convID := strings.TrimSpace(q.Get("conversationId"))
	if err := p.deps.Ext.Gate.CheckSession(sub, convID, q.Get("as"), extidentity.OpRead); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	p.serveConsoleTail(w, r, ctlSession{conversationID: convID})
}

func (p *ctlProxy) serveExtPending(w http.ResponseWriter, r *http.Request, sub extidentity.Subject, body []byte) {
	var req struct {
		ConversationID string `json:"conversationId,omitempty"`
		As             string `json:"as,omitempty"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeCtlErr(w, http.StatusBadRequest, "invalid json body")
		return
	}
	ctx := r.Context()
	if convID := strings.TrimSpace(req.ConversationID); convID != "" {
		if err := p.deps.Ext.Gate.CheckSession(sub, convID, req.As, extidentity.OpPending); err != nil {
			writeCtlExtErr(w, err)
			return
		}
		acct, err := p.account()
		if err != nil {
			p.writeAccountErr(w, ctx, ctlSession{conversationID: convID}, err)
			return
		}
		defer acct.Close()
		items, err := acct.Pending(ctx, convID)
		if err != nil {
			p.writeAccountErr(w, ctx, ctlSession{conversationID: convID}, err)
			return
		}
		if items == nil {
			items = []ctlaccount.PendingItem{}
		}
		writeCtlJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	if err := p.deps.Ext.Gate.CheckPendingAll(sub, req.As); err != nil {
		writeCtlExtErr(w, err)
		return
	}
	acct, err := p.account()
	if err != nil {
		p.writeAccountErr(w, ctx, ctlSession{}, err)
		return
	}
	defer acct.Close()
	waiting, err := acct.ListSessions(ctx, ctlaccount.SessionFilter{Status: ctlaccount.StatusWaiting, Limit: 500})
	if err != nil {
		p.writeAccountErr(w, ctx, ctlSession{}, err)
		return
	}
	items := []ctlaccount.PendingItem{}
	for _, s := range waiting {
		if !p.extCanSeeSession(sub, s.ID, true) {
			continue
		}
		got, perr := acct.Pending(ctx, s.ID)
		if perr != nil {
			continue
		}
		items = append(items, got...)
	}
	writeCtlJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (p *ctlProxy) serveExtAnswer(w http.ResponseWriter, r *http.Request, sub extidentity.Subject, body []byte) {
	var req struct {
		ConversationID string   `json:"conversationId"`
		RequestID      string   `json:"requestId"`
		Options        []string `json:"options,omitempty"`
		Text           string   `json:"text,omitempty"`
		Decision       string   `json:"decision,omitempty"`
		Message        string   `json:"message,omitempty"`
		As             string   `json:"as,omitempty"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeCtlErr(w, http.StatusBadRequest, "invalid json body")
		return
	}
	if strings.TrimSpace(req.RequestID) == "" {
		writeCtlErr(w, http.StatusBadRequest, "requestId is required")
		return
	}
	convID := strings.TrimSpace(req.ConversationID)
	decisionStr := strings.TrimSpace(req.Decision)
	isApproval := decisionStr != ""
	var dec extidentity.ApprovalDecision
	if isApproval {
		switch decisionStr {
		case "allow", "once":
			dec = extidentity.DecisionOnce
		case "deny":
			dec = extidentity.DecisionDeny
		default:
			dec = extidentity.ApprovalDecision(decisionStr)
		}
	}
	if err := p.deps.Ext.Gate.CheckAnswer(sub, convID, req.As, isApproval, dec); err != nil {
		writeCtlExtErr(w, err)
		return
	}

	reqID := strings.TrimSpace(req.RequestID)
	if isApproval && p.deps.Sessions != nil && p.deps.Sessions.HasPendingApproval(convID, reqID) {
		kind := agenttool.DecisionDeny
		if dec == extidentity.DecisionOnce {
			kind = agenttool.DecisionOnce
		}
		if err := p.deps.Sessions.AnswerApproval(convID, reqID, agenttool.Decision{
			Kind:       kind,
			AnsweredBy: p.extAnsweredBy(r.Context(), sub, req.As),
		}); err == nil {
			writeCtlJSON(w, http.StatusOK, map[string]any{"answered": true, "kind": "approval"})
			return
		}
		writeCtlErrCode(w, http.StatusNotFound, "already_handled", "pending item not found or already handled")
		return
	}

	acct, err := p.account()
	if err != nil {
		p.writeAccountErr(w, r.Context(), ctlSession{conversationID: convID}, err)
		return
	}
	defer acct.Close()

	in := ctlaccount.AnswerInput{
		Session: convID,
		Item:    strings.TrimSpace(req.RequestID),
		Options: req.Options,
		Text:    req.Text,
		HasText: req.Text != "",
		Message: req.Message,
	}
	if isApproval {
		in.Allow = dec == extidentity.DecisionOnce
		in.Deny = dec == extidentity.DecisionDeny
		in.AnsweredBy = p.extAnsweredBy(r.Context(), sub, req.As)
	}
	kind, err := acct.Answer(r.Context(), in)
	if err != nil {
		p.writeAccountErr(w, r.Context(), ctlSession{conversationID: convID}, err)
		return
	}
	writeCtlJSON(w, http.StatusOK, map[string]any{"answered": true, "kind": kind})
}
