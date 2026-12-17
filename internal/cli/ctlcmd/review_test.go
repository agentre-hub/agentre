package ctlcmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

type fakeReviewExec struct {
	mu           sync.Mutex
	listResp     []*agentrewire.CtlReview
	getResp      *agentrewire.CtlReview
	actionResult *agentrewire.CtlReviewActionResult
	lastList     *agentrewire.CtlListRequest
	lastGet      *agentrewire.CtlGetRequest
	lastAction   *agentrewire.CtlReviewAction
	lastHeaders  http.Header
	emit102      string

	uploads     map[string][]byte
	uploadParts int
	blobs       map[string][]byte // sha256 -> bytes
	blobNames   map[string]string
	corruptGet  bool
}

func newFakeReviewExec(t *testing.T) (*fakeReviewExec, *httptest.Server) {
	t.Helper()
	f := &fakeReviewExec{
		uploads:   map[string][]byte{},
		blobs:     map[string][]byte{},
		blobNames: map[string]string{},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req agentrewire.CtlRequest
		require.NoError(t, protojson.Unmarshal(raw, &req))

		f.mu.Lock()
		f.lastHeaders = r.Header.Clone()
		f.mu.Unlock()

		var resp *agentrewire.CtlResponse
		switch op := req.GetOp().(type) {
		case *agentrewire.CtlRequest_List:
			f.mu.Lock()
			var items []*agentrewire.CtlResource
			switch op.List.GetKind() {
			case agentrewire.CtlKind_CTL_KIND_AGENT:
				items = []*agentrewire.CtlResource{
					{Doc: &agentrewire.CtlResource_Agent{Agent: &agentrewire.CtlAgent{Id: 3, Name: "architect", SyncId: "ag-sync-3"}}},
					{Doc: &agentrewire.CtlResource_Agent{Agent: &agentrewire.CtlAgent{Id: 12, Name: "reviewer", SyncId: "ag-sync-12"}}},
					{Doc: &agentrewire.CtlResource_Agent{Agent: &agentrewire.CtlAgent{Id: 20, Name: "coder", SyncId: "ag-sync-20"}}},
				}
			case agentrewire.CtlKind_CTL_KIND_PROJECT:
				items = []*agentrewire.CtlResource{
					{Doc: &agentrewire.CtlResource_Project{Project: &agentrewire.CtlProject{Id: 1, Name: "agentre", SyncId: "proj-sync-1"}}},
					{Doc: &agentrewire.CtlResource_Project{Project: &agentrewire.CtlProject{Id: 2, Name: "agentre-hub", SyncId: "proj-sync-2"}}},
					{Doc: &agentrewire.CtlResource_Project{Project: &agentrewire.CtlProject{Id: 8, Name: "docs", ParentId: 1, SyncId: "proj-sync-8"}}},
					{Doc: &agentrewire.CtlResource_Project{Project: &agentrewire.CtlProject{Id: 15, Name: "docs", ParentId: 2, SyncId: "proj-sync-15"}}},
				}
			default:
				f.lastList = op.List
				items = make([]*agentrewire.CtlResource, 0, len(f.listResp))
				for _, rv := range f.listResp {
					items = append(items, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Review{Review: rv}})
				}
			}
			f.mu.Unlock()
			resp = &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_List{List: &agentrewire.CtlListResponse{Items: items}}}
		case *agentrewire.CtlRequest_Get:
			f.mu.Lock()
			f.lastGet = op.Get
			rv := f.getResp
			f.mu.Unlock()
			resp = &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_Get{Get: &agentrewire.CtlGetResponse{
				Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Review{Review: rv}},
			}}}
		case *agentrewire.CtlRequest_ReviewAction:
			f.mu.Lock()
			f.lastAction = op.ReviewAction
			res := f.actionResult
			emit := f.emit102
			f.mu.Unlock()
			if emit != "" {
				w.Header().Set(approvalPendingHeader, emit)
				w.WriteHeader(http.StatusProcessing)
				w.Header().Del(approvalPendingHeader)
			}
			if res == nil {
				res = &agentrewire.CtlReviewActionResult{
					Review: &agentrewire.CtlReview{Id: "rev-sync-12345678", ShortId: "12345678", Number: 7, Status: "pending", Round: 1, Title: "Test"},
				}
			}
			resp = &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_ReviewAction{ReviewAction: res}}
		case *agentrewire.CtlRequest_AttachmentPut:
			put := op.AttachmentPut
			f.mu.Lock()
			f.uploadParts++
			uid := put.GetUploadId()
			if uid == "" {
				uid = "up-1"
			}
			f.uploads[uid] = append(f.uploads[uid], put.GetData()...)
			rec := int64(len(f.uploads[uid]))
			var att *agentrewire.CtlAttachment
			if rec == put.GetSize() {
				sum := sha256.Sum256(f.uploads[uid])
				h := hex.EncodeToString(sum[:])
				f.blobs[h] = append([]byte(nil), f.uploads[uid]...)
				f.blobNames[h] = put.GetName()
				att = &agentrewire.CtlAttachment{
					Id: sharedreview.AttachmentID(h), Sha256: h, Name: put.GetName(), Mime: put.GetMime(), Size: rec,
				}
			}
			f.mu.Unlock()
			resp = &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_AttachmentPut{
				AttachmentPut: &agentrewire.CtlAttachmentPutResponse{UploadId: uid, Received: rec, Attachment: att},
			}}
		case *agentrewire.CtlRequest_AttachmentGet:
			get := op.AttachmentGet
			f.mu.Lock()
			var matchHash string
			for h := range f.blobs {
				if h == get.GetRef() || strings.HasPrefix(h, get.GetRef()) {
					matchHash = h
					break
				}
			}
			data := f.blobs[matchHash]
			name := f.blobNames[matchHash]
			corrupt := f.corruptGet
			f.mu.Unlock()
			if matchHash == "" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":"attachment not found"}`)
				return
			}
			off := int(get.GetOffset())
			end := off + int(wirelimits.CtlAttachmentChunkBytes)
			if end > len(data) {
				end = len(data)
			}
			chunk := append([]byte(nil), data[off:end]...)
			if corrupt && len(chunk) > 0 {
				chunk[0] ^= 0xff
			}
			resp = &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_AttachmentGet{
				AttachmentGet: &agentrewire.CtlAttachmentGetResponse{
					Attachment: &agentrewire.CtlAttachment{Id: sharedreview.AttachmentID(matchHash), Sha256: matchHash, Name: name, Size: int64(len(data))},
					Data:       chunk,
					Eof:        end >= len(data),
				},
			}}
		}
		out, err := protojson.Marshal(resp)
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(out)
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func runReviewCLI(t *testing.T, srv *httptest.Server, inSession bool, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := map[string]string{
		"AGENTRE_CTL_ENDPOINT": srv.URL,
	}
	if inSession {
		env["AGENTRE_CTL_TOKEN"] = "sess-tok"
	} else {
		env["AGENTRE_CTL_TOKEN"] = "desk-tok"
	}
	s := &sys{
		stdin:      strings.NewReader(stdin),
		stdout:     &stdout,
		stderr:     &stderr,
		stdinIsTTY: !inSession,
		lookupEnv: func(k string) (string, bool) {
			v, ok := env[k]
			return v, ok
		},
	}
	code := run(args, s)
	return code, stdout.String(), stderr.String()
}

