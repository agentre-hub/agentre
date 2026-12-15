package ctlcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/ctlaccount"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

const refusalCodeNeedsHost = "needs_host"

// isLocalIssueNumber 识别桌面本地任务编号（如 "12"、"#12"）；账号服务端只认任务同步 id。
func isLocalIssueNumber(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "#") {
		return true
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isNeedsHostRefusal(res *agentrewire.CtlReviewActionResult) bool {
	return res != nil && res.GetRefusal() != nil && res.GetRefusal().GetCode() == refusalCodeNeedsHost
}

func getReviewForAccount(ctx context.Context, x *executor, ref string) (*agentrewire.CtlReview, error) {
	resp, err := postCtlProtoRequest(ctx, x, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Get{Get: &agentrewire.CtlGetRequest{
			Kind: agentrewire.CtlKind_CTL_KIND_REVIEW,
			Ref:  ref,
		}},
	}, nil, nil)
	if err != nil {
		return nil, err
	}
	rv := resp.GetGet().GetResource().GetReview()
	if rv == nil {
		return nil, fmt.Errorf("review %q not found", ref)
	}
	return rv, nil
}

func reviewHostTarget(refusal *agentrewire.CtlReviewActionRefusal, rv *agentrewire.CtlReview) (fp, path string, err error) {
	if refusal != nil {
		fp = strings.TrimSpace(refusal.GetHostFingerprint())
		path = strings.TrimSpace(refusal.GetHostPath())
	}
	if rv != nil && rv.GetHost() != nil {
		if fp == "" {
			fp = strings.TrimSpace(rv.GetHost().GetDeviceFingerprint())
		}
		if path == "" {
			path = strings.TrimSpace(rv.GetHost().GetPath())
		}
	}
	if fp == "" || path == "" {
		detail := ""
		if refusal != nil {
			detail = strings.TrimSpace(refusal.GetDetail())
		}
		if detail == "" {
			detail = "review host device or repository path is not configured"
		}
		return "", "", errors.New(detail)
	}
	return fp, path, nil
}

func protoGitCommitsToCtl(in []*agentrewire.WorkspaceFsGitCommit) []*agentrewire.CtlReviewCommit {
	if len(in) == 0 {
		return nil
	}
	out := make([]*agentrewire.CtlReviewCommit, 0, len(in))
	for _, c := range in {
		out = append(out, &agentrewire.CtlReviewCommit{
			Sha:     c.GetSha(),
			Subject: c.GetSubject(),
		})
	}
	return out
}

func latestRoundCommits(rv *agentrewire.CtlReview) []sharedreview.CommitInfo {
	rounds := rv.GetRounds()
	if len(rounds) == 0 {
		return nil
	}
	latest := rounds[len(rounds)-1]
	out := make([]sharedreview.CommitInfo, 0, len(latest.GetCommits()))
	for _, c := range latest.GetCommits() {
		out = append(out, sharedreview.CommitInfo{SHA: c.GetSha(), Subject: c.GetSubject()})
	}
	return out
}

// roundBaseSHA 取一轮审阅应记录的基线分支头提交：优先 GetBaseSha()，仅在为空时回退到 merge_base。
func roundBaseSHA(rng *agentrewire.WorkspaceFsGitRangeResponse) string {
	if base := strings.TrimSpace(rng.GetBaseSha()); base != "" {
		return base
	}
	return strings.TrimSpace(rng.GetMergeBase())
}

