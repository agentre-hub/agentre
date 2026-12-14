package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginspec"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// CtlAppGateway 是本机程序应用管理器的窄端口；*apphost.Manager 直接满足。
type CtlAppGateway interface {
	List() []apphost.App
	Get(appID string) (apphost.App, error)
	Install(ctx context.Context, req apphost.InstallRequest) (apphost.App, error)
	Control(ctx context.Context, appID string, action apphost.Action) (apphost.App, error)
	Update(ctx context.Context, appID string, req apphost.UpdateRequest) (apphost.App, error)
	Delete(ctx context.Context, appID string) error
}

var _ CtlAppGateway = (*apphost.Manager)(nil)

func isAppResourceRequest(body []byte) bool {
	var req agentrewire.CtlRequest
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, &req); err != nil {
		return false
	}
	switch op := req.GetOp().(type) {
	case *agentrewire.CtlRequest_List:
		return op.List.GetKind() == agentrewire.CtlKind_CTL_KIND_APP
	case *agentrewire.CtlRequest_Get:
		return op.Get.GetKind() == agentrewire.CtlKind_CTL_KIND_APP
	case *agentrewire.CtlRequest_Write:
		return op.Write.GetKind() == agentrewire.CtlKind_CTL_KIND_APP
	default:
		return false
	}
}

func ctlAppResource(a apphost.App) *agentrewire.CtlResource {
	return &agentrewire.CtlResource{
		Doc: &agentrewire.CtlResource_App{App: &agentrewire.CtlApp{
			Id:          a.ID,
			Name:        a.Name,
			Description: a.Description,
			Kind:        a.Kind,
			State:       string(a.State),
			Dir:         a.Dir,
		}},
	}
}

type daemonAppWritePlan struct {
	op        agentrewire.CtlOp
	appID     string
	dir       string
	autostart *bool
	action    apphost.Action
	command   string
	change    *agentrewire.CtlChange
}

func (p *ctlProxy) serveSessionAppResources(w http.ResponseWriter, r *http.Request, owner ctlSession, body []byte) {
	var req agentrewire.CtlRequest
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, &req); err != nil {
		writeCtlErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	switch op := req.GetOp().(type) {
	case *agentrewire.CtlRequest_List:
		items := p.deps.Apps.List()
		out := make([]*agentrewire.CtlResource, 0, len(items))
		for _, a := range items {
			out = append(out, ctlAppResource(a))
		}
		raw, err := protojson.Marshal(&agentrewire.CtlResponse{
			Result: &agentrewire.CtlResponse_List{List: &agentrewire.CtlListResponse{Items: out}},
		})
		if err != nil {
			writeCtlErr(w, http.StatusInternalServerError, "encode response failed")
			return
		}
		writeCtlRaw(w, http.StatusOK, raw)
	case *agentrewire.CtlRequest_Write:
		p.serveSessionAppWrite(w, r, owner, op.Write)
	default:
		writeCtlErr(w, http.StatusBadRequest, "app supports list and write operations")
	}
}

