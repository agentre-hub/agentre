package transcript_repo_test

import (
	"database/sql/driver"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// 规格 2026-12-01「任务的最终状态」「桌面端启动时」:启动清理只找本机会话里、这次启动前
// 创建的、没有结果(或旧状态 stopped)的原生卡;改卡时只动状态与消息版本,未知字段原样
// 保留,压缩过的记录照样能改。

// decodedBlockData 是 sqlmock 参数匹配器:按 codec 解出写回的块正文,再要求它包含全部子串
// (压缩写回的正文是 deflate,直接比字节查不出内容)。
type decodedBlockData struct {
	codec      int
	substrings []string
}

func (m decodedBlockData) Match(v driver.Value) bool {
	raw, ok := v.([]byte)
	if !ok {
		return false
	}
	data, err := transcript_entity.DecodeBlockData(m.codec, raw)
	if err != nil {
		return false
	}
	for _, sub := range m.substrings {
		if !strings.Contains(string(data), sub) {
			return false
		}
	}
	return true
}

func expectBlockRewrite(mock sqlmock.Sqlmock, codec int, data driver.Value, messageID int64) {
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `chat_message_blocks` SET `codec`=\\?,`data`=\\? WHERE message_id = \\? AND idx = \\?").
		WithArgs(codec, data, messageID, 0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectVersionBump(mock, messageID)
	mock.ExpectCommit()
}

func TestMessageRepo_SettleSubagentState(t *testing.T) {
	t.Run("Given a running command card with fields this version does not know, When settled, Then only statuses change, unknown fields stay and the message version moves", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		card := `{"parent_tool_call_id":"tu1","task_id":"t1","kind":"local_bash","status":"running",` +
			`"summary":"still going","total_tokens":12345,"future_field":{"a":1},` +
			`"runs":[{"id":"r1","index":0,"task":"x","status":"running","future_run_field":"keep"}]}`
		expectSubagentBlockLookup(mock, 3, "tu1", subagentBlockRows(42, "tu1", card))
		expectBlockRewrite(mock, transcript_entity.BlockCodecRaw, blockDataContains{substrings: []string{
			`"status":"unknown"`, `"future_field":{"a":1}`, `"future_run_field":"keep"`,
			`"summary":"still going"`, `"total_tokens":12345`, `"task_id":"t1"`,
		}}, 42)

		got, err := transcript_repo.NewMessage().SettleSubagentState(ctx, 3, "tu1")
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "unknown", got.Status)
		require.Len(t, got.Runs, 1)
		assert.Equal(t, "unknown", got.Runs[0].Status)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given a compressed subagent card, When settled, Then it is decoded, canceled and written back compressed", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		card := `{"parent_tool_call_id":"tu2","kind":"local_agent","status":"waiting","pad":"` + strings.Repeat("x", 8192) + `"}`
		codec, enc := transcript_entity.EncodeBlockData([]byte(card))
		require.Equal(t, transcript_entity.BlockCodecDeflate, codec)
		expectSubagentBlockLookup(mock, 3, "tu2", sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
			AddRow(43, 0, "subagent_state", "tu2", codec, enc))
		expectBlockRewrite(mock, transcript_entity.BlockCodecDeflate, decodedBlockData{codec: codec, substrings: []string{
			`"status":"canceled"`, `"pad":"xxxx`,
		}}, 43)

		got, err := transcript_repo.NewMessage().SettleSubagentState(ctx, 3, "tu2")
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "canceled", got.Status)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given a card that already has a result, When settled, Then nothing is written", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		const card = `{"parent_tool_call_id":"tu1","kind":"local_bash","status":"completed"}`
		expectSubagentBlockLookup(mock, 3, "tu1", subagentBlockRows(42, "tu1", card))
		expectSharedCardLookup(mock, 3, "tu1", subagentBlockRows(42, "tu1", card))

		got, err := transcript_repo.NewMessage().SettleSubagentState(ctx, 3, "tu1")
		require.NoError(t, err)
		assert.Nil(t, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given no such card, When settled, Then nothing is written", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "tu-x", emptyBlockRows())

		got, err := transcript_repo.NewMessage().SettleSubagentState(ctx, 3, "tu-x")
		require.NoError(t, err)
		assert.Nil(t, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given a block that cannot be decoded, When settled, Then the error comes back and nothing is written", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "tu1", sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
			AddRow(42, 0, "subagent_state", "tu1", transcript_entity.BlockCodecDeflate, []byte("not deflate")))

		got, err := transcript_repo.NewMessage().SettleSubagentState(ctx, 3, "tu1")
		assert.Error(t, err)
		assert.Nil(t, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

var settleStartup = time.UnixMilli(1_700_000_000_000)

// unfinishedCardRows 是清单查询的结果集:定位键带上块自己的身份(所在消息与下标)。
func unfinishedCardRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"session_id", "message_id", "idx", "tool_call_id", "codec", "data"})
}

func TestMessageRepo_ListUnfinishedNativeCards_QueriesLocalCardsCreatedBeforeStartup(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	// 本机判据与 ResetActiveSessions 同源;启动时间界限看宿主消息的 createtime(改卡会推
	// updatetime,不能拿它当界限);状态与来源的 JSON 判据在 SQL 里收窄,正文不是合法 JSON 的块
	// 不进 json_extract(否则整条查询报错),放行到 Go 里跳过。
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks` JOIN `chat_messages` .* JOIN `chat_sessions` .*"+
		"`chat_sessions`.`exec_device_id` <= \\? OR `chat_sessions`.`exec_device_fingerprint` = \\?.*"+
		"`chat_messages`.`createtime` < \\?.*"+
		"CASE WHEN json_valid\\(CAST\\(`chat_message_blocks`.`data` AS TEXT\\)\\) THEN .*"+
		"json_extract\\(CAST\\(`chat_message_blocks`.`data` AS TEXT\\), '\\$.status'\\) IN \\(\\?,\\?,\\?\\).*"+
		"COALESCE\\(json_extract\\(CAST\\(`chat_message_blocks`.`data` AS TEXT\\), '\\$.origin'\\), ''\\) <> \\?").
		WithArgs("subagent_state", 1, int64(0), "", settleStartup.UnixMilli(), transcript_entity.BlockCodecRaw,
			"running", "waiting", "stopped", "agrctl").
		WillReturnRows(unfinishedCardRows().
			AddRow(7, 70, 2, "tu1", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"tu1","task_id":"t1","kind":"local_bash","status":"running"}`)).
			AddRow(8, 80, 0, "tu2", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"tu2","status":"stopped"}`)))

	got, err := transcript_repo.NewMessage().ListUnfinishedNativeCards(ctx, settleStartup)
	require.NoError(t, err)
	assert.Equal(t, []transcript_repo.UnfinishedCard{
		{SessionID: 7, MessageID: 70, BlockIdx: 2, ToolCallID: "tu1", TaskID: "t1"},
		{SessionID: 8, MessageID: 80, ToolCallID: "tu2"},
	}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_ListUnfinishedNativeCards_ChecksCompressedBlocksInGo(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	pad := `,"pad":"` + strings.Repeat("x", 8192) + `"}`
	rows := unfinishedCardRows()
	for i, raw := range []struct{ id, data string }{
		{"tu-open", `{"parent_tool_call_id":"tu-open","task_id":"t-open","kind":"local_agent","status":"waiting"` + pad},
		{"tu-done", `{"parent_tool_call_id":"tu-done","kind":"local_agent","status":"completed"` + pad},
		{"tu-agrctl", `{"parent_tool_call_id":"tu-agrctl","status":"running","origin":"agrctl"` + pad},
		{"tu-stopped", `{"parent_tool_call_id":"tu-stopped","kind":"local_bash","status":"stopped"` + pad},
	} {
		codec, enc := transcript_entity.EncodeBlockData([]byte(raw.data))
		require.NotEqual(t, transcript_entity.BlockCodecRaw, codec)
		rows.AddRow(int64(10+i), int64(100+i), 0, raw.id, codec, enc)
	}
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks`").WillReturnRows(rows)

	got, err := transcript_repo.NewMessage().ListUnfinishedNativeCards(ctx, settleStartup)
	require.NoError(t, err)
	assert.Equal(t, []transcript_repo.UnfinishedCard{
		{SessionID: 10, MessageID: 100, ToolCallID: "tu-open", TaskID: "t-open"},
		{SessionID: 13, MessageID: 103, ToolCallID: "tu-stopped"},
	}, got, "压缩块 SQL 判不了,Go 里解码后只留原生卡里没有结果或旧状态 stopped 的")
}

func TestMessageRepo_ListUnfinishedNativeCards_SkipsABlockThatCannotBeDecoded(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	// 一块解不开的不能让整次启动清理落空:其余的卡照样交出去,下次启动再试那一块。
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks`").WillReturnRows(unfinishedCardRows().
		AddRow(int64(9), int64(90), 0, "tu-broken", transcript_entity.BlockCodecDeflate, []byte("not a compressed block")).
		AddRow(int64(10), int64(100), 1, "tu-open", transcript_entity.BlockCodecRaw,
			[]byte(`{"parent_tool_call_id":"tu-open","kind":"local_bash","status":"running"}`)))

	got, err := transcript_repo.NewMessage().ListUnfinishedNativeCards(ctx, settleStartup)
	require.NoError(t, err)
	assert.Equal(t, []transcript_repo.UnfinishedCard{{SessionID: 10, MessageID: 100, BlockIdx: 1, ToolCallID: "tu-open"}}, got)
}

func TestMessageRepo_ListUnfinishedNativeCards_QueryErrorComesBack(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks`").WillReturnError(assert.AnError)

	got, err := transcript_repo.NewMessage().ListUnfinishedNativeCards(ctx, settleStartup)
	assert.ErrorIs(t, err, assert.AnError)
	assert.Empty(t, got)
}

func TestMessageRepo_ListAllUnfinishedNativeCards_QueriesWithoutSessionTable(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	// agentred 的库没有 chat_sessions:不 JOIN 它、也没有「本机」与启动时间的界限,
	// 状态与来源判据与桌面端清单一致。
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks` JOIN `chat_messages` ON .*").
		WithArgs("subagent_state", transcript_entity.BlockCodecRaw, "running", "waiting", "stopped", "agrctl").
		WillReturnRows(unfinishedCardRows().
			AddRow(7, 70, 0, "tu1", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"tu1","task_id":"t1","kind":"local_bash","status":"running"}`)).
			AddRow(8, 80, 0, "tu2", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"tu2","status":"stopped"}`)).
			AddRow(9, 90, 0, "tu3", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"tu3","status":"running","origin":"agrctl"}`)))

	got, err := transcript_repo.NewMessage().ListAllUnfinishedNativeCards(ctx)
	require.NoError(t, err)
	assert.Equal(t, []transcript_repo.UnfinishedCard{
		{SessionID: 7, MessageID: 70, ToolCallID: "tu1", TaskID: "t1"},
		{SessionID: 8, MessageID: 80, ToolCallID: "tu2"},
	}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_ListAllUnfinishedNativeCards_SkipsABlockThatCannotBeDecodedAndReportsQueryErrors(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks`").WillReturnRows(unfinishedCardRows().
		AddRow(int64(9), int64(90), 0, "tu-broken", transcript_entity.BlockCodecDeflate, []byte("not a compressed block")).
		AddRow(int64(10), int64(100), 0, "tu-open", transcript_entity.BlockCodecRaw,
			[]byte(`{"parent_tool_call_id":"tu-open","kind":"local_bash","status":"running"}`)))
	got, err := transcript_repo.NewMessage().ListAllUnfinishedNativeCards(ctx)
	require.NoError(t, err)
	assert.Equal(t, []transcript_repo.UnfinishedCard{{SessionID: 10, MessageID: 100, ToolCallID: "tu-open"}}, got)

	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks`").WillReturnError(assert.AnError)
	_, err = transcript_repo.NewMessage().ListAllUnfinishedNativeCards(ctx)
	assert.ErrorIs(t, err, assert.AnError)
}

func TestMessageRepo_ListSessionUnfinishedNativeCards_QueriesOneSessionOnly(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	// agent 进程退出时只看它那条会话:会话在 SQL 里收窄,不扫别的会话的卡;不 JOIN chat_sessions
	// (agentred 的库没有它),状态与来源判据与启动清单一致。
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks` JOIN `chat_messages` ON .*"+
		"`chat_messages`.`session_id` = \\?.*").
		WithArgs("subagent_state", int64(7), transcript_entity.BlockCodecRaw, "running", "waiting", "stopped", "agrctl").
		WillReturnRows(unfinishedCardRows().
			AddRow(7, 70, 0, "tu1", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"tu1","task_id":"t1","kind":"local_bash","status":"running"}`)).
			AddRow(7, 71, 0, "tu2", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"tu2","status":"completed"}`)))

	got, err := transcript_repo.NewMessage().ListSessionUnfinishedNativeCards(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, []transcript_repo.UnfinishedCard{{SessionID: 7, MessageID: 70, ToolCallID: "tu1", TaskID: "t1"}}, got)
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks`").WillReturnError(assert.AnError)
	_, err = transcript_repo.NewMessage().ListSessionUnfinishedNativeCards(ctx, 7)
	assert.ErrorIs(t, err, assert.AnError)
}

