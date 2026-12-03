package chat_svc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_location_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc/mock_dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/workspace_fs_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件锁住 spec 2026-11-30「内部整理」：会话在哪台设备、哪个目录、钉没钉住，会话文件、Git 状态、
// 审批、agrctl（连同会话头与命令作用域）对同一个状态的回答必须一致。每一种状态都真的跑一遍这几处
// 的生产代码：派发服务是真的（端口是 mockgen 替身），断言的是它们**实际**连了哪台设备、读了哪个
// 目录、报了什么错 —— 谁再自己写一份规则，就会在某个状态上与别处不一样。

const placeSelf = devicefp.Carrier("sha256:self")

// placeWorld 是一个状态里桌面端看得到的全部事实。
type placeWorld struct {
	t    *testing.T
	ctrl *gomock.Controller

	sess                                     chat_entity.Session
	sessErr, planErr, pairedErr, locationErr error
	// localRuns / boxRuns：本机、7 号设备此刻能不能跑；boxFirst：都能跑时先派到 7 号设备。
	localRuns, boxRuns, boxFirst bool
	noEngine                     bool
	profileStatus                int
	paired                       []*remote_device_svc.DeviceView
	locations                    []*project_location_entity.ProjectLocation
	selfCwdErr                   error

	selfDir, ownDir string // 两个真的 git 仓库，分支名分别是 self / own
	planned         int    // 派发判定跑了几次
	rt              *placeRuntime
}

// placeRuntime 记下投到本机 runtime 的审批与提问。
type placeRuntime struct {
	pinRuntime
	delivered []string
}

func (r *placeRuntime) SubmitToolPermission(context.Context, int64, string, bool, bool, string) error {
	r.delivered = append(r.delivered, "tool")
	return nil
}

func (r *placeRuntime) SubmitAnswer(context.Context, int64, string, []agentruntime.AskQuestion, []agentruntime.AskAnswer, bool) error {
	r.delivered = append(r.delivered, "answer")
	return nil
}

func (r *placeRuntime) ResolveExecApproval(context.Context, int64, string, string) (agentruntime.ExecApprovalResolution, error) {
	r.delivered = append(r.delivered, "exec")
	return agentruntime.ExecApprovalResolution{}, nil
}

func (r *placeRuntime) SetPermissionMode(context.Context, int64, string) error {
	r.delivered = append(r.delivered, "mode")
	return nil
}

// placeGitRepos 是「分支名 self / own 的两个真仓库」这份夹具的唯一一份。
//
// 每个状态都会起一个新的 placeWorld,而这两个一致性用例把 placeCases 逐个状态
// 各跑一遍:一个状态建两个仓库、每个仓 2 次 git 子进程,合起来十几秒,测的却始终
// 是同一件事实。仓库建好之后整包只读使用(取 cwd、读分支),所以建一次、各处复用。
var placeGitRepos struct {
	once sync.Once
	root string
}

