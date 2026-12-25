package ctlaccount

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/cagoenvelope"
	"github.com/agentre-hub/agentre/internal/pkg/conversationid"
	"github.com/agentre-hub/agentre/internal/pkg/ctlclient"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// HostUnavailableReason 表示审阅 git 宿主不可用的类型化原因，与桌面端 / 网页端界面保持同一词表。
type HostUnavailableReason string

const (
	HostUnavailableOffline  HostUnavailableReason = "offline"
	HostUnavailableOutdated HostUnavailableReason = "outdated"
	HostUnavailableMissing  HostUnavailableReason = "missing"
	HostUnavailableHosting  HostUnavailableReason = "hosting"
)

// HostUnavailableError 携带宿主不可用的类型化原因，便于 CLI 输出与界面一致的说明。
type HostUnavailableError struct {
	Reason HostUnavailableReason
	Device string
	Detail string
	Err    error
}

func (e *HostUnavailableError) Error() string {
	who := "the review host"
	if e.Device != "" {
		who = e.Device
	}
	switch e.Reason {
	case HostUnavailableOffline:
		return fmt.Sprintf("%s is offline; repository changes are unavailable", who)
	case HostUnavailableOutdated:
		if e.Detail != "" {
			return fmt.Sprintf("upgrade %s to run review git operations (%s)", who, e.Detail)
		}
		return fmt.Sprintf("upgrade %s to run review git operations", who)
	case HostUnavailableMissing:
		if e.Detail != "" {
			return fmt.Sprintf("repository on %s is unavailable: %s", who, e.Detail)
		}
		return fmt.Sprintf("repository on %s is unavailable", who)
	case HostUnavailableHosting:
		if e.Detail != "" {
			return fmt.Sprintf("git hosting is unavailable: %s", e.Detail)
		}
		return "git hosting is unavailable"
	default:
		if e.Detail != "" {
			return e.Detail
		}
		return fmt.Sprintf("%s is unavailable", who)
	}
}

func (e *HostUnavailableError) Unwrap() error { return e.Err }

// GitMergeError 表示宿主机器上的 git 合并被拒绝（例如冲突、基线被检出、源分支已移动）。
type GitMergeError struct {
	Code   string
	Detail string
	Files  []string
}

func (e *GitMergeError) Error() string {
	msg := strings.TrimSpace(e.Detail)
	if msg == "" {
		msg = e.Code
	}
	if len(e.Files) > 0 {
		msg += "\nConflicting files:\n  " + strings.Join(e.Files, "\n  ")
	}
	return msg
}

// ReviewDelivery 描述账号 server 返回给调用方执行的一条审阅投递。
type ReviewDelivery struct {
	Role              string
	Conversation      string
	DeviceFingerprint string
	AgentSyncID       string
	ProjectSyncID     string
	Text              string
	CommentID         string
}

// ReviewDeliveryResult 记录一次审阅投递的执行结果；Created 为 true 时调用方需把新会话回传给 server。
type ReviewDeliveryResult struct {
	ConversationID    string
	DeviceFingerprint string
	Created           bool
	Queued            bool
}

// deviceLabel 尽力把设备指纹换成人可读的设备名；查不到时回退为原指纹。
func (a *Client) deviceLabel(ctx context.Context, fingerprint string) string {
	if fingerprint == "" {
		return ""
	}
	devices, err := a.devices(ctx)
	if err != nil {
		return fingerprint
	}
	for _, d := range devices {
		if d.Fingerprint == fingerprint {
			if name := d.label(); name != "" {
				return name
			}
		}
	}
	return fingerprint
}

