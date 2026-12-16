package ctlcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

const (
	ctlCallerHeader     = "Agentre-Ctl-Caller"
	ctlCommandHeader    = "Agentre-Ctl-Command"
	ctlCallerInfoHeader = "Agentre-Ctl-Caller-Info"
)

func isReviewResource(word string) bool {
	w := strings.ToLower(word)
	return w == "review" || w == "reviews"
}

func isAttachmentResource(word string) bool {
	w := strings.ToLower(word)
	return w == "attachment" || w == "attachments"
}

// ── HTTP 调用辅助 ────────────────────────────────────────────────────────────

func postCtlProtoRequest(ctx context.Context, x *executor, req *agentrewire.CtlRequest, headers map[string]string, stderr io.Writer) (*agentrewire.CtlResponse, error) {
	body, err := protojson.Marshal(req)
	if err != nil {
		return nil, err
	}
	if stderr != nil {
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			Got1xxResponse: func(code int, header textproto.MIMEHeader) error {
				if code == http.StatusProcessing {
					if line := waitingLine(header.Get(approvalPendingHeader)); line != "" {
						_, _ = fmt.Fprintln(stderr, line)
					}
				}
				return nil
			},
		})
	}
	var raw []byte
	if x.kind == execAccount {
		raw, err = x.acct.PostRaw(ctx, accountResourcesPath, body)
	} else {
		raw, err = postEndpointWithHeaders(ctx, x, body, headers)
	}
	if err != nil {
		return nil, err
	}
	var resp agentrewire.CtlResponse
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &resp, nil
}

func postEndpointWithHeaders(ctx context.Context, x *executor, body []byte, headers map[string]string) ([]byte, error) {
	if len(headers) == 0 {
		return x.ep.PostRaw(ctx, resourcesPath, body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, x.ep.Base+resourcesPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+x.ep.Token)
	httpReq.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		if v != "" {
			httpReq.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return raw, nil
	}
	var errBody struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &errBody) == nil && errBody.Error != "" {
		return nil, errors.New(errBody.Error)
	}
	msg := strings.TrimSpace(string(raw))
	if msg == "" {
		msg = resp.Status
	}
	return nil, errors.New(msg)
}

// headerCommandLine 是进请求头的命令行原文：HTTP 头不许带控制字符（多行 --body 的换行会让
// 请求在发出前就失败），含控制字符的参数改写成 shell 的 $'…' 形式，审批卡上照样看得出换行。
func headerCommandLine(args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, "agrctl")
	for _, a := range args {
		a = redactSecret(a)
		if strings.IndexFunc(a, isHeaderControl) < 0 {
			parts = append(parts, shellQuote(a))
			continue
		}
		var b strings.Builder
		b.WriteString("$'")
		for _, r := range a {
			switch r {
			case '\\', '\'':
				b.WriteByte('\\')
				b.WriteRune(r)
			case '\n':
				b.WriteString(`\n`)
			case '\r':
				b.WriteString(`\r`)
			case '\t':
				b.WriteString(`\t`)
			default:
				if isHeaderControl(r) {
					fmt.Fprintf(&b, `\x%02x`, r)
				} else {
					b.WriteRune(r)
				}
			}
		}
		b.WriteByte('\'')
		parts = append(parts, b.String())
	}
	return strings.Join(parts, " ")
}

func isHeaderControl(r rune) bool {
	return (r < 0x20 && r != '\t') || r == 0x7f
}

func reviewCallerHeaders(x *executor, s *sys, rawArgs []string) map[string]string {
	if x.kind == execAccount {
		return nil
	}
	h := map[string]string{
		ctlCommandHeader: headerCommandLine(rawArgs),
	}
	switch {
	case x.kind == execSession:
		h[ctlCallerHeader] = "session"
	case isHuman(s):
		h[ctlCallerHeader] = "human"
	default:
		h[ctlCallerHeader] = "external"
		if info := reportCaller(); info != nil {
			if raw, err := json.Marshal(map[string]any{
				"parentProcess": info.GetParentProcess(),
				"pid":           info.GetPid(),
				"workingDir":    info.GetCwd(),
			}); err == nil {
				h[ctlCallerInfoHeader] = string(raw)
			}
		}
	}
	return h
}

// ── list reviews ─────────────────────────────────────────────────────────────

var listReviewsFlags = append([]*flagDef{
	{name: "project", value: "<project>", usage: "filter by project (name, path, id or sync id)"},
	{name: "status", value: "<s[,s]>", usage: "filter by status (pending, changes, approved, merged, closed)"},
}, outputFlagNames...)

func resolveReviewProjectDoc(cat *catalog, ref string) (*agentrewire.CtlProject, string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, "", usageErrorf("empty project reference")
	}
	items, err := cat.list(kindProject.kind)
	if err != nil {
		return nil, "", err
	}
	for _, it := range items {
		if p := it.GetProject(); p != nil && p.GetSyncId() != "" && p.GetSyncId() == ref {
			return p, p.GetSyncId(), nil
		}
	}
	it, err := cat.locate(kindProject, ref)
	if err != nil {
		return nil, "", err
	}
	p := it.GetProject()
	id := p.GetSyncId()
	if id == "" {
		id = strconv.FormatInt(p.GetId(), 10)
	}
	return p, id, nil
}

func resolveReviewProject(cat *catalog, ref string) (string, string, error) {
	p, id, err := resolveReviewProjectDoc(cat, ref)
	if err != nil {
		return "", "", err
	}
	return id, p.GetName(), nil
}

func resolveReviewAgent(cat *catalog, ref string) (string, string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", "", usageErrorf("empty agent reference")
	}
	items, err := cat.list(kindAgent.kind)
	if err != nil {
		return "", "", err
	}
	for _, it := range items {
		if a := it.GetAgent(); a != nil && a.GetSyncId() != "" && a.GetSyncId() == ref {
			return a.GetSyncId(), a.GetName(), nil
		}
	}
	it, err := cat.locate(kindAgent, ref)
	if err != nil {
		return "", "", err
	}
	a := it.GetAgent()
	if a.GetSyncId() == "" {
		return "", "", fmt.Errorf("agent %q has no sync id", a.GetName())
	}
	return a.GetSyncId(), a.GetName(), nil
}