// gitRepoOn 交出分支名为 branch 的那份共用的真 git 仓库。
func gitRepoOn(t *testing.T, branch string) string {
	t.Helper()
	placeGitRepos.once.Do(func() {
		root, err := os.MkdirTemp("", "agentre-place-repos")
		require.NoError(t, err)
		placeGitRepos.root = root
		for _, name := range []string{"self", "own"} {
			dir := filepath.Join(root, name)
			require.NoError(t, os.MkdirAll(dir, 0o755))
			runGit(t, dir, "init", "-q", "-b", name)
			runGit(t, dir, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init")
		}
	})
	return filepath.Join(placeGitRepos.root, branch)
}

// cleanupPlaceGitRepos 删掉整包共用的夹具目录,TestMain 在所有用例跑完后调它。
func cleanupPlaceGitRepos() {
	if placeGitRepos.root != "" {
		_ = os.RemoveAll(placeGitRepos.root)
	}
}

func newPlaceWorld(t *testing.T) *placeWorld {
	t.Helper()
	_, m, _ := setupEnginePinTest(t)
	w := &placeWorld{
		t: t, ctrl: gomock.NewController(t), localRuns: true, boxRuns: true, profileStatus: consts.ACTIVE,
		sess:    chat_entity.Session{ID: 900, AgentID: 401, ConversationID: convID(900), AgentStatus: "idle", Status: consts.ACTIVE},
		paired:  []*remote_device_svc.DeviceView{{ID: 7, DaemonFingerprint: testDeviceFingerprint(7), Name: "box", Online: true}},
		selfDir: gitRepoOn(t, "self"), ownDir: gitRepoOn(t, "own"),
		rt: &placeRuntime{},
	}
	w.rt.env = &sessionPinEnv{}

	// 只读入口只许读会话；除权限模式那一列外，谁写一次会话行都会当场失败。
	m.session.EXPECT().Find(gomock.Any(), int64(900)).DoAndReturn(func(context.Context, int64) (*chat_entity.Session, error) {
		cp := w.sess
		return &cp, w.sessErr
	}).AnyTimes()
	m.session.EXPECT().UpdatePermissionMode(gomock.Any(), int64(900), gomock.Any()).Return(nil).AnyTimes()
	m.agent.EXPECT().Find(gomock.Any(), int64(401)).Return(&agent_entity.Agent{ID: 401, Name: "planner", Status: consts.ACTIVE}, nil).AnyTimes()
	m.profiles.EXPECT().FindAnyStatus(gomock.Any(), int64(31)).DoAndReturn(
		func(context.Context, int64) (*engine_profile_entity.EngineProfile, error) { return w.profile(), nil }).AnyTimes()
	sessionengine.RegisterEffective(func(context.Context, *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
		return w.effective(), nil
	})
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, w.rt))

	messages := mock_transcript_repo.NewMockMessageRepo(w.ctrl)
	messages.EXPECT().ListMeta(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	messages.EXPECT().FillBlocks(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	messages.EXPECT().LatestAssistant(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	prev := transcript_repo.Message()
	transcript_repo.RegisterMessage(messages)
	t.Cleanup(func() { transcript_repo.RegisterMessage(prev) })

	dispatch_svc.RegisterDispatch(w.dispatch()) // setupEnginePinTest 的 Cleanup 会还原
	return w
}

func (w *placeWorld) profile() *engine_profile_entity.EngineProfile {
	p := claudeProfile(31)
	p.Status = w.profileStatus
	return p
}

func (w *placeWorld) effective() *engine_profile_entity.EngineProfile {
	if w.noEngine {
		return nil
	}
	return w.profile()
}

// dispatch 是真的派发服务，端口都从 w 取数。
func (w *placeWorld) dispatch() dispatch_svc.DispatchSvc {
	devices := mock_dispatch_svc.NewMockDevices(w.ctrl)
	devices.EXPECT().Self().Return(placeSelf, nil).AnyTimes()
	devices.EXPECT().Account(gomock.Any()).Return(nil, false).AnyTimes()
	devices.EXPECT().Paired(gomock.Any()).DoAndReturn(func(context.Context) ([]dispatch_svc.PairedDevice, error) {
		out := make([]dispatch_svc.PairedDevice, 0, len(w.paired))
		for _, d := range w.paired {
			out = append(out, dispatch_svc.PairedDevice{ID: d.ID, Fingerprint: d.DaemonFingerprint, Name: d.Name, Online: d.Online})
		}
		return out, w.pairedErr
	}).AnyTimes()
	facts := mock_dispatch_svc.NewMockFacts(w.ctrl)
	facts.EXPECT().Reports(gomock.Any()).DoAndReturn(func(context.Context) map[devicefp.Carrier]*syncwire.DeviceFactsReport {
		w.planned++
		report := func(found bool) *syncwire.DeviceFactsReport {
			return &syncwire.DeviceFactsReport{Runtimes: []syncwire.RuntimeFact{
				{Runtime: "claudecode", Found: found, NativeLogin: syncwire.NativeLoginLoggedIn},
			}}
		}
		return map[devicefp.Carrier]*syncwire.DeviceFactsReport{
			placeSelf: report(w.localRuns), testDeviceFingerprint(7): report(w.boxRuns),
		}
	}).AnyTimes()
	prefs := mock_dispatch_svc.NewMockPrefs(w.ctrl)
	prefs.EXPECT().Order(gomock.Any()).DoAndReturn(func(context.Context) ([]dispatch_svc.DevicePref, error) {
		return []dispatch_svc.DevicePref{{Fingerprint: testDeviceFingerprint(7), SortOrder: 1}, {Fingerprint: placeSelf, SortOrder: 2}}, w.planErr
	}).AnyTimes()
	prefs.EXPECT().LocalFirst(gomock.Any()).DoAndReturn(func(context.Context) (bool, error) { return !w.boxFirst, nil }).AnyTimes()
	engines := mock_dispatch_svc.NewMockEngines(w.ctrl)
	engines.EXPECT().Agent(gomock.Any(), int64(401)).Return(&agent_entity.Agent{ID: 401}, nil).AnyTimes()
	engines.EXPECT().Effective(gomock.Any(), int64(401)).DoAndReturn(
		func(context.Context, int64) (*engine_profile_entity.EngineProfile, error) { return w.effective(), nil }).AnyTimes()
	engines.EXPECT().Profile(gomock.Any(), int64(31)).DoAndReturn(
		func(context.Context, int64) (*engine_profile_entity.EngineProfile, error) { return w.profile(), nil }).AnyTimes()
	providers := mock_dispatch_svc.NewMockProviders(w.ctrl)
	projects := mock_dispatch_svc.NewMockProjects(w.ctrl)
	projects.EXPECT().Find(gomock.Any(), int64(5)).Return(
		&project_entity.Project{ID: 5, Name: "site", Path: "/self/site", Status: consts.ACTIVE}, nil).AnyTimes()
	projects.EXPECT().Locations(gomock.Any(), int64(5)).DoAndReturn(
		func(context.Context, int64) ([]*project_location_entity.ProjectLocation, error) {
			return w.locations, w.locationErr
		}).AnyTimes()
	projects.EXPECT().SelfCwd(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, *chat_entity.Session) (string, error) { return w.selfDir, w.selfCwdErr }).AnyTimes()
	sessions := mock_dispatch_svc.NewMockSessions(w.ctrl)
	sessions.EXPECT().Find(gomock.Any(), int64(900)).DoAndReturn(func(context.Context, int64) (*chat_entity.Session, error) {
		cp := w.sess
		return &cp, w.sessErr
	}).AnyTimes()
	return dispatch_svc.New(dispatch_svc.Deps{
		Devices: devices, Facts: facts, Prefs: prefs, Engines: engines, Providers: providers, Projects: projects, Sessions: sessions,
	})
}

// seen 是一处消费方实际用到的：连的配对行（0 = 没连）、用了本机、读的目录、错误码、钉没钉住。
// 这一处不涉及的留零值。
type seen struct {
	row    int64
	local  bool
	cwd    string
	code   int
	pinned bool
	// blank 是「够不着、没有可显示的」（Git 的 notARepo）。
	blank bool
}

func placeErrCode(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		return 0
	}
	var appErr *httputils.Error
	require.True(t, errors.As(err, &appErr), "want a coded error, got %v", err)
	return appErr.Code
}

