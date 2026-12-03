package chat_svc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/gogo"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"gorm.io/gorm"
	gormtests "gorm.io/gorm/utils/tests"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/canonical"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	piagentrt "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/protorpctest"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件锁住 spec 2026-11-30「钉住会话」：开跑前设备与引擎配置一起保存成功；没保存成功时这
// 一轮不开跑、什么都不留下、报可重试的错误，再发一次照常钉住并开跑。仓储是 mockgen 的
// mock，它们背后是内存里的几行（rows / messages），断言落在「库里最后是什么」与「runtime 那
// 一刻看到库里是什么」上。

var errPinWrite = errors.New("disk I/O error at /Users/someone/agentre.db")

// txOnlyPool 只会开 / 提交空事务：仓储全是 mock，事务里没有 SQL；真有 SQL 发出来会当场 panic。
type txOnlyPool struct{ gorm.ConnPool }

func (txOnlyPool) BeginTx(context.Context, *sql.TxOptions) (gorm.ConnPool, error) {
	return &txOnlyTx{}, nil
}

type txOnlyTx struct{ gorm.ConnPool }

func (*txOnlyTx) Commit() error   { return nil }
func (*txOnlyTx) Rollback() error { return nil }

// pinRuntime 记下每一次进到 runtime 的调用，以及那一刻库里这一行的样子。
type pinRuntime struct {
	env   *sessionPinEnv
	calls []pinRuntimeCall
	// fixedInTurn 为 true 时像 Codex 一样不许在轮中切权限模式。
	fixedInTurn bool
}

type pinRuntimeCall struct {
	method string
	row    chat_entity.Session
	req    agentruntime.RunRequest
}

func (r *pinRuntime) record(method string, sessionID int64, req agentruntime.RunRequest) {
	r.env.mu.Lock()
	defer r.env.mu.Unlock()
	call := pinRuntimeCall{method: method, req: req}
	if row := r.env.rows[sessionID]; row != nil {
		call.row = *row
	}
	r.calls = append(r.calls, call)
}

func (r *pinRuntime) methods() []string {
	r.env.mu.Lock()
	defer r.env.mu.Unlock()
	out := make([]string, 0, len(r.calls))
	for _, c := range r.calls {
		out = append(out, c.method)
	}
	return out
}

func (r *pinRuntime) Capabilities() capability.Capabilities {
	return capability.Capabilities{
		Set: map[capability.Capability]bool{capability.CapCompact: true, capability.CapGoal: true},
		PermissionModeMeta: capability.PermissionModeMeta{
			AllowedModes: []string{"default", "acceptEdits", "plan"}, DefaultMode: "acceptEdits",
			SwitchableDuringTurn: !r.fixedInTurn,
		},
	}
}

func (r *pinRuntime) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.record("Run", req.SessionID, req)
	events := make(chan agentruntime.Event, 1)
	events <- agentruntime.TextDelta{Text: "ok"}
	close(events)
	return events, &agentruntime.RunResult{ProviderSessionID: "cli-1"}, nil
}

// PrepareRun 是 Pi 在落库之前起 RPC 进程的那一步；这里到此为止。
func (r *pinRuntime) PrepareRun(_ context.Context, req agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	r.record("PrepareRun", req.SessionID, req)
	return nil, errors.New("pi process reached")
}

func (r *pinRuntime) SetPermissionMode(_ context.Context, sessionID int64, _ string) error {
	r.record("SetPermissionMode", sessionID, agentruntime.RunRequest{})
	return nil
}

func (r *pinRuntime) GetGoal(_ context.Context, req agentruntime.GoalRequest) (*agentruntime.Goal, error) {
	r.record("GetGoal", req.SessionID, agentruntime.RunRequest{})
	return &agentruntime.Goal{ThreadID: "thread-1"}, nil
}

func (r *pinRuntime) SetGoal(_ context.Context, req agentruntime.GoalRequest) (*agentruntime.Goal, error) {
	r.record("SetGoal", req.SessionID, agentruntime.RunRequest{})
	return &agentruntime.Goal{ThreadID: "thread-1"}, nil
}

func (r *pinRuntime) ClearGoal(_ context.Context, req agentruntime.GoalRequest) (bool, error) {
	r.record("ClearGoal", req.SessionID, agentruntime.RunRequest{})
	return true, nil
}

type sessionPinEnv struct {
	*enginePinMocks
	t    *testing.T
	ctrl *gomock.Controller
	ctx  context.Context
	svc  *chatSvc
	rt   *pinRuntime

	mu       sync.Mutex
	rows     map[int64]*chat_entity.Session
	messages []*chat_entity.Message
	// pinErrs / createErrs 依次让接下来的 PinSession / Create 失败；用完即恢复正常。
	pinErrs, createErrs []error
	// createMessageErr 让写消息行失败。
	createMessageErr error
	// beforePin 在下一次 PinSession 落到「库」之前跑一次（持锁），模拟并发的另一个写入方。
	beforePin func()
	// created 是每次建行那一刻的会话实体；pinned 是走到 PinSession 的写入（含失败的）。
	created []chat_entity.Session
	pinned  []chat_repo.SessionPin
	// execWrites 是 UpdateExecDaemon 真正写进行里的设备，execAttempts 是走到它的次数（含按条件没写
	// 的）；borrowed 是每次借远端连接那一刻库里的行。
	execWrites   []devicefp.Carrier
	execAttempts int
	borrowed     []chat_entity.Session
	deleted      int
	// latest 是最近一条 assistant 消息。
	latest *chat_entity.Message
	events []string
	nextID int64
}

// setupSessionPinEnv 装好一条会话从派发到跑完一轮所需的依赖；引擎配置是 claudeProfile(31)，
// 派发默认选中本机。
func setupSessionPinEnv(t *testing.T) *sessionPinEnv {
	t.Helper()
	_, m, svc := setupEnginePinTest(t)
	env := &sessionPinEnv{
		enginePinMocks: m, t: t, ctrl: gomock.NewController(t), svc: svc,
		rows: map[int64]*chat_entity.Session{}, nextID: 1000,
	}
	env.rt = &pinRuntime{env: env}
	// 自己启动的轮次必须在仓储 mock 还原之前收尾（t.Cleanup 后登记的先跑，这条最后登记）。
	defer t.Cleanup(env.wait)

	gdb, err := gorm.Open(gormtests.DummyDialector{}, &gorm.Config{ConnPool: txOnlyPool{}, DisableAutomaticPing: true})
	require.NoError(t, err)
	env.ctx = db.WithContextDB(context.Background(), gdb)

	svc.emitter = EmitterFunc(func(_ context.Context, name string, _ any) {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.events = append(env.events, name)
	})
	memberEffective(t, claudeProfile(31))
	m.dispatch.plan = chosenOn("", true)
	for _, bt := range []engine_profile_entity.BackendType{
		engine_profile_entity.TypeClaudeCode, engine_profile_entity.TypeCodex, engine_profile_entity.TypePiAgent,
	} {
		t.Cleanup(agentruntime.SwapRuntimeForTest(bt, env.rt))
	}
	m.agent.EXPECT().Find(gomock.Any(), int64(401)).Return(&agent_entity.Agent{ID: 401, Status: consts.ACTIVE, PromptJSON: "[]"}, nil).AnyTimes()
	m.profiles.EXPECT().FindAnyStatus(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id int64) (*engine_profile_entity.EngineProfile, error) {
			return claudeProfile(id), nil
		}).AnyTimes()
	env.stubSessions()
	env.stubMessages()
	allowUnsetAppSettings(t, env.ctrl)
	prevCwd := CurrentCwdResolver()
	RegisterCwdResolver(func(context.Context, *chat_entity.Session) (string, error) { return t.TempDir(), nil })
	t.Cleanup(func() { RegisterCwdResolver(prevCwd) })
	return env
}