// hostErr 把经 relay 调机器宿主 git RPC 的底层错误翻译成与界面一致的不可用原因。
func (a *Client) hostErr(err error, device string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, relaypeer.ErrCredentialRejected) {
		return a.opts.CredentialRejected
	}
	var mismatch *relaypeer.VersionMismatchError
	switch {
	case errors.Is(err, relaypeer.ErrTargetOffline):
		return &HostUnavailableError{Reason: HostUnavailableOffline, Device: device, Err: err}
	case errors.As(err, &mismatch):
		return &HostUnavailableError{Reason: HostUnavailableOutdated, Device: device, Detail: mismatch.Error(), Err: err}
	case errors.Is(err, relaypeer.ErrPeerVersionMismatch), rpcerror.IsMethodNotFound(err):
		return &HostUnavailableError{Reason: HostUnavailableOutdated, Device: device, Detail: err.Error(), Err: err}
	case rpcCode(err) == rpcerror.CodeWorkspaceFSNotFound, rpcCode(err) == rpcerror.CodeProjectPathNotFound:
		return &HostUnavailableError{Reason: HostUnavailableMissing, Device: device, Detail: err.Error(), Err: err}
	}
	return a.ReachErr(err, device, "")
}

func (a *Client) openHost(ctx context.Context, hostFingerprint string) (*relaypeer.Conn, string, error) {
	label := a.deviceLabel(ctx, hostFingerprint)
	conn, err := a.peer.Open(ctx, relaypeer.MachineTarget(hostFingerprint))
	if err != nil {
		return nil, label, a.hostErr(err, label)
	}
	return conn, label, nil
}

// GitHeads 经 relay 向机器宿主读取分支列表与默认基线。
func (a *Client) GitHeads(ctx context.Context, hostFingerprint, hostPath string) (*agentrewire.WorkspaceFsGitHeadsResponse, error) {
	conn, label, err := a.openHost(ctx, hostFingerprint)
	if err != nil {
		return nil, err
	}
	resp, err := wirecall.WorkspaceFsGitHeads(ctx, conn, &agentrewire.WorkspaceFsGitHeadsRequest{Root: hostPath})
	if err != nil {
		return nil, a.hostErr(err, label)
	}
	if code := strings.TrimSpace(resp.GetErrorCode()); code != "" {
		return nil, classifyGitRespErr(code, resp.GetDetail(), label)
	}
	return resp, nil
}

// GitRange 经 relay 向机器宿主读取两个提交/分支之间的变更与提交列表。
func (a *Client) GitRange(ctx context.Context, hostFingerprint, hostPath, base, head string, direct bool) (*agentrewire.WorkspaceFsGitRangeResponse, error) {
	conn, label, err := a.openHost(ctx, hostFingerprint)
	if err != nil {
		return nil, err
	}
	resp, err := wirecall.WorkspaceFsGitRange(ctx, conn, &agentrewire.WorkspaceFsGitRangeRequest{
		Root: hostPath, Base: base, Head: head, Direct: direct,
	})
	if err != nil {
		return nil, a.hostErr(err, label)
	}
	if code := strings.TrimSpace(resp.GetErrorCode()); code != "" {
		return nil, classifyGitRespErr(code, resp.GetDetail(), label)
	}
	return resp, nil
}

// GitFileAt 经 relay 向机器宿主读取指定提交上的单个文件内容。
func (a *Client) GitFileAt(ctx context.Context, hostFingerprint, hostPath, commit, path string) (*agentrewire.WorkspaceFsGitFileAtResponse, error) {
	conn, label, err := a.openHost(ctx, hostFingerprint)
	if err != nil {
		return nil, err
	}
	resp, err := wirecall.WorkspaceFsGitFileAt(ctx, conn, &agentrewire.WorkspaceFsGitFileAtRequest{
		Root: hostPath, Commit: commit, Path: path,
	})
	if err != nil {
		return nil, a.hostErr(err, label)
	}
	if code := strings.TrimSpace(resp.GetErrorCode()); code != "" {
		return nil, classifyGitRespErr(code, resp.GetDetail(), label)
	}
	return resp, nil
}

// GitMerge 经 relay 在机器宿主上执行无工作区合并，并返回合并后的提交 SHA。
func (a *Client) GitMerge(ctx context.Context, hostFingerprint string, req *agentrewire.WorkspaceFsGitMergeRequest) (*agentrewire.WorkspaceFsGitMergeResponse, error) {
	conn, label, err := a.openHost(ctx, hostFingerprint)
	if err != nil {
		return nil, err
	}
	resp, err := wirecall.WorkspaceFsGitMerge(ctx, conn, req)
	if err != nil {
		return nil, a.hostErr(err, label)
	}
	if code := strings.TrimSpace(resp.GetErrorCode()); code != "" {
		return nil, &GitMergeError{Code: code, Detail: resp.GetDetail(), Files: resp.GetFiles()}
	}
	return resp, nil
}