// devices 装上这次观察用的设备服务：配对表与 w 一致；连接池记下借了哪一行，gitRoot 非 nil 时连得上、
// 记下远端 Git 请求的目录，否则拨不通。
func (w *placeWorld) devices(borrowed *int64, gitRoot *string) remote_device_svc.ConnPool {
	w.t.Helper()
	pool := mock_remote_device_svc.NewMockConnPool(w.ctrl)
	pool.EXPECT().Borrow(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id int64) (remote_device_svc.Lease, error) {
		*borrowed = id
		if gitRoot == nil {
			return nil, errors.New("connection refused")
		}
		lease := mock_remote_device_svc.NewMockLease(w.ctrl)
		lease.EXPECT().Client().Return(newGitStateProtoClient(w.t,
			func(req *agentrewire.WorkspaceFsGitStateRequest) (*agentrewire.WorkspaceFsGitStateResponse, error) {
				*gitRoot = req.Root
				return &agentrewire.WorkspaceFsGitStateResponse{Branch: "remote"}, nil
			})).AnyTimes()
		lease.EXPECT().Release().AnyTimes()
		return lease, nil
	}).AnyTimes()
	rds := mock_remote_device_svc.NewMockRemoteDeviceSvc(w.ctrl)
	rds.EXPECT().DeviceFingerprint().Return(placeSelf, nil).AnyTimes()
	rds.EXPECT().List(gomock.Any()).DoAndReturn(func(context.Context) ([]*remote_device_svc.DeviceView, error) {
		if w.pairedErr != nil {
			return nil, w.pairedErr
		}
		return w.paired, nil
	}).AnyTimes()
	// 会话头问的那一份设备状态（名称 / 在线 / 是否已移除）：同一张配对表，同一份读失败。
	rds.EXPECT().SessionDevice(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, fp devicefp.Carrier) (*remote_device_svc.SessionDeviceState, error) {
			if w.pairedErr != nil {
				return nil, w.pairedErr
			}
			for _, d := range w.paired {
				if d != nil && d.DaemonFingerprint == fp {
					return &remote_device_svc.SessionDeviceState{ID: d.ID, Name: d.Name, Online: d.Online}, nil
				}
			}
			return nil, nil
		}).AnyTimes()
	rds.EXPECT().Pool().Return(pool).AnyTimes()
	prev := remote_device_svc.Default()
	remote_device_svc.SetDefault(rds)
	w.t.Cleanup(func() { remote_device_svc.SetDefault(prev) })
	return pool
}

func (w *placeWorld) chat(pool remote_device_svc.ConnPool) *chatSvc {
	svc := NewChat(NoopEmitter{}).(*chatSvc)
	svc.setConnPoolForTest(pool)
	return svc
}

// localDirOf 把本机 Git 读到的分支换回目录。
func (w *placeWorld) localDirOf(branch string) string {
	switch branch {
	case "self":
		return w.selfDir
	case "own":
		return w.ownDir
	}
	return ""
}

func (w *placeWorld) files(ctx context.Context) seen {
	var (
		out     seen
		gitRoot string
	)
	w.devices(&out.row, &gitRoot)
	workspace_fs_svc.RegisterSessionWorkspaceResolver(func(ctx context.Context, id int64) (int64, string, error) {
		return dispatch_svc.Dispatch().ResolveSessionWorkspace(ctx, id)
	})
	defer workspace_fs_svc.RegisterSessionWorkspaceResolver(nil)
	state, err := workspace_fs_svc.Default().GitState(ctx, 900, "")
	if out.code = placeErrCode(w.t, err); err != nil {
		return out
	}
	if out.row > 0 {
		out.cwd = gitRoot
		return out
	}
	out.local, out.cwd = true, w.localDirOf(state.Branch)
	return out
}