func flagOccurrenceAt(p parsedArgs, name string) int {
	for _, o := range p.flags {
		if o.def.name == name {
			return o.at
		}
	}
	return -1
}

func runListReviews(args []string, s *sys) error {
	p, err := parseArgs(args, listReviewsFlags)
	if err != nil {
		return err
	}
	if len(p.positional) > 0 {
		return usageErrorf("unexpected argument %q", p.positional[0])
	}
	asJSON, err := wantJSON(p)
	if err != nil {
		return err
	}
	x, err := selectExecutor(s, "", "")
	if err != nil {
		return err
	}
	projRef := strings.TrimSpace(last(p, "project"))
	if projRef != "" {
		cat := newCatalog(x, append([]string{"list", "reviews"}, args...))
		if at := flagOccurrenceAt(p, "project"); at >= 0 {
			cat.from(at)
		}
		projRef, _, err = resolveReviewProject(cat, projRef)
		if err != nil {
			return err
		}
	}
	resp, err := postCtlProtoRequest(context.Background(), x, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_List{List: &agentrewire.CtlListRequest{
			Kind:    agentrewire.CtlKind_CTL_KIND_REVIEW,
			Project: projRef,
			Status:  last(p, "status"),
		}},
	}, nil, nil)
	if err != nil {
		return err
	}
	items := resp.GetList().GetItems()
	if asJSON {
		views := make([]map[string]any, 0, len(items))
		for _, it := range items {
			if rv := it.GetReview(); rv != nil {
				views = append(views, reviewJSONView(rv, false))
			}
		}
		return printJSON(s.stdout, views)
	}
	rows := make([][]string, 0, len(items))
	for _, it := range items {
		rv := it.GetReview()
		if rv == nil {
			continue
		}
		proj := rv.GetProject().GetName()
		if proj == "" {
			proj = rv.GetProject().GetId()
		}
		branch := "(no code)"
		if rv.GetSourceBranch() != "" {
			branch = rv.GetSourceBranch() + " -> " + rv.GetBaseBranch()
		}
		rows = append(rows, []string{
			formatReviewRef(rv),
			proj,
			rv.GetStatus(),
			fmt.Sprintf("r%d", rv.GetRound()),
			branch,
			rv.GetTitle(),
		})
	}
	return printTable(s.stdout, []string{"REF", "PROJECT", "STATUS", "ROUND", "BRANCH", "TITLE"}, rows)
}

// ── get review ───────────────────────────────────────────────────────────────

var getReviewFlags = append([]*flagDef{
	{name: "unresolved", usage: "show only unresolved threads"},
}, outputFlagNames...)

func runGetReview(args []string, s *sys) error {
	p, err := parseArgs(args, getReviewFlags)
	if err != nil {
		return err
	}
	asJSON, err := wantJSON(p)
	if err != nil {
		return err
	}
	if len(p.positional) != 1 {
		return usageErrorf("get review needs exactly one <ref>")
	}
	unresolvedOnly := p.on("unresolved")
	x, err := selectExecutor(s, "", "")
	if err != nil {
		return err
	}
	resp, err := postCtlProtoRequest(context.Background(), x, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Get{Get: &agentrewire.CtlGetRequest{
			Kind: agentrewire.CtlKind_CTL_KIND_REVIEW,
			Ref:  p.positional[0],
		}},
	}, nil, nil)
	if err != nil {
		return err
	}
	rv := resp.GetGet().GetResource().GetReview()
	if rv == nil {
		return fmt.Errorf("review %q not found", p.positional[0])
	}
	if asJSON {
		return printJSON(s.stdout, reviewJSONView(rv, unresolvedOnly))
	}
	printReviewDetail(s.stdout, rv, unresolvedOnly)
	return nil
}

func formatReviewRef(rv *agentrewire.CtlReview) string {
	short := rv.GetShortId()
	if short == "" {
		short = sharedreview.ShortID(rv.GetId())
	}
	if rv.GetNumber() > 0 && short != "" {
		return fmt.Sprintf("#%d (%s)", rv.GetNumber(), short)
	}
	if rv.GetNumber() > 0 {
		return fmt.Sprintf("#%d", rv.GetNumber())
	}
	return short
}