func classifyGitRespErr(code, detail, device string) error {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		detail = code
	}
	if code == "not_a_repo" || code == "ref_not_found" {
		return &HostUnavailableError{Reason: HostUnavailableMissing, Device: device, Detail: detail}
	}
	return errors.New(detail)
}

// ProjectLocation 描述项目在某台设备上的仓库路径（来自 CtlProject.locations）。
type ProjectLocation struct {
	DeviceFingerprint string
	DeviceName        string
	Path              string
}

// HostSelection 是从项目各机器路径中选中的审阅宿主机器及其分支头列表。
type HostSelection struct {
	DeviceFingerprint string
	DeviceName        string
	Path              string
	Heads             *agentrewire.WorkspaceFsGitHeadsResponse
}

// PickReviewHost 在项目的各台机器路径中，依次跳过离线机器，向在线机器调用 GitHeads，
// 返回第一台包含 sourceBranch 的机器；全部不满足时列出每台尝试过的机器与原因。
func (a *Client) PickReviewHost(ctx context.Context, locations []ProjectLocation, sourceBranch string) (HostSelection, error) {
	if len(locations) == 0 {
		return HostSelection{}, errors.New("no machine locations are configured for this project")
	}
	devByFP := map[string]accountDevice{}
	if devices, err := a.devices(ctx); err == nil {
		for _, d := range devices {
			devByFP[d.Fingerprint] = d
		}
	}

	var tried []string
	for _, loc := range locations {
		fp := strings.TrimSpace(loc.DeviceFingerprint)
		path := strings.TrimSpace(loc.Path)
		name := strings.TrimSpace(loc.DeviceName)
		if dev, ok := devByFP[fp]; ok && name == "" {
			name = dev.label()
		}
		if name == "" {
			name = fp
		}
		if fp == "" || path == "" {
			tried = append(tried, fmt.Sprintf("%s: repository path not configured", name))
			continue
		}
		if dev, ok := devByFP[fp]; ok && !dev.Online {
			tried = append(tried, fmt.Sprintf("%s: offline", name))
			continue
		}
		heads, err := a.GitHeads(ctx, fp, path)
		if err != nil {
			tried = append(tried, fmt.Sprintf("%s: %s", name, formatHostProbeReason(err)))
			continue
		}
		for _, h := range heads.GetHeads() {
			if h.GetName() == sourceBranch {
				return HostSelection{
					DeviceFingerprint: fp,
					DeviceName:        name,
					Path:              path,
					Heads:             heads,
				}, nil
			}
		}
		tried = append(tried, fmt.Sprintf("%s: branch %q not found", name, sourceBranch))
	}
	return HostSelection{}, fmt.Errorf("could not find branch %q on any project machine:\n  %s", sourceBranch, strings.Join(tried, "\n  "))
}

func formatHostProbeReason(err error) string {
	var hu *HostUnavailableError
	if errors.As(err, &hu) {
		switch hu.Reason {
		case HostUnavailableOffline:
			return "offline"
		case HostUnavailableOutdated:
			return "outdated (upgrade required)"
		case HostUnavailableMissing:
			if hu.Detail != "" {
				return hu.Detail
			}
			return "not a git repository"
		}
	}
	return err.Error()
}

// serverGitErr 把账号 server 托管 git 接口的 HTTP 错误映射为 missing（not_a_repo / ref_not_found / 404）
// 或 hosting（其余托管错误）；凭据失效类错误原样透出。
func serverGitErr(err error) error {
	if errors.Is(err, ctlclient.ErrLoginExpired) || errors.Is(err, ctlclient.ErrTokenRejected) || errors.Is(err, ctlclient.ErrNotLoggedIn) {
		return err
	}
	var se *ctlclient.ServerError
	if errors.As(err, &se) {
		msg := strings.TrimSpace(se.Message)
		if se.Status == http.StatusNotFound || strings.Contains(msg, "not_a_repo") || strings.Contains(msg, "ref_not_found") {
			return &HostUnavailableError{Reason: HostUnavailableMissing, Detail: msg, Err: err}
		}
		return &HostUnavailableError{Reason: HostUnavailableHosting, Detail: msg, Err: err}
	}
	return &HostUnavailableError{Reason: HostUnavailableHosting, Detail: err.Error(), Err: err}
}