func (w *placeWorld) git(ctx context.Context) seen {
	var (
		out     seen
		gitRoot string
	)
	resp, err := w.chat(w.devices(&out.row, &gitRoot)).GetSessionGitState(ctx, &GetSessionGitStateRequest{SessionID: 900})
	if out.code = placeErrCode(w.t, err); err != nil {
		return out
	}
	switch {
	case out.row > 0:
		out.cwd = gitRoot
	case resp.State.NotARepo:
		out.blank = true
	default:
		out.local, out.cwd = true, w.localDirOf(resp.State.Branch)
	}
	return out
}

func (w *placeWorld) command(ctx context.Context) seen {
	var out seen
	scope, err := dispatch_svc.Dispatch().ResolveLocalCommandScope(ctx, &dispatch_svc.ScopeRequest{SessionID: 900})
	if out.code = placeErrCode(w.t, err); err != nil {
		return out
	}
	out.local, out.cwd = scope.DeviceID == "", scope.Cwd
	out.row = w.rowOf(scope.DeviceID)
	return out
}

func (w *placeWorld) rowOf(device devicefp.Carrier) int64 {
	for _, d := range w.paired {
		if device != "" && d.DaemonFingerprint == device {
			return d.ID
		}
	}
	return 0
}

// approvals 依次跑四个投递入口。拨不通那台设备不影响它们选了哪台，那时不看错误码。
func (w *placeWorld) approvals(ctx context.Context) map[string]seen {
	entries := map[string]func(*chatSvc) error{
		"tool": func(s *chatSvc) error {
			_, err := s.AnswerToolPermission(ctx, &AnswerToolPermissionRequest{SessionID: 900, RequestID: "r", Allow: true})
			return err
		},
		"answer": func(s *chatSvc) error {
			_, err := s.AnswerUserQuestion(ctx, &AnswerUserQuestionRequest{
				SessionID: 900, RequestID: "r", Answers: []blocks.AskAnswerDTO{{}},
			})
			return err
		},
		"exec": func(s *chatSvc) error {
			_, err := s.ResolveExecApproval(ctx, &ResolveExecApprovalRequest{SessionID: 900, ApprovalID: "r", Decision: "allow-once"})
			return err
		},
		"mode": func(s *chatSvc) error {
			_, err := s.SetPermissionMode(ctx, &SetPermissionModeRequest{SessionID: 900, Mode: "plan"})
			return err
		},
	}
	out := make(map[string]seen, len(entries))
	for name, run := range entries {
		var got seen
		w.rt.delivered = nil
		err := run(w.chat(w.devices(&got.row, nil)))
		if got.row == 0 {
			got.code = placeErrCode(w.t, err)
		}
		got.local = len(w.rt.delivered) == 1 && w.rt.delivered[0] == name
		out[name] = got
	}
	return out
}

func (w *placeWorld) agrctl(ctx context.Context) (seen, string) {
	var out seen
	d, err := w.chat(w.devices(&out.row, nil)).DetailCtlConversation(ctx, 900)
	if out.code = placeErrCode(w.t, err); err != nil {
		return out, ""
	}
	if out.code = placeErrCode(w.t, d.DeviceErr); d.DeviceErr != nil && !w.noEngine {
		assert.Equal(w.t, "Claude", d.Backend, "答不出在哪不影响其余详情")
	}
	assert.Zero(w.t, out.row, "agrctl 不为查位置联系设备")
	out.pinned = d.Pinned
	return out, d.Device
}

func (w *placeWorld) header(ctx context.Context) (seen, ChatSessionDetail) {
	var out seen
	resp, err := w.chat(w.devices(&out.row, nil)).LoadSession(ctx, &LoadSessionRequest{SessionID: 900})
	if out.code = placeErrCode(w.t, err); err != nil {
		return out, ChatSessionDetail{}
	}
	assert.Zero(w.t, out.row, "打开会话不为查位置联系设备")
	return out, resp.Session
}

type placeCase struct {
	name  string
	setup func(w *placeWorld)
	// device 空 = 本机；unpaired = 那台设备没在本机配对。
	device   devicefp.Carrier
	unpaired bool
	// cwd 取值：self / own / 其它原样；noCwd = 那台设备自己兜底。
	cwd    string
	noCwd  bool
	pinned bool
	// placeErr：答不出在哪台，谁都报这个码；lookupErr：知道在哪台，但配对表读不出来；cwdErr：知道在
	// 哪台、答不出目录；sessionErr：会话读不出来。
	placeErr, cwdErr      int
	lookupErr, sessionErr bool
	// plans 是答一次「在哪」跑几次派发判定：会话行上记着的恒为 0。
	plans int
}