// handleAccountCreateNeedsHost 在账号模式发起带代码审阅且服务端返回 needs_host 时，
// 若服务端未指定宿主指纹与路径，则从项目的 CtlProject.locations 中挑选第一台在线且包含 --source 的机器，
// 读取默认基线（若省略 --base）与提交范围后重新提交创建请求。
func handleAccountCreateNeedsHost(ctx context.Context, s *sys, x *executor, rawArgs []string, doc *agentrewire.CtlReview, proj *agentrewire.CtlProject, res *agentrewire.CtlReviewActionResult) (*agentrewire.CtlReviewActionResult, error) {
	ac := newAccountChat(s, x, rawArgs)
	defer ac.Close()

	source := strings.TrimSpace(doc.GetSourceBranch())
	base := strings.TrimSpace(doc.GetBaseBranch())

	hostFP := strings.TrimSpace(res.GetRefusal().GetHostFingerprint())
	hostPath := strings.TrimSpace(res.GetRefusal().GetHostPath())
	var heads *agentrewire.WorkspaceFsGitHeadsResponse

	if hostFP == "" || hostPath == "" {
		var locs []ctlaccount.ProjectLocation
		if proj != nil {
			locs = make([]ctlaccount.ProjectLocation, 0, len(proj.GetLocations()))
			for _, l := range proj.GetLocations() {
				locs = append(locs, ctlaccount.ProjectLocation{
					DeviceFingerprint: l.GetDeviceId(),
					DeviceName:        l.GetDeviceName(),
					Path:              l.GetPath(),
				})
			}
		}
		sel, err := ac.PickReviewHost(ctx, locs, source)
		if err != nil {
			return nil, accountErr(err)
		}
		hostFP, hostPath, heads = sel.DeviceFingerprint, sel.Path, sel.Heads
	} else if base == "" {
		var err error
		heads, err = ac.GitHeads(ctx, hostFP, hostPath)
		if err != nil {
			return nil, accountErr(err)
		}
	}

	if base == "" {
		base = strings.TrimSpace(heads.GetDefaultBase())
		if base == "" {
			return nil, errors.New("could not determine default base branch on host; pass --base")
		}
	}

	rng, err := ac.GitRange(ctx, hostFP, hostPath, base, source, false)
	if err != nil {
		return nil, accountErr(err)
	}
	doc.SourceBranch = source
	doc.BaseBranch = base
	doc.HeadSha = rng.GetHead()
	doc.Host = &agentrewire.CtlReviewHost{
		Kind:              sharedreview.HostMachine,
		DeviceFingerprint: hostFP,
		Path:              hostPath,
	}
	if len(doc.Rounds) == 0 {
		doc.Rounds = []*agentrewire.CtlReviewRound{{Round: 1}}
	}
	doc.Rounds[0].HeadSha = rng.GetHead()
	doc.Rounds[0].BaseSha = roundBaseSHA(rng)
	doc.Rounds[0].Commits = protoGitCommitsToCtl(rng.GetCommits())

	resp, err := postCtlProtoRequest(ctx, x, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
			Action: &agentrewire.CtlReviewAction_Create{Create: &agentrewire.CtlReviewCreateAction{Review: doc}},
		}},
	}, nil, s.stderr)
	if err != nil {
		return nil, err
	}
	return resp.GetReviewAction(), nil
}

// handleAccountReadyNeedsHost 在账号模式 --ready 返回 needs_host 时，
// 向机器宿主读取最新提交范围并重新提交。
func handleAccountReadyNeedsHost(ctx context.Context, s *sys, x *executor, rawArgs []string, ref string, readyAct *agentrewire.CtlReviewReadyAction, res *agentrewire.CtlReviewActionResult) (*agentrewire.CtlReviewActionResult, error) {
	rv := res.GetReview()
	if rv == nil || rv.GetSourceBranch() == "" || rv.GetBaseBranch() == "" {
		var err error
		rv, err = getReviewForAccount(ctx, x, ref)
		if err != nil {
			return nil, err
		}
	}
	hostFP, hostPath, err := reviewHostTarget(res.GetRefusal(), rv)
	if err != nil {
		return nil, err
	}
	ac := newAccountChat(s, x, rawArgs)
	defer ac.Close()

	rng, err := ac.GitRange(ctx, hostFP, hostPath, rv.GetBaseBranch(), rv.GetSourceBranch(), false)
	if err != nil {
		return nil, accountErr(err)
	}
	readyAct.HeadSha = rng.GetHead()
	readyAct.BaseSha = roundBaseSHA(rng)
	readyAct.Commits = protoGitCommitsToCtl(rng.GetCommits())

	resp, err := postCtlProtoRequest(ctx, x, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
			Ref:    ref,
			Action: &agentrewire.CtlReviewAction_Ready{Ready: readyAct},
		}},
	}, nil, s.stderr)
	if err != nil {
		return nil, err
	}
	return resp.GetReviewAction(), nil
}

