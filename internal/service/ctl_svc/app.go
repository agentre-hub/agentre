package ctl_svc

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

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginspec"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// AppGateway 是本机程序应用管理器的窄端口；*apphost.Manager 直接满足。
type AppGateway interface {
	List() []apphost.App
	Get(appID string) (apphost.App, error)
	Install(ctx context.Context, req apphost.InstallRequest) (apphost.App, error)
	Control(ctx context.Context, appID string, action apphost.Action) (apphost.App, error)
	Update(ctx context.Context, appID string, req apphost.UpdateRequest) (apphost.App, error)
	Delete(ctx context.Context, appID string) error
}

var _ AppGateway = (*apphost.Manager)(nil)

type appWritePlan struct {
	op        agentrewire.CtlOp
	appID     string
	dir       string
	autostart *bool
	action    apphost.Action
	command   string
	change    *agentrewire.CtlChange
	caller    Caller
	info      *agentrewire.CtlCallerInfo
}

func appResource(a apphost.App) *agentrewire.CtlResource {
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

func (h *ctlHandler) serveApp(w http.ResponseWriter, r *http.Request, cred credential, req *agentrewire.CtlRequest) {
	if cred.ext {
		writeExtErr(w, extidentity.ErrNotAllowed)
		return
	}
	if h.resources.Apps == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	switch op := req.GetOp().(type) {
	case *agentrewire.CtlRequest_List:
		items := h.resources.Apps.List()
		out := make([]*agentrewire.CtlResource, 0, len(items))
		for _, a := range items {
			out = append(out, appResource(a))
		}
		writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_List{List: &agentrewire.CtlListResponse{Items: out}}})
	case *agentrewire.CtlRequest_Write:
		h.serveAppWrite(w, r, cred, op.Write)
	default:
		writeErr(w, http.StatusBadRequest, "app supports list and write operations")
	}
}

func (h *ctlHandler) serveAppWrite(w http.ResponseWriter, r *http.Request, cred credential, req *agentrewire.CtlWriteRequest) {
	caller := cred.caller(req.GetCaller())
	plan, status, err := h.planAppWrite(req, caller)
	if err != nil {
		writeErr(w, status, err.Error())
		return
	}
	switch caller.Class {
	case CallerHuman:
		_, _ = h.executeAppWrite(r.Context(), w, r, plan)
	case CallerSession:
		h.approveAppInSession(w, r, plan)
	default:
		h.approveInDesktop(w, r, approvalRequest{
			input: approvalInput(plan.command, plan.change, nil),
			execute: func(ctx context.Context, w http.ResponseWriter) (string, error) {
				_, err := h.executeAppWrite(ctx, w, r, plan)
				return "", err
			},
		}, callerInfoOf(plan.info))
	}
}

