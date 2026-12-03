package chat_svc_test

import (
	"errors"
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/ctlaccount"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func ctlSession(id int64, conv, status string, agentID int64) *chat_entity.Session {
	return &chat_entity.Session{ID: id, ConversationID: conv, AgentID: agentID, Title: "t" + conv,
		AgentStatus: status, LastMessageAt: 1000 + id, Createtime: 500 + id, Status: consts.ACTIVE}
}

func ctlMsg(id int64, seq int, role string, bs ...blocks.ContentBlock) *chat_entity.Message {
	m := &chat_entity.Message{ID: id, SessionID: 100, Seq: seq, Role: role, Createtime: int64(seq) * 10}
	if err := m.SetBlocks(bs); err != nil {
		panic(err)
	}
	return m
}

// Given 四条会话(本机 idle、本机 running、跑在远端设备上的 waiting、还没定设备的 idle) When 按
// status / device / limit 列出 Then 只留下命中的,按最近活动顺序,agent 名与设备名带齐;agent 与项目收窄下推给仓储。
func TestCtlList_FiltersStatusDeviceAndLimit(t *testing.T) {
	setup := func(t *testing.T) (*chatMocks, *[]chat_repo.SessionIndexFilter) {
		m := setupChatTest(t)
		pairChatTestDevices(t, 9)
		var seen []chat_repo.SessionIndexFilter
		pinned := func(sess *chat_entity.Session) *chat_entity.Session {
			sess.EngineProfileID = 31
			return sess
		}
		remote := pinned(ctlSession(3, "c3", "waiting", 7))
		remote.ExecDeviceID, remote.ExecDeviceFingerprint = 5, "sha256:device-9" // 重新配对之前的行号
		all := []*chat_entity.Session{
			pinned(ctlSession(1, "c1", "idle", 7)), pinned(ctlSession(2, "c2", "running", 7)), remote, ctlSession(4, "c4", "idle", 7),
		}
		m.session.EXPECT().ListIndexPaged(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ any, f chat_repo.SessionIndexFilter, offset, _ int) ([]*chat_entity.Session, error) {
				seen = append(seen, f)
				if offset > 0 {
					return nil, nil
				}
				return all, nil
			}).AnyTimes()
		m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{ID: 7, Name: "planner"}, nil).AnyTimes()
		return m, &seen
	}

	t.Run("status", func(t *testing.T) {
		m, _ := setup(t)
		got, err := ctlConversations(t, m).ListCtlConversations(m.ctx, chat_svc.CtlListFilter{Status: chat_svc.CtlStatusRunning})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "c2", got[0].ConversationID)
		assert.Equal(t, "planner", got[0].AgentName)
		assert.Equal(t, "tc2", got[0].Title)
		assert.Equal(t, int64(1002), got[0].LastMessageAt)
		assert.Equal(t, int64(502), got[0].CreatedAt)
	})
	t.Run("device local keeps only this desktop's sessions", func(t *testing.T) {
		m, _ := setup(t)
		got, err := ctlConversations(t, m).ListCtlConversations(m.ctx, chat_svc.CtlListFilter{Device: "local"})
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, []string{"c1", "c2"}, []string{got[0].ConversationID, got[1].ConversationID})
		assert.Equal(t, chat_svc.CtlLocalDevice, got[0].Device)
		assert.True(t, got[0].Pinned)
	})
	t.Run("a remote device, matched by its fingerprint and not by an old row", func(t *testing.T) {
		m, _ := setup(t)
		got, err := ctlConversations(t, m).ListCtlConversations(m.ctx, chat_svc.CtlListFilter{Device: "sha256:device-9"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "c3", got[0].ConversationID)
		assert.Equal(t, "sha256:device-9", got[0].Device, "a device without a name shows its fingerprint")
	})
	t.Run("a session not on any device yet is listed as such, and no --device selects it", func(t *testing.T) {
		m, _ := setup(t)
		got, err := ctlConversations(t, m).ListCtlConversations(m.ctx, chat_svc.CtlListFilter{})
		require.NoError(t, err)
		require.Len(t, got, 4)
		assert.Equal(t, "c4", got[3].ConversationID)
		assert.Equal(t, chat_svc.CtlDeviceUndecided, got[3].Device)
		assert.False(t, got[3].Pinned)
		for _, want := range []string{"this desktop", chat_svc.CtlDeviceUndecided} {
			got, err = ctlConversations(t, m).ListCtlConversations(m.ctx, chat_svc.CtlListFilter{Device: want})
			require.NoError(t, err)
			for _, c := range got {
				assert.NotEqual(t, "c4", c.ConversationID, "--device %q", want)
			}
		}
	})
	t.Run("limit and agent / project push down", func(t *testing.T) {
		m, seen := setup(t)
		got, err := ctlConversations(t, m).ListCtlConversations(m.ctx, chat_svc.CtlListFilter{AgentID: 7, ProjectID: 5, Limit: 2})
		require.NoError(t, err)
		assert.Len(t, got, 2)
		require.NotEmpty(t, *seen)
		f := (*seen)[0]
		require.NotNil(t, f.AgentID)
		require.NotNil(t, f.ProjectID)
		assert.Equal(t, int64(7), *f.AgentID)
		assert.Equal(t, int64(5), *f.ProjectID)
	})
}