func placeCases() []placeCase {
	box := testDeviceFingerprint(7)
	errRead := errors.New("database is locked")
	onBox := func(w *placeWorld) {
		w.sess.EngineProfileID, w.sess.ExecDeviceID, w.sess.ExecDeviceFingerprint = 31, 7, box
	}
	elsewhere := &project_location_entity.ProjectLocation{
		ProjectID: 5, DeviceFingerprint: testDeviceFingerprint(8), Path: "/other/site", Status: consts.ACTIVE,
	}
	location := func(status int, path string) *project_location_entity.ProjectLocation {
		return &project_location_entity.ProjectLocation{ProjectID: 5, DeviceFingerprint: box, Path: path, Status: status}
	}
	return []placeCase{
		// ── 已钉住：派发此刻选另一台也不换 ──
		{name: "pinned local", pinned: true, cwd: "self", setup: func(w *placeWorld) { w.sess.EngineProfileID, w.boxFirst = 31, true }},
		{name: "pinned with this computer's own fingerprint", pinned: true, cwd: "self", setup: func(w *placeWorld) {
			w.sess.EngineProfileID, w.sess.ExecDeviceFingerprint, w.boxFirst = 31, placeSelf, true
		}},
		{name: "pinned remote free session", pinned: true, device: box, noCwd: true, setup: onBox},
		{name: "pinned remote, re-paired as a new row", pinned: true, device: box, cwd: "/srv/site", setup: func(w *placeWorld) {
			onBox(w)
			w.sess.ExecDeviceID, w.sess.ProjectID = 3, 5
			w.locations = []*project_location_entity.ProjectLocation{location(consts.ACTIVE, "/srv/site")}
		}},
		{name: "pinned remote, no longer paired", pinned: true, device: "sha256:gone", unpaired: true, setup: func(w *placeWorld) {
			w.sess.EngineProfileID, w.sess.ExecDeviceID, w.sess.ExecDeviceFingerprint = 31, 7, "sha256:gone"
		}},
		{name: "pinned to a deleted profile", pinned: true, device: box, cwd: "/srv/site", setup: func(w *placeWorld) {
			onBox(w)
			w.profileStatus, w.sess.ProjectID = consts.DELETE, 5
			w.locations = []*project_location_entity.ProjectLocation{location(consts.ACTIVE, "/srv/site")}
		}},
		{name: "pinned remote with its own cwd", pinned: true, device: box, cwd: "/box/own", setup: func(w *placeWorld) {
			onBox(w)
			w.sess.ProjectID, w.sess.Cwd = 5, "/box/own" // 先于项目路径
			w.locations = []*project_location_entity.ProjectLocation{location(consts.ACTIVE, "/srv/site")}
		}},
		// ── 还没定：第一轮会派到哪台就是哪台 ──
		{name: "unpinned, dispatch picks this computer", cwd: "self", plans: 1, setup: func(*placeWorld) {}},
		{name: "unpinned, dispatch picks a remote device", device: box, noCwd: true, plans: 1, setup: func(w *placeWorld) { w.boxFirst = true }},
		{name: "unpinned project, dispatch picks a remote device", device: box, cwd: "/srv/site", plans: 1, setup: func(w *placeWorld) {
			w.boxFirst, w.sess.ProjectID = true, 5
			w.locations = []*project_location_entity.ProjectLocation{location(consts.ACTIVE, "/srv/site")}
		}},
		{name: "unpinned, no device can run it", placeErr: code.DispatchNoEligibleDevice, plans: 1, setup: func(w *placeWorld) {
			w.localRuns, w.boxRuns = false, false
		}},
		{name: "unpinned, no effective engine", placeErr: code.EngineProfileRequired, setup: func(w *placeWorld) { w.noEngine = true }},
		// ── 没钉住、但已经定了设备（导入的会话） ──
		{name: "imported here", cwd: "own", setup: func(w *placeWorld) {
			w.sess.ProviderSessionID, w.sess.Cwd, w.boxFirst = "cli-1", w.ownDir, true
		}},
		{name: "imported here with only its own cwd", cwd: "own", setup: func(w *placeWorld) { w.sess.Cwd, w.boxFirst = w.ownDir, true }},
		{name: "imported here with only its provider session", cwd: "self", setup: func(w *placeWorld) {
			w.sess.ProviderSessionID, w.boxFirst = "cli-1", true
		}},
		{name: "imported from a device", device: box, cwd: "/box/repo", setup: func(w *placeWorld) {
			w.sess.ExecDeviceID, w.sess.ExecDeviceFingerprint = 3, box
			w.sess.ProviderSessionID, w.sess.Cwd = "cli-1", "/box/repo"
		}},
		{name: "imported from a device that can no longer run it", device: box, noCwd: true, setup: func(w *placeWorld) {
			w.sess.ExecDeviceID, w.sess.ExecDeviceFingerprint, w.sess.ProviderSessionID = 7, box, "cli-1"
			w.boxRuns = false
		}},
		{name: "imported from a removed device", device: "sha256:gone", unpaired: true, cwd: "/box/repo", setup: func(w *placeWorld) {
			w.sess.ExecDeviceID, w.sess.ExecDeviceFingerprint = 7, "sha256:gone"
			w.sess.ProviderSessionID, w.sess.Cwd = "cli-1", "/box/repo"
		}},
		// ── 知道在哪台，答不出目录 ──
		{name: "remote project without a path there", pinned: true, device: box, cwdErr: code.ProjectLocationMissing, setup: func(w *placeWorld) {
			onBox(w)
			w.sess.ProjectID = 5
			w.locations = []*project_location_entity.ProjectLocation{elsewhere} // 别的设备上的路径不算
		}},
		{name: "remote project with only inactive or blank paths", pinned: true, device: box, cwdErr: code.ProjectLocationMissing, setup: func(w *placeWorld) {
			onBox(w)
			w.sess.ProjectID = 5
			w.locations = []*project_location_entity.ProjectLocation{location(consts.DELETE, "/srv/old"), location(consts.ACTIVE, "  ")}
		}},
		{name: "remote project, paths cannot be read", pinned: true, device: box, cwdErr: code.OperationFailed, setup: func(w *placeWorld) {
			onBox(w)
			w.sess.ProjectID, w.locationErr = 5, errRead
		}},
		{name: "local project without a path here", pinned: true, cwdErr: code.ProjectLocalPathMissing, setup: func(w *placeWorld) {
			w.sess.EngineProfileID, w.sess.ProjectID = 31, 5
			w.selfCwdErr = i18n.NewError(context.Background(), code.ProjectLocalPathMissing)
		}},
		// ── 读不出来 ──
		{name: "the session cannot be read", sessionErr: true, setup: func(w *placeWorld) { w.sessErr = errRead }},
		{name: "dispatch cannot be read", placeErr: code.OperationFailed, setup: func(w *placeWorld) { w.planErr = errRead }},
		{name: "unpinned, the paired devices cannot be read", placeErr: code.OperationFailed, setup: func(w *placeWorld) { w.pairedErr = errRead }},
		{name: "pinned remote, the paired devices cannot be read", pinned: true, device: box, lookupErr: true, setup: func(w *placeWorld) {
			onBox(w)
			w.pairedErr = errRead
		}},
	}
}