// handleAccountMergeNeedsHost 在账号模式 --merge 返回 needs_host 时，
// 先以 approved_head 与共享规则 sharedreview.CanMerge 校验审阅状态与宿主当前源分支头，
// 全部通过后才在机器宿主上执行 GIT_MERGE，再把 merged_sha 回传账号 server。
func handleAccountMergeNeedsHost(ctx context.Context, s *sys, x *executor, rawArgs []string, ref string, mergeAct *agentrewire.CtlReviewMergeAction, res *agentrewire.CtlReviewActionResult) (*agentrewire.CtlReviewActionResult, error) {
	rv := res.GetReview()
	if rv == nil || rv.GetSourceBranch() == "" || rv.GetBaseBranch() == "" || rv.GetStatus() == "" {
		var err error
		rv, err = getReviewForAccount(ctx, x, ref)
		if err != nil {
			return nil, err
		}
	}

	// 绝不拿 head_sha 替代 approved_head：未通过或缺少 approved_head 时不得触碰机器宿主。
	expected := strings.TrimSpace(rv.GetApprovedHead())
	ruleState := sharedreview.Review{
		SourceBranch: rv.GetSourceBranch(),
		Status:       rv.GetStatus(),
		ApprovedHead: expected,
	}
	if err := sharedreview.CanMerge(ruleState, expected); err != nil {
		return nil, err
	}
	if expected == "" {
		return nil, errors.New("review has no approved_head; cannot merge")
	}

	hostFP, hostPath, err := reviewHostTarget(res.GetRefusal(), rv)
	if err != nil {
		return nil, err
	}
	ac := newAccountChat(s, x, rawArgs)
	defer ac.Close()

	// 向机器宿主核对源分支当前头提交，再用共享规则 CanMerge 检查是否已被新提交推前。
	heads, err := ac.GitHeads(ctx, hostFP, hostPath)
	if err != nil {
		return nil, accountErr(err)
	}
	liveHead := ""
	for _, h := range heads.GetHeads() {
		if h.GetName() == rv.GetSourceBranch() {
			liveHead = strings.TrimSpace(h.GetSha())
			break
		}
	}
	if liveHead == "" {
		return nil, fmt.Errorf("source branch %q not found on host", rv.GetSourceBranch())
	}
	if err := sharedreview.CanMerge(ruleState, liveHead); err != nil {
		return nil, err
	}

	method := mergeAct.GetMethod()
	if method == "" {
		method = sharedreview.MergeSquash
	}
	title, body := sharedreview.MergeMessage(rv.GetTitle(), method, latestRoundCommits(rv))
	merged, err := ac.GitMerge(ctx, hostFP, &agentrewire.WorkspaceFsGitMergeRequest{
		Root:           hostPath,
		Base:           rv.GetBaseBranch(),
		Source:         rv.GetSourceBranch(),
		ExpectedSource: expected,
		Method:         method,
		Title:          title,
		Body:           body,
	})
	if err != nil {
		return nil, accountErr(err)
	}
	mergeAct.MergedSha = merged.GetMergedSha()

	resp, err := postCtlProtoRequest(ctx, x, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
			Ref:    ref,
			Action: &agentrewire.CtlReviewAction_Merge{Merge: mergeAct},
		}},
	}, nil, s.stderr)
	if err != nil {
		return nil, err
	}
	return resp.GetReviewAction(), nil
}

// prepareAccountOpenThread 在账号模式下决定 --comment 的锚点与代码/附件/说明片段：
// 账号 server 不接受空锚点，CLI 按与桌面端一致的优先级（代码优先于同名附件，attachment: 强制附件）
// 取回内容并校验行号范围，越界时直接拒绝而不发给 server。
func prepareAccountOpenThread(ctx context.Context, s *sys, x *executor, rawArgs []string, ref string, openAct *agentrewire.CtlReviewOpenThreadAction) error {
	anchor := strings.TrimSpace(openAct.GetAnchor())
	switch anchor {
	case "", sharedreview.AnchorCode, sharedreview.AnchorFileLine, sharedreview.AnchorNoteLine:
	default:
		return nil
	}

	rv, err := getReviewForAccount(ctx, x, ref)
	if err != nil {
		return err
	}
	side := strings.TrimSpace(openAct.GetSide())
	if side == "" {
		side = sharedreview.SideSource
	}
	startLine := int(openAct.GetStartLine())
	endLine := int(openAct.GetEndLine())
	if startLine > 0 && endLine == 0 {
		endLine = startLine
	}
	path := strings.TrimSpace(openAct.GetPath())

	switch anchor {
	case "", sharedreview.AnchorCode:
		if rv.GetSourceBranch() != "" {
			snippet, found, err := accountCodeLineSnippet(ctx, s, x, rawArgs, rv, path, side, startLine, endLine)
			if err != nil {
				return err
			}
			if found {
				openAct.Anchor = sharedreview.AnchorCode
				openAct.Side = side
				openAct.Snippet = snippet
				return nil
			}
		}
		if anchor == sharedreview.AnchorCode {
			return fmt.Errorf("file %q not found in review", path)
		}
		snippet, err := accountAttachmentLineSnippet(ctx, x, rv, path, side, startLine, endLine)
		if err != nil {
			return err
		}
		openAct.Anchor = sharedreview.AnchorFileLine
		openAct.Side = side
		openAct.Snippet = snippet
		return nil

	case sharedreview.AnchorFileLine:
		snippet, err := accountAttachmentLineSnippet(ctx, x, rv, path, side, startLine, endLine)
		if err != nil {
			return err
		}
		openAct.Side = side
		openAct.Snippet = snippet
		return nil

	case sharedreview.AnchorNoteLine:
		snippet, err := accountNoteLineSnippet(rv, side, startLine, endLine)
		if err != nil {
			return err
		}
		openAct.Side = side
		openAct.Snippet = snippet
		return nil
	}
	return nil
}