func (h *ctlHandler) planAppWrite(req *agentrewire.CtlWriteRequest, caller Caller) (*appWritePlan, int, error) {
	op := req.GetOp()
	doc := req.GetResource().GetApp()
	plan := &appWritePlan{
		op:      op,
		command: blocks.RedactCtlCommand(req),
		caller:  caller,
		info:    req.GetCallerInfo(),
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
		plan.dir = dir
		after := dir
		fields := []*agentrewire.CtlFieldChange{{Field: "dir", After: &after}}
		// 登记即会运行这条命令，审批的人要看得到它。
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
		cur, err := h.resources.Apps.Get(appID)
		if err != nil {
			if errors.Is(err, apphost.ErrNotFound) {
				return nil, http.StatusNotFound, fmt.Errorf("app %q not found", appID)
			}
			return nil, http.StatusInternalServerError, err
		}
		if cur.Kind == pluginspec.AppKindWeb {
			return nil, http.StatusBadRequest, fmt.Errorf("web app %q does not support update or start/stop/restart", cur.ID)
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
		cur, err := h.resources.Apps.Get(appID)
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
		return nil, http.StatusBadRequest, errors.New("write needs an op: create, update or delete")
	}
}

func (h *ctlHandler) executeAppWrite(ctx context.Context, w http.ResponseWriter, r *http.Request, plan *appWritePlan) (*agentrewire.CtlWriteResponse, error) {
	var (
		app apphost.App
		err error
	)
	switch plan.op {
	case agentrewire.CtlOp_CTL_OP_CREATE:
		app, err = h.resources.Apps.Install(ctx, apphost.InstallRequest{
			Dir:     plan.dir,
			Source:  "directory",
			Managed: false,
		})
	case agentrewire.CtlOp_CTL_OP_UPDATE:
		if plan.autostart != nil {
			app, err = h.resources.Apps.Update(ctx, plan.appID, apphost.UpdateRequest{Autostart: plan.autostart})
		}
		if err == nil && plan.action != "" {
			app, err = h.resources.Apps.Control(ctx, plan.appID, plan.action)
		}
	case agentrewire.CtlOp_CTL_OP_DELETE:
		err = h.resources.Apps.Delete(ctx, plan.appID)
	}
	log := logger.Ctx(ctx).With(
		zap.String("op", plan.op.String()),
		zap.String("kind", agentrewire.CtlKind_CTL_KIND_APP.String()),
		zap.String("appId", plan.appID),
		zap.Int("callerClass", int(plan.caller.Class)),
		zap.Int64("sessionId", plan.caller.Session.SessionID),
	)
	if err != nil {
		log.Warn("ctl_svc.serveAppWrite: write failed", zap.Error(err))
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, apphost.ErrNotFound):
			status = http.StatusNotFound
		case errors.Is(err, apphost.ErrAlreadyExists), errors.Is(err, apphost.ErrNotRunning):
			status = http.StatusConflict
		case errors.Is(err, apphost.ErrInvalidAction), errors.Is(err, apphost.ErrUnsupportedKind), errors.Is(err, apphost.ErrInvalidCommand):
			status = http.StatusBadRequest
		}
		writeErr(w, status, err.Error())
		return nil, err
	}
	name := plan.change.GetName()
	if app.Name != "" {
		name = app.Name
		plan.change.Name = app.Name
	}
	resp := &agentrewire.CtlWriteResponse{
		Name:    name,
		Changes: []*agentrewire.CtlChange{plan.change},
	}
	if plan.op != agentrewire.CtlOp_CTL_OP_DELETE {
		resp.Resource = appResource(app)
	}
	log.Info("ctl_svc.serveAppWrite: written")
	writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_Write{Write: resp}})
	return resp, nil
}

func (h *ctlHandler) approveAppInSession(w http.ResponseWriter, r *http.Request, plan *appWritePlan) {
	if h.approvals == nil {
		writeErr(w, http.StatusServiceUnavailable, "control service not ready")
		return
	}
	sessionID := plan.caller.Session.SessionID
	requestID := uuid.NewString()
	ch, err := h.approvals.BeginToolApproval(r.Context(), sessionID, &blocks.ToolApprovalBlock{
		ToolKey:   agenttool.KeyCtl,
		RequestID: requestID,
		ToolName:  "ctl_" + opName(plan.op) + "_app",
		ToolInput: approvalInput(plan.command, plan.change, nil).ToolInput(),
		Status:    "pending",
	})
	if err != nil {
		writeErr(w, http.StatusConflict, fmt.Sprintf("cannot ask for approval in session #%d: %v", sessionID, err))
		return
	}
	finish := func(ctx context.Context, status, result string, decision agenttool.Decision) {
		if err := h.approvals.FinishToolApproval(ctx, sessionID, requestID, status, result, decision); err != nil {
			logger.Ctx(ctx).Warn("ctl_svc.approveAppInSession: finish approval failed",
				zap.Int64("sessionId", sessionID), zap.String("requestId", requestID), zap.Error(err))
		}
	}
	announcePending(w, fmt.Sprintf("session=%d", sessionID))
	select {
	case dec := <-ch:
		dec.Kind = agenttool.ClampDecision(dec.Kind, nil)
		if !dec.Allowed() {
			finish(r.Context(), "denied", "", dec)
			writeErr(w, http.StatusForbidden, fmt.Sprintf("rejected in session #%d", sessionID))
			return
		}
		ctx := context.WithoutCancel(r.Context())
		if _, err := h.executeAppWrite(ctx, w, r, plan); err != nil {
			finish(ctx, "approved", "执行失败："+err.Error(), dec)
			return
		}
		finish(ctx, "approved", blocks.CtlResultText(plan.change), dec)
	case <-r.Context().Done():
		finish(context.Background(), "expired", "", agenttool.Decision{})
	}
}