func printReviewDetail(w io.Writer, rv *agentrewire.CtlReview, unresolvedOnly bool) {
	// Header
	_, _ = fmt.Fprintf(w, "%s  %s\n", formatReviewRef(rv), rv.GetTitle())
	proj := rv.GetProject().GetName()
	if proj == "" {
		proj = rv.GetProject().GetId()
	}
	branch := "(no code)"
	if rv.GetSourceBranch() != "" {
		branch = fmt.Sprintf("%s -> %s", rv.GetSourceBranch(), rv.GetBaseBranch())
	}
	_, _ = fmt.Fprintf(w, "Status: %s  |  Round: %d  |  Project: %s  |  Branch: %s\n",
		rv.GetStatus(), rv.GetRound(), proj, branch)
	if len(rv.GetReviewers()) > 0 {
		parts := make([]string, 0, len(rv.GetReviewers()))
		for _, r := range rv.GetReviewers() {
			label := r.GetAgentName()
			if label == "" {
				label = r.GetKind()
			}
			if r.GetVerdict() != "" {
				label += fmt.Sprintf(" (%s r%d)", r.GetVerdict(), r.GetVerdictRound())
			}
			parts = append(parts, label)
		}
		_, _ = fmt.Fprintf(w, "Reviewers: %s\n", strings.Join(parts, ", "))
	}

	// Rounds
	if len(rv.GetRounds()) > 0 {
		_, _ = fmt.Fprintln(w, "\nRounds:")
		for _, rd := range rv.GetRounds() {
			_, _ = fmt.Fprintf(w, "  Round %d", rd.GetRound())
			if rd.GetHeadSha() != "" {
				sha := rd.GetHeadSha()
				if len(sha) > 8 {
					sha = sha[:8]
				}
				_, _ = fmt.Fprintf(w, " (%s)", sha)
			}
			_, _ = fmt.Fprintln(w)
			if note := strings.TrimSpace(rd.GetNote()); note != "" {
				for _, line := range strings.Split(note, "\n") {
					_, _ = fmt.Fprintf(w, "    %s\n", line)
				}
			}
			if len(rd.GetAttachments()) > 0 {
				_, _ = fmt.Fprintln(w, "    Attachments:")
				for _, a := range rd.GetAttachments() {
					_, _ = fmt.Fprintf(w, "      - %s [%s] (%d B)\n", a.GetName(), a.GetId(), a.GetSize())
				}
			}
			if len(rd.GetChecklist()) > 0 {
				_, _ = fmt.Fprintln(w, "    Checklist:")
				for _, item := range rd.GetChecklist() {
					mark := ""
					if item.GetMark() != "" {
						mark = " [" + item.GetMark() + "]"
					}
					_, _ = fmt.Fprintf(w, "      - (%s) %s: %s%s\n", item.GetState(), item.GetId(), item.GetTitle(), mark)
					if item.GetReason() != "" {
						_, _ = fmt.Fprintf(w, "        reason: %s\n", item.GetReason())
					}
				}
			}
		}
	}

	// Summary comments
	if len(rv.GetComments()) > 0 {
		_, _ = fmt.Fprintln(w, "\nComments:")
		for _, c := range rv.GetComments() {
			_, _ = fmt.Fprintf(w, "  %s: %s\n", commentActorLabel(c), c.GetBody())
			printCommentAttachments(w, "    ", c.GetAttachments())
		}
	}

	// Threads
	var threads []*agentrewire.CtlReviewThread
	for _, th := range rv.GetThreads() {
		if unresolvedOnly && th.GetResolved() {
			continue
		}
		threads = append(threads, th)
	}
	if len(threads) > 0 {
		_, _ = fmt.Fprintln(w, "\nThreads:")
		for _, th := range threads {
			state := "open"
			if th.GetResolved() {
				state = "resolved"
			}
			if th.GetDraft() {
				state = "draft"
			}
			shortID := sharedreview.ShortID(th.GetId())
			_, _ = fmt.Fprintf(w, "  %s [%s] %s\n", formatThreadLocation(th), shortID, state)
			if snip := strings.TrimSpace(th.GetSnippet()); snip != "" {
				for _, line := range strings.Split(snip, "\n") {
					_, _ = fmt.Fprintf(w, "    | %s\n", line)
				}
			}
			for _, c := range th.GetComments() {
				_, _ = fmt.Fprintf(w, "    %s: %s\n", commentActorLabel(c), c.GetBody())
				printCommentAttachments(w, "      ", c.GetAttachments())
			}
		}
	}
}

func formatThreadLocation(th *agentrewire.CtlReviewThread) string {
	switch th.GetAnchor() {
	case sharedreview.AnchorChecklist:
		return "item:" + th.GetItemId()
	case sharedreview.AnchorImage:
		return fmt.Sprintf("%s@%.1f,%.1f", th.GetPath(), th.GetX(), th.GetY())
	case sharedreview.AnchorFile:
		return th.GetPath()
	case sharedreview.AnchorNoteLine:
		return "note:" + formatLineRange(th.GetStartLine(), th.GetEndLine())
	default:
		loc := th.GetPath()
		if th.GetStartLine() > 0 {
			loc += ":" + formatLineRange(th.GetStartLine(), th.GetEndLine())
		}
		if th.GetSide() == sharedreview.SideBase {
			loc += " (base)"
		}
		return loc
	}
}

func formatLineRange(start, end int32) string {
	if end > start {
		return fmt.Sprintf("%d-%d", start, end)
	}
	return fmt.Sprintf("%d", start)
}

func commentActorLabel(c *agentrewire.CtlReviewComment) string {
	if c.GetActorName() != "" {
		return c.GetActorName()
	}
	if c.GetActorKind() != "" {
		return c.GetActorKind()
	}
	return "user"
}

func printCommentAttachments(w io.Writer, indent string, atts []*agentrewire.CtlAttachment) {
	for _, a := range atts {
		_, _ = fmt.Fprintf(w, "%s[attachment: %s (%s)]\n", indent, a.GetName(), a.GetId())
	}
}

func reviewJSONView(rv *agentrewire.CtlReview, unresolvedOnly bool) map[string]any {
	cp := rv
	if unresolvedOnly && len(rv.GetThreads()) > 0 {
		clone := proto.Clone(rv).(*agentrewire.CtlReview)
		var filtered []*agentrewire.CtlReviewThread
		for _, th := range clone.GetThreads() {
			if !th.GetResolved() {
				filtered = append(filtered, th)
			}
		}
		clone.Threads = filtered
		cp = clone
	}
	raw, _ := (protojson.MarshalOptions{EmitUnpopulated: false}).Marshal(cp)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return m
}

// ── create review ────────────────────────────────────────────────────────────

var createReviewFlags = []*flagDef{
	{name: "title", value: "<title>", usage: "review title"},
	{name: "note", value: "<text|->", usage: "delivery note (Markdown; - reads stdin)"},
	{name: "note-file", value: "<file|->", usage: "read delivery note from file (- for stdin)"},
	{name: "body", value: "<text|->", usage: "alias of --note"},
	{name: "body-file", value: "<file|->", usage: "alias of --note-file"},
	{name: "base", value: "<branch>", usage: "base branch (default: project default branch)"},
	{name: "source", value: "<branch>", usage: "source branch (default: current branch)"},
	{name: "project", value: "<project>", usage: "project (required outside a session)"},
	{name: "reviewer", value: "<agent>", repeat: true, usage: "reviewer agent (repeatable)"},
	{name: "issue", value: "<n>", usage: "linked board issue number"},
	{name: "no-code", usage: "create a review without a code branch"},
	{name: "attach", value: "<file>", repeat: true, usage: "attach a file (repeatable)"},
	{name: "checklist", value: "<file|->", usage: "JSON array of checklist items (- for stdin)"},
}