// wait 等本用例启动的轮次全部收尾；不该开跑的一轮跑到远端、迟迟不结束时报错，不让整个包卡住。
func (env *sessionPinEnv) wait() {
	env.t.Helper()
	done := make(chan struct{})
	go func() {
		gogo.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		env.t.Error("this test left a turn running")
	}
}

func (env *sessionPinEnv) stubSessions() {
	repo := env.session.EXPECT()
	repo.Find(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id int64) (*chat_entity.Session, error) {
		return env.row(id), nil
	}).AnyTimes()
	repo.FindByConversationID(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, cid string) (*chat_entity.Session, error) {
		env.mu.Lock()
		defer env.mu.Unlock()
		for _, row := range env.rows {
			if row.ConversationID == cid {
				cp := *row
				return &cp, nil
			}
		}
		return nil, nil
	}).AnyTimes()
	repo.Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, s *chat_entity.Session) error {
		env.mu.Lock()
		defer env.mu.Unlock()
		if len(env.createErrs) > 0 {
			err := env.createErrs[0]
			env.createErrs = env.createErrs[1:]
			return err
		}
		env.nextID++
		s.ID = env.nextID
		cp := *s
		env.rows[s.ID] = &cp
		env.created = append(env.created, cp)
		return nil
	}).AnyTimes()
	// 与仓储同一条规则：先写先得，全部钉住列一次写入。
	repo.PinSession(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id int64, pin chat_repo.SessionPin) (chat_repo.SessionPinResult, error) {
			env.mu.Lock()
			defer env.mu.Unlock()
			env.pinned = append(env.pinned, pin)
			if len(env.pinErrs) > 0 {
				err := env.pinErrs[0]
				env.pinErrs = env.pinErrs[1:]
				return chat_repo.SessionPinResult{}, err
			}
			if env.beforePin != nil {
				env.beforePin()
				env.beforePin = nil
			}
			row := env.rows[id]
			if row == nil {
				return chat_repo.SessionPinResult{Outcome: chat_repo.SessionPinMissing}, nil
			}
			stored := chat_repo.SessionPin{
				EngineProfileID: row.EngineProfileID, ExecDeviceID: row.ExecDeviceID, ExecDeviceFingerprint: row.ExecDeviceFingerprint,
			}
			switch {
			case stored.SameTarget(pin):
				return chat_repo.SessionPinResult{Outcome: chat_repo.SessionPinUnchanged, Stored: stored}, nil
			case stored.EngineProfileID > 0 || (stored.ExecDeviceFingerprint != "" && stored.ExecDeviceFingerprint != pin.ExecDeviceFingerprint):
				return chat_repo.SessionPinResult{Outcome: chat_repo.SessionPinConflict, Stored: stored}, nil
			}
			row.EngineProfileID, row.ExecDeviceID, row.ExecDeviceFingerprint = pin.EngineProfileID, pin.ExecDeviceID, pin.ExecDeviceFingerprint
			return chat_repo.SessionPinResult{Outcome: chat_repo.SessionPinSaved, Stored: pin}, nil
		}).AnyTimes()
	repo.Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, s *chat_entity.Session) error {
		env.mu.Lock()
		defer env.mu.Unlock()
		if row := env.rows[s.ID]; row != nil {
			row.AgentStatus, row.LastMessageAt, row.ProviderSessionID = s.AgentStatus, s.LastMessageAt, s.ProviderSessionID
		}
		return nil
	}).AnyTimes()
	repo.UpdatePermissionMode(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id int64, mode string) error {
		env.mu.Lock()
		defer env.mu.Unlock()
		if row := env.rows[id]; row != nil {
			row.PermissionMode = mode
		}
		return nil
	}).AnyTimes()
	repo.UpdateExecDaemon(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id, deviceID int64, fp devicefp.Carrier) error {
			env.mu.Lock()
			defer env.mu.Unlock()
			env.execAttempts++
			// 与仓储同一条规则：没钉住的不动，已钉住的只在同一台设备上更新。
			row := env.rows[id]
			if row == nil || row.EngineProfileID <= 0 || (row.ExecDeviceID != deviceID && row.ExecDeviceFingerprint != fp) {
				return nil
			}
			row.ExecDeviceID, row.ExecDeviceFingerprint = deviceID, fp
			env.execWrites = append(env.execWrites, fp)
			return nil
		}).AnyTimes()
	repo.SaveMemorySnapshot(gomock.Any(), gomock.Any(), gomock.Any()).Return(true, nil).AnyTimes()
}

// daemon 让 7 号配对设备拨得通：连接的另一端是 client，它拒绝 runtime.run。
func (env *sessionPinEnv) daemon(client *recordingDaemonClient) devicefp.Carrier {
	env.t.Helper()
	client.expect(wire.MethodRun, func(_, _ any) error { return errors.New("run refused") })
	installPairedDevice(env.t, env.ctrl, 7)
	pool, lease := mock_remote_device_svc.NewMockConnPool(env.ctrl), mock_remote_device_svc.NewMockLease(env.ctrl)
	pool.EXPECT().Borrow(gomock.Any(), int64(7)).Return(lease, nil).AnyTimes()
	lease.EXPECT().Client().Return(protorpctest.WrapConnection(client)).AnyTimes()
	lease.EXPECT().Closed().Return(make(chan struct{})).AnyTimes()
	lease.EXPECT().Release().AnyTimes()
	env.svc.setConnPoolForTest(pool)
	fp := testDeviceFingerprint(7)
	env.dispatch.plan = chosenOn(fp, false)
	return fp
}