// Given 会话的某一种状态，When 会话文件、Git 状态、命令作用域、四个审批入口、agrctl 与会话头各自
// 读它在哪，Then 设备、目录、钉没钉住与错误都一致，没有一处回落到本机，也没有一处写会话行。
func TestSessionPlace_EveryConsumerGivesTheSameAnswer(t *testing.T) {
	for _, c := range placeCases() {
		t.Run(c.name, func(t *testing.T) {
			w := newPlaceWorld(t)
			c.setup(w)
			ctx := context.Background()

			want := seen{row: w.rowOf(c.device), local: c.device == "", cwd: c.cwd}
			switch c.cwd {
			case "self":
				want.cwd = w.selfDir
			case "own":
				want.cwd = w.ownDir
			}
			wantDir, wantGit, wantCommand, wantApproval := want, want, want, seen{row: want.row, local: want.local}
			wantCtl := seen{pinned: c.pinned}
			switch {
			case c.sessionErr:
				wantDir = seen{code: code.OperationFailed}
				wantGit, wantCommand, wantApproval, wantCtl = wantDir, wantDir, wantDir, wantDir
			case c.placeErr != 0:
				wantDir = seen{code: c.placeErr}
				wantGit, wantCommand, wantApproval = wantDir, wantDir, wantDir
				wantCtl.code = c.placeErr
			case c.lookupErr:
				wantDir = seen{code: code.OperationFailed}
				wantGit, wantCommand, wantApproval, wantCtl = wantDir, wantDir, wantDir, wantDir
			case c.cwdErr != 0:
				wantDir = seen{code: c.cwdErr}
				wantGit, wantCommand = wantDir, wantDir
			case c.unpaired: // 各个入口保持各自原来的错误，都不回落本机
				wantDir = seen{code: code.RemoteDeviceNotFound}
				wantGit = seen{blank: true}
				wantCommand = seen{code: code.EngineProfileInvalidDevice}
				wantApproval = seen{code: code.EngineProfileTypeUnsupported}
			case c.noCwd:
				wantDir = seen{code: code.WorkspaceFsNoCwd}
				wantGit = seen{blank: true}
			}

			assert.Equal(t, wantDir, w.files(ctx), "会话文件")
			assert.Equal(t, wantGit, w.git(ctx), "Git 状态")
			assert.Equal(t, wantCommand, w.command(ctx), "命令作用域")
			for name, got := range w.approvals(ctx) {
				entry := wantApproval
				if name == "mode" && c.unpaired {
					entry.code = code.ChatPermissionModeUnsupported
				}
				assert.Equal(t, entry, got, "审批：%s", name)
			}

			ctl, label := w.agrctl(ctx)
			assert.Equal(t, wantCtl, ctl, "agrctl")
			switch {
			case c.sessionErr || c.lookupErr:
			case c.placeErr != 0:
				assert.Equal(t, CtlDeviceUndecided, label)
			case c.device == "":
				assert.Equal(t, CtlLocalDevice, label)
			case c.unpaired:
				assert.Equal(t, string(c.device), label)
			default:
				assert.Equal(t, "box", label)
			}

			head, detail := w.header(ctx)
			if c.sessionErr {
				assert.Equal(t, code.OperationFailed, head.code, "会话头")
				return
			}
			assert.Zero(t, head.code, "会话头总能打开")
			assert.Equal(t, c.device, detail.DeviceID, "会话头的设备")
			if !w.noEngine {
				assert.Equal(t, "claudecode", detail.BackendType, "引擎字段不受「在哪」影响")
			}
			switch {
			case c.placeErr != 0:
				assert.Zero(t, detail.ExecTargetCount, "答不出在哪时不显示机器，不能写成本机")
				assert.Empty(t, detail.Cwd)
			case c.cwdErr != 0:
				assert.Empty(t, detail.Cwd)
				wantReason := map[int]string{code.ProjectLocationMissing: "location-missing", code.ProjectLocalPathMissing: "local-path-missing"}
				assert.Equal(t, wantReason[c.cwdErr], detail.CwdUnavailableReason)
			default:
				assert.Equal(t, want.cwd, detail.Cwd, "会话头的目录")
			}
		})
	}
}