func runCreateReview(rawArgs, args []string, s *sys) error {
	p, err := parseArgs(args, createReviewFlags)
	if err != nil {
		return err
	}
	if len(p.positional) > 0 {
		return usageErrorf("unexpected argument %q", p.positional[0])
	}
	noCode := p.on("no-code")
	base := strings.TrimSpace(last(p, "base"))
	source := strings.TrimSpace(last(p, "source"))
	if noCode && (base != "" || source != "") {
		return usageErrorf("--no-code cannot be combined with --source or --base")
	}

	stdinUsed := false
	note, err := resolveNoteOrBody(p, s.stdin, &stdinUsed, "note", "note-file", "body", "body-file")
	if err != nil {
		return err
	}
	checklist, _, err := resolveChecklistFlag(p, s.stdin, &stdinUsed)
	if err != nil {
		return err
	}

	x, err := selectExecutor(s, "", "")
	if err != nil {
		return err
	}
	if err := x.refuseExternal(s, "creating a review"); err != nil {
		return err
	}
	proj := strings.TrimSpace(last(p, "project"))
	if x.kind != execSession && proj == "" {
		return usageErrorf("--project is required outside an Agentre session")
	}
	if x.kind == execAccount && !noCode && source == "" {
		return usageErrorf("in account mode, pass --source <branch> or --no-code")
	}

	cat := newCatalog(x, rawArgs)
	var projDoc *agentrewire.CtlReviewProject
	var projItem *agentrewire.CtlProject
	if proj != "" {
		if at := flagOccurrenceAt(p, "project"); at >= 0 {
			cat.from(at)
		}
		var projSyncID string
		projItem, projSyncID, err = resolveReviewProjectDoc(cat, proj)
		if err != nil {
			return err
		}
		projDoc = &agentrewire.CtlReviewProject{Id: projSyncID, Name: projItem.GetName()}
	}
	var reviewers []*agentrewire.CtlReviewReviewer
	for _, occ := range p.flags {
		if occ.def.name != "reviewer" {
			continue
		}
		r := strings.TrimSpace(occ.value)
		if r == "" {
			continue
		}
		if strings.EqualFold(r, "user") || strings.EqualFold(r, "me") {
			reviewers = append(reviewers, &agentrewire.CtlReviewReviewer{Kind: sharedreview.ActorUser})
			continue
		}
		cat.from(occ.at)
		agSyncID, agName, err := resolveReviewAgent(cat, r)
		if err != nil {
			return err
		}
		reviewers = append(reviewers, &agentrewire.CtlReviewReviewer{
			Kind:        sharedreview.ActorAgent,
			AgentSyncId: agSyncID,
			AgentName:   agName,
		})
	}

	atts, err := uploadReviewAttachments(context.Background(), x, p.values("attach"), sharedreview.MaxRoundAttachments)
	if err != nil {
		return err
	}

	doc := &agentrewire.CtlReview{
		Title:        strings.TrimSpace(last(p, "title")),
		Project:      projDoc,
		Reviewers:    reviewers,
		SourceBranch: source,
		BaseBranch:   base,
		Rounds: []*agentrewire.CtlReviewRound{{
			Round:       1,
			Note:        note,
			Attachments: atts,
			Checklist:   checklist,
		}},
	}
	if !noCode {
		// 带代码时设置 host 提示，便于执行者在 --source / --base 省略时自动推断当前分支。
		doc.Host = &agentrewire.CtlReviewHost{Kind: sharedreview.HostMachine}
	}
	if iss := strings.TrimSpace(last(p, "issue")); iss != "" {
		if x.kind == execAccount && isLocalIssueNumber(iss) {
			return usageErrorf("--issue %q is a local desktop issue number; in account mode pass the issue's sync id instead", iss)
		}
		doc.Issue = &agentrewire.CtlReviewIssue{Id: iss}
	}

	ctx := context.Background()
	resp, err := postCtlProtoRequest(ctx, x, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
			Action: &agentrewire.CtlReviewAction_Create{Create: &agentrewire.CtlReviewCreateAction{Review: doc}},
		}},
	}, reviewCallerHeaders(x, s, rawArgs), s.stderr)
	if err != nil {
		return err
	}
	res := resp.GetReviewAction()
	if x.kind == execAccount && isNeedsHostRefusal(res) {
		res, err = handleAccountCreateNeedsHost(ctx, s, x, rawArgs, doc, projItem, res)
		if err != nil {
			return err
		}
	}
	if err := checkReviewRefusal(res); err != nil {
		return err
	}
	rv := res.GetReview()
	_, _ = fmt.Fprintf(s.stdout, "review %s created\n", formatReviewRef(rv))
	return deliverReviewNotifications(ctx, s, x, rawArgs, rv, res.GetDeliveries())
}

// ── update review ────────────────────────────────────────────────────────────

var updateReviewFlags = []*flagDef{
	// 动作 flag（每次调用恰好一个）
	{name: "ready", usage: "deliver a new round and request re-review"},
	{name: "close", usage: "close the review"},
	{name: "reopen", usage: "reopen a closed review"},
	{name: "merge", value: "<squash|merge>", usage: "merge an approved review (default: squash)"},
	{name: "submit", value: "<changes|approve>", usage: "submit a review verdict"},
	{name: "comment", value: "<location>", usage: "open a thread at location, or plain comment if omitted"},
	{name: "reply", value: "<thread>", usage: "reply to an existing thread"},
	{name: "mark", value: "<item>=approved|changes", usage: "mark a checklist item"},
	{name: "resolve", value: "<thread>", usage: "resolve a thread"},
	{name: "unresolve", value: "<thread>", usage: "reopen a resolved thread"},
	// 附属参数
	{name: "note", value: "<text|->", usage: "round note for --ready (- reads stdin)"},
	{name: "note-file", value: "<file|->", usage: "read round note from file"},
	{name: "body", value: "<text|->", usage: "comment/reply/submit body (- reads stdin)"},
	{name: "body-file", value: "<file|->", usage: "read body from file"},
	{name: "side", value: "<base|source>", usage: "comment side (base or source)"},
	{name: "fixer", value: "<agent>", usage: "fixer agent for --submit changes"},
	{name: "attach", value: "<file>", repeat: true, usage: "attach a file (repeatable)"},
	{name: "remove-attach", value: "<name>", repeat: true, usage: "remove an attachment in --ready (repeatable)"},
	{name: "checklist", value: "<file|->", usage: "JSON array of checklist items for --ready (- for stdin)"},
}