func (env *sessionPinEnv) stubMessages() {
	messages := mock_transcript_repo.NewMockMessageRepo(env.ctrl)
	prevMessages, prevFrames := transcript_repo.Message(), transcript_repo.FrameSeq()
	transcript_repo.RegisterMessage(messages)
	transcript_repo.RegisterFrameSeq(&fakeFrameSeqLedger{})
	env.t.Cleanup(func() {
		transcript_repo.RegisterMessage(prevMessages)
		transcript_repo.RegisterFrameSeq(prevFrames)
	})
	repo := messages.EXPECT()
	repo.NextSeq(gomock.Any(), gomock.Any()).Return(3, nil).AnyTimes()
	repo.Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
		env.mu.Lock()
		defer env.mu.Unlock()
		if env.createMessageErr != nil {
			return env.createMessageErr
		}
		env.nextID++
		msg.ID = env.nextID
		cp := *msg
		env.messages = append(env.messages, &cp)
		return nil
	}).AnyTimes()
	// 历史里有一轮：user(1) 与 assistant(2)，给 Regenerate / Edit 定位。
	user := &chat_entity.Message{ID: 1, SessionID: 900, Role: "user", Seq: 1, ForkAnchor: "anchor-1"}
	_ = user.SetBlocks(userBlocksForSend("hi", nil))
	assistant := &chat_entity.Message{ID: 2, SessionID: 900, Role: "assistant", Seq: 2, BlocksJSON: "[]"}
	repo.Find(gomock.Any(), int64(1)).Return(user, nil).AnyTimes()
	repo.Find(gomock.Any(), int64(2)).Return(assistant, nil).AnyTimes()
	repo.LatestBeforeSeq(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(user, nil).AnyTimes()
	repo.ListMeta(gomock.Any(), gomock.Any()).Return([]*chat_entity.Message{user, assistant}, nil).AnyTimes()
	repo.DeleteFromSeq(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, int64, int) (int64, error) {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.deleted++
		return 2, nil
	}).AnyTimes()
	repo.List(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	repo.FillBlocks(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	repo.Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	repo.UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, msg *chat_entity.Message, _ []*transcript_entity.MessageBlock, _ int) error {
			env.mu.Lock()
			defer env.mu.Unlock()
			for _, row := range env.messages {
				if row.ID == msg.ID {
					row.ErrorText = msg.ErrorText
				}
			}
			return nil
		}).AnyTimes()
	repo.LatestAssistant(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, int64) (*chat_entity.Message, error) {
		return env.latest, nil
	}).AnyTimes()
}

// dispatched 摆一条还没跑过、也没记着任何只存在于某台机器上的东西的会话 900：第一轮在哪由派发定。
func (env *sessionPinEnv) dispatched() *chat_entity.Session {
	sess := env.unpinned()
	env.mu.Lock()
	defer env.mu.Unlock()
	sess.Cwd, sess.ProviderSessionID = "", ""
	return sess
}

// importedFrom 摆一条从 device 导入、还没钉住的会话 900；rowID 是导入那一刻的配对行号。
func (env *sessionPinEnv) importedFrom(device devicefp.Carrier, rowID int64) *chat_entity.Session {
	sess := env.unpinned()
	env.mu.Lock()
	defer env.mu.Unlock()
	sess.ExecDeviceID, sess.ExecDeviceFingerprint = rowID, device
	return sess
}

// unpinned 摆一条从本机导入、还没钉住的空闲会话 900（有 cwd 与 provider 会话，它们就在本机）。
func (env *sessionPinEnv) unpinned() *chat_entity.Session {
	env.mu.Lock()
	defer env.mu.Unlock()
	sess := &chat_entity.Session{
		ID: 900, AgentID: 401, AgentStatus: "idle", Status: consts.ACTIVE, ConversationID: convID(900),
		Cwd: env.t.TempDir(), ProviderSessionID: "imported-1", PermissionMode: "acceptEdits",
	}
	env.rows[sess.ID] = sess
	return sess
}

// remoteDevice 让派发选中 7 号配对设备。借连接一律拨不通，但记下那一刻库里 900 这一行。
func (env *sessionPinEnv) remoteDevice() devicefp.Carrier {
	env.t.Helper()
	installPairedDevice(env.t, env.ctrl, 7)
	fp := testDeviceFingerprint(7)
	env.dispatch.plan = chosenOn(fp, false)
	pool := mock_remote_device_svc.NewMockConnPool(env.ctrl)
	pool.EXPECT().Borrow(gomock.Any(), int64(7)).DoAndReturn(func(context.Context, int64) (remote_device_svc.Lease, error) {
		env.mu.Lock()
		defer env.mu.Unlock()
		if row := env.rows[900]; row != nil {
			env.borrowed = append(env.borrowed, *row)
		}
		return nil, errors.New("connection refused")
	}).AnyTimes()
	env.svc.setConnPoolForTest(pool)
	return fp
}

// pairedLookupFails 让读配对表失败（不是「没有配对行」）。
func (env *sessionPinEnv) pairedLookupFails(times int) devicefp.Carrier {
	env.t.Helper()
	fp := testDeviceFingerprint(7)
	rds := mock_remote_device_svc.NewMockRemoteDeviceSvc(env.ctrl)
	rds.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:self"), nil).AnyTimes()
	rds.EXPECT().List(gomock.Any()).Return(nil, errPinWrite).Times(times)
	rds.EXPECT().List(gomock.Any()).Return([]*remote_device_svc.DeviceView{{ID: 7, DaemonFingerprint: fp}}, nil).AnyTimes()
	prev := remote_device_svc.Default()
	remote_device_svc.SetDefault(rds)
	env.t.Cleanup(func() { remote_device_svc.SetDefault(prev) })
	env.dispatch.plan = chosenOn(fp, false)
	return fp
}

func (env *sessionPinEnv) row(id int64) *chat_entity.Session {
	env.mu.Lock()
	defer env.mu.Unlock()
	if row := env.rows[id]; row != nil {
		cp := *row
		return &cp
	}
	return nil
}

func (env *sessionPinEnv) pinsWritten() []chat_repo.SessionPin {
	env.mu.Lock()
	defer env.mu.Unlock()
	return append([]chat_repo.SessionPin(nil), env.pinned...)
}

// requirePinFailed 断言报的是可重试的新错误码，文本里没有底层原因。
func requirePinFailed(t *testing.T, err error) {
	t.Helper()
	requireEngineCode(t, err, code.ChatSessionPinFailed)
	for _, raw := range []string{"disk", "/Users/", "agentre.db", "connection refused"} {
		assert.NotContains(t, err.Error(), raw)
	}
}

// requireNothingLeft 断言没钉上的那一次什么都没留下：会话行与 before 一字不差，没有消息、
// 没删历史、没进过 runtime、没借过远端连接、没发事件，也没有占着的轮次锁与取消入口。
func (env *sessionPinEnv) requireNothingLeft(before chat_entity.Session) {
	env.t.Helper()
	env.requireNothingLeftBut(before, nil)
}

// requireNothingLeftBut 同上，但允许发过这几条事件（别处发起的一轮没能开跑时的那一条通知）。
func (env *sessionPinEnv) requireNothingLeftBut(before chat_entity.Session, events []string) {
	t := env.t
	t.Helper()
	env.wait()
	assert.Empty(t, env.rt.methods(), "没钉上就不进 runtime")
	env.mu.Lock()
	defer env.mu.Unlock()
	if before.ID > 0 {
		assert.Equal(t, before, *env.rows[before.ID], "会话行保持原样：没有只写一半的钉住、没有 running、权限模式没动")
	} else {
		assert.Empty(t, env.rows, "新会话没保存成功就没有会话行")
	}
	assert.Empty(t, env.messages)
	assert.Zero(t, env.deleted)
	assert.Empty(t, env.borrowed, "没钉上就不借远端连接")
	assert.Empty(t, env.execWrites)
	assert.Equal(t, events, env.events)
	_, active := env.svc.activeCancels.Load(before.ID)
	assert.False(t, active)
	lock := env.svc.lockFor(before.ID)
	if assert.True(t, lock.TryLock(), "轮次锁已释放") {
		lock.Unlock()
	}
	assert.Zero(t, env.svc.remoteRuntimeCount(7), "没有占着的远端引用")
}