// Given 一条会话里两张没有结果的卡共用同一个 tool_call_id(在不同的消息里);When 列出;Then 交回两张,
// 各自带着自己的块身份 —— 只凭 tool_call_id 分不出它们。
func TestMessageRepo_ListSessionUnfinishedNativeCards_CardsSharingAToolCallIDKeepTheirOwnBlock(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks`").WillReturnRows(unfinishedCardRows().
		AddRow(7, 70, 1, "dup", transcript_entity.BlockCodecRaw,
			[]byte(`{"parent_tool_call_id":"dup","kind":"local_agent","status":"running"}`)).
		AddRow(7, 72, 3, "dup", transcript_entity.BlockCodecRaw,
			[]byte(`{"parent_tool_call_id":"dup","kind":"local_agent","status":"waiting"}`)))

	got, err := transcript_repo.NewMessage().ListSessionUnfinishedNativeCards(ctx, 7)

	require.NoError(t, err)
	assert.Equal(t, []transcript_repo.UnfinishedCard{
		{SessionID: 7, MessageID: 70, BlockIdx: 1, ToolCallID: "dup"},
		{SessionID: 7, MessageID: 72, BlockIdx: 3, ToolCallID: "dup"},
	}, got)
}

// expectListedCardLookup 是按块身份点查清单里那张卡的查询:会话、消息、下标、类型与 tool_call_id 全对上。
func expectListedCardLookup(mock sqlmock.Sqlmock, card transcript_repo.UnfinishedCard, rows *sqlmock.Rows) {
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks` JOIN `chat_messages` .*"+
		"`chat_messages`.`session_id` = \\? AND `chat_message_blocks`.`message_id` = \\? AND `chat_message_blocks`.`idx` = \\?"+
		" AND `chat_message_blocks`.`type` = \\? AND `chat_message_blocks`.`tool_call_id` = \\?").
		WithArgs(card.SessionID, card.MessageID, card.BlockIdx, "subagent_state", card.ToolCallID, 1).
		WillReturnRows(rows)
}