func TestReviewCLI_ListAndGet(t *testing.T) {
	f, srv := newFakeReviewExec(t)
	f.listResp = []*agentrewire.CtlReview{
		{
			Id: "rev-sync-12345678", ShortId: "12345678", Number: 7,
			Project: &agentrewire.CtlReviewProject{Id: "1", Name: "agentre"},
			Title:   "Add review CLI", Status: "pending", Round: 1,
			SourceBranch: "feat/review", BaseBranch: "main",
		},
		{
			Id: "rev-sync-abcdef01", ShortId: "abcdef01", Number: 8,
			Project: &agentrewire.CtlReviewProject{Id: "1", Name: "agentre"},
			Title:   "Design doc", Status: "changes", Round: 2,
		},
	}
	f.getResp = &agentrewire.CtlReview{
		Id: "rev-sync-12345678", ShortId: "12345678", Number: 7,
		Project:      &agentrewire.CtlReviewProject{Id: "1", Name: "agentre"},
		Title:        "Add review CLI",
		Status:       "changes",
		Round:        1,
		SourceBranch: "feat/review",
		BaseBranch:   "main",
		Reviewers:    []*agentrewire.CtlReviewReviewer{{Kind: "user"}, {Kind: "agent", AgentName: "reviewer", Verdict: "changes", VerdictRound: 1}},
		Rounds: []*agentrewire.CtlReviewRound{{
			Round: 1, Note: "Initial delivery",
			Attachments: []*agentrewire.CtlAttachment{{Id: "0123456789ab", Name: "spec.md", Size: 120}},
			Checklist:   []*agentrewire.CtlReviewChecklistItem{{Id: "c1", Title: "Tests pass", State: "done", Mark: "approved"}},
		}},
		Comments: []*agentrewire.CtlReviewComment{{Id: "cm-1", ActorKind: "user", Body: "Overall looks close"}},
		Threads: []*agentrewire.CtlReviewThread{
			{
				Id: "th-sync-aaa11111", Round: 1, Anchor: "code", Path: "cmd/main.go", StartLine: 10, EndLine: 12,
				Snippet: "func main() {}", Resolved: false,
				Comments: []*agentrewire.CtlReviewComment{{ActorKind: "user", Body: "Handle error"}},
			},
			{
				Id: "th-sync-bbb22222", Round: 1, Anchor: "code", Path: "cmd/old.go", StartLine: 5, EndLine: 5,
				Snippet: "old()", Resolved: true,
				Comments: []*agentrewire.CtlReviewComment{{ActorKind: "user", Body: "Done"}},
			},
		},
	}

	// list table
	code, out, errOut := runReviewCLI(t, srv, true, "", "list", "reviews", "--project", "agentre", "--status", "pending,changes")
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, "proj-sync-1", f.lastList.GetProject())
	assert.Equal(t, "pending,changes", f.lastList.GetStatus())
	assert.Contains(t, out, "#7 (12345678)")
	assert.Contains(t, out, "feat/review -> main")
	assert.Contains(t, out, "(no code)")

	// list json
	code, out, errOut = runReviewCLI(t, srv, true, "", "list", "reviews", "-o", "json")
	require.Equal(t, 0, code, errOut)
	var arr []map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &arr))
	assert.Len(t, arr, 2)

	// get review text
	code, out, errOut = runReviewCLI(t, srv, true, "", "get", "review", "#7")
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, "#7", f.lastGet.GetRef())
	assert.Contains(t, out, "#7 (12345678)")
	assert.Contains(t, out, "Initial delivery")
	assert.Contains(t, out, "Overall looks close")
	assert.Contains(t, out, "cmd/main.go:10-12")
	assert.Contains(t, out, "aaa11111")
	assert.Contains(t, out, "func main() {}")
	assert.Contains(t, out, "cmd/old.go:5")

	// get review --unresolved hides resolved threads
	code, out, errOut = runReviewCLI(t, srv, true, "", "get", "review", "12345678", "--unresolved")
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "cmd/main.go:10-12")
	assert.NotContains(t, out, "cmd/old.go:5")
}