func accountCodeLineSnippet(ctx context.Context, s *sys, x *executor, rawArgs []string, rv *agentrewire.CtlReview, path, side string, startLine, endLine int) (string, bool, error) {
	ac := newAccountChat(s, x, rawArgs)
	defer ac.Close()

	commit := rv.GetHeadSha()
	host := rv.GetHost()
	hostKind := host.GetKind()
	if side == sharedreview.SideBase {
		// diff 的 base 侧是本轮 base_sha 与 head_sha 的 merge_base，而非 base_sha 本身；
		// range 查询失败直接报错，不回退到其它提交。
		cur := findCtlRound(rv, rv.GetRound())
		baseRef := ""
		headRef := ""
		if cur != nil {
			baseRef = strings.TrimSpace(cur.GetBaseSha())
			headRef = strings.TrimSpace(cur.GetHeadSha())
		}
		if baseRef == "" {
			baseRef = strings.TrimSpace(rv.GetBaseBranch())
		}
		if headRef == "" {
			headRef = strings.TrimSpace(rv.GetHeadSha())
		}
		if baseRef == "" || headRef == "" {
			return "", false, errors.New("cannot determine base and head commits for --side base")
		}
		switch hostKind {
		case sharedreview.HostMachine:
			rng, err := ac.GitRange(ctx, host.GetDeviceFingerprint(), host.GetPath(), baseRef, headRef, false)
			if err != nil {
				return "", false, accountErr(err)
			}
			commit = strings.TrimSpace(rng.GetMergeBase())
		case sharedreview.HostServer:
			mb, _, err := ac.ServerGitRange(ctx, rv.GetProject().GetId(), baseRef, headRef)
			if err != nil {
				return "", false, accountErr(err)
			}
			commit = strings.TrimSpace(mb)
		default:
			return "", false, errors.New("review host is not configured")
		}
		if commit == "" {
			return "", false, errors.New("could not determine merge base for --side base")
		}
	}

	var content []byte
	var exists, tooLarge bool
	switch hostKind {
	case sharedreview.HostMachine:
		resp, err := ac.GitFileAt(ctx, host.GetDeviceFingerprint(), host.GetPath(), commit, path)
		if err != nil {
			return "", false, accountErr(err)
		}
		content, exists, tooLarge = resp.GetContent(), resp.GetExists(), resp.GetTooLarge()
	case sharedreview.HostServer:
		var err error
		content, exists, tooLarge, err = ac.ServerGitFileAt(ctx, rv.GetProject().GetId(), commit, path)
		if err != nil {
			return "", false, accountErr(err)
		}
	default:
		return "", false, errors.New("review host is not configured")
	}

	if !exists {
		return "", false, nil
	}
	if tooLarge {
		return "", true, fmt.Errorf("file %q is too large to comment by line", path)
	}
	snippet, err := sharedreview.LineSnippet(string(content), path, startLine, endLine)
	if err != nil {
		return "", true, err
	}
	return snippet, true, nil
}

func accountAttachmentLineSnippet(ctx context.Context, x *executor, rv *agentrewire.CtlReview, name, side string, startLine, endLine int) (string, error) {
	round := rv.GetRound()
	if side == sharedreview.SideBase {
		round--
		if round < 1 {
			return "", errors.New("no previous round for --side base")
		}
	}
	att := findCtlRoundAttachment(rv, round, name)
	if att == nil {
		return "", fmt.Errorf("attachment %q not found in round %d", name, round)
	}
	notText := fmt.Errorf("attachment %q is not a text file that can be commented by line", name)
	if att.GetSize() > sharedreview.MaxTextAnchorBytes {
		return "", notText
	}
	raw, err := downloadAttachmentBytes(ctx, x, att.GetSha256())
	if err != nil {
		return "", err
	}
	// 与本机执行器（attachment_svc.ReadText）同一判定：MIME、体积上限、UTF-8 / NUL。
	if !sharedreview.IsTextAnchorable(att.GetMime(), raw) {
		return "", notText
	}
	return sharedreview.LineSnippet(string(raw), name, startLine, endLine)
}