// normalizeOptionalUpdateFlags 把无值裸写的 --merge / --comment 改写为 --merge=squash / --comment=，
// 以便沿用统一的 parseArgs。
func normalizeOptionalUpdateFlags(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			out = append(out, args[i:]...)
			break
		}
		if a == "--merge" {
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				out = append(out, "--merge=squash")
				continue
			}
		}
		if a == "--comment" {
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				out = append(out, "--comment=")
				continue
			}
		}
		out = append(out, a)
	}
	return out
}

func runUpdateReview(rawArgs, args []string, s *sys) error {
	p, err := parseArgs(normalizeOptionalUpdateFlags(args), updateReviewFlags)
	if err != nil {
		return err
	}
	if len(p.positional) != 1 {
		return usageErrorf("update review needs exactly one <ref>")
	}
	ref := p.positional[0]

	actionNames := []string{"ready", "close", "reopen", "merge", "submit", "comment", "reply", "mark", "resolve", "unresolve"}
	var chosen []string
	for _, name := range actionNames {
		if p.has(name) {
			chosen = append(chosen, name)
		}
	}
	if len(chosen) == 0 {
		return usageErrorf("update review requires one action (--ready, --close, --reopen, --merge, --submit, --comment, --reply, --mark, --resolve, --unresolve)")
	}
	if len(chosen) > 1 {
		return usageErrorf("update review takes exactly one action per call (got --%s and --%s)", chosen[0], chosen[1])
	}
	action := chosen[0]

	if err := validateUpdateFlagsForAction(action, p); err != nil {
		return err
	}
	if action == "ready" {
		if err := validateReadyAttachmentFlags(p); err != nil {
			return err
		}
	}

	stdinUsed := false
	x, err := selectExecutor(s, "", "")
	if err != nil {
		return err
	}
	if err := x.refuseExternal(s, "updating a review"); err != nil {
		return err
	}

	actReq := &agentrewire.CtlReviewAction{Ref: ref}
	switch action {
	case "ready":
		note, err := resolveNoteOrBody(p, s.stdin, &stdinUsed, "note", "note-file", "body", "body-file")
		if err != nil {
			return err
		}
		checklist, clSet, err := resolveChecklistFlag(p, s.stdin, &stdinUsed)
		if err != nil {
			return err
		}
		atts, err := uploadReviewAttachments(context.Background(), x, p.values("attach"), sharedreview.MaxRoundAttachments)
		if err != nil {
			return err
		}
		actReq.Action = &agentrewire.CtlReviewAction_Ready{Ready: &agentrewire.CtlReviewReadyAction{
			Note:              note,
			Attachments:       atts,
			RemoveAttachments: p.values("remove-attach"),
			Checklist:         checklist,
			ChecklistSet:      clSet,
		}}
	case "close":
		actReq.Action = &agentrewire.CtlReviewAction_Close{Close: &agentrewire.CtlReviewCloseAction{}}
	case "reopen":
		actReq.Action = &agentrewire.CtlReviewAction_Reopen{Reopen: &agentrewire.CtlReviewReopenAction{}}
	case "merge":
		method := strings.TrimSpace(last(p, "merge"))
		if method == "" {
			method = sharedreview.MergeSquash
		}
		if method != sharedreview.MergeSquash && method != sharedreview.MergeCommit {
			return usageErrorf("invalid --merge method %q (want squash or merge)", method)
		}
		actReq.Action = &agentrewire.CtlReviewAction_Merge{Merge: &agentrewire.CtlReviewMergeAction{Method: method}}
	case "submit":
		verdict := strings.TrimSpace(last(p, "submit"))
		if verdict != sharedreview.VerdictChanges && verdict != sharedreview.VerdictApprove {
			return usageErrorf("invalid --submit verdict %q (want changes or approve)", verdict)
		}
		body, err := resolveNoteOrBody(p, s.stdin, &stdinUsed, "body", "body-file")
		if err != nil {
			return err
		}
		fixerSyncID := ""
		if fixer := strings.TrimSpace(last(p, "fixer")); fixer != "" {
			cat := newCatalog(x, rawArgs)
			if at := flagOccurrenceAt(p, "fixer"); at >= 0 {
				cat.from(at)
			}
			fixerSyncID, _, err = resolveReviewAgent(cat, fixer)
			if err != nil {
				return err
			}
		}
		atts, err := uploadReviewAttachments(context.Background(), x, p.values("attach"), sharedreview.MaxCommentAttachments)
		if err != nil {
			return err
		}
		actReq.Action = &agentrewire.CtlReviewAction_Submit{Submit: &agentrewire.CtlReviewSubmitAction{
			Verdict:     verdict,
			Summary:     body,
			FixAgent:    fixerSyncID,
			Attachments: atts,
		}}
	case "comment":
		body, err := resolveNoteOrBody(p, s.stdin, &stdinUsed, "body", "body-file")
		if err != nil {
			return err
		}
		// 评论可以只有附件没有文字。
		if strings.TrimSpace(body) == "" && len(p.values("attach")) == 0 {
			return usageErrorf("--comment requires --body (or --body-file) or --attach")
		}
		loc := strings.TrimSpace(last(p, "comment"))
		side := strings.TrimSpace(last(p, "side"))
		if side != "" && side != sharedreview.SideBase && side != sharedreview.SideSource {
			return usageErrorf("invalid --side %q (want base or source)", side)
		}
		var openAct *agentrewire.CtlReviewOpenThreadAction
		if loc == "" {
			if side != "" {
				return usageErrorf("--side cannot be used with a plain comment (no location)")
			}
		} else {
			openAct, err = parseCommentLocation(loc, side)
			if err != nil {
				return err
			}
		}
		if openAct != nil && x.kind == execAccount {
			if err := prepareAccountOpenThread(context.Background(), s, x, rawArgs, ref, openAct); err != nil {
				return err
			}
		}
		atts, err := uploadReviewAttachments(context.Background(), x, p.values("attach"), sharedreview.MaxCommentAttachments)
		if err != nil {
			return err
		}
		if openAct == nil {
			actReq.Action = &agentrewire.CtlReviewAction_Comment{Comment: &agentrewire.CtlReviewCommentAction{
				Body:        body,
				Attachments: atts,
			}}
		} else {
			openAct.Body = body
			openAct.Attachments = atts
			actReq.Action = &agentrewire.CtlReviewAction_OpenThread{OpenThread: openAct}
		}
	case "reply":
		threadRef := strings.TrimSpace(last(p, "reply"))
		body, err := resolveNoteOrBody(p, s.stdin, &stdinUsed, "body", "body-file")
		if err != nil {
			return err
		}
		if strings.TrimSpace(body) == "" && len(p.values("attach")) == 0 {
			return usageErrorf("--reply requires --body (or --body-file) or --attach")
		}
		atts, err := uploadReviewAttachments(context.Background(), x, p.values("attach"), sharedreview.MaxCommentAttachments)
		if err != nil {
			return err
		}
		actReq.Action = &agentrewire.CtlReviewAction_Reply{Reply: &agentrewire.CtlReviewReplyAction{
			Thread:      threadRef,
			Body:        body,
			Attachments: atts,
		}}
	case "mark":
		rawMark := last(p, "mark")
		itemID, markVal, ok := strings.Cut(rawMark, "=")
		itemID = strings.TrimSpace(itemID)
		markVal = strings.TrimSpace(markVal)
		if !ok || itemID == "" || (markVal != sharedreview.MarkApproved && markVal != sharedreview.MarkChanges) {
			return usageErrorf("invalid --mark %q (want <item>=approved|changes)", rawMark)
		}
		actReq.Action = &agentrewire.CtlReviewAction_Mark{Mark: &agentrewire.CtlReviewMarkAction{
			Item: itemID,
			Mark: markVal,
		}}
	case "resolve":
		actReq.Action = &agentrewire.CtlReviewAction_Resolve{Resolve: &agentrewire.CtlReviewResolveAction{
			Thread:   strings.TrimSpace(last(p, "resolve")),
			Resolved: true,
		}}
	case "unresolve":
		actReq.Action = &agentrewire.CtlReviewAction_Resolve{Resolve: &agentrewire.CtlReviewResolveAction{
			Thread:   strings.TrimSpace(last(p, "unresolve")),
			Resolved: false,
		}}
	}

	ctx := context.Background()
	resp, err := postCtlProtoRequest(ctx, x, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: actReq},
	}, reviewCallerHeaders(x, s, rawArgs), s.stderr)
	if err != nil {
		return err
	}
	res := resp.GetReviewAction()
	if x.kind == execAccount && isNeedsHostRefusal(res) {
		switch a := actReq.GetAction().(type) {
		case *agentrewire.CtlReviewAction_Ready:
			res, err = handleAccountReadyNeedsHost(ctx, s, x, rawArgs, ref, a.Ready, res)
		case *agentrewire.CtlReviewAction_Merge:
			res, err = handleAccountMergeNeedsHost(ctx, s, x, rawArgs, ref, a.Merge, res)
		}
		if err != nil {
			return err
		}
	}
	if err := checkReviewRefusal(res); err != nil {
		return err
	}
	outRef := ref
	if res.GetReview() != nil {
		outRef = formatReviewRef(res.GetReview())
	}
	if action == "merge" {
		_, _ = fmt.Fprintf(s.stdout, "review %s merged\n", outRef)
		if rv := res.GetReview(); rv != nil && rv.GetUpstreamState() == sharedreview.UpstreamFailed {
			reason := strings.TrimSpace(rv.GetUpstreamError())
			if reason == "" {
				reason = "unknown error"
			}
			_, _ = fmt.Fprintf(s.stderr, "Warning: merged, but pushing to the upstream failed: %s\n", reason)
		}
		return deliverReviewNotifications(ctx, s, x, rawArgs, res.GetReview(), res.GetDeliveries())
	}
	_, _ = fmt.Fprintf(s.stdout, "review %s updated (%s)\n", outRef, action)
	return deliverReviewNotifications(ctx, s, x, rawArgs, res.GetReview(), res.GetDeliveries())
}