// ServerGitFileAt 从账号 server 托管的 git 仓库读取指定提交的文件内容。
func (a *Client) ServerGitFileAt(ctx context.Context, projectSyncID, commit, path string) (content []byte, exists bool, tooLarge bool, err error) {
	q := url.Values{}
	q.Set("commit", commit)
	q.Set("path", path)
	endpoint := fmt.Sprintf("/v1/git/repos/%s/file?%s", url.PathEscape(projectSyncID), q.Encode())
	raw, err := a.srv.GetRaw(ctx, endpoint)
	if err != nil {
		return nil, false, false, serverGitErr(err)
	}
	var out struct {
		Content  []byte `json:"content"`
		Exists   bool   `json:"exists"`
		TooLarge bool   `json:"too_large"`
	}
	if err := cagoenvelope.Decode(raw, &out); err != nil {
		return nil, false, false, fmt.Errorf("decode hosted file response: %w", err)
	}
	if !out.Exists || out.TooLarge || len(out.Content) == 0 {
		return nil, out.Exists, out.TooLarge, nil
	}
	return out.Content, out.Exists, out.TooLarge, nil
}

// ServerGitRange 从账号 server 托管的 git 仓库读取两个引用之间的 merge_base 与 base_sha。
func (a *Client) ServerGitRange(ctx context.Context, projectSyncID, base, head string) (mergeBase, baseSHA string, err error) {
	q := url.Values{}
	q.Set("base", base)
	q.Set("head", head)
	endpoint := fmt.Sprintf("/v1/git/repos/%s/range?%s", url.PathEscape(projectSyncID), q.Encode())
	raw, err := a.srv.GetRaw(ctx, endpoint)
	if err != nil {
		return "", "", serverGitErr(err)
	}
	var out struct {
		MergeBase string `json:"merge_base"`
		BaseSHA   string `json:"base_sha"`
	}
	if err := cagoenvelope.Decode(raw, &out); err != nil {
		return "", "", fmt.Errorf("decode hosted range response: %w", err)
	}
	return out.MergeBase, out.BaseSHA, nil
}

// DeliverReview 执行账号 server 返回的单条审阅投递：
//   - 已有会话：直连承载机器发新轮次，会话忙时排队插话（RuntimeSteer）；
//   - 只有 agent + project：按与 send --agent 相同的派发路线开新会话并保存进账号，交回新会话标识。
func (a *Client) DeliverReview(ctx context.Context, d ReviewDelivery) (ReviewDeliveryResult, error) {
	if strings.TrimSpace(d.Conversation) != "" {
		return a.deliverToConversation(ctx, d)
	}
	return a.deliverToNewSession(ctx, d)
}

func (a *Client) deliverToConversation(ctx context.Context, d ReviewDelivery) (ReviewDeliveryResult, error) {
	h, err := a.openDeliverySession(ctx, d.Conversation, d.DeviceFingerprint)
	if err != nil {
		return ReviewDeliveryResult{}, err
	}
	in := SendInput{Session: d.Conversation, Text: d.Text, Steer: true}
	out := Reply{ConversationID: d.Conversation, Device: h.device, Status: StatusRunning}
	if h.summary.GetLifecycleState() == lifecycleRunning {
		if _, err := a.steerInto(ctx, h, in, nil, out); err != nil {
			return ReviewDeliveryResult{}, err
		}
		return ReviewDeliveryResult{ConversationID: d.Conversation, DeviceFingerprint: d.DeviceFingerprint, Queued: true}, nil
	}
	s := h.summary
	req := &agentrewire.RuntimeRunRequest{
		ConversationId: s.GetConversationId(), PeerFingerprint: s.GetPeerFingerprint(), Cwd: s.GetCwd(), Title: s.GetTitle(),
		AgentSyncId: s.GetAgentSyncId(), ProjectSyncId: s.GetProjectSyncId(), EngineProfile: &agentrewire.EngineProfile{Type: s.GetBackendType()},
		LlmProviderKey: s.GetProviderKey(), LlmModelKey: s.GetModelKey(),
		CliModelMode: s.GetCliModelMode(), CliModel: s.GetCliModel(), ReasoningEffort: s.GetReasoningEffort(),
	}
	a.fillTurn(req, h.conn, in, nil)
	if _, err := wirecall.RuntimeRun(ctx, h.conn, req); err != nil {
		if isSessionRunning(err) {
			if _, serr := a.steerInto(ctx, h, in, nil, out); serr != nil {
				return ReviewDeliveryResult{}, serr
			}
			return ReviewDeliveryResult{ConversationID: d.Conversation, DeviceFingerprint: d.DeviceFingerprint, Queued: true}, nil
		}
		return ReviewDeliveryResult{}, a.ReachErr(err, h.device, d.Conversation)
	}
	return ReviewDeliveryResult{ConversationID: d.Conversation, DeviceFingerprint: d.DeviceFingerprint}, nil
}