func accountNoteLineSnippet(rv *agentrewire.CtlReview, side string, startLine, endLine int) (string, error) {
	round := rv.GetRound()
	if side == sharedreview.SideBase {
		round--
		if round < 1 {
			return "", errors.New("no previous round note for --side base")
		}
	}
	r := findCtlRound(rv, round)
	if r == nil || r.GetNote() == "" {
		return "", fmt.Errorf("round %d has no note", round)
	}
	return sharedreview.LineSnippet(r.GetNote(), "note", startLine, endLine)
}

func downloadAttachmentBytes(ctx context.Context, x *executor, ref string) ([]byte, error) {
	var buf bytes.Buffer
	var offset int64
	for {
		resp, err := postCtlProtoRequest(ctx, x, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_AttachmentGet{AttachmentGet: &agentrewire.CtlAttachmentGet{
				Ref:    ref,
				Offset: offset,
			}},
		}, nil, nil)
		if err != nil {
			return nil, err
		}
		g := resp.GetAttachmentGet()
		if g == nil {
			return nil, errors.New("executor returned an empty attachment_get response")
		}
		chunk := g.GetData()
		if len(chunk) > 0 {
			buf.Write(chunk)
			offset += int64(len(chunk))
		}
		if g.GetEof() || len(chunk) == 0 {
			break
		}
	}
	return buf.Bytes(), nil
}

func findCtlRound(rv *agentrewire.CtlReview, round int32) *agentrewire.CtlReviewRound {
	for _, r := range rv.GetRounds() {
		if r.GetRound() == round {
			return r
		}
	}
	return nil
}

func findCtlRoundAttachment(rv *agentrewire.CtlReview, round int32, name string) *agentrewire.CtlAttachment {
	r := findCtlRound(rv, round)
	if r == nil {
		return nil
	}
	for _, a := range r.GetAttachments() {
		if a.GetName() == name {
			return a
		}
	}
	return nil
}

// deliverReviewNotifications 在账号模式下把服务端交回的投递逐条经账号对端发往目标机器；
// 新开的会话立即通过 link_conversation 回传服务端。任一条投递失败时审阅改动仍保留，
// 返回的错误会明确说明改动已保存并附上失败原因（以非零退出码结束）。
func deliverReviewNotifications(ctx context.Context, s *sys, x *executor, rawArgs []string, rv *agentrewire.CtlReview, deliveries []*agentrewire.CtlReviewDelivery) error {
	if x.kind != execAccount || len(deliveries) == 0 {
		return nil
	}
	ac := newAccountChat(s, x, rawArgs)
	defer ac.Close()

	reviewRef := ""
	if rv != nil {
		reviewRef = rv.GetId()
	}

	var errs []string
	for _, d := range deliveries {
		dr, err := ac.DeliverReview(ctx, ctlaccount.ReviewDelivery{
			Role:              d.GetRole(),
			Conversation:      d.GetConversation(),
			DeviceFingerprint: d.GetDeviceFingerprint(),
			AgentSyncID:       d.GetAgentSyncId(),
			ProjectSyncID:     d.GetProjectSyncId(),
			Text:              d.GetText(),
			CommentID:         d.GetCommentId(),
		})
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if dr.Created && reviewRef != "" {
			linkResp, lerr := postCtlProtoRequest(ctx, x, &agentrewire.CtlRequest{
				Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
					Ref: reviewRef,
					Action: &agentrewire.CtlReviewAction_LinkConversation{LinkConversation: &agentrewire.CtlReviewLinkConversationAction{
						Role:              d.GetRole(),
						AgentSyncId:       d.GetAgentSyncId(),
						Conversation:      dr.ConversationID,
						DeviceFingerprint: dr.DeviceFingerprint,
					}},
				}},
			}, nil, nil)
			if lerr != nil {
				errs = append(errs, fmt.Sprintf("link new conversation %s: %v", dr.ConversationID, lerr))
				continue
			}
			if rerr := checkReviewRefusal(linkResp.GetReviewAction()); rerr != nil {
				errs = append(errs, fmt.Sprintf("link new conversation %s: %v", dr.ConversationID, rerr))
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("review change was saved, but delivering notification failed: %s", strings.Join(errs, "; "))
	}
	return nil
}