func (p *ctlProxy) planDaemonAppWrite(req *agentrewire.CtlWriteRequest) (*daemonAppWritePlan, int, error) {
	op := req.GetOp()
	doc := req.GetResource().GetApp()
	plan := &daemonAppWritePlan{
		op:      op,
		command: transcriptblocks.RedactCtlCommand(req),
	}
	switch op {
	case agentrewire.CtlOp_CTL_OP_CREATE:
		dir := strings.TrimSpace(doc.GetDir())
		if dir == "" {
			return nil, http.StatusBadRequest, errors.New("create app requires --dir")
		}
		manifest, err := pluginspec.ParseApp(dir)
		if err != nil {
			return nil, http.StatusBadRequest, fmt.Errorf("invalid app directory: %w", err)
		}
		if manifest.Kind != pluginspec.AppKindProgram {
			return nil, http.StatusBadRequest, errors.New("only program apps can be registered on agentred")
		}
		plan.appID = manifest.ID
		plan.dir = dir
		after := dir
		fields := []*agentrewire.CtlFieldChange{{Field: "dir", After: &after}}
		if run := manifest.RunLine(); run != "" {
			fields = append(fields, &agentrewire.CtlFieldChange{Field: "run", After: &run})
		}
		plan.change = &agentrewire.CtlChange{
			Op:     op,
			Kind:   agentrewire.CtlKind_CTL_KIND_APP,
			Name:   manifest.Name,
			Fields: fields,
		}
		return plan, 0, nil

	case agentrewire.CtlOp_CTL_OP_UPDATE:
		appID := strings.TrimSpace(doc.GetId())
		if appID == "" {
			return nil, http.StatusBadRequest, errors.New("update app requires app id")
		}
		cur, err := p.deps.Apps.Get(appID)
		if err != nil {
			if errors.Is(err, apphost.ErrNotFound) {
				return nil, http.StatusNotFound, fmt.Errorf("app %q not found", appID)
			}
			return nil, http.StatusInternalServerError, err
		}
		plan.appID = cur.ID
		var changes []*agentrewire.CtlFieldChange
		for _, f := range req.GetFields() {
			switch f {
			case "autostart=true", "autostart=false":
				val := f == "autostart=true"
				plan.autostart = &val
				before := strconv.FormatBool(cur.Autostart)
				after := strconv.FormatBool(val)
				if before != after {
					changes = append(changes, &agentrewire.CtlFieldChange{Field: "autostart", Before: &before, After: &after})
				}
			case "action":
				act := apphost.Action(strings.TrimSpace(doc.GetState()))
				switch act {
				case apphost.ActionStart, apphost.ActionStop, apphost.ActionRestart:
					plan.action = act
					after := string(act)
					changes = append(changes, &agentrewire.CtlFieldChange{Field: "action", After: &after})
				default:
					return nil, http.StatusBadRequest, fmt.Errorf("unsupported app action %q (one of: start, stop, restart)", doc.GetState())
				}
			default:
				return nil, http.StatusBadRequest, fmt.Errorf("app field %q cannot be written by update", f)
			}
		}
		if plan.autostart == nil && plan.action == "" {
			return nil, http.StatusBadRequest, errors.New("update app needs at least one of --autostart, --start, --stop, --restart")
		}
		plan.change = &agentrewire.CtlChange{
			Op:     op,
			Kind:   agentrewire.CtlKind_CTL_KIND_APP,
			Name:   cur.Name,
			Fields: changes,
		}
		return plan, 0, nil

	case agentrewire.CtlOp_CTL_OP_DELETE:
		appID := strings.TrimSpace(doc.GetId())
		if appID == "" {
			return nil, http.StatusBadRequest, errors.New("delete app requires app id")
		}
		cur, err := p.deps.Apps.Get(appID)
		if err != nil {
			if errors.Is(err, apphost.ErrNotFound) {
				return nil, http.StatusNotFound, fmt.Errorf("app %q not found", appID)
			}
			return nil, http.StatusInternalServerError, err
		}
		plan.appID = cur.ID
		plan.change = &agentrewire.CtlChange{
			Op:   op,
			Kind: agentrewire.CtlKind_CTL_KIND_APP,
			Name: cur.Name,
		}
		return plan, 0, nil

	default:
		return nil, http.StatusBadRequest, fmt.Errorf("unsupported app write op %s", op)
	}
}

func (p *ctlProxy) serveSessionAppWrite(w http.ResponseWriter, r *http.Request, owner ctlSession, write *agentrewire.CtlWriteRequest) {
	ctx := r.Context()
	plan, status, err := p.planDaemonAppWrite(write)
	if err != nil {
		writeCtlErr(w, status, err.Error())
		return
	}
	if owner.turn == nil {
		writeCtlErr(w, http.StatusConflict, "cannot ask for approval in this session: no turn is running")
		return
	}

	requestID := uuid.NewString()
	card := &transcriptblocks.ToolApprovalBlock{
		ToolKey:   agenttool.KeyCtl,
		RequestID: requestID,
		ToolName:  "ctl_" + transcriptblocks.CtlOpName(write.GetOp()) + "_" + transcriptblocks.CtlKindNames[write.GetKind()],
		ToolInput: ctlApprovalInput(plan.command, []*agentrewire.CtlChange{plan.change}).ToolInput(),
		Status:    "pending",
	}
	ch := p.deps.Sessions.beginWait(owner.conversationID, card, owner.turn.ended())
	sessionID, err := owner.turn.beginApproval(ctx, card)
	if err != nil {
		p.deps.Sessions.endWait(requestID)
		writeCtlErr(w, http.StatusConflict, "cannot ask for approval in this session: "+err.Error())
		return
	}
	announceCtlPending(w, fmt.Sprintf("session=%d", sessionID))

	dec, answered := p.awaitAnswer(ctx, ch, requestID, owner.turn.ended())
	switch {
	case !answered:
		owner.turn.resolveApproval(context.WithoutCancel(ctx), requestID, "expired", "", agenttool.Decision{})
		writeCtlErr(w, http.StatusRequestTimeout, "approval canceled")
		return
	case !dec.Allowed():
		owner.turn.resolveApproval(context.WithoutCancel(ctx), requestID, "denied", "", dec)
		writeCtlErr(w, http.StatusForbidden, "approval denied")
		return
	}

	// 用户已批准：脱离请求 ctx 取消，保证即便调用方此刻断开也把写入做完并回写审批卡终态。
	execCtx := context.WithoutCancel(ctx)
	resp, execStatus, execErr := p.executeDaemonAppWrite(execCtx, plan)
	if execErr != nil {
		owner.turn.resolveApproval(execCtx, requestID, "approved", "执行失败："+execErr.Error(), dec)
		logger.Ctx(execCtx).Warn("handlers.ctlProxy.serveSessionAppWrite: execute failed",
			zap.String("conversationId", owner.conversationID), zap.Error(execErr))
		writeCtlErr(w, execStatus, execErr.Error())
		return
	}
	owner.turn.resolveApproval(execCtx, requestID, "approved", transcriptblocks.CtlResultText(plan.change), dec)
	raw, err := protojson.Marshal(resp)
	if err != nil {
		writeCtlErr(w, http.StatusInternalServerError, "encode response failed")
		return
	}
	writeCtlRaw(w, http.StatusOK, raw)
}