func (a *Client) openDeliverySession(ctx context.Context, conversationID, deviceFingerprint string) (*session, error) {
	if deviceFingerprint != "" {
		label := a.deviceLabel(ctx, deviceFingerprint)
		conn, err := a.peer.Open(ctx, relaypeer.MachineTarget(deviceFingerprint))
		if err != nil {
			return nil, a.ReachErr(err, label, conversationID)
		}
		sum, err := summaryOf(ctx, conn, conversationID)
		if err == nil && sum != nil {
			return &session{conn: conn, summary: sum, device: label}, nil
		}
		_ = conn.Close()
		if err != nil && !errors.Is(err, ErrSessionNotVisible) {
			return nil, a.ReachErr(err, label, conversationID)
		}
	}
	h, err := a.openSession(ctx, conversationID)
	if err != nil {
		return nil, a.ReachErr(err, "", conversationID)
	}
	return h, nil
}

func (a *Client) deliverToNewSession(ctx context.Context, d ReviewDelivery) (ReviewDeliveryResult, error) {
	agentSync := strings.TrimSpace(d.AgentSyncID)
	if agentSync == "" {
		return ReviewDeliveryResult{}, errors.New("delivery target has neither conversation nor agent")
	}
	agentName := a.agentName(agentSync)
	p, err := a.plan(ctx, agentSync, strings.TrimSpace(d.ProjectSyncID), "", "")
	if err != nil {
		return ReviewDeliveryResult{}, err
	}
	choice := p.Chosen
	if choice == nil {
		return ReviewDeliveryResult{}, unavailable(agentName, p)
	}
	conn, err := a.peer.Open(ctx, relaypeer.MachineTarget(choice.DeviceFingerprint))
	if err != nil {
		return ReviewDeliveryResult{}, a.ReachErr(err, choice.DeviceName, "")
	}
	id, err := conversationid.New()
	if err != nil {
		return ReviewDeliveryResult{}, err
	}
	req := &agentrewire.RuntimeRunRequest{
		ConversationId: id, Title: deriveTitle(d.Text), AgentSyncId: agentSync, ProjectSyncId: strings.TrimSpace(d.ProjectSyncID),
		Cwd: choice.Cwd, EngineProfile: &agentrewire.EngineProfile{Type: choice.Runtime}, EngineProfileSyncId: choice.EngineSyncID,
	}
	a.fillTurn(req, conn, SendInput{Text: d.Text}, nil)
	if choice.Kind == "agentred" && choice.Runtime == "piagent" {
		err = a.runPiGeneration(ctx, conn, req)
	} else {
		_, err = wirecall.RuntimeRun(ctx, conn, req)
	}
	if err != nil {
		return ReviewDeliveryResult{}, a.ReachErr(err, choice.DeviceName, id)
	}
	a.save(ctx, choice.DeviceFingerprint, conn.SelfFingerprint, id)
	return ReviewDeliveryResult{
		ConversationID:    id,
		DeviceFingerprint: choice.DeviceFingerprint,
		Created:           true,
	}, nil
}