// Given 6 条消息(3 轮) When 取最近 2 轮 Then 从倒数第 2 个用户消息起、按时间顺序、只含文本;
// before 是第一条的 seq,还有更早的。
func TestCtlMessages_LastTurnsAndCursor(t *testing.T) {
	m := setupChatTest(t)
	desc := []*chat_entity.Message{
		ctlMsg(16, 6, "assistant", blocks.ThinkingBlock{Text: "hmm"}, blocks.TextBlock{Text: "a3"}),
		ctlMsg(15, 5, "user", blocks.TextBlock{Text: "u3"}),
		ctlMsg(14, 4, "assistant", blocks.TextBlock{Text: "a2"}),
		ctlMsg(13, 3, "user", blocks.TextBlock{Text: "u2"}),
		ctlMsg(12, 2, "assistant", blocks.TextBlock{Text: "a1"}),
		ctlMsg(11, 1, "user", blocks.TextBlock{Text: "u1"}),
	}
	m.message.EXPECT().ListMetaBefore(gomock.Any(), int64(100), gomock.Any(), gomock.Any()).Return(desc, nil)
	expectTranscriptWindowFilled(m)

	page, err := ctlConversations(t, m).ListCtlMessages(m.ctx, 100, chat_svc.CtlMessagesQuery{Last: 2})
	require.NoError(t, err)
	require.Len(t, page.Messages, 4)
	texts := make([]string, 0, len(page.Messages))
	for _, msg := range page.Messages {
		texts = append(texts, msg.Role+":"+msg.Text)
		assert.Empty(t, msg.Blocks, "default mode carries text only")
	}
	assert.Equal(t, []string{"user:u2", "assistant:a2", "user:u3", "assistant:a3"}, texts)
	assert.True(t, page.HasMore)
	assert.Equal(t, 3, page.BeforeSeq)
}

// Given 只有 1 轮 When 取最近 20 轮 Then 全部返回,没有更多。
func TestCtlMessages_FewerTurnsThanAsked(t *testing.T) {
	m := setupChatTest(t)
	m.message.EXPECT().ListMetaBefore(gomock.Any(), int64(100), gomock.Any(), gomock.Any()).Return([]*chat_entity.Message{
		ctlMsg(12, 2, "assistant", blocks.TextBlock{Text: "a1"}),
		ctlMsg(11, 1, "user", blocks.TextBlock{Text: "u1"}),
	}, nil)
	expectTranscriptWindowFilled(m)
	page, err := ctlConversations(t, m).ListCtlMessages(m.ctx, 100, chat_svc.CtlMessagesQuery{Last: 20})
	require.NoError(t, err)
	assert.Len(t, page.Messages, 2)
	assert.False(t, page.HasMore)
	assert.Equal(t, 0, page.BeforeSeq)
}

// Given --before 游标 When 翻页 Then 只查 seq 小于游标的消息。--full 带工具调用与结果、不带思考。
func TestCtlMessages_BeforeCursorAndFull(t *testing.T) {
	m := setupChatTest(t)
	m.message.EXPECT().ListMetaBefore(gomock.Any(), int64(100), 3, gomock.Any()).Return([]*chat_entity.Message{
		ctlMsg(12, 2, "assistant",
			blocks.ThinkingBlock{Text: "secret thoughts"},
			blocks.ToolUseBlock{ID: "tu1", Name: "Bash", Input: map[string]any{"command": "ls"}},
			blocks.ToolResultBlock{ToolUseID: "tu1", Content: []blocks.ContentBlock{blocks.TextBlock{Text: "file.go"}}, IsError: true},
			blocks.TextBlock{Text: "done"}),
		ctlMsg(11, 1, "user", blocks.TextBlock{Text: "u1"}),
	}, nil)
	expectTranscriptWindowFilled(m)
	page, err := ctlConversations(t, m).ListCtlMessages(m.ctx, 100, chat_svc.CtlMessagesQuery{Last: 20, BeforeSeq: 3, Full: true})
	require.NoError(t, err)
	require.Len(t, page.Messages, 2)
	asst := page.Messages[1]
	assert.Equal(t, "done", asst.Text)
	require.Len(t, asst.Blocks, 3)
	assert.Equal(t, "tool_use", asst.Blocks[0].Type)
	assert.Equal(t, "Bash", asst.Blocks[0].Name)
	assert.Equal(t, "ls", asst.Blocks[0].Input["command"])
	assert.Equal(t, "tool_result", asst.Blocks[1].Type)
	assert.Equal(t, "file.go", asst.Blocks[1].Text)
	assert.True(t, asst.Blocks[1].IsError)
	assert.Equal(t, "text", asst.Blocks[2].Type)
}