// Given 状态表里答得出目录的每一种状态，When 真的起一轮、复制启动命令、设置目标，Then 三处用的目录
// 就是会话文件显示的那一个：在远端跑却用了本机的目录，会在错的地方读写文件。
func TestSessionPlace_WhatRunsUsesTheSameDirectory(t *testing.T) {
	for _, c := range placeCases() {
		if c.sessionErr || c.lookupErr || c.placeErr != 0 || c.cwdErr != 0 || c.noCwd {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			w := newPlaceWorld(t)
			c.setup(w)
			allowUnsetAppSettings(t, w.ctrl)
			w.sess.MemorySnapshotTaken = true // 快照已经取过就原样沿用，这里不看记忆
			projects := mock_project_repo.NewMockProjectRepo(w.ctrl)
			projects.EXPECT().Find(gomock.Any(), int64(5)).Return(&project_entity.Project{ID: 5, Status: consts.ACTIVE}, nil).AnyTimes()
			prev := project_repo.Project()
			project_repo.RegisterProject(projects)
			t.Cleanup(func() { project_repo.RegisterProject(prev) })
			ctx := context.Background()
			want := c.cwd
			switch c.cwd {
			case "self":
				want = w.selfDir
			case "own":
				want = w.ownDir
			}
			var row int64
			svc := w.chat(w.devices(&row, nil))
			svc.gateway = newRecordingGateway() // 本机的 Claude Code 每轮都要签一个 hook 用的 token
			sess, member := w.sess, &agent_entity.Agent{ID: 401, Name: "planner", Status: consts.ACTIVE}
			be, err := sessionExecBackend(ctx, &sess, member)
			require.NoError(t, err)

			goalCwd, err := chatGoalHost{s: svc}.ResolveSessionCwd(ctx, &sess, be)
			require.NoError(t, err)
			assert.Equal(t, want, goalCwd, "目标")

			req, err := svc.buildRunRequest(ctx, &sess, member, be, nil,
				&chat_entity.Message{SessionID: 900, Role: "user"}, &chat_entity.Message{SessionID: 900, Role: "assistant"},
				"", false, w.rt)
			require.NoError(t, err)
			assert.Equal(t, want, req.Cwd, "这一轮")

			launch, err := svc.GetLaunchCommand(ctx, &LaunchCommandRequest{SessionID: 900})
			require.NoError(t, err)
			assert.Contains(t, launch.Command, want, "启动命令")
		})
	}
}

// Given 同一张状态表，When 各处各答一次，Then 会话行上记着的位置一次派发都不跑；还没定的每处只跑
// 一次，会话头也不再多跑一次；逐行要答的地方（agrctl 的列表与等待轮询、待决策、改会话设置）从不跑。
func TestSessionPlace_DispatchRunsOnlyWhenItDecidesThePlace(t *testing.T) {
	for _, c := range placeCases() {
		if c.sessionErr {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			w := newPlaceWorld(t)
			c.setup(w)
			ctx := context.Background()
			count := func(run func()) int {
				w.planned = 0
				run()
				return w.planned
			}
			assert.Equal(t, c.plans, count(func() { w.files(ctx) }), "会话文件")
			assert.Equal(t, c.plans, count(func() { w.git(ctx) }), "Git 状态")
			assert.Equal(t, c.plans, count(func() { w.agrctl(ctx) }), "agrctl get session")
			if c.placeErr == 0 && c.plans > 0 {
				assert.Equal(t, 1, count(func() { w.header(ctx) }), "会话头")
			}

			var row int64
			svc := w.chat(w.devices(&row, nil))
			assert.Zero(t, count(func() { _, _ = svc.DescribeCtlConversation(ctx, 900) }), "agrctl wait / tail 的轮询")
			assert.Zero(t, count(func() { _, _ = svc.PendingCtlWaiters(ctx, 900) }), "待决策")
			assert.Zero(t, count(func() {
				sess := w.sess
				_, _ = sessionProviderBackend(ctx, &sess)
			}), "改会话设置")
			assert.Zero(t, row, "这些都不联系设备")
		})
	}
}