// turnEntry 是能在会话 900 上起第一轮的一个入口；method 是它第一次进到 runtime 的那个调用。
type turnEntry struct {
	name   string
	method string
	// codex 为 true 时成员生效的是一份 Codex 配置。
	codex bool
	// announced 是没能开跑时发出去的事件：没有界面在看的发起方才有。
	announced []string
	start     func(env *sessionPinEnv) error
}

func existingSessionEntries() []turnEntry {
	objective := "ship it"
	return []turnEntry{
		{name: "Send", method: "SetPermissionMode", start: func(env *sessionPinEnv) error {
			_, err := env.svc.Send(env.ctx, &SendRequest{SessionID: 900, Text: "hi", PermissionMode: "plan"})
			return err
		}},
		{name: "Regenerate", method: "SetPermissionMode", start: func(env *sessionPinEnv) error {
			_, err := env.svc.Regenerate(env.ctx, &RegenerateRequest{SessionID: 900, MessageID: 2, PermissionMode: "plan"})
			return err
		}},
		{name: "Edit", method: "SetPermissionMode", start: func(env *sessionPinEnv) error {
			_, err := env.svc.Edit(env.ctx, &EditRequest{SessionID: 900, MessageID: 1, Text: "again", PermissionMode: "plan"})
			return err
		}},
		{name: "Compact", method: "Run", start: func(env *sessionPinEnv) error {
			_, err := env.svc.Compact(env.ctx, &CompactRequest{SessionID: 900})
			return err
		}},
		{name: "SetGoal", method: "SetGoal", codex: true, start: func(env *sessionPinEnv) error {
			_, err := env.svc.SetGoal(env.ctx, &SetGoalRequest{SessionID: 900, Objective: &objective})
			return err
		}},
		{name: "RunPeerSession", method: "Run", announced: []string{"chat:turn-end"}, start: func(env *sessionPinEnv) error {
			_, err := env.svc.RunPeerSession(env.ctx, wire.RunParams{ConversationID: convID(900), UserText: "hi"},
				PeerSessionSource{Device: "fp-web"})
			return err
		}},
	}
}

func (e turnEntry) setup(t *testing.T) *sessionPinEnv {
	env := setupSessionPinEnv(t)
	if e.codex {
		codex := claudeProfile(31)
		codex.Type = string(engine_profile_entity.TypeCodex)
		memberEffective(t, codex)
	}
	return env
}

// Given 一条还没钉住的会话，When 第一轮的钉住写库失败，Then 报可重试的错误、这一轮不开跑、
// 什么都不留下；When 再来一次，Then 重新派发，钉住先落库、再进 runtime。
func TestFirstTurn_GivenThePinWriteFails_ThenNothingRunsAndARetryPinsFirst(t *testing.T) {
	for _, entry := range existingSessionEntries() {
		t.Run(entry.name, func(t *testing.T) {
			env := entry.setup(t)
			before := *env.unpinned()
			env.pinErrs = []error{errPinWrite}

			requirePinFailed(t, entry.start(env))
			env.requireNothingLeftBut(before, entry.announced)
			dispatched := len(env.dispatch.reqs)

			require.NoError(t, entry.start(env))
			env.wait()
			assert.Greater(t, len(env.dispatch.reqs), dispatched, "没钉上的会话重试时重新派发")
			assert.Equal(t, int64(31), env.row(900).EngineProfileID)
			assert.NotEqual(t, "running", env.row(900).AgentStatus)
			require.NotEmpty(t, env.rt.calls)
			assert.Equal(t, entry.method, env.rt.calls[0].method)
			for _, call := range env.rt.calls {
				assert.Equal(t, int64(31), call.row.EngineProfileID, "进 runtime（%s）时钉住已经落库", call.method)
			}
			if entry.method != "SetGoal" {
				assert.Contains(t, env.rt.methods(), "Run")
			}
			assert.Len(t, env.pinsWritten(), 2, "失败一次、成功一次")
		})
	}
}

// Given 第一轮派发到远端，When 钉住写库失败，Then 没有借过那台设备的连接，设备列也没被别的写入
// 抢先写上；When 再来一次，Then 借连接那一刻钉住已经完整落库。
func TestFirstTurn_GivenARemoteDevice_ThenThePinIsSavedBeforeAnyConnectionIsBorrowed(t *testing.T) {
	for _, entry := range existingSessionEntries() {
		if entry.name == "Compact" || entry.name == "RunPeerSession" {
			continue // 这两个入口先看远端能不能跑（借连接但不动会话行），见下面的专门用例。
		}
		for _, imported := range []bool{false, true} {
			if entry.codex && !imported {
				continue // 目标要有 provider 会话：没跑过的会话里只有导入的才有。
			}
			t.Run(fmt.Sprintf("%s/imported=%v", entry.name, imported), func(t *testing.T) {
				env := entry.setup(t)
				fp := env.remoteDevice()
				var before chat_entity.Session
				if imported {
					env.dispatch.plan = chosenOn("", true) // 派发此刻选本机，也不换设备
					before = *env.importedFrom(fp, 5)      // 行号是重新配对之前的
				} else {
					before = *env.dispatched()
				}
				env.pinErrs = []error{errPinWrite}

				requirePinFailed(t, entry.start(env))
				env.requireNothingLeft(before)

				_ = entry.start(env) // 那台设备拨不通，这一次的结果不是这里要看的
				env.wait()
				want := chat_repo.SessionPin{EngineProfileID: 31, ExecDeviceID: 7, ExecDeviceFingerprint: fp}
				require.Equal(t, []chat_repo.SessionPin{want, want}, env.pinsWritten(), "失败一次、成功一次")
				require.NotEmpty(t, env.borrowed)
				for _, row := range env.borrowed {
					assert.Equal(t, int64(31), row.EngineProfileID, "借连接时引擎配置已经钉住")
					assert.Equal(t, fp, row.ExecDeviceFingerprint, "借连接时设备已经钉住")
				}
			})
		}
	}
}

// Given 读配对表失败（不是没有配对行），When 第一轮派发到远端，Then 不拿错误的行号去钉：报可重试
// 的错误、什么都不写；配对表恢复后再来一次，行号是对的。
func TestFirstTurn_GivenThePairedDeviceLookupFails_ThenNothingIsPinned(t *testing.T) {
	env := setupSessionPinEnv(t)
	before := *env.dispatched()
	fp := env.pairedLookupFails(1)

	_, err := env.svc.Send(env.ctx, &SendRequest{SessionID: 900, Text: "hi"})
	requirePinFailed(t, err)
	assert.Empty(t, env.pinsWritten())
	env.requireNothingLeft(before)

	sess := env.row(900)
	require.NoError(t, env.svc.pinTurn(env.ctx, sess, &turnPin{engineProfileID: 31, device: fp}))
	assert.Equal(t, []chat_repo.SessionPin{{EngineProfileID: 31, ExecDeviceID: 7, ExecDeviceFingerprint: fp}}, env.pinsWritten())
	assert.Equal(t, int64(7), sess.ExecDeviceID)
}