// Given 一条有用量与最终文本的会话 When 取详情 Then 带后端名、模型、累计 token 与最后一轮最终文本。
func TestCtlDetail_BackendModelTokensAndLastText(t *testing.T) {
	m := setupChatTest(t)
	sess := ctlSession(100, ctlConvID, "idle", 7)
	sess.EngineProfileID = 12
	sess.ProviderKey, sess.ModelKey = "pk", "mk"
	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()
	m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{ID: 7, Name: "planner", EngineProfileID: 3}, nil).AnyTimes()
	m.engine.EXPECT().FindAnyStatus(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{ID: 12, Name: "claude-local", Status: consts.ACTIVE}, nil)
	last := ctlMsg(21, 2, "assistant", blocks.TextBlock{Text: "the answer"})
	m.message.EXPECT().LatestAssistant(gomock.Any(), int64(100)).Return(last, nil).AnyTimes()
	m.message.EXPECT().ListMeta(gomock.Any(), int64(100)).Return([]*chat_entity.Message{
		{ID: 20, Role: "user"},
		{ID: 21, Role: "assistant", TotalInputTokens: 100, CompletionTokens: 7},
		{ID: 22, Role: "assistant", TotalInputTokens: 50, CompletionTokens: 3},
	}, nil)
	m.message.EXPECT().Find(gomock.Any(), int64(21)).Return(last, nil)

	d, err := ctlConversations(t, m).DetailCtlConversation(m.ctx, 100)
	require.NoError(t, err)
	require.NotNil(t, d)
	assert.Equal(t, "claude-local", d.Backend)
	assert.Equal(t, "pk", d.ProviderKey)
	assert.Equal(t, "mk", d.ModelKey)
	assert.Equal(t, 150, d.InputTokens)
	assert.Equal(t, 10, d.OutputTokens)
	assert.Equal(t, "the answer", d.LastText)
	assert.Equal(t, "planner", d.AgentName)
}

// pairNamedChatTestDevices 把带名字的几台机器登记成本机配对表的全部内容。
func pairNamedChatTestDevices(t *testing.T, rows ...*remote_device_svc.DeviceView) {
	t.Helper()
	ctrl := gomock.NewController(t)
	rds := mock_remote_device_svc.NewMockRemoteDeviceSvc(ctrl)
	rds.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:self"), nil).AnyTimes()
	rds.EXPECT().List(gomock.Any()).Return(rows, nil).AnyTimes()
	rds.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	rds.EXPECT().ListDeviceProviders(gomock.Any()).Return(nil).AnyTimes()
	prev := remote_device_svc.Default()
	remote_device_svc.SetDefault(rds)
	t.Cleanup(func() { remote_device_svc.SetDefault(prev) })
}