// validateReadyAttachmentFlags 拒绝同一附件同时出现在 --attach 与 --remove-attach：
// 同名附件重新上传就是它的新版本，不需要先拿掉；在传输前给出具体原因。
func validateReadyAttachmentFlags(p parsedArgs) error {
	attached := make(map[string]struct{}, len(p.values("attach")))
	for _, path := range p.values("attach") {
		attached[strings.TrimSpace(filepath.Base(path))] = struct{}{}
	}
	for _, raw := range p.values("remove-attach") {
		name := strings.TrimSpace(raw)
		if _, clash := attached[name]; clash {
			return usageErrorf("attachment %q is both --attach and --remove-attach; omit --remove-attach — --attach with the same name already replaces it", name)
		}
	}
	return nil
}

func validateUpdateFlagsForAction(action string, p parsedArgs) error {
	allowed := map[string]map[string]bool{
		"ready":     {"ready": true, "note": true, "note-file": true, "body": true, "body-file": true, "checklist": true, "attach": true, "remove-attach": true},
		"close":     {"close": true},
		"reopen":    {"reopen": true},
		"merge":     {"merge": true},
		"submit":    {"submit": true, "body": true, "body-file": true, "attach": true, "fixer": true},
		"comment":   {"comment": true, "side": true, "body": true, "body-file": true, "attach": true},
		"reply":     {"reply": true, "body": true, "body-file": true, "attach": true},
		"mark":      {"mark": true},
		"resolve":   {"resolve": true},
		"unresolve": {"unresolve": true},
	}[action]
	for _, occ := range p.flags {
		if !allowed[occ.def.name] {
			return usageErrorf("flag --%s cannot be combined with --%s", occ.def.name, action)
		}
	}
	return nil
}