func TestReviewCLI_GetAttachment_ChunkedAndOverwriteGuard(t *testing.T) {
	f, srv := newFakeReviewExec(t)
	payload := bytes.Repeat([]byte("0123456789abcdef"), 40000) // ~640 KiB (> 512 KiB)
	sum := sha256.Sum256(payload)
	h := hex.EncodeToString(sum[:])
	f.blobs[h] = payload
	f.blobNames[h] = "report.txt"
	shortID := sharedreview.AttachmentID(h)

	dir := t.TempDir()
	dst := filepath.Join(dir, "out.txt")

	// download to file
	code, _, errOut := runReviewCLI(t, srv, true, "", "get", "attachment", shortID, "-o", dst)
	require.Equal(t, 0, code, errOut)
	got, err := os.ReadFile(dst) //nolint:gosec // G304: test temp dir
	require.NoError(t, err)
	assert.Equal(t, payload, got)

	// refuses existing file without --force
	code, _, errOut = runReviewCLI(t, srv, true, "", "get", "attachment", shortID, "-o", dst)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "exists")

	// succeeds with --force
	code, _, errOut = runReviewCLI(t, srv, true, "", "get", "attachment", shortID, "-o", dst, "--force")
	require.Equal(t, 0, code, errOut)

	// -o - writes to stdout
	code, out, errOut := runReviewCLI(t, srv, true, "", "get", "attachment", shortID, "-o", "-")
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, string(payload), out)

	// hash mismatch fails and leaves no target file
	f.corruptGet = true
	badDst := filepath.Join(dir, "bad.txt")
	code, _, errOut = runReviewCLI(t, srv, true, "", "get", "attachment", shortID, "-o", badDst)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "hash")
	_, err = os.Stat(badDst)
	assert.True(t, os.IsNotExist(err))
}