// Given 两台同名设备 When list sessions --device 用这个名字 Then 用法错误（退出码 2），列出两台
// 与完整指纹，哪怕其中只有一台、或一台都没有会话；用完整指纹时只留下那一台；不再配对的会话
// 仍按指纹选中。
func TestCtlList_GivenTwoDevicesWithTheSameNameThenTheNameIsAmbiguous(t *testing.T) {
	setup := func(t *testing.T, sessions ...*chat_entity.Session) *chatMocks {
		m := setupChatTest(t)
		pairNamedChatTestDevices(t,
			&remote_device_svc.DeviceView{ID: 9, Name: "build-box", DaemonFingerprint: "sha256:device-9"},
			&remote_device_svc.DeviceView{ID: 10, Name: "build-box", DaemonFingerprint: "sha256:device-10"},
		)
		m.session.EXPECT().ListIndexPaged(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ any, _ chat_repo.SessionIndexFilter, offset, _ int) ([]*chat_entity.Session, error) {
				if offset > 0 {
					return nil, nil
				}
				return sessions, nil
			}).AnyTimes()
		m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{ID: 7, Name: "planner"}, nil).AnyTimes()
		return m
	}

	t.Run("only one of them has sessions", func(t *testing.T) {
		onNine := pinned(ctlSession(3, "c3", "idle", 7))
		onNine.ExecDeviceID, onNine.ExecDeviceFingerprint = 9, "sha256:device-9"
		m := setup(t, onNine)

		_, err := ctlConversations(t, m).ListCtlConversations(m.ctx, chat_svc.CtlListFilter{Device: "build-box"})
		var usage *ctlaccount.UsageError
		require.ErrorAs(t, err, &usage)
		assert.Contains(t, usage.Msg, "ambiguous")
		assert.Contains(t, usage.Msg, "sha256:device-9")
		assert.Contains(t, usage.Msg, "sha256:device-10")

		got, err := ctlConversations(t, m).ListCtlConversations(m.ctx, chat_svc.CtlListFilter{Device: "sha256:device-9"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "c3", got[0].ConversationID)
	})

	t.Run("neither has sessions", func(t *testing.T) {
		m := setup(t, pinned(ctlSession(1, "c1", "idle", 7)))
		_, err := ctlConversations(t, m).ListCtlConversations(m.ctx, chat_svc.CtlListFilter{Device: "build-box"})
		var usage *ctlaccount.UsageError
		require.ErrorAs(t, err, &usage)
	})

	t.Run("a session whose device is no longer paired still matches by fingerprint", func(t *testing.T) {
		gone := pinned(ctlSession(5, "c5", "idle", 7))
		gone.ExecDeviceID, gone.ExecDeviceFingerprint = 55, "sha256:gone"
		m := setup(t, gone)
		got, err := ctlConversations(t, m).ListCtlConversations(m.ctx, chat_svc.CtlListFilter{Device: "sha256:gone"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "c5", got[0].ConversationID)
	})
}

// Given 配对表读不出来，When 按设备筛选，Then 报读取失败，不当成没有匹配，也不去读会话。
func TestCtlList_GivenThePairedDevicesCannotBeReadThenTheDeviceFilterFails(t *testing.T) {
	m := setupChatTest(t)
	rds := mock_remote_device_svc.NewMockRemoteDeviceSvc(gomock.NewController(t))
	rds.EXPECT().List(gomock.Any()).Return(nil, errors.New("database is locked")).Times(1)
	rds.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:self"), nil).AnyTimes()
	prev := remote_device_svc.Default()
	remote_device_svc.SetDefault(rds)
	t.Cleanup(func() { remote_device_svc.SetDefault(prev) })

	_, err := ctlConversations(t, m).ListCtlConversations(m.ctx, chat_svc.CtlListFilter{Device: "build-box"})
	var appErr *httputils.Error
	require.ErrorAs(t, err, &appErr)
	assert.Equal(t, code.OperationFailed, appErr.Code)
}

// Given 配对表里有一台没有指纹的设备，也有本机自己，When 按名字筛选，Then 没有指纹的那台不会把本机的
// 会话选出来；本机自己那一项就是本机。
func TestCtlList_GivenPairedRowsWithoutAFingerprintOrForThisComputer(t *testing.T) {
	for name, c := range map[string]struct {
		device string
		want   []string
	}{
		"a row without a fingerprint selects nothing":  {device: "no-fp", want: []string{}},
		"this computer's own row is this computer":     {device: "my-row", want: []string{"c1"}},
		"this computer's own fingerprint":              {device: "sha256:self", want: []string{"c1"}},
		"the reserved word beats a device named local": {device: "local", want: []string{"c1"}},
		"a device named local, by fingerprint":         {device: "sha256:device-9", want: []string{"c3"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := setupChatTest(t)
			pairNamedChatTestDevices(t,
				&remote_device_svc.DeviceView{ID: 8, Name: "no-fp"},
				&remote_device_svc.DeviceView{ID: 7, Name: "my-row", DaemonFingerprint: "sha256:self"},
				&remote_device_svc.DeviceView{ID: 9, Name: "local", DaemonFingerprint: "sha256:device-9"},
			)
			here, there := pinned(ctlSession(1, "c1", "idle", 7)), pinned(ctlSession(3, "c3", "idle", 7))
			there.ExecDeviceID, there.ExecDeviceFingerprint = 9, "sha256:device-9"
			m.session.EXPECT().ListIndexPaged(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				Return([]*chat_entity.Session{here, there}, nil).AnyTimes()
			m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{ID: 7, Name: "planner"}, nil).AnyTimes()

			got, err := ctlConversations(t, m).ListCtlConversations(m.ctx, chat_svc.CtlListFilter{Device: c.device})
			require.NoError(t, err)
			ids := make([]string, 0, len(got))
			for _, conv := range got {
				ids = append(ids, conv.ConversationID)
			}
			assert.Equal(t, c.want, ids)
		})
	}
}

func pinned(sess *chat_entity.Session) *chat_entity.Session {
	sess.EngineProfileID = 31
	return sess
}