func TestMessageRepo_SettleUnfinishedCard(t *testing.T) {
	older := transcript_repo.UnfinishedCard{SessionID: 3, MessageID: 41, BlockIdx: 2, ToolCallID: "dup"}

	t.Run("Given a listed running card whose tool_call_id a newer finished card also uses, When settled, Then its own block is rewritten", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectListedCardLookup(mock, older, sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
			AddRow(41, 2, "subagent_state", "dup", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"dup","kind":"local_bash","status":"running","future_field":1}`)))
		mock.ExpectBegin()
		mock.ExpectExec("UPDATE `chat_message_blocks` SET `codec`=\\?,`data`=\\? WHERE message_id = \\? AND idx = \\?").
			WithArgs(transcript_entity.BlockCodecRaw, blockDataContains{substrings: []string{`"status":"unknown"`, `"future_field":1`}}, int64(41), 2).
			WillReturnResult(sqlmock.NewResult(0, 1))
		expectVersionBump(mock, 41)
		mock.ExpectCommit()

		got, err := transcript_repo.NewMessage().SettleUnfinishedCard(ctx, older)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "unknown", got.Status)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given the listed card got a result since it was listed, When settled, Then nothing is written", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectListedCardLookup(mock, older, sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
			AddRow(41, 2, "subagent_state", "dup", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"dup","kind":"local_bash","status":"completed"}`)))

		got, err := transcript_repo.NewMessage().SettleUnfinishedCard(ctx, older)
		require.NoError(t, err)
		assert.Nil(t, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given the listed block is gone, When settled, Then nothing is written", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectListedCardLookup(mock, older, emptyBlockRows())

		got, err := transcript_repo.NewMessage().SettleUnfinishedCard(ctx, older)
		require.NoError(t, err)
		assert.Nil(t, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given the lookup fails, When settled, Then the error comes back", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		mock.ExpectQuery("SELECT .* FROM `chat_message_blocks`").WillReturnError(assert.AnError)

		got, err := transcript_repo.NewMessage().SettleUnfinishedCard(ctx, older)
		assert.ErrorIs(t, err, assert.AnError)
		assert.Nil(t, got)
	})
}