func TestReviewCLI_Create_FlagsChecklistAttachAndConflicts(t *testing.T) {
	f, srv := newFakeReviewExec(t)
	dir := t.TempDir()
	attPath := filepath.Join(dir, "big.bin")
	attBytes := bytes.Repeat([]byte("z"), int(wirelimits.CtlAttachmentChunkBytes)+100)
	require.NoError(t, os.WriteFile(attPath, attBytes, 0o600))

	checklistPath := filepath.Join(dir, "check.json")
	require.NoError(t, os.WriteFile(checklistPath, []byte(`[
		{"id":"c1","title":"Unit tests","state":"done","evidence":[{"kind":"file","ref":"a_test.go","label":"tests"}]}
	]`), 0o600))

	// create inside session with --attach (chunked) + --checklist + --body - (stdin)
	code, out, errOut := runReviewCLI(t, srv, true, "Note from stdin",
		"create", "review", "--title", "My PR", "--body", "-", "--reviewer", "reviewer",
		"--issue", "12", "--attach", attPath, "--checklist", checklistPath)
	require.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "#7")
	assert.Equal(t, 2, f.uploadParts, "attachment > 512 KiB must upload in 2 chunks")
	create := f.lastAction.GetCreate().GetReview()
	require.NotNil(t, create)
	assert.Equal(t, "My PR", create.GetTitle())
	assert.Equal(t, "Note from stdin", create.GetRounds()[0].GetNote())
	assert.Len(t, create.GetRounds()[0].GetAttachments(), 1)
	assert.Len(t, create.GetRounds()[0].GetChecklist(), 1)
	assert.Equal(t, "12", create.GetIssue().GetId())
	assert.NotNil(t, create.GetHost(), "with-code create must set host hint when branches omitted")

	// --no-code with --source is usage error (exit 2)
	code, _, errOut = runReviewCLI(t, srv, true, "", "create", "review", "--no-code", "--source", "feat")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "--no-code")

	// checklist with unknown field is usage error (exit 2)
	badCL := filepath.Join(dir, "bad.json")
	require.NoError(t, os.WriteFile(badCL, []byte(`[{"title":"Item A","state":"done","extra":1}]`), 0o600))
	code, _, errOut = runReviewCLI(t, srv, true, "", "create", "review", "--no-code", "--checklist", badCL)
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "extra")

	// checklist with wrong state names the item (exit 2)
	badStateCL := filepath.Join(dir, "badstate.json")
	require.NoError(t, os.WriteFile(badStateCL, []byte(`[{"id":"c9","title":"Broken step","state":"wip"}]`), 0o600))
	code, _, errOut = runReviewCLI(t, srv, true, "", "create", "review", "--no-code", "--checklist", badStateCL)
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "Broken step")
}