// Given 一页会话里有本机的、远端的与还没定的，When agrctl 列出它们，Then 不为任何一行派发，钥匙串
// 与配对表整页各只读一次；配对表读不出来时报错，不拿别的名字顶替。
func TestListCtlConversations_ReadsThePlaceWithoutDispatchingPerRow(t *testing.T) {
	w := newPlaceWorld(t)
	_, m, svc := setupEnginePinTest(t)
	dispatch_svc.RegisterDispatch(w.dispatch())
	var rows []*chat_entity.Session
	for i := int64(1); i <= 30; i++ {
		sess := &chat_entity.Session{ID: i, AgentID: 401, ConversationID: convID(i), AgentStatus: "idle", Status: consts.ACTIVE}
		switch i % 3 {
		case 0:
			sess.EngineProfileID, sess.ExecDeviceID, sess.ExecDeviceFingerprint = 31, 7, testDeviceFingerprint(7)
		case 1:
			sess.EngineProfileID = 31
		}
		rows = append(rows, sess)
	}
	m.session.EXPECT().ListIndexPaged(gomock.Any(), gomock.Any(), 0, gomock.Any()).Return(rows, nil).AnyTimes()
	m.agent.EXPECT().Find(gomock.Any(), int64(401)).Return(&agent_entity.Agent{ID: 401}, nil).AnyTimes()
	for _, listErr := range []error{nil, errors.New("database is locked")} {
		t.Run(fmt.Sprintf("paired table error: %v", listErr), func(t *testing.T) {
			rds := mock_remote_device_svc.NewMockRemoteDeviceSvc(gomock.NewController(t))
			rds.EXPECT().DeviceFingerprint().Return(placeSelf, nil).Times(1)
			rds.EXPECT().List(gomock.Any()).Return(w.paired, listErr).Times(1)
			prev := remote_device_svc.Default()
			remote_device_svc.SetDefault(rds)
			t.Cleanup(func() { remote_device_svc.SetDefault(prev) })

			w.planned = 0
			got, err := svc.ListCtlConversations(context.Background(), CtlListFilter{})
			assert.Zero(t, w.planned)
			if listErr != nil {
				requireEngineCode(t, err, code.OperationFailed)
				return
			}
			require.NoError(t, err)
			require.Len(t, got, 30)
			assert.Equal(t, []string{CtlLocalDevice, CtlDeviceUndecided, "box"}, []string{got[0].Device, got[1].Device, got[2].Device})
			assert.Equal(t, []bool{true, false, true}, []bool{got[0].Pinned, got[1].Pinned, got[2].Pinned})
		})
	}
}

// Given 一条跑在远端设备上的会话，When agrctl wait / tail 反复描述它（每秒一次，外加每个流事件一次）、
// 待决策反复读它，Then 会话位置这条规则对本机指纹（每读一次都起一个系统钥匙串子进程）只读成功一次；
// 读失败的那次不记住，下次再读。
func TestPolledReads_ReadTheKeychainAtMostOnce(t *testing.T) {
	w := newPlaceWorld(t)
	w.sess.EngineProfileID, w.sess.ExecDeviceID, w.sess.ExecDeviceFingerprint = 31, 7, testDeviceFingerprint(7)
	var reads int
	readErr := errors.New("keychain locked")
	rds := mock_remote_device_svc.NewMockRemoteDeviceSvc(w.ctrl)
	rds.EXPECT().DeviceFingerprint().DoAndReturn(func() (devicefp.Carrier, error) {
		reads++
		return placeSelf, readErr
	}).AnyTimes()
	rds.EXPECT().List(gomock.Any()).Return(w.paired, nil).AnyTimes()
	prev := remote_device_svc.Default()
	remote_device_svc.SetDefault(rds)
	t.Cleanup(func() { remote_device_svc.SetDefault(prev) })
	svc := NewChat(NoopEmitter{}).(*chatSvc)
	ctx := context.Background()
	describe := func() {
		c, err := svc.DescribeCtlConversation(ctx, 900)
		require.NoError(t, err)
		assert.Equal(t, "box", c.Device)
	}

	describe()
	assert.Equal(t, 1, reads)
	readErr = nil
	for range 5 {
		describe()
	}
	assert.Equal(t, 2, reads, "失败的那次不记住，成功之后不再读")

	reads = 0
	for range 5 {
		sess := w.sess
		_, err := svc.peerSessionExecBackend(ctx, &sess)
		require.NoError(t, err)
	}
	assert.Zero(t, reads, "待决策与描述共用同一次读取")
}