// Given 派发选中的设备在本机没有配对行（读配对表是成功的），Then 照常钉住指纹，行号记 0。
func TestPinTurn_GivenAnUnpairedRemoteDevice_ThenPinsTheFingerprintWithoutARowID(t *testing.T) {
	env := setupSessionPinEnv(t)
	sess := env.unpinned()
	installPairedDevice(t, env.ctrl, 7)

	require.NoError(t, env.svc.pinTurn(env.ctx, sess, &turnPin{engineProfileID: 31, device: "sha256:unpaired"}))
	assert.Equal(t, []chat_repo.SessionPin{{EngineProfileID: 31, ExecDeviceFingerprint: "sha256:unpaired"}}, env.pinsWritten())
	assert.Equal(t, devicefp.Carrier("sha256:unpaired"), sess.ExecDeviceFingerprint)
}

// Given 写库失败，Then 内存里的会话也保持没钉住 —— 不能先改内存再写库。
func TestPinTurn_GivenTheWriteFails_ThenTheInMemorySessionStaysUnpinned(t *testing.T) {
	env := setupSessionPinEnv(t)
	fp := env.remoteDevice()
	env.unpinned()
	env.pinErrs = []error{errPinWrite}
	sess := env.row(900)
	before := *sess

	requirePinFailed(t, env.svc.pinTurn(env.ctx, sess, &turnPin{engineProfileID: 31, device: fp}))
	assert.Equal(t, before, *sess)
}

// Given 派发之后、写入之前，并发的另一个第一轮把会话钉到了别处，When 写钉住，Then 这一轮不跑
// （绝不在与库里不同的设备或配置上跑）、报可重试的错误；再来一次直接用已钉的那份，不再派发。
func TestFirstTurn_GivenAConcurrentFirstTurnPinnedAnotherTarget_ThenTheLoserDoesNotRun(t *testing.T) {
	for _, entry := range existingSessionEntries() {
		if entry.codex {
			continue // 已钉的那份（FindAnyStatus）是 Claude 配置，重试那一半不适用于 Codex 目标。
		}
		t.Run(entry.name, func(t *testing.T) {
			env := entry.setup(t)
			won := *env.unpinned()
			won.EngineProfileID = 77
			env.beforePin = func() { env.rows[900].EngineProfileID = 77 }

			requirePinFailed(t, entry.start(env))
			env.requireNothingLeftBut(won, entry.announced)
			dispatched := len(env.dispatch.reqs)

			require.NoError(t, entry.start(env))
			env.wait()
			assert.Len(t, env.dispatch.reqs, dispatched, "已钉住的会话不再派发")
			assert.Len(t, env.pinsWritten(), 1, "已钉住的会话不再写")
			require.NotEmpty(t, env.rt.calls)
			run := env.rt.calls[len(env.rt.calls)-1]
			assert.Equal(t, "Run", run.method)
			assert.Equal(t, int64(77), run.req.EngineProfileID, "跑的是已保存的那份")
		})
	}
}

// Given 并发的另一个第一轮钉成了同一份，When 写钉住，Then 这一轮照常跑，内存里用库里那份的行号。
func TestPinTurn_GivenTheSameTargetIsAlreadyStored_ThenItSucceedsWithTheStoredRowID(t *testing.T) {
	env := setupSessionPinEnv(t)
	fp := env.remoteDevice()
	env.unpinned()
	sess := env.row(900)
	env.beforePin = func() {
		row := env.rows[900]
		row.EngineProfileID, row.ExecDeviceID, row.ExecDeviceFingerprint = 31, 9, fp
	}

	require.NoError(t, env.svc.pinTurn(env.ctx, sess, &turnPin{engineProfileID: 31, device: fp}))
	assert.Equal(t, int64(31), sess.EngineProfileID)
	assert.Equal(t, int64(9), sess.ExecDeviceID)
	assert.Equal(t, fp, sess.ExecDeviceFingerprint)
}

// Given 设备列在派发之后被写成另一台设备（引擎配置还没钉），Then 派发结果已过时，不钉也不跑。
func TestFirstTurn_GivenTheDeviceChangedAfterDispatch_ThenTheStaleChoiceIsNotPinned(t *testing.T) {
	env := setupSessionPinEnv(t)
	before := *env.unpinned()
	before.ExecDeviceID, before.ExecDeviceFingerprint = 4, "sha256:other"
	env.beforePin = func() { env.rows[900].ExecDeviceID, env.rows[900].ExecDeviceFingerprint = 4, "sha256:other" }

	_, err := env.svc.Send(env.ctx, &SendRequest{SessionID: 900, Text: "hi"})
	requirePinFailed(t, err)
	env.requireNothingLeft(before)
}

// Given 派发之后会话被删除，When 写钉住，Then 报会话不存在，这一轮不跑。
func TestFirstTurn_GivenTheSessionWasDeletedAfterDispatch_ThenSessionNotFoundAndNothingRuns(t *testing.T) {
	for _, entry := range existingSessionEntries() {
		t.Run(entry.name, func(t *testing.T) {
			env := entry.setup(t)
			env.unpinned()
			env.beforePin = func() { delete(env.rows, 900) }

			requireEngineCode(t, entry.start(env), code.ChatSessionNotFound)
			env.requireNothingLeft(chat_entity.Session{})
			if lock := env.svc.lockFor(900); assert.True(t, lock.TryLock(), "轮次锁已释放") {
				lock.Unlock()
			}
		})
	}
}

// Given 已经钉住的会话，When 从任何入口再起一轮，Then 不派发、不写钉住。
func TestLaterTurn_GivenAPinnedSession_ThenThePinIsNotWrittenAgain(t *testing.T) {
	for _, entry := range existingSessionEntries() {
		if entry.codex {
			continue // 已钉的那份（FindAnyStatus）是 Claude 配置。
		}
		t.Run(entry.name, func(t *testing.T) {
			env := entry.setup(t)
			env.unpinned().EngineProfileID = 77

			require.NoError(t, entry.start(env))
			env.wait()
			assert.Empty(t, env.dispatch.reqs)
			assert.Empty(t, env.pinsWritten())
			assert.Contains(t, env.rt.methods(), "Run")
		})
	}
}

// Given 这一轮的钉住已经写过，When 同一份 turnExtras 再来一次（自动续轮会一直带着它），Then 不再写；
// 换成别的目标则拒绝，不悄悄跑在与会话不同的地方。
func TestPinTurn_GivenTheSamePinIsReplayed_ThenItIsNotWrittenAgain(t *testing.T) {
	env := setupSessionPinEnv(t)
	fp := env.remoteDevice()
	sess := env.unpinned()
	pin := &turnPin{engineProfileID: 31, device: fp}

	require.NoError(t, env.svc.pinTurn(env.ctx, sess, pin))
	require.NoError(t, env.svc.pinTurn(env.ctx, sess, pin))
	assert.Len(t, env.pinsWritten(), 1)

	requirePinFailed(t, env.svc.pinTurn(env.ctx, sess, &turnPin{engineProfileID: 31}))
	requirePinFailed(t, env.svc.pinTurn(env.ctx, sess, &turnPin{engineProfileID: 32, device: fp}))
	assert.Len(t, env.pinsWritten(), 1)
}

// Given 仓储交回一个没说明的结果（零值），Then 不当成已保存。
func TestPinTurn_GivenAnUnknownOutcome_ThenItIsNotTreatedAsSaved(t *testing.T) {
	ctx, m, svc := setupEnginePinTest(t)
	sess := &chat_entity.Session{ID: 900, AgentID: 401}
	m.session.EXPECT().PinSession(ctx, int64(900), chat_repo.SessionPin{EngineProfileID: 31}).Return(chat_repo.SessionPinResult{}, nil)

	requirePinFailed(t, svc.pinTurn(ctx, sess, &turnPin{engineProfileID: 31}))
	assert.Zero(t, sess.EngineProfileID)
}