func TestReviewCLI_Update_AllActionsConflictsRefusalAndApproval(t *testing.T) {
	f, srv := newFakeReviewExec(t)

	// 1. plain comment (no location)
	code, _, errOut := runReviewCLI(t, srv, true, "", "update", "review", "#7", "--comment", "--body", "Plain note")
	require.Equal(t, 0, code, errOut)
	require.NotNil(t, f.lastAction.GetComment())
	assert.Equal(t, "Plain note", f.lastAction.GetComment().GetBody())

	// 2. code line comment with --side base
	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--comment", "src/a.go:10-15", "--side", "base", "--body", "Check")
	require.Equal(t, 0, code, errOut)
	ot := f.lastAction.GetOpenThread()
	require.NotNil(t, ot)
	assert.Empty(t, ot.GetAnchor(), "ambiguous path lets host prefer code over attachment")
	assert.Equal(t, "src/a.go", ot.GetPath())
	assert.Equal(t, "base", ot.GetSide())
	assert.Equal(t, int32(10), ot.GetStartLine())
	assert.Equal(t, int32(15), ot.GetEndLine())

	// 3. forced attachment line comment
	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--comment", "attachment:README.md:2-4", "--body", "Doc typo")
	require.Equal(t, 0, code, errOut)
	ot = f.lastAction.GetOpenThread()
	require.NotNil(t, ot)
	assert.Equal(t, sharedreview.AnchorFileLine, ot.GetAnchor())
	assert.Equal(t, "README.md", ot.GetPath())

	// 4. image coordinate comment
	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--comment", "shot.png@42.5,60", "--body", "Misaligned")
	require.Equal(t, 0, code, errOut)
	ot = f.lastAction.GetOpenThread()
	require.NotNil(t, ot)
	assert.Equal(t, sharedreview.AnchorImage, ot.GetAnchor())
	assert.Equal(t, "shot.png", ot.GetPath())
	assert.InDelta(t, 42.5, ot.GetX(), 0.001)
	assert.InDelta(t, 60.0, ot.GetY(), 0.001)

	// 5. note line & checklist item comments
	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--comment", "note:3-5", "--body", "Clarify")
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, sharedreview.AnchorNoteLine, f.lastAction.GetOpenThread().GetAnchor())

	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--comment", "item:c1", "--body", "Verify")
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, sharedreview.AnchorChecklist, f.lastAction.GetOpenThread().GetAnchor())
	assert.Equal(t, "c1", f.lastAction.GetOpenThread().GetItem())

	// 6. reply, mark, resolve, unresolve, ready, submit, reopen
	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--reply", "th123456", "--body", "Fixed")
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, "th123456", f.lastAction.GetReply().GetThread())

	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--mark", "c1=approved")
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, "c1", f.lastAction.GetMark().GetItem())
	assert.Equal(t, "approved", f.lastAction.GetMark().GetMark())

	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--resolve", "th123456")
	require.Equal(t, 0, code, errOut)
	assert.True(t, f.lastAction.GetResolve().GetResolved())

	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--unresolve", "th123456")
	require.Equal(t, 0, code, errOut)
	assert.False(t, f.lastAction.GetResolve().GetResolved())

	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--ready", "--note", "Round 2", "--remove-attach", "old.png")
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, "Round 2", f.lastAction.GetReady().GetNote())
	assert.Equal(t, []string{"old.png"}, f.lastAction.GetReady().GetRemoveAttachments())

	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--submit", "changes", "--body", "Fix tests", "--fixer", "coder")
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, "changes", f.lastAction.GetSubmit().GetVerdict())
	assert.Equal(t, "ag-sync-20", f.lastAction.GetSubmit().GetFixAgent())

	// 7. conflicting actions -> exit 2
	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--close", "--reopen")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "one action")

	// 8. merge with 102 waiting line and conflict refusal listing files -> exit 1
	f.emit102 = "session=42"
	f.actionResult = &agentrewire.CtlReviewActionResult{
		Refusal: &agentrewire.CtlReviewActionRefusal{
			Code: "conflict", Detail: "merge conflict", Files: []string{"a.go", "b.go"},
		},
	}
	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--merge", "squash")
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "waiting for approval in session #42")
	assert.Contains(t, errOut, "merge conflict")
	assert.Contains(t, errOut, "a.go")
	assert.Contains(t, errOut, "b.go")
}