func (p *ctlProxy) executeDaemonAppWrite(ctx context.Context, plan *daemonAppWritePlan) (*agentrewire.CtlResponse, int, error) {
	switch plan.op {
	case agentrewire.CtlOp_CTL_OP_CREATE:
		if plan.appID != "" {
			if existing, gerr := p.deps.Apps.Get(plan.appID); gerr == nil && existing.Managed {
				if upgrader, ok := p.deps.Apps.(interface {
					Upgrade(ctx context.Context, appID string, req apphost.UpgradeRequest) (apphost.App, error)
				}); ok {
					app, err := upgrader.Upgrade(ctx, existing.ID, apphost.UpgradeRequest{Dir: plan.dir})
					if err != nil {
						return nil, http.StatusInternalServerError, err
					}
					return &agentrewire.CtlResponse{
						Result: &agentrewire.CtlResponse_Write{Write: &agentrewire.CtlWriteResponse{
							Changes:  []*agentrewire.CtlChange{plan.change},
							Resource: ctlAppResource(app),
						}},
					}, http.StatusOK, nil
				}
			}
		}
		app, err := p.deps.Apps.Install(ctx, apphost.InstallRequest{
			Dir:     plan.dir,
			Source:  pluginstore.SourceTypeDirectory,
			Managed: false,
		})
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, apphost.ErrAlreadyExists) {
				status = http.StatusConflict
			} else if errors.Is(err, apphost.ErrUnsupportedKind) || errors.Is(err, apphost.ErrInvalidCommand) {
				status = http.StatusBadRequest
			}
			return nil, status, err
		}
		return &agentrewire.CtlResponse{
			Result: &agentrewire.CtlResponse_Write{Write: &agentrewire.CtlWriteResponse{
				Changes:  []*agentrewire.CtlChange{plan.change},
				Resource: ctlAppResource(app),
			}},
		}, http.StatusOK, nil

	case agentrewire.CtlOp_CTL_OP_UPDATE:
		var app apphost.App
		var err error
		if plan.autostart != nil {
			app, err = p.deps.Apps.Update(ctx, plan.appID, apphost.UpdateRequest{Autostart: plan.autostart})
			if err != nil {
				return nil, http.StatusInternalServerError, err
			}
		}
		if plan.action != "" {
			app, err = p.deps.Apps.Control(ctx, plan.appID, plan.action)
			if err != nil {
				return nil, http.StatusInternalServerError, err
			}
		}
		return &agentrewire.CtlResponse{
			Result: &agentrewire.CtlResponse_Write{Write: &agentrewire.CtlWriteResponse{
				Changes:  []*agentrewire.CtlChange{plan.change},
				Resource: ctlAppResource(app),
			}},
		}, http.StatusOK, nil

	case agentrewire.CtlOp_CTL_OP_DELETE:
		if err := p.deps.Apps.Delete(ctx, plan.appID); err != nil {
			return nil, http.StatusInternalServerError, err
		}
		return &agentrewire.CtlResponse{
			Result: &agentrewire.CtlResponse_Write{Write: &agentrewire.CtlWriteResponse{
				Changes: []*agentrewire.CtlChange{plan.change},
			}},
		}, http.StatusOK, nil

	default:
		return nil, http.StatusBadRequest, fmt.Errorf("unsupported app write op %s", plan.op)
	}
}