// ── 位置、正文与完成清单解析 ─────────────────────────────────────────────────

func parseCommentLocation(loc, side string) (*agentrewire.CtlReviewOpenThreadAction, error) {
	if itemID, ok := strings.CutPrefix(loc, "item:"); ok {
		itemID = strings.TrimSpace(itemID)
		if itemID == "" {
			return nil, usageErrorf("empty checklist item id in %q", loc)
		}
		if side != "" {
			return nil, usageErrorf("--side cannot be used with item: comments")
		}
		return &agentrewire.CtlReviewOpenThreadAction{Anchor: sharedreview.AnchorChecklist, Item: itemID}, nil
	}
	if rest, ok := strings.CutPrefix(loc, "note:"); ok {
		start, end, err := parseLineRangeSpec(rest)
		if err != nil {
			return nil, usageErrorf("invalid note line range %q: %v", loc, err)
		}
		return &agentrewire.CtlReviewOpenThreadAction{
			Anchor:    sharedreview.AnchorNoteLine,
			Side:      side,
			StartLine: int32(start),
			EndLine:   int32(end),
		}, nil
	}

	forcedAtt := false
	if rest, ok := strings.CutPrefix(loc, "attachment:"); ok {
		forcedAtt = true
		loc = rest
		if loc == "" {
			return nil, usageErrorf("empty attachment name in attachment:")
		}
	}

	// 图片坐标: NAME@X,Y。只有 @ 后面是两个数字才算坐标——路径本身可以带 @
	// （packages/@scope/x.ts、shot@2x.png），那些落到下面的行范围 / 整份附件分支。
	if xVal, yVal, name, ok := splitImageCoords(loc); ok {
		if !(xVal >= 0 && xVal <= 100 && yVal >= 0 && yVal <= 100) { // 也挡住 NaN
			return nil, usageErrorf("image coordinates %q must be percentages between 0 and 100", loc[len(name)+1:])
		}
		if side != "" {
			return nil, usageErrorf("--side cannot be used with image comments")
		}
		return &agentrewire.CtlReviewOpenThreadAction{
			Anchor: sharedreview.AnchorImage,
			Path:   name,
			X:      xVal,
			Y:      yVal,
		}, nil
	}

	// 行范围: PATH:START[-END]
	if colon := strings.LastIndexByte(loc, ':'); colon > 0 {
		if start, end, err := parseLineRangeSpec(loc[colon+1:]); err == nil {
			anchor := ""
			if forcedAtt {
				anchor = sharedreview.AnchorFileLine
			}
			return &agentrewire.CtlReviewOpenThreadAction{
				Anchor:    anchor,
				Path:      loc[:colon],
				Side:      side,
				StartLine: int32(start),
				EndLine:   int32(end),
			}, nil
		}
	}

	// 整份附件评论: ATTACHMENT
	if side != "" {
		return nil, usageErrorf("--side cannot be used with whole-file attachment comments")
	}
	return &agentrewire.CtlReviewOpenThreadAction{
		Anchor: sharedreview.AnchorFile,
		Path:   loc,
	}, nil
}

// splitImageCoords 拆 NAME@X,Y；@ 之后不是「数字,数字」时 ok=false。
func splitImageCoords(loc string) (x, y float64, name string, ok bool) {
	at := strings.LastIndexByte(loc, '@')
	if at <= 0 {
		return 0, 0, "", false
	}
	xStr, yStr, found := strings.Cut(loc[at+1:], ",")
	if !found {
		return 0, 0, "", false
	}
	xVal, err1 := strconv.ParseFloat(strings.TrimSpace(xStr), 64)
	yVal, err2 := strconv.ParseFloat(strings.TrimSpace(yStr), 64)
	if err1 != nil || err2 != nil {
		return 0, 0, "", false
	}
	return xVal, yVal, loc[:at], true
}

func parseLineRangeSpec(s string) (int, int, error) {
	s = strings.TrimSpace(s)
	if a, b, ok := strings.Cut(s, "-"); ok {
		start, err1 := strconv.Atoi(strings.TrimSpace(a))
		end, err2 := strconv.Atoi(strings.TrimSpace(b))
		if err1 != nil || err2 != nil || start < 1 || end < start {
			return 0, 0, fmt.Errorf("want START or START-END with 1 <= START <= END")
		}
		return start, end, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, 0, fmt.Errorf("want a positive line number")
	}
	return n, n, nil
}

func resolveNoteOrBody(p parsedArgs, stdin io.Reader, stdinUsed *bool, names ...string) (string, error) {
	var present []string
	for _, n := range names {
		if p.has(n) {
			present = append(present, n)
		}
	}
	if len(present) > 1 {
		return "", usageErrorf("cannot combine --%s and --%s", present[0], present[1])
	}
	if len(present) == 0 {
		return "", nil
	}
	flagName := present[0]
	val := last(p, flagName)
	if strings.HasSuffix(flagName, "-file") {
		return readTextSource(val, stdin, stdinUsed)
	}
	if val == "-" {
		return readTextSource("-", stdin, stdinUsed)
	}
	return val, nil
}