func TestReviewCLI_ExecutorSelectionAndHelp(t *testing.T) {
	// Outside a session (desktop/account), create review requires --project (exit 2)
	_, srv := newFakeReviewExec(t)
	var stdout, stderr bytes.Buffer
	s := &sys{
		stdin:      strings.NewReader(""),
		stdout:     &stdout,
		stderr:     &stderr,
		stdinIsTTY: true,
		lookupEnv: func(k string) (string, bool) {
			if k == "AGENTRE_TOKEN" {
				return "personal-tok", true
			}
			if k == "AGENTRE_SERVER_URL" {
				return srv.URL, true
			}
			return "", false
		},
	}
	code := run([]string{"create", "review", "--no-code", "--note", "hi"}, s)
	assert.Equal(t, 2, code)
	assert.Contains(t, stderr.String(), "--project")

	// Help review & top-level help
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"help", "review"}, s)
	assert.Equal(t, 0, code, stderr.String())
	assert.Contains(t, stdout.String(), "agrctl create review")
	assert.Contains(t, stdout.String(), "agrctl get attachment")
	assert.Contains(t, stdout.String(), "--ready")
}

func TestReviewCLI_IdentityResolution_DesktopAndAccountMode(t *testing.T) {
	f, srv := newFakeReviewExec(t)
	dir := t.TempDir()
	attPath := filepath.Join(dir, "note.txt")
	require.NoError(t, os.WriteFile(attPath, []byte("hello"), 0o600))

	runAccount := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		s := &sys{
			stdin:      strings.NewReader(""),
			stdout:     &stdout,
			stderr:     &stderr,
			stdinIsTTY: true,
			lookupEnv: func(k string) (string, bool) {
				switch k {
				case "AGENTRE_TOKEN":
					return "personal-tok", true
				case "AGENTRE_SERVER_URL":
					return srv.URL, true
				default:
					return "", false
				}
			},
		}
		return run(args, s), stdout.String(), stderr.String()
	}

	// Desktop/session mode: project path -> sync id, reviewer name -> sync id + name
	code, _, errOut := runReviewCLI(t, srv, true, "",
		"create", "review", "--project", "agentre/docs", "--reviewer", "reviewer", "--no-code", "--note", "hi")
	require.Equal(t, 0, code, errOut)
	createDoc := f.lastAction.GetCreate().GetReview()
	assert.Equal(t, "proj-sync-8", createDoc.GetProject().GetId())
	require.Len(t, createDoc.GetReviewers(), 1)
	assert.Equal(t, "ag-sync-12", createDoc.GetReviewers()[0].GetAgentSyncId())
	assert.Equal(t, "reviewer", createDoc.GetReviewers()[0].GetAgentName())

	// Account mode: list reviews --project path -> sync id; submit --fixer name -> sync id
	code, _, errOut = runAccount("list", "reviews", "--project", "agentre/docs")
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, "proj-sync-8", f.lastList.GetProject())

	code, _, errOut = runAccount("update", "review", "#7", "--submit", "changes", "--body", "fix", "--fixer", "coder")
	require.Equal(t, 0, code, errOut)
	assert.Equal(t, "ag-sync-20", f.lastAction.GetSubmit().GetFixAgent())

	// Unknown reviewer fails BEFORE any attachment upload
	f.uploadParts = 0
	code, _, errOut = runReviewCLI(t, srv, true, "",
		"create", "review", "--no-code", "--note", "hi", "--reviewer", "nobody", "--attach", attPath)
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut, "not found")
	assert.Equal(t, 0, f.uploadParts, "unknown reviewer must fail before uploading attachments")

	// Ambiguous project name exits 2 BEFORE any attachment upload (both desktop & account)
	f.uploadParts = 0
	code, _, errOut = runAccount("create", "review", "--project", "docs", "--no-code", "--note", "hi", "--attach", attPath)
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "ambiguous")
	assert.Equal(t, 0, f.uploadParts, "ambiguous project must fail before uploading attachments")
}