// Given 写库失败，Then 用户看到的中英文文案都说明没保存、可以重发；真正的原因在日志里，带着会话、
// 引擎配置与设备。
func TestSessionPinFailed_GivenACause_ThenTheUserIsToldToResendAndTheCauseIsLogged(t *testing.T) {
	env := setupSessionPinEnv(t)
	core, logs := observer.New(zapcore.InfoLevel)
	for lang, want := range map[string]string{"zh-cn": "重新发送", "en": "send it again"} {
		env.unpinned()
		env.pinErrs = []error{errPinWrite}
		ctx := logger.WithContextLogger(i18n.WithLanguage(env.ctx, lang), zap.New(core))

		_, err := env.svc.Send(ctx, &SendRequest{SessionID: 900, Text: "hi"})
		requirePinFailed(t, err)
		assert.Contains(t, err.Error(), want)
	}
	entries := logs.FilterMessage("chat_svc: session pin failed").AllUntimed()
	require.Len(t, entries, 2)
	fields := entries[0].ContextMap()
	assert.Equal(t, errPinWrite.Error(), fields["error"])
	assert.Equal(t, int64(900), fields["sessionId"])
	assert.Equal(t, int64(31), fields["engineProfileId"])
	assert.Contains(t, fields, "deviceFingerprint")
}

// Given 没有引擎配置的钉住，或会话还没落库，Then 拒绝 —— 只写设备、不写配置就是只保存了一半。
func TestPinTurn_GivenAnIncompletePinOrAnUnsavedSession_ThenItIsRefused(t *testing.T) {
	env := setupSessionPinEnv(t)
	requirePinFailed(t, env.svc.pinTurn(env.ctx, env.unpinned(), &turnPin{device: "sha256:box"}))
	requirePinFailed(t, env.svc.pinTurn(env.ctx, &chat_entity.Session{AgentID: 401}, &turnPin{engineProfileID: 31}))
	assert.Empty(t, env.pinsWritten())
}

// Given 请求里的权限模式不合法，When 发出第一轮，Then 在钉住之前就拒绝：没跑的一轮不把会话定下来。
func TestSend_GivenAnInvalidPermissionMode_ThenRejectedBeforePinning(t *testing.T) {
	env := setupSessionPinEnv(t)
	before := *env.unpinned()

	_, err := env.svc.Send(env.ctx, &SendRequest{SessionID: 900, Text: "hi", PermissionMode: "nope"})
	requireEngineCode(t, err, code.ChatPermissionModeInvalid)
	assert.Empty(t, env.pinsWritten())
	env.requireNothingLeft(before)
}

// Given 停在等待中的 Codex 会话（轮中不许切权限模式），When 普通发送带上权限模式，Then 在钉住之前
// 就拒绝；When 是在继续一份可操作的计划，Then 放行：钉住、应用权限模式、开跑。
func TestSend_GivenAWaitingCodexSession_ThenOnlyAPlanContinuationMayChangeTheMode(t *testing.T) {
	env := turnEntry{codex: true}.setup(t)
	env.rt.fixedInTurn = true
	env.unpinned().AgentStatus = "waiting"
	before := *env.row(900)
	req := &SendRequest{SessionID: 900, Text: "go", PermissionMode: "plan"}

	_, err := env.svc.Send(env.ctx, req)
	requireEngineCode(t, err, code.ChatSendInFlight)
	assert.Empty(t, env.pinsWritten())
	env.requireNothingLeft(before)

	env.latest = &chat_entity.Message{ID: 2, SessionID: 900, Role: "assistant"}
	require.NoError(t, env.latest.SetBlocks([]blocks.ContentBlock{PlanBlock{Actions: []canonical.PlanAction{{ID: canonical.PlanActionIDExecute}}}}))
	_, err = env.svc.send(env.ctx, req, sendOptions{allowPlanWaiting: true})
	require.NoError(t, err)
	env.wait()
	assert.Equal(t, int64(31), env.row(900).EngineProfileID)
	assert.Equal(t, "plan", env.row(900).PermissionMode)
	assert.Contains(t, env.rt.methods(), "Run")
}

// Given Pi 会话重新生成（起轮前就要起 RPC 进程），When 钉住写库失败，Then 进程没起；再来一次时
// 钉住在起进程之前已经落库。
func TestRegenerate_GivenAPiSession_ThenThePinIsSavedBeforeTheProcessStarts(t *testing.T) {
	env := setupSessionPinEnv(t)
	pi := claudeProfile(31)
	pi.Type, pi.DefaultPermissionMode = string(engine_profile_entity.TypePiAgent), ""
	memberEffective(t, pi)
	before := *env.unpinned()
	env.pinErrs = []error{errPinWrite}
	regenerate := func() error {
		_, err := env.svc.Regenerate(env.ctx, &RegenerateRequest{SessionID: 900, MessageID: 2})
		return err
	}

	requirePinFailed(t, regenerate())
	env.requireNothingLeft(before)

	require.ErrorContains(t, regenerate(), "pi process reached")
	require.Equal(t, []string{"PrepareRun"}, env.rt.methods())
	assert.Equal(t, int64(31), env.rt.calls[0].row.EngineProfileID)
}

// ── 先看远端能不能跑的两个入口 ──────────────────────────────────────────────

// Given 还没钉住的会话派发到远端，When 对端续轮或压缩先去看那台设备能不能跑，Then 这次查看不写设备
// 列 —— 那会在钉住之前留下「有设备、没配置」的半份；接着钉住失败时会话行仍保持原样。
func TestRemotePreflight_GivenAnUnpinnedSession_ThenTheCheckDoesNotWriteTheDeviceColumns(t *testing.T) {
	for _, entry := range existingSessionEntries() {
		if entry.name != "Compact" && entry.name != "RunPeerSession" {
			continue
		}
		t.Run(entry.name, func(t *testing.T) {
			env := entry.setup(t)
			before := *env.dispatched()
			client := newRecordingDaemonClient()
			client.expect(wire.MethodCapabilities, func(_, result any) error {
				*(result.(*wire.CapabilitiesResult)) = wire.CapabilitiesResult{Capabilities: env.rt.Capabilities()}
				return nil
			})
			env.daemon(client)
			env.pinErrs = []error{errPinWrite}

			requirePinFailed(t, entry.start(env))
			env.wait()
			assert.Positive(t, client.count(wire.MethodCapabilities), "确实去看了那台设备")
			assert.Equal(t, before, *env.row(900))
			assert.Empty(t, env.execWrites)
			assert.Empty(t, env.messages)
			assert.Zero(t, client.count(wire.MethodRun), "没钉上就不发 runtime.run")
			assert.Zero(t, env.svc.remoteRuntimeCount(7), "查看时占的引用已归还")
		})
	}
}

// ── 新会话：会话行与钉住同一条 INSERT ───────────────────────────────────────

type newSessionEntry struct {
	name  string
	codex bool
	start func(env *sessionPinEnv) (int64, error)
}