func readTextSource(path string, stdin io.Reader, stdinUsed *bool) (string, error) {
	if path == "-" {
		if *stdinUsed {
			return "", usageErrorf("stdin (-) can only be read by one flag")
		}
		*stdinUsed = true
		b, err := io.ReadAll(stdin)
		if err != nil {
			return "", fmt.Errorf("read stdin: %w", err)
		}
		return string(b), nil
	}
	b, err := os.ReadFile(path) //nolint:gosec // G304: 用户显式传入的文件路径
	if err != nil {
		return "", fmt.Errorf("read %q: %w", path, err)
	}
	return string(b), nil
}

type checklistEvidenceJSON struct {
	Kind  string `json:"kind"`
	Ref   string `json:"ref"`
	Label string `json:"label"`
}

type checklistItemJSON struct {
	ID       string                  `json:"id"`
	Title    string                  `json:"title"`
	Note     string                  `json:"note"`
	State    string                  `json:"state"`
	Reason   string                  `json:"reason"`
	Evidence []checklistEvidenceJSON `json:"evidence"`
}

func resolveChecklistFlag(p parsedArgs, stdin io.Reader, stdinUsed *bool) ([]*agentrewire.CtlReviewChecklistItem, bool, error) {
	if !p.has("checklist") {
		return nil, false, nil
	}
	raw, err := readTextSource(last(p, "checklist"), stdin, stdinUsed)
	if err != nil {
		return nil, false, err
	}
	items, err := parseChecklistJSON(raw)
	if err != nil {
		return nil, false, err
	}
	return items, true, nil
}

func parseChecklistJSON(raw string) ([]*agentrewire.CtlReviewChecklistItem, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var parsed []checklistItemJSON
	if err := dec.Decode(&parsed); err != nil {
		return nil, usageErrorf("invalid --checklist JSON: %v", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, usageErrorf("invalid --checklist JSON: unexpected trailing data")
	}
	if len(parsed) > sharedreview.MaxChecklistItems {
		return nil, usageErrorf("checklist has %d items (max %d)", len(parsed), sharedreview.MaxChecklistItems)
	}
	out := make([]*agentrewire.CtlReviewChecklistItem, 0, len(parsed))
	for i, it := range parsed {
		label := strings.TrimSpace(it.Title)
		if label == "" {
			label = strings.TrimSpace(it.ID)
		}
		if label == "" {
			label = fmt.Sprintf("#%d", i+1)
		}
		if strings.TrimSpace(it.Title) == "" {
			return nil, usageErrorf("checklist item %s: title is required", label)
		}
		switch it.State {
		case sharedreview.ItemDone:
		case sharedreview.ItemPartial, sharedreview.ItemSkipped:
			if strings.TrimSpace(it.Reason) == "" {
				return nil, usageErrorf("checklist item %q (%s): reason is required", label, it.State)
			}
		default:
			return nil, usageErrorf("checklist item %q: invalid state %q (want done, partial or skipped)", label, it.State)
		}
		ci := &agentrewire.CtlReviewChecklistItem{
			Id:     strings.TrimSpace(it.ID),
			Title:  strings.TrimSpace(it.Title),
			Note:   it.Note,
			State:  it.State,
			Reason: it.Reason,
		}
		for _, ev := range it.Evidence {
			switch ev.Kind {
			case sharedreview.EvidenceAttachment, sharedreview.EvidenceFile, sharedreview.EvidenceCommit:
			default:
				return nil, usageErrorf("checklist item %q: invalid evidence kind %q (want attachment, file or commit)", label, ev.Kind)
			}
			ci.Evidence = append(ci.Evidence, &agentrewire.CtlReviewChecklistEvidence{
				Kind:  ev.Kind,
				Ref:   strings.TrimSpace(ev.Ref),
				Label: strings.TrimSpace(ev.Label),
			})
		}
		out = append(out, ci)
	}
	return out, nil
}

func checkReviewRefusal(res *agentrewire.CtlReviewActionResult) error {
	if res == nil || res.GetRefusal() == nil {
		return nil
	}
	r := res.GetRefusal()
	msg := strings.TrimSpace(r.GetDetail())
	if msg == "" {
		msg = r.GetCode()
	}
	if len(r.GetFiles()) > 0 {
		msg += "\nConflicting files:\n  " + strings.Join(r.GetFiles(), "\n  ")
	}
	return errors.New(msg)
}

const reviewHelpText = `review — inspect, create and act on local or hosted reviews

Usage:
  agrctl list reviews [--project <p>] [--status <s[,s]>] [-o json]
  agrctl get review <ref> [--unresolved] [-o json]
  agrctl get attachment <id> -o <path|-> [--force]
  agrctl create review [--title <t>] [--note <t|->|--note-file <f>] [--base <b>] [--source <s>]
                       [--project <p>] [--reviewer <agent>]... [--issue <n>]
                       [--no-code] [--attach <file>]... [--checklist <file|->]
  agrctl update review <ref> <action> [flags]

Actions for update review (exactly one per call):
  --ready [--note <t|->|--note-file <f>] [--checklist <file|->] [--attach <file>]... [--remove-attach <name>]...
  --close
  --reopen
  --merge [squash|merge]
  --submit changes|approve [--body <t|->] [--attach <file>]... [--fixer <agent>]
  --comment [PATH:START[-END] | ATTACHMENT[:START[-END]] | ATTACHMENT@X,Y | note:START[-END] | item:<id>]
            [--side base] --body <t|-> [--attach <file>]...   (no location = plain comment)
  --reply <thread> --body <t|-> [--attach <file>]...
  --mark <item>=approved|changes
  --resolve <thread>
  --unresolve <thread>

Notes:
  - <ref> is a local number (7 or #7), full id, or short id.
  - --body / --body-file are accepted as aliases of --note / --note-file on create and --ready.
  - Inside an Agentre session, project, directory, source branch and origin session are inferred;
    outside a session --project is required.
  - A line comment PATH:START[-END] targets the code file, and falls back to an attachment of the same
    name when this review has no such code file; attachment:NAME[:START[-END]] always targets the attachment.
  - A whole-file comment (a location without a line) targets the attachment of that name in the current
    round; code files only take PATH:START[-END], so they can never be commented whole.
  - Review actions by agents run without an approval prompt, except --merge and --close.`