func TestReviewCLI_MergeUpstreamFailureWarnsAndExitsZero(t *testing.T) {
	f, srv := newFakeReviewExec(t)
	f.actionResult = &agentrewire.CtlReviewActionResult{
		Review: &agentrewire.CtlReview{
			Id: "rev-sync-12345678", ShortId: "12345678", Number: 7,
			Status: "merged", MergeMethod: "squash", MergedSha: "deadbeef",
			UpstreamState: "failed", UpstreamError: "non-fast-forward on origin/main",
		},
	}
	code, out, errOut := runReviewCLI(t, srv, true, "", "update", "review", "#7", "--merge", "squash")
	assert.Equal(t, 0, code, errOut)
	assert.Contains(t, out, "merged")
	assert.Contains(t, errOut, "non-fast-forward on origin/main")
}

func TestReviewCLI_UsageErrorsHappenBeforeAttachmentUpload(t *testing.T) {
	f, srv := newFakeReviewExec(t)
	dir := t.TempDir()
	attPath := filepath.Join(dir, "shot.png")
	require.NoError(t, os.WriteFile(attPath, []byte("pngdata"), 0o600))

	// Invalid --side with plain comment -> exit 2, 0 uploads
	f.uploadParts = 0
	code, _, errOut := runReviewCLI(t, srv, true, "",
		"update", "review", "#7", "--comment", "--side", "base", "--body", "hi", "--attach", attPath)
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "--side")
	assert.Equal(t, 0, f.uploadParts, "usage error must fail before uploading attachments")

	// Invalid image coordinates in --comment -> exit 2, 0 uploads
	f.uploadParts = 0
	code, _, errOut = runReviewCLI(t, srv, true, "",
		"update", "review", "#7", "--comment", "shot.png@200,50", "--body", "hi", "--attach", attPath)
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "100")
	assert.Equal(t, 0, f.uploadParts, "bad comment location must fail before uploading attachments")
}

func TestReviewCLI_Ready_GivenAttachmentAlsoRemoved_ThenClearReasonAndNoUpload(t *testing.T) {
	f, srv := newFakeReviewExec(t)
	dir := t.TempDir()
	attPath := filepath.Join(dir, "screenshot.png")
	require.NoError(t, os.WriteFile(attPath, []byte("pngdata"), 0o600))

	f.uploadParts = 0
	code, _, errOut := runReviewCLI(t, srv, true, "",
		"update", "review", "#7", "--ready", "--remove-attach", "screenshot.png", "--attach", attPath)
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "screenshot.png")
	assert.Contains(t, errOut, "--attach")
	assert.Contains(t, errOut, "replace")
	assert.Equal(t, 0, f.uploadParts, "conflicting flags must fail before uploading attachments")
	assert.Empty(t, f.lastAction)

	// 不同名时照常：拿掉旧的、上传新版本。
	code, _, errOut = runReviewCLI(t, srv, true, "",
		"update", "review", "#7", "--ready", "--remove-attach", "old.png", "--attach", attPath)
	require.Equal(t, 0, code, errOut)
	require.NotNil(t, f.lastAction.GetReady())
	assert.Equal(t, []string{"old.png"}, f.lastAction.GetReady().GetRemoveAttachments())
	require.Len(t, f.lastAction.GetReady().GetAttachments(), 1)
	assert.Equal(t, "screenshot.png", f.lastAction.GetReady().GetAttachments()[0].GetName())
}

func TestReviewCLI_ChecklistRejectsTrailingGarbage(t *testing.T) {
	_, srv := newFakeReviewExec(t)
	dir := t.TempDir()
	clPath := filepath.Join(dir, "trailing.json")
	require.NoError(t, os.WriteFile(clPath, []byte(`[{"title":"A","state":"done"}] garbage`), 0o600))

	code, _, errOut := runReviewCLI(t, srv, true, "", "create", "review", "--no-code", "--checklist", clPath)
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "checklist")
}