func newSessionEntries() []newSessionEntry {
	objective := "ship it"
	return []newSessionEntry{
		{name: "Send", start: func(env *sessionPinEnv) (int64, error) {
			out, err := env.svc.Send(env.ctx, &SendRequest{AgentID: 401, Text: "hi"})
			if err != nil {
				return 0, err
			}
			return out.SessionID, nil
		}},
		{name: "StartGoal", codex: true, start: func(env *sessionPinEnv) (int64, error) {
			out, err := env.svc.StartGoal(env.ctx, &StartGoalRequest{AgentID: 401, Objective: &objective})
			if err != nil {
				return 0, err
			}
			return out.SessionID, nil
		}},
	}
}

// Given 新会话，When 保存失败，Then 没有会话行、没有进过 runtime，报可重试的错误；When 再来一次，
// Then 会话行建出来就带着完整的钉住，进 runtime 时也是。
func TestNewSession_GivenSavingFails_ThenNoRowIsLeftAndARetryCreatesItPinned(t *testing.T) {
	for _, entry := range newSessionEntries() {
		t.Run(entry.name, func(t *testing.T) {
			env := turnEntry{codex: entry.codex}.setup(t)
			env.createErrs = []error{errPinWrite}
			env.pinErrs = []error{errPinWrite}

			_, err := entry.start(env)
			requirePinFailed(t, err)
			env.requireNothingLeft(chat_entity.Session{})
			env.pinErrs = nil

			id, err := entry.start(env)
			require.NoError(t, err)
			env.wait()
			assert.Len(t, env.rows, 1)
			assert.Equal(t, int64(31), env.row(id).EngineProfileID)
			assert.Len(t, env.dispatch.reqs, 2, "重试重新派发")
			require.NotEmpty(t, env.rt.calls)
			assert.Equal(t, int64(31), env.rt.calls[0].row.EngineProfileID)
			assert.Empty(t, env.pinsWritten(), "钉住在建行那条 INSERT 里，不另写一次")
		})
	}
}

// Given 新会话派发到远端、读配对表失败，Then 在建行之前就报可重试的错误，什么都不留下。
func TestNewSession_GivenThePairedDeviceLookupFails_ThenNoRowIsCreated(t *testing.T) {
	for _, entry := range newSessionEntries() {
		t.Run(entry.name, func(t *testing.T) {
			env := turnEntry{codex: entry.codex}.setup(t)
			env.pairedLookupFails(1)

			_, err := entry.start(env)
			requirePinFailed(t, err)
			env.requireNothingLeft(chat_entity.Session{})
		})
	}
}

// Given 新会话手动选了远端设备与「这次改用」的配置，When 建会话，Then 三列在同一条 INSERT 里。
func TestSend_GivenANewSessionOnARemoteDevice_ThenTheRowIsCreatedWithEveryPinColumn(t *testing.T) {
	env := setupSessionPinEnv(t)
	fp := env.remoteDevice()
	env.profiles.EXPECT().Find(gomock.Any(), int64(32)).Return(claudeProfile(32), nil)

	_, err := env.svc.Send(env.ctx, &SendRequest{AgentID: 401, Text: "hi", ExecDevice: fp, EngineProfileID: 32})
	require.NoError(t, err)
	env.wait()
	require.Len(t, env.created, 1)
	assert.Equal(t, int64(32), env.created[0].EngineProfileID)
	assert.Equal(t, int64(7), env.created[0].ExecDeviceID)
	assert.Equal(t, fp, env.created[0].ExecDeviceFingerprint)
	assert.Equal(t, dispatch_svc.PlanRequest{AgentID: 401, EngineProfileID: 32, ManualDevice: fp}, env.dispatch.reqs[0])
}

// ── agrctl ─────────────────────────────────────────────────────────────────

// Given agrctl 新建的会话，When 首轮之前的钉住写库失败，Then 报可重试的错误、会话保持没钉住；
// When 在这条会话上再钉一次并发出，Then 钉住生效，Send 不再派发也不再写。
func TestPinCtlDispatch_GivenTheWriteFails_ThenARetryPinsAndSendRunsOnIt(t *testing.T) {
	env := setupSessionPinEnv(t)
	before := *env.unpinned()
	env.pinErrs = []error{errPinWrite}

	requirePinFailed(t, env.svc.PinCtlDispatch(env.ctx, 900, 31, "sha256:self"))
	env.requireNothingLeft(before)

	require.NoError(t, env.svc.PinCtlDispatch(env.ctx, 900, 31, ""))
	require.NoError(t, env.svc.PinCtlDispatch(env.ctx, 900, 31, ""), "同一份再钉一次是安全的重试")
	_, err := env.svc.Send(env.ctx, &SendRequest{SessionID: 900, Text: "hi"})
	require.NoError(t, err)
	env.wait()
	assert.Empty(t, env.dispatch.reqs)
	assert.Len(t, env.pinsWritten(), 2)
	assert.Equal(t, []string{"Run"}, env.rt.methods())
}

// Given 还没钉住的会话派发到远端，When agrctl send --session 带权限模式继续它（Send 之前先写覆盖），
// Then 写覆盖这一步只落权限模式，不抢先写设备列、也不占着远端引用；接着 Send 钉住失败时，会话行
// 上没有只写一半的钉住。
func TestApplyCtlOverrides_GivenAnUnpinnedRemoteSession_ThenNoDeviceIsWrittenBeforeThePin(t *testing.T) {
	env := setupSessionPinEnv(t)
	before := *env.dispatched()
	before.PermissionMode = "plan"
	env.daemon(newRecordingDaemonClient())
	env.pinErrs = []error{errPinWrite}

	require.NoError(t, env.svc.ApplyCtlOverrides(env.ctx, 900, CtlOverrides{PermissionMode: "plan"}))
	_, err := env.svc.Send(env.ctx, &SendRequest{SessionID: 900, Text: "hi"})
	requirePinFailed(t, err)
	env.requireNothingLeft(before)
}

// Given 会话已钉在别处、已删除，或并发写入方先钉了别处，When agrctl 钉住，Then 都不算成功。
func TestPinCtlDispatch_GivenAnotherTargetOrADeletedSession_ThenItIsRefused(t *testing.T) {
	t.Run("same profile already pinned on another device", func(t *testing.T) {
		env := setupSessionPinEnv(t)
		fp := env.remoteDevice()
		env.unpinned().EngineProfileID = 31
		requirePinFailed(t, env.svc.PinCtlDispatch(env.ctx, 900, 31, fp))
		assert.Empty(t, env.row(900).ExecDeviceFingerprint)
	})
	t.Run("pinned elsewhere between the read and the write", func(t *testing.T) {
		env := setupSessionPinEnv(t)
		env.unpinned()
		env.beforePin = func() { env.rows[900].EngineProfileID = 77 }
		requirePinFailed(t, env.svc.PinCtlDispatch(env.ctx, 900, 31, ""))
		assert.Equal(t, int64(77), env.row(900).EngineProfileID)
	})
	t.Run("deleted between the read and the write", func(t *testing.T) {
		env := setupSessionPinEnv(t)
		env.unpinned()
		env.beforePin = func() { delete(env.rows, 900) }
		requireEngineCode(t, env.svc.PinCtlDispatch(env.ctx, 900, 31, ""), code.ChatSessionNotFound)
	})
}