// 规格「评论带附件」：可以只有附件没有文字；CLI 写评论 / 回复都可带 --attach。
func TestReviewCLI_AttachmentOnlyCommentAndReply(t *testing.T) {
	f, srv := newFakeReviewExec(t)
	dir := t.TempDir()
	attPath := filepath.Join(dir, "shot.png")
	require.NoError(t, os.WriteFile(attPath, []byte("pngdata"), 0o600))

	// 只有 --attach 的普通评论 → 成功，正文为空、带一个附件
	code, _, errOut := runReviewCLI(t, srv, true, "",
		"update", "review", "#7", "--comment", "--attach", attPath)
	require.Equal(t, 0, code, errOut)
	require.NotNil(t, f.lastAction.GetComment())
	assert.Empty(t, f.lastAction.GetComment().GetBody())
	assert.Len(t, f.lastAction.GetComment().GetAttachments(), 1)

	// 只有 --attach 的回复 → 成功（假执行器的上传 id 固定，换一次上传前清掉上一份）
	f.mu.Lock()
	f.uploads = map[string][]byte{}
	f.mu.Unlock()
	code, _, errOut = runReviewCLI(t, srv, true, "",
		"update", "review", "#7", "--reply", "th123456", "--attach", attPath)
	require.Equal(t, 0, code, errOut)
	require.NotNil(t, f.lastAction.GetReply())
	assert.Len(t, f.lastAction.GetReply().GetAttachments(), 1)

	// 既无正文也无附件 → 用法错误
	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--comment")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "--attach")
	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--reply", "th123456")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "--attach")
}

// 多行正文是审阅评论的常态：命令行原文进请求头时不能带原始换行（Go 的 HTTP 客户端拒发），
// 审批卡上仍要看得出正文里的换行。
func TestReviewCLI_MultiLineBodyStillSendsWithReadableCommandHeader(t *testing.T) {
	f, srv := newFakeReviewExec(t)

	code, _, errOut := runReviewCLI(t, srv, true, "", "update", "review", "#7", "--submit", "changes", "--body", "line1\nline2")
	require.Equal(t, 0, code, errOut)
	require.NotNil(t, f.lastAction.GetSubmit())
	assert.Equal(t, "line1\nline2", f.lastAction.GetSubmit().GetSummary())
	cmd := f.lastHeaders.Get(ctlCommandHeader)
	assert.NotContains(t, cmd, "\n")
	assert.Contains(t, cmd, `$'line1\nline2'`)
}

// 路径里带 @（npm scope、@2x 图）时不是图片坐标：只有 @ 后面是 X,Y 两个数字才按图钉解析。
func TestReviewCLI_CommentLocationWithAtSignInPath(t *testing.T) {
	f, srv := newFakeReviewExec(t)

	code, _, errOut := runReviewCLI(t, srv, true, "", "update", "review", "#7", "--comment", "packages/@scope/x.ts:3", "--body", "Check")
	require.Equal(t, 0, code, errOut)
	ot := f.lastAction.GetOpenThread()
	require.NotNil(t, ot)
	assert.Equal(t, "packages/@scope/x.ts", ot.GetPath())
	assert.Equal(t, int32(3), ot.GetStartLine())
	assert.Equal(t, int32(3), ot.GetEndLine())

	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--comment", "shot@2x.png", "--body", "Blurry")
	require.Equal(t, 0, code, errOut)
	ot = f.lastAction.GetOpenThread()
	require.NotNil(t, ot)
	assert.Equal(t, sharedreview.AnchorFile, ot.GetAnchor())
	assert.Equal(t, "shot@2x.png", ot.GetPath())

	// 真正的坐标仍按图钉解析，越界仍报错。
	code, _, errOut = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--comment", "shot@2x.png@10,20", "--body", "Here")
	require.Equal(t, 0, code, errOut)
	ot = f.lastAction.GetOpenThread()
	assert.Equal(t, sharedreview.AnchorImage, ot.GetAnchor())
	assert.Equal(t, "shot@2x.png", ot.GetPath())
	code, _, _ = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--comment", "shot.png@120,20", "--body", "Out")
	assert.Equal(t, 2, code)
	code, _, _ = runReviewCLI(t, srv, true, "", "update", "review", "#7", "--comment", "shot.png@NaN,20", "--body", "Out")
	assert.Equal(t, 2, code)
}