// Given 还没钉住的会话，When 只读或清除目标，Then 不钉住 —— 只有设置目标会让它开跑。
func TestGoal_GivenAnUnpinnedSession_ThenGetAndClearDoNotPin(t *testing.T) {
	env := turnEntry{codex: true}.setup(t)
	env.unpinned()

	_, err := env.svc.GetGoal(env.ctx, &GoalRequest{SessionID: 900})
	require.NoError(t, err)
	_, err = env.svc.ClearGoal(env.ctx, &ClearGoalRequest{SessionID: 900})
	require.NoError(t, err)
	assert.Empty(t, env.pinsWritten())
	assert.Zero(t, env.row(900).EngineProfileID)
}

// Given 还没钉住、下一轮在一台拨得通的远端设备上的会话，When 停止、插话、撤回插话、读目标或清目标
// 为它借了那台设备的连接，Then 钉住的三列一字不变：没有记着设备的不写设备（只有设备、没有引擎
// 配置就是只钉一半，之后的第一轮再也派发不到别处），从那台设备导入的也不改行号。
func TestRemoteControl_GivenAnUnpinnedSession_ThenNothingIsWritten(t *testing.T) {
	ops := []struct {
		name string
		// imported：从那台设备导入的会话（有 provider 会话），配对行号是导入时的旧行号。
		imported, codex, running bool
		run                      func(env *sessionPinEnv)
	}{
		{name: "Stop", running: true, run: func(env *sessionPinEnv) {
			_, _ = env.svc.Stop(env.ctx, &StopRequest{SessionID: 900})
		}},
		{name: "Enqueue", run: func(env *sessionPinEnv) {
			_, _ = env.svc.Enqueue(env.ctx, &EnqueueRequest{SessionID: 900, Text: "more"})
		}},
		{name: "CancelQueued", run: func(env *sessionPinEnv) {
			_, _ = env.svc.CancelQueued(env.ctx, &CancelQueuedRequest{SessionID: 900, QueuedID: "q-1"})
		}},
		{name: "GetGoal", imported: true, codex: true, run: func(env *sessionPinEnv) {
			_, _ = env.svc.GetGoal(env.ctx, &GoalRequest{SessionID: 900})
		}},
		{name: "ClearGoal", imported: true, codex: true, run: func(env *sessionPinEnv) {
			_, _ = env.svc.ClearGoal(env.ctx, &ClearGoalRequest{SessionID: 900})
		}},
	}
	for _, op := range ops {
		t.Run(op.name, func(t *testing.T) {
			env := turnEntry{codex: op.codex}.setup(t)
			fp := env.daemon(newRecordingDaemonClient())
			var sess *chat_entity.Session
			if op.imported {
				sess = env.importedFrom(fp, 5)
			} else {
				sess = env.dispatched()
			}
			if op.running {
				sess.AgentStatus = "running"
			}
			before := *sess

			op.run(env) // 那边没有在跑的一轮，这里不看它的结果
			env.wait()
			assert.Positive(t, env.execAttempts, "这条路确实借了那台设备的连接")
			assert.Empty(t, env.execWrites)
			after := env.row(900)
			assert.Equal(t, before.EngineProfileID, after.EngineProfileID)
			assert.Equal(t, before.ExecDeviceID, after.ExecDeviceID)
			assert.Equal(t, before.ExecDeviceFingerprint, after.ExecDeviceFingerprint)
		})
	}
}

// Given 从一台设备导入、还没跑过的会话，When 第一轮开始时那台设备已经不再配对，Then 仍钉在它上面
// （没有配对行，行号 0）、不换到派发此刻选中的本机；那台设备够不着，这一轮在那里失败。
func TestFirstTurn_GivenAnImportedSessionWhoseDeviceWasRemoved_ThenItStaysOnThatDevice(t *testing.T) {
	env := setupSessionPinEnv(t)
	installPairedDevice(t, env.ctrl, 8) // 只剩别的设备
	env.dispatch.plan = chosenOn("", true)
	gone := testDeviceFingerprint(7)
	env.importedFrom(gone, 7)

	_, err := env.svc.Send(env.ctx, &SendRequest{SessionID: 900, Text: "hi"})
	require.NoError(t, err)
	env.wait()
	assert.Equal(t, []chat_repo.SessionPin{{EngineProfileID: 31, ExecDeviceFingerprint: gone}}, env.pinsWritten())
	assert.Equal(t, gone, env.row(900).ExecDeviceFingerprint)
	assert.Empty(t, env.rt.methods(), "没有在本机跑")
}

// Given 从本机导入、还没跑过的会话，When 派发此刻会选一台远端设备，Then 第一轮仍在本机 —— 它的
// provider 会话与目录只在本机。
func TestFirstTurn_GivenASessionImportedHere_ThenItStaysOnThisComputer(t *testing.T) {
	env := setupSessionPinEnv(t)
	env.remoteDevice()
	env.unpinned()

	_, err := env.svc.Send(env.ctx, &SendRequest{SessionID: 900, Text: "hi"})
	require.NoError(t, err)
	env.wait()
	assert.Equal(t, []chat_repo.SessionPin{{EngineProfileID: 31}}, env.pinsWritten())
	assert.Contains(t, env.rt.methods(), "Run")
	assert.Empty(t, env.borrowed)
}

// Given 已经钉住的会话，When 为它借连接那一刻那台设备换了 daemon 实例、或重新配对成了新的行，
// Then 照常更新；When 算出来的是另一台设备（例如并发的第一轮刚把它钉到别处），Then 不换过去。
func TestRecordExecDaemon_GivenAPinnedSession_ThenItFollowsItsDeviceButNeverMoves(t *testing.T) {
	for name, c := range map[string]struct {
		deviceID int64
		fp       devicefp.Carrier
		wantID   int64
		wantFP   devicefp.Carrier
	}{
		"new instance on the same pairing": {7, "sha256:reinstalled", 7, "sha256:reinstalled"},
		"re-paired as a new row":           {9, "sha256:box", 9, "sha256:box"},
		"another device":                   {8, "sha256:other", 7, "sha256:box"},
		"no pairing row":                   {0, "sha256:other", 7, "sha256:box"},
		"no instance identity":             {7, "", 7, "sha256:box"},
	} {
		t.Run(name, func(t *testing.T) {
			env := setupSessionPinEnv(t)
			sess := env.importedFrom("sha256:box", 7)
			sess.EngineProfileID = 31

			env.svc.recordExecDaemon(env.ctx, 900, c.deviceID, c.fp)
			assert.Equal(t, c.wantID, env.row(900).ExecDeviceID)
			assert.Equal(t, c.wantFP, env.row(900).ExecDeviceFingerprint)
		})
	}
}

// Given 钉在本机的会话（没有配对行），When 没有行号的写入到来，Then 连仓储都不碰 —— 行号 0 会与
// 「本机没有配对行」的 0 相等。
func TestRecordExecDaemon_GivenNoPairingRow_ThenTheRepositoryIsNotCalled(t *testing.T) {
	env := setupSessionPinEnv(t)
	env.dispatched().EngineProfileID = 31

	env.svc.recordExecDaemon(env.ctx, 900, 0, "sha256:other")
	assert.Zero(t, env.execAttempts)
	assert.Empty(t, env.row(900).ExecDeviceFingerprint)
}
