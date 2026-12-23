package transcript_repo_test

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// blockDataContains 是 sqlmock 自定义参数匹配器:校验写回块行的正文包含全部指定子串,
// 捕捉 AnyArg() 查不出的「未改写(原样回传)」缺陷。
type blockDataContains struct {
	substrings []string
}

func (m blockDataContains) Match(v driver.Value) bool {
	data, ok := v.([]byte)
	if !ok {
		return false
	}
	for _, sub := range m.substrings {
		if !strings.Contains(string(data), sub) {
			return false
		}
	}
	return true
}

// subagentBlockRows 造一行 subagent_state 块行(未压缩),供块级方法的点查用例返回。
func subagentBlockRows(messageID int64, toolCallID, data string) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
		AddRow(messageID, 0, "subagent_state", toolCallID, transcript_entity.BlockCodecRaw, []byte(data))
}

// emptyBlockRows 是「定位不到目标块」的空结果集。
func emptyBlockRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"})
}

// blockData 把块正文解成 map(数字按 json.Number 保留,以便检测整数是否被破坏)。
func blockData(t *testing.T, data []byte) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var decoded map[string]any
	require.NoError(t, dec.Decode(&decoded))
	return decoded
}

// TestSubagentStateFromBlockData 单测按块正文读出 task_id + status(供 StopBackgroundTask
// 定位 CLI task_id)。
func TestSubagentStateFromBlockData(t *testing.T) {
	const input = `{"parent_tool_call_id":"tu1","task_id":"b0n82mqaj","kind":"local_bash","status":"running"}`

	t.Run("读出 task_id + status", func(t *testing.T) {
		taskID, status, err := transcript_repo.SubagentStateFromBlockData([]byte(input))
		require.NoError(t, err)
		assert.Equal(t, "b0n82mqaj", taskID)
		assert.Equal(t, "running", status)
	})

	t.Run("块里没有 task_id:taskID 空但 status 仍读得出", func(t *testing.T) {
		const withoutTaskID = `{"parent_tool_call_id":"tu1","kind":"local_bash","status":"running"}`
		taskID, status, err := transcript_repo.SubagentStateFromBlockData([]byte(withoutTaskID))
		require.NoError(t, err)
		assert.Equal(t, "", taskID)
		assert.Equal(t, "running", status)
	})

	t.Run("非法 JSON 返回 error", func(t *testing.T) {
		_, _, err := transcript_repo.SubagentStateFromBlockData([]byte("{not json"))
		assert.Error(t, err)
	})
}

func TestFlipSubagentInBlockData(t *testing.T) {
	// 一条 subagent_state(running,带数字 + 数组字段)。
	const input = `{"parent_tool_call_id":"tu1","kind":"local_bash","description":"sleep 20","total_tokens":12345,"duration_ms":6789,"status":"running","tool_uses":42,"nested_tool_call_ids":["n1","n2"]}`

	t.Run("翻转 status,其余字段全保留", func(t *testing.T) {
		out, flipped, err := transcript_repo.FlipSubagentInBlockData([]byte(input), "completed", "")
		require.NoError(t, err)
		assert.True(t, flipped)

		inData := blockData(t, []byte(input))
		outData := blockData(t, out)

		assert.Equal(t, "completed", outData["status"])
		// 其余字段逐项保留(数字仍是整数语义,数组仍是数组)—— 删掉 status 后 deep-equal。
		delete(inData, "status")
		delete(outData, "status")
		assert.Equal(t, inData, outData)
		// 显式校验数字 / 数组没被破坏(json.Number 比较,排除 1e+04 之类科学计数)。
		assert.Equal(t, json.Number("12345"), outData["total_tokens"])
		assert.Equal(t, json.Number("6789"), outData["duration_ms"])
		assert.Equal(t, json.Number("42"), outData["tool_uses"])
		assert.Equal(t, []any{"n1", "n2"}, outData["nested_tool_call_ids"])
	})

	t.Run("非空 summary 同时写入", func(t *testing.T) {
		out, flipped, err := transcript_repo.FlipSubagentInBlockData([]byte(input), "completed", "Background command completed")
		require.NoError(t, err)
		assert.True(t, flipped)
		outData := blockData(t, out)
		assert.Equal(t, "completed", outData["status"])
		assert.Equal(t, "Background command completed", outData["summary"])
		assert.Equal(t, json.Number("12345"), outData["total_tokens"])
	})

	t.Run("非法正文返回 error", func(t *testing.T) {
		_, flipped, err := transcript_repo.FlipSubagentInBlockData([]byte("{not json"), "completed", "")
		require.Error(t, err)
		assert.False(t, flipped)
	})
}

// TestAppendNestedToolCallIDsInBlockData 单测子块 id 的去重追加。
func TestAppendNestedToolCallIDsInBlockData(t *testing.T) {
	t.Run("追加进空数组", func(t *testing.T) {
		const base = `{"parent_tool_call_id":"toolu_agent","status":"running","nested_tool_call_ids":[]}`
		out, ok, err := transcript_repo.AppendNestedToolCallIDsInBlockData([]byte(base), []string{"sub_bash"})
		require.NoError(t, err)
		assert.True(t, ok)
		ids, _ := blockData(t, out)["nested_tool_call_ids"].([]any)
		assert.Equal(t, []any{"sub_bash"}, ids)
	})

	t.Run("childIDs 去重", func(t *testing.T) {
		const withExisting = `{"parent_tool_call_id":"toolu_agent","status":"running","nested_tool_call_ids":["existing_id"]}`
		out, ok, err := transcript_repo.AppendNestedToolCallIDsInBlockData([]byte(withExisting), []string{"existing_id", "new_id"})
		require.NoError(t, err)
		assert.True(t, ok)
		ids, _ := blockData(t, out)["nested_tool_call_ids"].([]any)
		assert.Equal(t, []any{"existing_id", "new_id"}, ids)
	})

	t.Run("非法正文返回 error", func(t *testing.T) {
		_, ok, err := transcript_repo.AppendNestedToolCallIDsInBlockData([]byte("{not json"), []string{"x"})
		require.Error(t, err)
		assert.False(t, ok)
	})
}

// TestFlipAndAppendCompose 证明两个纯改写 helper 在任意执行顺序下可以安全组合:
// Flip(Append(...)) 和 Append(Flip(...)) 产出的结果都同时带 completed 状态和嵌套子块 id。
// 这是 per-session mutex 序列化并发写的正确性依据 —— 先后无关,两个路径不互相覆写对方的字段。
func TestFlipAndAppendCompose(t *testing.T) {
	const base = `{"parent_tool_call_id":"toolu_agent","kind":"local_bash","description":"run something","status":"running","nested_tool_call_ids":[]}`

	assertBothPresent := func(t *testing.T, out []byte) {
		t.Helper()
		data := blockData(t, out)
		assert.Equal(t, "completed", data["status"])
		ids, _ := data["nested_tool_call_ids"].([]any)
		assert.Contains(t, ids, "sub_bash")
	}

	t.Run("Flip-then-Append", func(t *testing.T) {
		flipped, _, err := transcript_repo.FlipSubagentInBlockData([]byte(base), "completed", "done")
		require.NoError(t, err)
		result, _, err := transcript_repo.AppendNestedToolCallIDsInBlockData(flipped, []string{"sub_bash"})
		require.NoError(t, err)
		assertBothPresent(t, result)
	})

	t.Run("Append-then-Flip", func(t *testing.T) {
		appended, _, err := transcript_repo.AppendNestedToolCallIDsInBlockData([]byte(base), []string{"sub_bash"})
		require.NoError(t, err)
		result, _, err := transcript_repo.FlipSubagentInBlockData(appended, "completed", "done")
		require.NoError(t, err)
		assertBothPresent(t, result)
	})
}

func TestMessageRepo_List(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectQuery("SELECT \\* FROM `chat_messages` WHERE session_id = \\? ORDER BY seq ASC").
		WithArgs(int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role", "seq"}).
			AddRow(1, 3, "user", 1).
			AddRow(2, 3, "assistant", 2))
	mock.ExpectQuery("SELECT \\* FROM `chat_message_blocks` WHERE message_id IN \\(\\?,\\?\\)").
		WithArgs(int64(1), int64(2)).
		WillReturnRows(sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
			AddRow(1, 0, "text", "", transcript_entity.BlockCodecRaw, []byte(`{"text":"hi"}`)))

	got, err := transcript_repo.NewMessage().List(ctx, 3)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "user", got[0].Role)
	assert.Equal(t, `[{"type":"text","data":{"text":"hi"}}]`, got[0].BlocksJSON)
	assert.Equal(t, "[]", got[1].BlocksJSON, "没有块行的消息拿到空正文而不是空串")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_NextSeq(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectQuery("SELECT COALESCE\\(MAX\\(seq\\), 0\\) \\+ 1 FROM `chat_messages` WHERE session_id = \\?").
		WithArgs(int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{"next"}).AddRow(5))

	got, err := transcript_repo.NewMessage().NextSeq(ctx, 3)
	assert.NoError(t, err)
	assert.Equal(t, 5, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_Create(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `chat_messages`").
		WithArgs(
			int64(3), "", "user", "",
			0, 0, 0, 0, 0, 0, 0,
			0, 0.0, // first_token_ms, tokens_per_sec
			"", "", "", 1, // fork_anchor, error_text, turn_trigger, seq
			sqlmock.AnyArg(), sqlmock.AnyArg(),
		).
		WillReturnResult(sqlmock.NewResult(42, 1))
	mock.ExpectCommit()

	m := &transcript_entity.Message{SessionID: 3, Role: "user", BlocksJSON: "[]", Seq: 1}
	err := transcript_repo.NewMessage().Create(ctx, m)
	assert.NoError(t, err)
	assert.Equal(t, int64(42), m.ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_CreateReplacementStage(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `chat_messages`").
		WithArgs(
			int64(-3), "", "user", "",
			0, 0, 0, 0, 0, 0, 0,
			0, 0.0, // first_token_ms, tokens_per_sec
			"", "", "", 5, // fork_anchor, error_text, turn_trigger, seq
			sqlmock.AnyArg(), sqlmock.AnyArg(),
		).
		WillReturnResult(sqlmock.NewResult(52, 1))
	mock.ExpectCommit()

	message := &transcript_entity.Message{
		SessionID:  -3,
		Role:       "user",
		BlocksJSON: "[]",
		Seq:        5,
	}
	err := transcript_repo.NewMessage().Create(ctx, message)
	require.NoError(t, err)
	assert.Equal(t, int64(52), message.ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_Find(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectQuery("SELECT \\* FROM `chat_messages` WHERE id = \\? ORDER BY `chat_messages`.`id` LIMIT \\?").
		WithArgs(int64(42), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role", "seq"}).
			AddRow(42, 3, "assistant", 4))
	mock.ExpectQuery("SELECT \\* FROM `chat_message_blocks` WHERE message_id IN \\(\\?\\)").
		WithArgs(int64(42)).
		WillReturnRows(emptyBlockRows())

	got, err := transcript_repo.NewMessage().Find(ctx, 42)
	assert.NoError(t, err)
	assert.NotNil(t, got)
	assert.Equal(t, int64(42), got.ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_Find_NotFound(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectQuery("SELECT \\* FROM `chat_messages` WHERE id = \\? ORDER BY `chat_messages`.`id` LIMIT \\?").
		WithArgs(int64(99), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := transcript_repo.NewMessage().Find(ctx, 99)
	assert.NoError(t, err)
	assert.Nil(t, got, "missing row 应返回 nil 而不是 ErrRecordNotFound")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// expectSubagentBlockLookup 是块级方法共用的定位期望:按 (tool_call_id, type) 索引点查,
// 不再对整列正文做 LIKE 全扫。
//
// WHERE 里必须带 `tool_call_id` <> ”。定位索引是**部分索引**
// (idx_chat_message_blocks_tool_call ... WHERE tool_call_id != ”),而 SQLite 只在能
// 证明查询蕴含索引的 WHERE 子句时才肯用它 —— `tool_call_id = ?` 里的绑定变量证不出
// `? != ”`,少了这一句,EXPLAIN QUERY PLAN 走的是全表串扫(只有 UNIQUE 索引时)或
// 按 type 扫遍全库的 subagent_state 块(补了 (type, message_id) 索引之后),正是本轮
// 要消灭的那个形态。它对结果集没有影响 —— 调用方在 toolCallID 为空时就已经返回了。
func expectSubagentBlockLookup(mock sqlmock.Sqlmock, sessionID int64, toolCallID string, rows *sqlmock.Rows) {
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks` JOIN `chat_messages`.*`chat_message_blocks`.`tool_call_id` <> ''").
		WithArgs(sessionID, "subagent_state", toolCallID, 1).
		WillReturnRows(rows)
}

func TestMessageRepo_FlipSubagentStatus_FlipsMatchingBlock(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	expectSubagentBlockLookup(mock, 3, "tu1", subagentBlockRows(42, "tu1",
		`{"parent_tool_call_id":"tu1","kind":"local_bash","description":"sleep 20","status":"running"}`))
	// 命中后只重写那一个块行,不再读出并重写宿主消息的全部块。
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `chat_message_blocks` SET `codec`=\\?,`data`=\\? WHERE message_id = \\? AND idx = \\?").
		WithArgs(transcript_entity.BlockCodecRaw, blockDataContains{substrings: []string{
			`"status":"completed"`, `"summary":"Background command completed"`, `"description":"sleep 20"`,
		}}, int64(42), 0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectVersionBump(mock, 42)
	mock.ExpectCommit()

	got, err := transcript_repo.NewMessage().FlipSubagentStatus(ctx, 3, "tu1", "", "completed", "Background command completed")
	assert.NoError(t, err)
	assert.Equal(t, "tu1", got, "交回实际翻转的那张卡")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_FlipSubagentStatus_NoMatchSilentNil(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	// 定位不到目标块 → 不写库,静默返回 nil(任务可能已 evict / 非本会话)。
	expectSubagentBlockLookup(mock, 3, "tu-missing", emptyBlockRows())

	got, err := transcript_repo.NewMessage().FlipSubagentStatus(ctx, 3, "tu-missing", "", "completed", "")
	assert.NoError(t, err)
	assert.Equal(t, "", got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// SendMessage 恢复一个后台子代理时,CLI 沿用原 task_id、换一个新 tool_use_id;这一段的
// 完成通知带的是新的那个。恢复与完成落在不同的轮里时,「新 id → 原卡」的别名早已随轮
// 丢失,完成帧按新 id 翻转必然落空,原卡被恢复推回 running 后就永远停在那(sess-4198)。
// task_id 是 CLI 给这个任务的稳定身份:按 tool call 找不到时按它找回原卡。
func TestMessageRepo_FlipSubagentStatus_FallsBackToTaskID(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	expectSubagentBlockLookup(mock, 3, "tu-B", emptyBlockRows())
	rows := sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
		AddRow(int64(41), 2, "subagent_state", "tu-other", transcript_entity.BlockCodecRaw,
			[]byte(`{"parent_tool_call_id":"tu-other","task_id":"OTHER","status":"running"}`)).
		AddRow(int64(40), 5, "subagent_state", "tu-A", transcript_entity.BlockCodecRaw,
			[]byte(`{"parent_tool_call_id":"tu-A","task_id":"T","status":"running"}`))
	expectSubagentBlocksByType(mock, 3, rows)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `chat_message_blocks` SET `codec`=\\?,`data`=\\? WHERE message_id = \\? AND idx = \\?").
		WithArgs(transcript_entity.BlockCodecRaw, blockDataContains{substrings: []string{
			`"parent_tool_call_id":"tu-A"`, `"status":"completed"`, `"summary":"报告"`,
		}}, int64(40), 5).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectVersionBump(mock, 40)
	mock.ExpectCommit()

	got, err := transcript_repo.NewMessage().FlipSubagentStatus(ctx, 3, "tu-B", "T", "completed", "报告")
	assert.NoError(t, err)
	assert.Equal(t, "tu-A", got, "交回原卡的 tool_call_id,调用方据此镜像到界面上那张卡")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 按 task_id 也找不到时照旧静默:不写库,交回空串。
func TestMessageRepo_FlipSubagentStatus_TaskIDFallbackNoMatch(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	expectSubagentBlockLookup(mock, 3, "tu-B", emptyBlockRows())
	expectSubagentBlocksByType(mock, 3, subagentBlockRows(41, "tu-other",
		`{"parent_tool_call_id":"tu-other","task_id":"OTHER","status":"running"}`))

	got, err := transcript_repo.NewMessage().FlipSubagentStatus(ctx, 3, "tu-B", "T", "completed", "")
	assert.NoError(t, err)
	assert.Equal(t, "", got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_FlipSubagentStatus_EmptyArgsShortCircuit(t *testing.T) {
	ctx, _, _ := testutils.Database(t)

	_, err := transcript_repo.NewMessage().FlipSubagentStatus(ctx, 3, "", "", "completed", "")
	require.NoError(t, err)
	_, err = transcript_repo.NewMessage().FlipSubagentStatus(ctx, 3, "tu1", "", "", "")
	require.NoError(t, err)
}

// TestMessageRepo_AppendSubagentChildren_AppendsBlocks 钉住要求 3:父块的 nested_tool_call_ids
// 改写与子块追加必须同一事务 —— 一条 BEGIN…COMMIT 包住「定位 → UPDATE → SELECT MAX → INSERT」
// 全部四步,不再是两条各自 autocommit 的语句(旧形态下父块更新成功、子块追加失败会留下
// 「父块说有这几个子块,但块表里没有」的不一致)。
func TestMessageRepo_AppendSubagentChildren_AppendsBlocks(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	childBlocksJSON := `[{"type":"tool_use","data":{"id":"sub_bash","name":"Bash","input":{"command":"ls"}}}]`

	mock.ExpectBegin()
	expectSubagentBlockLookup(mock, 3, "toolu_agent", subagentBlockRows(42, "toolu_agent",
		`{"parent_tool_call_id":"toolu_agent","kind":"local_bash","status":"running","nested_tool_call_ids":[]}`))
	mock.ExpectExec("UPDATE `chat_message_blocks` SET `codec`=\\?,`data`=\\? WHERE message_id = \\? AND idx = \\?").
		WithArgs(transcript_entity.BlockCodecRaw, blockDataContains{substrings: []string{`"sub_bash"`}}, int64(42), 0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// 子块作为新块行追加到该消息正文末尾,idx 从当前最大值往后排。
	mock.ExpectQuery("SELECT COALESCE\\(MAX\\(idx\\), -1\\) \\+ 1 FROM `chat_message_blocks` WHERE message_id = \\?").
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"next"}).AddRow(2))
	mock.ExpectExec("INSERT INTO `chat_message_blocks`").
		WithArgs(int64(42), 2, "tool_use", "sub_bash", transcript_entity.BlockCodecRaw, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// 子块追加改的是宿主消息的正文:同一事务里推进它的版本,增量读才看得见这次追加。
	expectVersionBump(mock, 42)
	mock.ExpectCommit()

	err := transcript_repo.NewMessage().AppendSubagentChildren(ctx, 3, "toolu_agent", childBlocksJSON, []string{"sub_bash"})
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestMessageRepo_AppendSubagentChildren_ChildInsertFailureRollsBackParentUpdate 证明
// 「要么同时生效,要么都不生效」:子块追加的 INSERT 失败时,同一事务里已经执行的父块
// UPDATE(改写 nested_tool_call_ids)必须回滚 —— 不允许父块说「有这个子块」而块表里
// 其实没有。sqlmock 的 ExpectRollback 只有在两条语句共用同一个 BEGIN 时才可能被触发到;
// 分开的两条 autocommit 语句里,父块的 UPDATE 一旦提交就没有回滚的余地。
func TestMessageRepo_AppendSubagentChildren_ChildInsertFailureRollsBackParentUpdate(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	childBlocksJSON := `[{"type":"tool_use","data":{"id":"sub_bash","name":"Bash","input":{"command":"ls"}}}]`

	mock.ExpectBegin()
	expectSubagentBlockLookup(mock, 3, "toolu_agent", subagentBlockRows(42, "toolu_agent",
		`{"parent_tool_call_id":"toolu_agent","kind":"local_bash","status":"running","nested_tool_call_ids":[]}`))
	mock.ExpectExec("UPDATE `chat_message_blocks` SET `codec`=\\?,`data`=\\? WHERE message_id = \\? AND idx = \\?").
		WithArgs(transcript_entity.BlockCodecRaw, blockDataContains{substrings: []string{`"sub_bash"`}}, int64(42), 0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT COALESCE\\(MAX\\(idx\\), -1\\) \\+ 1 FROM `chat_message_blocks` WHERE message_id = \\?").
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"next"}).AddRow(2))
	mock.ExpectExec("INSERT INTO `chat_message_blocks`").
		WithArgs(int64(42), 2, "tool_use", "sub_bash", transcript_entity.BlockCodecRaw, sqlmock.AnyArg()).
		WillReturnError(assert.AnError)
	mock.ExpectRollback()

	err := transcript_repo.NewMessage().AppendSubagentChildren(ctx, 3, "toolu_agent", childBlocksJSON, []string{"sub_bash"})
	assert.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet(), "父块 UPDATE 必须和子块 INSERT 一起回滚,不能只留下前者已提交")
}

func TestMessageRepo_AppendSubagentChildren_NoMatchSilentNil(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectBegin()
	expectSubagentBlockLookup(mock, 3, "toolu_missing", emptyBlockRows())
	mock.ExpectCommit()

	err := transcript_repo.NewMessage().AppendSubagentChildren(ctx, 3, "toolu_missing", `[{"type":"tool_use","data":{}}]`, []string{"x"})
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_FindAssistantBySubagentToolCallID_ReturnsMatch(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	expectSubagentBlockLookup(mock, 3, "toolu_agent", subagentBlockRows(42, "toolu_agent",
		`{"parent_tool_call_id":"toolu_agent","kind":"local_agent","status":"running"}`))
	mock.ExpectQuery("SELECT \\* FROM `chat_messages` WHERE id = \\? ORDER BY `chat_messages`.`id` LIMIT \\?").
		WithArgs(int64(42), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role", "seq"}).
			AddRow(42, 3, "assistant", 4))
	mock.ExpectQuery("SELECT \\* FROM `chat_message_blocks` WHERE message_id IN \\(\\?\\)").
		WithArgs(int64(42)).
		WillReturnRows(emptyBlockRows())

	got, err := transcript_repo.NewMessage().FindAssistantBySubagentToolCallID(ctx, 3, "toolu_agent")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(42), got.ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_FindAssistantBySubagentToolCallID_NoMatchNil(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	expectSubagentBlockLookup(mock, 3, "toolu_missing", emptyBlockRows())

	got, err := transcript_repo.NewMessage().FindAssistantBySubagentToolCallID(ctx, 3, "toolu_missing")
	require.NoError(t, err)
	assert.Nil(t, got, "无命中 subagent_state 应返回 (nil, nil)")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_FindAssistantBySubagentToolCallID_EmptyToolCallID(t *testing.T) {
	ctx, _, _ := testutils.Database(t)

	got, err := transcript_repo.NewMessage().FindAssistantBySubagentToolCallID(ctx, 3, "")
	require.NoError(t, err)
	assert.Nil(t, got, "空 toolCallID 短路返回 (nil, nil),不查库")
}

// 按 task_id 找回承载它的那条消息,与按 task_id 翻转 / 恢复认的是同一张卡(新消息在前的
// 第一张):调用方在改写之前读出它,改写之后才比得出哪些帧变了。
func TestMessageRepo_FindAssistantBySubagentTaskID_ReturnsTheCardTheTaskIDWritesWouldHit(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	rows := sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
		AddRow(int64(43), 1, "subagent_state", "tu-other", transcript_entity.BlockCodecRaw,
			[]byte(`{"parent_tool_call_id":"tu-other","task_id":"OTHER","status":"running"}`)).
		AddRow(int64(42), 5, "subagent_state", "tu-A", transcript_entity.BlockCodecRaw,
			[]byte(`{"parent_tool_call_id":"tu-A","task_id":"T","status":"failed"}`)).
		AddRow(int64(40), 2, "subagent_state", "tu-older", transcript_entity.BlockCodecRaw,
			[]byte(`{"parent_tool_call_id":"tu-older","task_id":"T","status":"completed"}`))
	expectSubagentBlocksByType(mock, 3, rows)
	mock.ExpectQuery("SELECT \\* FROM `chat_messages` WHERE id = \\? ORDER BY `chat_messages`.`id` LIMIT \\?").
		WithArgs(int64(42), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role", "seq"}).
			AddRow(42, 3, "assistant", 4))
	mock.ExpectQuery("SELECT \\* FROM `chat_message_blocks` WHERE message_id IN \\(\\?\\)").
		WithArgs(int64(42)).
		WillReturnRows(emptyBlockRows())

	got, err := transcript_repo.NewMessage().FindAssistantBySubagentTaskID(ctx, 3, "T")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(42), got.ID, "新消息在前的第一张同 task 的卡")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_FindAssistantBySubagentTaskID_NoMatchNil(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	expectSubagentBlocksByType(mock, 3, subagentBlockRows(41, "tu-other",
		`{"parent_tool_call_id":"tu-other","task_id":"OTHER","status":"running"}`))

	got, err := transcript_repo.NewMessage().FindAssistantBySubagentTaskID(ctx, 3, "T")
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_FindAssistantBySubagentTaskID_EmptyTaskID(t *testing.T) {
	ctx, _, _ := testutils.Database(t)

	got, err := transcript_repo.NewMessage().FindAssistantBySubagentTaskID(ctx, 3, "")
	require.NoError(t, err)
	assert.Nil(t, got, "空 task_id 短路,不查库")
}

// 按 task_id 认出一张卡的 tool_call_id(agentred 收到停止而 agent 已不在时,停止请求只带
// task_id):认的是按 task_id 翻转 / 恢复会改写的那同一张卡(新消息在前的第一张)。
func TestMessageRepo_FindSubagentToolCallIDByTaskID(t *testing.T) {
	t.Run("Given cards of several tasks, When looking up a task, Then the newest card of that task answers", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		rows := sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
			AddRow(int64(43), 1, "subagent_state", "tu-other", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"tu-other","task_id":"OTHER","status":"running"}`)).
			AddRow(int64(42), 5, "subagent_state", "tu-A", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"tu-A","task_id":"T","status":"running"}`)).
			AddRow(int64(40), 2, "subagent_state", "tu-older", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"tu-older","task_id":"T","status":"completed"}`))
		expectSubagentBlocksByType(mock, 3, rows)

		got, err := transcript_repo.NewMessage().FindSubagentToolCallIDByTaskID(ctx, 3, "T")

		require.NoError(t, err)
		assert.Equal(t, "tu-A", got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given no card of the task, When looking it up, Then an empty id comes back", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlocksByType(mock, 3, subagentBlockRows(41, "tu-other",
			`{"parent_tool_call_id":"tu-other","task_id":"OTHER","status":"running"}`))

		got, err := transcript_repo.NewMessage().FindSubagentToolCallIDByTaskID(ctx, 3, "T")

		require.NoError(t, err)
		assert.Empty(t, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given an empty task id, When looking it up, Then nothing is queried", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)

		got, err := transcript_repo.NewMessage().FindSubagentToolCallIDByTaskID(ctx, 3, "")

		require.NoError(t, err)
		assert.Empty(t, got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given the query fails, When looking it up, Then the error comes back", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		mock.ExpectQuery("SELECT \\* FROM `chat_message_blocks`").WillReturnError(errors.New("database is locked"))

		_, err := transcript_repo.NewMessage().FindSubagentToolCallIDByTaskID(ctx, 3, "T")

		assert.ErrorContains(t, err, "database is locked")
	})
}

func TestMessageRepo_FindSubagentState(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	expectSubagentBlockLookup(mock, 3, "tu1", subagentBlockRows(42, "tu1",
		`{"parent_tool_call_id":"tu1","task_id":"b0n82mqaj","status":"running"}`))

	taskID, status, found, err := transcript_repo.NewMessage().FindSubagentState(ctx, 3, "tu1")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "b0n82mqaj", taskID)
	assert.Equal(t, "running", status)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_FindSubagentState_NoMatch(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	expectSubagentBlockLookup(mock, 3, "tu-missing", emptyBlockRows())

	_, _, found, err := transcript_repo.NewMessage().FindSubagentState(ctx, 3, "tu-missing")
	require.NoError(t, err)
	assert.False(t, found)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_LatestAssistant(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	// gorm appends `,`chat_messages`.`id`` to ORDER BY when using First(); regex adjusted to match.
	mock.ExpectQuery("SELECT \\* FROM `chat_messages` WHERE session_id = \\? AND role = \\? ORDER BY seq DESC,`chat_messages`.`id` LIMIT \\?").
		WithArgs(int64(7), "assistant", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role", "seq"}).
			AddRow(42, 7, "assistant", 9))
	mock.ExpectQuery("SELECT \\* FROM `chat_message_blocks` WHERE message_id IN \\(\\?\\)").
		WithArgs(int64(42)).
		WillReturnRows(emptyBlockRows())
	got, err := transcript_repo.NewMessage().LatestAssistant(ctx, 7)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(42), got.ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_LatestAssistant_None(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	// gorm appends `,`chat_messages`.`id`` to ORDER BY when using First(); regex adjusted to match.
	mock.ExpectQuery("SELECT \\* FROM `chat_messages` WHERE session_id = \\? AND role = \\? ORDER BY seq DESC,`chat_messages`.`id` LIMIT \\?").
		WithArgs(int64(7), "assistant", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	got, err := transcript_repo.NewMessage().LatestAssistant(ctx, 7)
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// latestBeforeSeqQuery 是 LatestBeforeSeq 的定位语句:按 (session_id, seq) 索引倒着找
// seq < beforeSeq 的第一条该角色消息,只取一行(gorm 的 First 会在 ORDER BY 后补主键)。
const latestBeforeSeqQuery = "SELECT \\* FROM `chat_messages` WHERE session_id = \\? AND role = \\? AND seq < \\? " +
	"ORDER BY seq DESC,`chat_messages`.`id` LIMIT \\?"

// TestMessageRepo_LatestBeforeSeq 钉住重新生成找 user 锚点的读法(要求 13):只取 target
// 之前最后一条 user 消息这一行,并只给这一条补正文 —— 不再读回整条转录再在内存里挑。
func TestMessageRepo_LatestBeforeSeq(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectQuery(latestBeforeSeqQuery).
		WithArgs(int64(7), "user", 5, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role", "seq"}).
			AddRow(40, 7, "user", 3))
	mock.ExpectQuery("SELECT \\* FROM `chat_message_blocks` WHERE message_id IN \\(\\?\\)").
		WithArgs(int64(40)).
		WillReturnRows(sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
			AddRow(40, 0, "text", "", transcript_entity.BlockCodecRaw, []byte(`{"text":"second"}`)))

	got, err := transcript_repo.NewMessage().LatestBeforeSeq(ctx, 7, "user", 5)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(40), got.ID)
	assert.Equal(t, 3, got.Seq)
	assert.Equal(t, `[{"type":"text","data":{"text":"second"}}]`, got.BlocksJSON, "命中的那一条带全部正文")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_LatestBeforeSeq_NoneReturnsNil(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectQuery(latestBeforeSeqQuery).
		WithArgs(int64(7), "user", 1, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := transcript_repo.NewMessage().LatestBeforeSeq(ctx, 7, "user", 1)
	require.NoError(t, err, "没有更早的该角色消息不是错误,由调用方决定怎么报")
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet(), "无命中时不再发块查询")
}

func TestMessageRepo_LatestBeforeSeq_QueryErrorPropagates(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectQuery(latestBeforeSeqQuery).
		WithArgs(int64(7), "user", 5, 1).
		WillReturnError(assert.AnError)

	got, err := transcript_repo.NewMessage().LatestBeforeSeq(ctx, 7, "user", 5)
	require.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// expectMessageInsert 是一条消息元数据行的 INSERT 期望,seq 是这一行应当拿到的号。
func expectMessageInsert(mock sqlmock.Sqlmock, sessionID int64, seq int) *sqlmock.ExpectedExec {
	return mock.ExpectExec("INSERT INTO `chat_messages`").
		WithArgs(
			sessionID, "", "assistant", "",
			0, 0, 0, 0, 0, 0, 0,
			0, 0.0, // first_token_ms, tokens_per_sec
			"", "", "", seq, // fork_anchor, error_text, turn_trigger, seq
			sqlmock.AnyArg(), sqlmock.AnyArg(),
		)
}

// TestMessageRepo_CreateAtNextSeq 钉住「取号与建行同事务」(要求 2 桌面端):SELECT MAX(seq)
// 与每条消息及其块行的 INSERT 共用同一个 BEGIN…COMMIT,多条消息拿到连续的号。取号若在
// 事务外做,另一个写事务可以插进取号与建行之间拿到同一个号 —— (session_id, seq) 不是唯一索引。
func TestMessageRepo_CreateAtNextSeq(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT COALESCE\\(MAX\\(seq\\), 0\\) \\+ 1 FROM `chat_messages` WHERE session_id = \\?").
		WithArgs(int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{"next"}).AddRow(5))
	expectMessageInsert(mock, 3, 5).WillReturnResult(sqlmock.NewResult(42, 1))
	mock.ExpectExec("INSERT INTO `chat_message_blocks`").
		WithArgs(int64(42), 0, "notice", "", transcript_entity.BlockCodecRaw, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectMessageInsert(mock, 3, 6).WillReturnResult(sqlmock.NewResult(43, 1))
	mock.ExpectCommit()

	first := &transcript_entity.Message{
		SessionID: 3, Role: "assistant",
		BlocksJSON: `[{"type":"notice","data":{"level":"info","text":"switched"}}]`,
	}
	second := &transcript_entity.Message{SessionID: 3, Role: "assistant", BlocksJSON: "[]"}
	err := transcript_repo.NewMessage().CreateAtNextSeq(ctx, first, second)
	require.NoError(t, err)
	assert.Equal(t, 5, first.Seq)
	assert.Equal(t, 6, second.Seq, "同一批消息拿到连续的号")
	assert.Equal(t, int64(42), first.ID)
	assert.Equal(t, int64(43), second.ID)
	assert.NotZero(t, first.Createtime)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_CreateAtNextSeq_InsertFailureRollsBack(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT COALESCE\\(MAX\\(seq\\), 0\\) \\+ 1 FROM `chat_messages` WHERE session_id = \\?").
		WithArgs(int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{"next"}).AddRow(5))
	expectMessageInsert(mock, 3, 5).WillReturnResult(sqlmock.NewResult(42, 1))
	expectMessageInsert(mock, 3, 6).WillReturnError(assert.AnError)
	mock.ExpectRollback()

	err := transcript_repo.NewMessage().CreateAtNextSeq(ctx,
		&transcript_entity.Message{SessionID: 3, Role: "assistant", BlocksJSON: "[]"},
		&transcript_entity.Message{SessionID: 3, Role: "assistant", BlocksJSON: "[]"},
	)
	require.ErrorIs(t, err, assert.AnError)
	assert.NoError(t, mock.ExpectationsWereMet(), "任一行写失败,整批连同已写的行一起回滚")
}

func TestMessageRepo_CreateAtNextSeq_Boundaries(t *testing.T) {
	t.Run("Given no messages, When CreateAtNextSeq runs, Then it issues no statement", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		require.NoError(t, transcript_repo.NewMessage().CreateAtNextSeq(ctx))
		assert.NoError(t, mock.ExpectationsWereMet())
	})
	t.Run("Given messages of two sessions, When CreateAtNextSeq runs, Then it rejects them before any statement", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		err := transcript_repo.NewMessage().CreateAtNextSeq(ctx,
			&transcript_entity.Message{SessionID: 3, Role: "assistant", BlocksJSON: "[]"},
			&transcript_entity.Message{SessionID: 4, Role: "assistant", BlocksJSON: "[]"},
		)
		require.Error(t, err, "一个号段只属于一个会话,混进别的会话会拿到错误的 seq")
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

// TestPatchSubagentProgressInBlockData 单测进度快照的就地改写:后台 subagent 在会话
// **空闲态**跑的那段时间,CLI 持续吐 task_progress,但这些进度只能靠定向 patch 落回发起
// 消息(per-turn accumulator 已经收尾)。零值字段不覆盖已有值 —— 缺 usage 的帧不该把
// 已经攒起来的工具数 / token 抹回 0。
func TestPatchSubagentProgressInBlockData(t *testing.T) {
	const base = `{"parent_tool_call_id":"toolu_agent","kind":"local_agent","description":"T7","status":"running","total_tokens":84739,"tool_uses":9,"last_tool_name":"Read","nested_tool_call_ids":["n1"]}`

	t.Run("进度字段被更新", func(t *testing.T) {
		out, ok, err := transcript_repo.PatchSubagentProgressInBlockData([]byte(base), transcript_repo.SubagentProgress{
			TotalTokens: 132480, ToolUses: 21, DurationMs: 754000, LastToolName: "Edit",
		})
		require.NoError(t, err)
		assert.True(t, ok)
		data := blockData(t, out)
		assert.Equal(t, json.Number("132480"), data["total_tokens"])
		assert.Equal(t, json.Number("21"), data["tool_uses"])
		assert.Equal(t, json.Number("754000"), data["duration_ms"])
		assert.Equal(t, "Edit", data["last_tool_name"])
		// 非进度字段原样保留。
		assert.Equal(t, "running", data["status"])
		assert.Equal(t, "local_agent", data["kind"])
		assert.Equal(t, []any{"n1"}, data["nested_tool_call_ids"])
	})

	t.Run("零值字段不覆盖已有值", func(t *testing.T) {
		out, ok, err := transcript_repo.PatchSubagentProgressInBlockData([]byte(base), transcript_repo.SubagentProgress{
			ToolUses: 12, // 只有工具数是新的,其余零值
		})
		require.NoError(t, err)
		assert.True(t, ok)
		data := blockData(t, out)
		assert.Equal(t, json.Number("12"), data["tool_uses"])
		assert.Equal(t, json.Number("84739"), data["total_tokens"], "零值 TotalTokens 不该抹掉已有值")
		assert.Equal(t, "Read", data["last_tool_name"], "零值 LastToolName 不该抹掉已有值")
	})

	t.Run("全零进度不改写", func(t *testing.T) {
		out, ok, err := transcript_repo.PatchSubagentProgressInBlockData([]byte(base), transcript_repo.SubagentProgress{})
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Equal(t, base, string(out))
	})

	t.Run("非法正文返回 error", func(t *testing.T) {
		_, ok, err := transcript_repo.PatchSubagentProgressInBlockData([]byte("{not json"), transcript_repo.SubagentProgress{ToolUses: 3})
		require.Error(t, err)
		assert.False(t, ok)
	})

	// 后台子代理跨轮写回模型(R6/A9):子代理在会话空闲活动轮解出实际模型,靠这条
	// 定向 patch 落回发起消息;其它字段(status/kind/进度数字)必须原样保留。
	t.Run("模型字段被写入且不影响其它字段", func(t *testing.T) {
		out, ok, err := transcript_repo.PatchSubagentProgressInBlockData([]byte(base), transcript_repo.SubagentProgress{
			Model: "claude-haiku-4-5-20251001",
		})
		require.NoError(t, err)
		assert.True(t, ok)
		data := blockData(t, out)
		assert.Equal(t, "claude-haiku-4-5-20251001", data["model"])
		assert.Equal(t, json.Number("84739"), data["total_tokens"])
		assert.Equal(t, json.Number("9"), data["tool_uses"])
		assert.Equal(t, "Read", data["last_tool_name"])
		assert.Equal(t, "running", data["status"])
		assert.Equal(t, "local_agent", data["kind"])
	})

	t.Run("空模型不覆盖已记录模型", func(t *testing.T) {
		const withModel = `{"parent_tool_call_id":"toolu_agent","kind":"local_agent","status":"running","total_tokens":84739,"tool_uses":9,"model":"claude-opus-5"}`
		out, ok, err := transcript_repo.PatchSubagentProgressInBlockData([]byte(withModel), transcript_repo.SubagentProgress{
			ToolUses: 12, // 只有工具数更新,Model 留空(first-wins,已记录的模型不该被空值抹掉)
		})
		require.NoError(t, err)
		assert.True(t, ok)
		data := blockData(t, out)
		assert.Equal(t, json.Number("12"), data["tool_uses"])
		assert.Equal(t, "claude-opus-5", data["model"], "空 Model 不该抹掉已记录模型")
	})
}

// TestMessageRepo_PatchSubagentProgress_UpdatesMatchingBlock 走 repo:定位方式与
// FlipSubagentStatus 一致(块表索引点查),命中即改写那一个块行。
func TestMessageRepo_PatchSubagentProgress_UpdatesMatchingBlock(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	expectSubagentBlockLookup(mock, 3, "tu1", subagentBlockRows(42, "tu1",
		`{"parent_tool_call_id":"tu1","kind":"local_agent","status":"running","tool_uses":9}`))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `chat_message_blocks` SET `codec`=\\?,`data`=\\? WHERE message_id = \\? AND idx = \\?").
		WithArgs(transcript_entity.BlockCodecRaw, blockDataContains{substrings: []string{
			`"tool_uses":21`, `"total_tokens":132480`,
		}}, int64(42), 0).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectVersionBump(mock, 42)
	mock.ExpectCommit()

	err := transcript_repo.NewMessage().PatchSubagentProgress(ctx, 3, "tu1", transcript_repo.SubagentProgress{ToolUses: 21, TotalTokens: 132480})
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestMessageRepo_PatchSubagentProgress_NoMatchSilentNil 无命中静默返回:任务可能已 evict。
func TestMessageRepo_PatchSubagentProgress_NoMatchSilentNil(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	expectSubagentBlockLookup(mock, 3, "tu-missing", emptyBlockRows())

	err := transcript_repo.NewMessage().PatchSubagentProgress(ctx, 3, "tu-missing", transcript_repo.SubagentProgress{ToolUses: 3})
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestMessageRepo_UpdateUsage 钉死 per-call usage 的**单列**写入。
//
// 此前这条路径走 Update(整行 Save):usage 帧每个 API call 来一次,而整行回写会把当时
// 已累积的正文一起写回去 —— 一条消息的正文在长轮次里是 MB 级的,实测单条最大 12.9 MB。
// 于是「存 6 个整数」变成了「重写整条正文」,一个 30 次工具调用的轮次要为此重写几十遍。
// 改成单列 UPDATE 后,这条路径在结构上就碰不到块表。
func TestMessageRepo_UpdateUsage(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := transcript_repo.NewMessage()

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `chat_messages` SET `cache_creation_tokens`=\\?,`cached_tokens`=\\?,`completion_tokens`=\\?,`prompt_tokens`=\\?,`reasoning_tokens`=\\?,`total_input_tokens`=\\?,`updatetime`=\\? WHERE id = \\?").
		WithArgs(4, 3, 2, 1, 5, 6, sqlmock.AnyArg(), int64(42)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.UpdateUsage(ctx, 42, transcript_repo.MessageUsage{
		PromptTokens:        1,
		CompletionTokens:    2,
		CachedTokens:        3,
		CacheCreationTokens: 4,
		ReasoningTokens:     5,
		TotalInputTokens:    6,
	}))
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestMessageRepo_UpdateErrorText 钉死 error_text 的单列写入,理由同 UpdateUsage:
// 存一个字符串不该把整条正文一起重写。
func TestMessageRepo_UpdateErrorText(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := transcript_repo.NewMessage()

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `chat_messages` SET `error_text`=\\?,`updatetime`=\\? WHERE id = \\?").
		WithArgs("boom", sqlmock.AnyArg(), int64(42)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.UpdateErrorText(ctx, 42, "boom"))
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestMessageRepo_ListMeta 钉住读路径的第一步:元数据全量取回,**不碰块表**。
// LoadSession 打开一条 8k 块的会话时,这一步只能是一条查询。
func TestMessageRepo_ListMeta(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectQuery("SELECT \\* FROM `chat_messages` WHERE session_id = \\? ORDER BY seq ASC").
		WithArgs(int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role", "seq"}).
			AddRow(1, 3, "user", 1).
			AddRow(2, 3, "assistant", 2))

	got, err := transcript_repo.NewMessage().ListMeta(ctx, 3)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "", got[0].BlocksJSON, "元数据查询不取正文,BlocksJSON 留空串表示「没补过」")
	assert.Equal(t, "", got[1].BlocksJSON)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestMessageRepo_ListMetaBefore 钉住上翻分页的 SQL 侧 keyset(要求 12):只读
// `seq < beforeSeq` 的末尾 limit 条元数据,SQL 层面就把窗口收窄到 (session_id, seq)
// 索引能命中的一段 —— 不再是 ListMeta 读回整条会话再在内存里切片。
func TestMessageRepo_ListMetaBefore(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectQuery("SELECT \\* FROM `chat_messages` WHERE session_id = \\? AND seq < \\? ORDER BY seq DESC LIMIT \\?").
		WithArgs(int64(3), 6, 4).
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role", "seq"}).
			AddRow(5, 3, "assistant", 5).
			AddRow(4, 3, "user", 4).
			AddRow(3, 3, "assistant", 3).
			AddRow(2, 3, "user", 2))

	got, err := transcript_repo.NewMessage().ListMetaBefore(ctx, 3, 6, 4)
	require.NoError(t, err)
	require.Len(t, got, 4)
	assert.Equal(t, []int{5, 4, 3, 2}, []int{got[0].Seq, got[1].Seq, got[2].Seq, got[3].Seq},
		"按 seq 降序返回,调用方据此判断 HasMore 并反转成正序")
	assert.Equal(t, "", got[0].BlocksJSON, "元数据查询不取正文")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestMessageRepo_FillBlocks 钉住读路径的第二步:只给点名的那几条消息补正文,
// 一次 IN 查询。窗口外的消息不进 IN 列表,也拿不到正文。
func TestMessageRepo_FillBlocks(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectQuery("SELECT \\* FROM `chat_message_blocks` WHERE message_id IN \\(\\?\\)").
		WithArgs(int64(2)).
		WillReturnRows(sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
			AddRow(2, 1, "text", "", transcript_entity.BlockCodecRaw, []byte(`{"text":"b"}`)).
			AddRow(2, 0, "text", "", transcript_entity.BlockCodecRaw, []byte(`{"text":"a"}`)))

	window := []*transcript_entity.Message{{ID: 2, SessionID: 3, Role: "assistant", Seq: 2}}
	require.NoError(t, transcript_repo.NewMessage().FillBlocks(ctx, window))
	assert.Equal(t,
		`[{"type":"text","data":{"text":"a"}},{"type":"text","data":{"text":"b"}}]`,
		window[0].BlocksJSON, "块按 idx 升序重组")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestMessageRepo_FillBlocksAttachesDecodedBlocks 钉住读路径不再「解压 → 拼 JSON → 再整份
// 解析」:填过正文的消息,GetBlocks 交出的块与照字面解析正文相同,但省掉了整份正文的
// 再解析 —— 分配次数严格少于只带正文串的同一条消息。
func TestMessageRepo_FillBlocksAttachesDecodedBlocks(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	rows := sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"})
	for i := range 8 {
		rows.AddRow(2, i, "text", "", transcript_entity.BlockCodecRaw, []byte(`{"text":"block `+strings.Repeat("x", i)+`"}`))
	}
	mock.ExpectQuery("SELECT \\* FROM `chat_message_blocks` WHERE message_id IN \\(\\?\\)").
		WithArgs(int64(2)).
		WillReturnRows(rows)

	filled := &transcript_entity.Message{ID: 2, SessionID: 3, Role: "assistant", Seq: 2}
	require.NoError(t, transcript_repo.NewMessage().FillBlocks(ctx, []*transcript_entity.Message{filled}))
	assert.NoError(t, mock.ExpectationsWereMet())

	bare := &transcript_entity.Message{BlocksJSON: strings.Clone(filled.BlocksJSON)}
	want, err := bare.GetBlocks()
	require.NoError(t, err)
	got, err := filled.GetBlocks()
	require.NoError(t, err)
	assert.Equal(t, want, got)

	parseAllocs := testing.AllocsPerRun(20, func() { _, _ = bare.GetBlocks() })
	filledAllocs := testing.AllocsPerRun(20, func() { _, _ = filled.GetBlocks() })
	assert.Less(t, filledAllocs, parseAllocs, "填过正文的消息不该再整份解析正文")
}

// TestMessageRepo_FillBlocksByType 钉住派生视图的取数口径:按类型点查,
// 过滤在 SQL 里而不是把整条转录读回来再筛。
func TestMessageRepo_FillBlocksByType(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectQuery("SELECT \\* FROM `chat_message_blocks` WHERE message_id IN \\(\\?,\\?\\) AND `type` IN \\(\\?,\\?\\)").
		WithArgs(int64(1), int64(2), "tool_use", "subagent_state").
		WillReturnRows(sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
			AddRow(2, 3, "tool_use", "tu1", transcript_entity.BlockCodecRaw, []byte(`{"id":"tu1"}`)))

	msgs := []*transcript_entity.Message{
		{ID: 1, SessionID: 3, Role: "user", Seq: 1},
		{ID: 2, SessionID: 3, Role: "assistant", Seq: 2},
	}
	require.NoError(t, transcript_repo.NewMessage().FillBlocksByType(ctx, msgs, []string{"tool_use", "subagent_state"}))
	assert.Equal(t, "[]", msgs[0].BlocksJSON, "没有命中类型的消息拿到空正文而不是空串")
	assert.Equal(t, `[{"type":"tool_use","data":{"id":"tu1"}}]`, msgs[1].BlocksJSON)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestMessageRepo_FillBlocksByType_NoTypes 空类型集合不发查询 —— 让「一个类型都不要」
// 退化成整条转录全取回来,正是本轮要消灭的那个形态。
func TestMessageRepo_FillBlocksByType_NoTypes(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	msgs := []*transcript_entity.Message{{ID: 1, SessionID: 3, Role: "user", Seq: 1}}
	require.NoError(t, transcript_repo.NewMessage().FillBlocksByType(ctx, msgs, nil))
	assert.Equal(t, "[]", msgs[0].BlocksJSON)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// expectSubagentBlocksByType 是「按 task_id 找」用的定位期望:task_id 不是列、它在
// 块正文的 JSON 里,只能按 (type, message_id) 索引把本会话的 subagent_state 块取出来
// 逐条解。会话里这种块数量有限(一次派遣一条),不是全表扫。
// expectSubagentBlocksByType 是 findSubagentStateBlocks 的定位期望:先按会话收窄到一个
// message id 子查询(走 idx_chat_messages_session_seq),再用 (type, message_id) 索引点查
// 本会话的 subagent_state 块 —— 不再 JOIN chat_messages 后扫全库同类型块。
func expectSubagentBlocksByType(mock sqlmock.Sqlmock, sessionID int64, rows *sqlmock.Rows) {
	mock.ExpectQuery("SELECT \\* FROM `chat_message_blocks` WHERE `type` = \\? AND message_id IN "+
		"\\(SELECT `id` FROM `chat_messages` WHERE session_id = \\?\\) ORDER BY message_id DESC").
		WithArgs("subagent_state", sessionID).
		WillReturnRows(rows)
}

// CLI 恢复一个被中断的子代理时沿用同一个 task_id、换一个 tool_use_id。恢复若发生在
// **后一轮**,原来那张派遣卡早已落库、过不了当轮 accumulator —— 这个方法就是那条路:
// 按 task_id 把它找回来,推回运行态,并把被覆盖的终态收进 resumes 留证。
func TestMessageRepo_ResumeSubagentByTaskID_ReopensTheEarlierCard(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	rows := sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
		AddRow(int64(41), 2, "subagent_state", "tu-other", transcript_entity.BlockCodecRaw,
			[]byte(`{"parent_tool_call_id":"tu-other","task_id":"OTHER","status":"completed"}`)).
		AddRow(int64(42), 5, "subagent_state", "tu-A", transcript_entity.BlockCodecRaw,
			[]byte(`{"parent_tool_call_id":"tu-A","task_id":"T","status":"failed","summary":"API error","tool_uses":61}`))
	expectSubagentBlocksByType(mock, 3, rows)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `chat_message_blocks` SET `codec`=\\?,`data`=\\? WHERE message_id = \\? AND idx = \\?").
		WithArgs(transcript_entity.BlockCodecRaw, blockDataContains{substrings: []string{
			`"status":"running"`,
			`"resumes":[{"status":"failed","summary":"API error"}]`,
			`"tool_uses":61`,
		}}, int64(42), 5).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectVersionBump(mock, 42)
	mock.ExpectCommit()

	got, err := transcript_repo.NewMessage().ResumeSubagentByTaskID(ctx, 3, "T", "running")
	assert.NoError(t, err)
	assert.Equal(t, "tu-A", got, "交回原卡的 tool_call_id,调用方据此把恢复段的新 tool call 路由到它")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_ResumeSubagentByTaskID_NoMatchSilentEmpty(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	expectSubagentBlocksByType(mock, 3, emptyBlockRows())

	got, err := transcript_repo.NewMessage().ResumeSubagentByTaskID(ctx, 3, "MISSING", "running")
	assert.NoError(t, err)
	assert.Equal(t, "", got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_ResumeSubagentByTaskID_EmptyArgsShortCircuit(t *testing.T) {
	ctx, _, _ := testutils.Database(t)
	got, err := transcript_repo.NewMessage().ResumeSubagentByTaskID(ctx, 3, "", "running")
	require.NoError(t, err)
	require.Equal(t, "", got, "task_id 为空不查库 —— 空 task_id 匹配不出唯一的卡")
}

// TestFlipSubagentInBlockData_AgrctlCard 钉住 CLI 跨消息翻转落在 agrctl 绑定的卡上时的
// 写入分工(spec「agrctl send 子代理卡」Design 11 与「写入冲突」):后台卡的状态归 CLI,
// 但 resume 前奏补发的 stopped 不能把已收尾的卡翻回已取消;前台卡上 CLI 什么都不写;
// 状态变化同步到单运行快照(重载时卡片读的是它)。
func TestFlipSubagentInBlockData_AgrctlCard(t *testing.T) {
	const background = `{"parent_tool_call_id":"sh-bg","kind":"local_bash","origin":"agrctl","child_session_id":9,` +
		`"status":"%s","final_text":"子任务结论","mode":"single","runs":[{"id":"agrctl:9","agent":"reviewer","status":"%s"}]}`

	t.Run("后台卡运行中 → CLI 的完成通知翻状态并同步单运行快照,最终文本不动", func(t *testing.T) {
		in := []byte(strings.ReplaceAll(background, "%s", "running"))
		out, flipped, err := transcript_repo.FlipSubagentInBlockData(in, "completed", "Background command completed (exit code 0)")
		require.NoError(t, err)
		assert.True(t, flipped)
		got := blockData(t, out)
		assert.Equal(t, "completed", got["status"])
		assert.Equal(t, "Background command completed (exit code 0)", got["summary"])
		assert.Equal(t, "子任务结论", got["final_text"])
		assert.Equal(t, "completed", got["runs"].([]any)[0].(map[string]any)["status"])
	})

	t.Run("后台卡已完成 → resume 前奏的 stopped(canceled)整帧不收", func(t *testing.T) {
		in := []byte(strings.ReplaceAll(background, "%s", "completed"))
		out, flipped, err := transcript_repo.FlipSubagentInBlockData(in, "canceled", "stopped")
		require.NoError(t, err)
		assert.False(t, flipped)
		assert.Equal(t, in, out)
	})

	t.Run("前台卡 → CLI 的翻转一律不收", func(t *testing.T) {
		in := []byte(`{"parent_tool_call_id":"sh-1","kind":"agrctl_send","origin":"agrctl","status":"running"}`)
		out, flipped, err := transcript_repo.FlipSubagentInBlockData(in, "failed", "exit code 143")
		require.NoError(t, err)
		assert.False(t, flipped)
		assert.Equal(t, in, out)
	})
}

// TestMessageRepo_PatchSubagentState_RewritesTheCardUnderMutate 钉住父轮结束后宿主改写原消息
// 里那块 overlay 的入口:按定位键点查到那一个块行,把解出的块交给 mutate 改,改过才写回
// 那一行(与 FlipSubagentStatus 同一把会话锁,读-改-写不丢对方的写入)。
func TestMessageRepo_PatchSubagentState_RewritesTheCardUnderMutate(t *testing.T) {
	const card = `{"parent_tool_call_id":"sh-1","kind":"agrctl_send","origin":"agrctl","status":"running","task_id":"keep"}`

	t.Run("命中 → mutate 看到落库的块,改过的整块写回", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "sh-1", subagentBlockRows(42, "sh-1", card))
		mock.ExpectBegin()
		mock.ExpectExec("UPDATE `chat_message_blocks` SET `codec`=\\?,`data`=\\? WHERE message_id = \\? AND idx = \\?").
			WithArgs(transcript_entity.BlockCodecRaw, blockDataContains{substrings: []string{
				`"status":"completed"`, `"final_text":"LGTM"`, `"task_id":"keep"`, `"origin":"agrctl"`,
			}}, int64(42), 0).
			WillReturnResult(sqlmock.NewResult(0, 1))
		expectVersionBump(mock, 42)
		mock.ExpectCommit()

		var seen blocks.SubagentStateBlock
		found, err := transcript_repo.NewMessage().PatchSubagentState(ctx, 3, "sh-1", func(sb *blocks.SubagentStateBlock) bool {
			seen = *sb
			sb.Status, sb.FinalText = "completed", "LGTM"
			return true
		})
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, "running", seen.Status)
		assert.Equal(t, agentruntime.SubagentOriginAgrctl, seen.Origin)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("mutate 说没改 → 不写库", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "sh-1", subagentBlockRows(42, "sh-1", card))
		found, err := transcript_repo.NewMessage().PatchSubagentState(ctx, 3, "sh-1", func(*blocks.SubagentStateBlock) bool { return false })
		require.NoError(t, err)
		assert.True(t, found)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("定位不到 → found=false,不调 mutate、不写库", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "sh-x", emptyBlockRows())
		called := false
		found, err := transcript_repo.NewMessage().PatchSubagentState(ctx, 3, "sh-x", func(*blocks.SubagentStateBlock) bool {
			called = true
			return true
		})
		require.NoError(t, err)
		assert.False(t, found)
		assert.False(t, called)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

// TestMessageRepo_PatchSubagentStateFor 钉住按这次改写的状态挑卡的读-改-写:同一会话里几张卡
// 共用一个 tool_call_id 时,与 FlipSubagentStatus 同一规则(handlers.RouteSharedCard),挑选与改写
// 在同一把会话锁里,所以挑中的那张不会在两者之间被别人改掉。
func TestMessageRepo_PatchSubagentStateFor(t *testing.T) {
	const (
		newerCompleted = `{"parent_tool_call_id":"dup","task_id":"A","kind":"local_agent","status":"completed"}`
		olderUnknown   = `{"parent_tool_call_id":"dup","task_id":"B","kind":"local_bash","status":"unknown","future_field":1}`
		olderCompleted = `{"parent_tool_call_id":"dup","task_id":"B","kind":"local_agent","status":"completed"}`
	)

	t.Run("Given a newer completed card and an older unknown one, When an explicit completion is patched, Then the unknown card is rewritten and its message version bumps", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "dup", subagentBlockRows(42, "dup", newerCompleted))
		expectSharedCardLookup(mock, 3, "dup", sharedCardRows(sharedCard{42, newerCompleted}, sharedCard{40, olderUnknown}))
		expectBlockRewrite(mock, transcript_entity.BlockCodecRaw, blockDataContains{substrings: []string{
			`"task_id":"B"`, `"status":"completed"`,
		}}, 40)

		var seen string
		found, err := transcript_repo.NewMessage().PatchSubagentStateFor(ctx, 3, "dup", "completed", func(sb *blocks.SubagentStateBlock) bool {
			seen = sb.TaskID
			sb.Status = "completed"
			return true
		})
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, "B", seen)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given every card sharing the id has a result, When a settle-shaped status is patched, Then found=true, mutate is not called and nothing is written", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "dup", subagentBlockRows(42, "dup", newerCompleted))
		expectSharedCardLookup(mock, 3, "dup", sharedCardRows(sharedCard{42, newerCompleted}, sharedCard{40, olderCompleted}))

		called := false
		found, err := transcript_repo.NewMessage().PatchSubagentStateFor(ctx, 3, "dup", "canceled", func(*blocks.SubagentStateBlock) bool {
			called = true
			return true
		})
		require.NoError(t, err)
		assert.True(t, found)
		assert.False(t, called)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given no card with the id, Then found=false and mutate is not called", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "dup", emptyBlockRows())
		called := false
		found, err := transcript_repo.NewMessage().PatchSubagentStateFor(ctx, 3, "dup", "completed", func(*blocks.SubagentStateBlock) bool {
			called = true
			return true
		})
		require.NoError(t, err)
		assert.False(t, found)
		assert.False(t, called)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func openCardRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"session_id", "tool_call_id", "codec", "data", "exec_device_id", "exec_device_fingerprint"})
}

// TestMessageRepo_ListOpenAgrctlCards_QueriesLocalSessionsByJSONPredicate 钉住启动清理的取材:
// 本机父会话里的任何 agrctl 卡,外加远端父会话里的异步卡(远端 --wait 卡归 agentred)。
// 每行还要交回卡片 kind 与子会话,重启后按子会话的真实状态收尾。
func TestMessageRepo_ListOpenAgrctlCards_QueriesLocalSessionsByJSONPredicate(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	// 本机判据与 ResetActiveSessions 同源(exec_device_id<=0 OR 指纹为空);远端只放行
	// kind=agrctl_async 的行。JSON 判据在 SQL 里收窄,不读消息正文。
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks` JOIN `chat_messages` .* JOIN `chat_sessions` .*"+
		"`chat_sessions`.`exec_device_id` <= \\? OR `chat_sessions`.`exec_device_fingerprint` = \\?.*"+
		"json_extract\\(CAST\\(`chat_message_blocks`.`data` AS TEXT\\), '\\$.kind'\\) = \\?.*"+
		"json_extract\\(CAST\\(`chat_message_blocks`.`data` AS TEXT\\), '\\$.origin'\\) = \\?.*'\\$.status'\\) IN \\(\\?,\\?\\)").
		WithArgs("subagent_state", 1, int64(0), "", transcript_entity.BlockCodecRaw, agentruntime.SubagentKindAgrctlAsync,
			transcript_entity.BlockCodecRaw, "agrctl", "running", "waiting").
		WillReturnRows(openCardRows().
			AddRow(7, "tu1", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"tu1","kind":"local_bash","status":"running","origin":"agrctl","child_session_id":21}`), 0, "").
			AddRow(8, "tu2", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"tu2","kind":"agrctl_async","status":"waiting","origin":"agrctl","child_session_id":22,"tool_uses":4}`), 3, "sha256:box").
			AddRow(9, "tu3", transcript_entity.BlockCodecRaw,
				[]byte(`{"parent_tool_call_id":"tu3","kind":"agrctl_send","status":"running","origin":"agrctl","child_session_id":23}`), 3, "sha256:box"))

	got, err := transcript_repo.NewMessage().ListOpenAgrctlCards(ctx)
	require.NoError(t, err)
	assert.Equal(t, []transcript_repo.OpenAgrctlCard{
		{SessionID: 7, ToolCallID: "tu1", Kind: "local_bash", ChildSessionID: 21},
		{SessionID: 8, ToolCallID: "tu2", Kind: agentruntime.SubagentKindAgrctlAsync, ChildSessionID: 22, Remote: true, ToolUses: 4},
	}, got, "远端父会话只收异步卡,远端 --wait 卡不归桌面端清理;卡上已记的步数一并交回,重启后接着记")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMessageRepo_ListOpenAgrctlCards_ChecksCompressedBlocksInGo(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	big := `{"parent_tool_call_id":"tu-open","status":"waiting","origin":"agrctl","pad":"` + strings.Repeat("x", 8192) + `"}`
	done := `{"parent_tool_call_id":"tu-done","status":"completed","origin":"agrctl","pad":"` + strings.Repeat("y", 8192) + `"}`
	native := `{"parent_tool_call_id":"tu-native","status":"running","pad":"` + strings.Repeat("z", 8192) + `"}`
	rows := openCardRows()
	for i, raw := range []struct{ id, data string }{{"tu-open", big}, {"tu-done", done}, {"tu-native", native}} {
		codec, enc := transcript_entity.EncodeBlockData([]byte(raw.data))
		require.NotEqual(t, transcript_entity.BlockCodecRaw, codec)
		rows.AddRow(int64(10+i), raw.id, codec, enc, 0, "")
	}
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks`").WillReturnRows(rows)

	got, err := transcript_repo.NewMessage().ListOpenAgrctlCards(ctx)
	require.NoError(t, err)
	assert.Equal(t, []transcript_repo.OpenAgrctlCard{{SessionID: 10, ToolCallID: "tu-open"}}, got,
		"压缩块 SQL 判不了,Go 里解码后只留 agrctl + 未收尾")
}

func TestMessageRepo_ListOpenAgrctlCards_NoCards(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks`").WillReturnRows(openCardRows())

	got, err := transcript_repo.NewMessage().ListOpenAgrctlCards(ctx)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestMessageRepo_ListOpenAgrctlCards_SkipsABlockThatCannotBeDecoded(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	// 一块解不开的(损坏的压缩正文)不能让整次启动清理落空:其余的孤儿卡照样交出去。
	open := `{"parent_tool_call_id":"tu-open","status":"running","origin":"agrctl","pad":"` + strings.Repeat("x", 8192) + `"}`
	codec, enc := transcript_entity.EncodeBlockData([]byte(open))
	require.NotEqual(t, transcript_entity.BlockCodecRaw, codec)
	mock.ExpectQuery("SELECT .* FROM `chat_message_blocks`").WillReturnRows(openCardRows().
		AddRow(int64(9), "tu-broken", codec, []byte("not a compressed block"), 0, "").
		AddRow(int64(10), "tu-open", codec, enc, 0, ""))

	got, err := transcript_repo.NewMessage().ListOpenAgrctlCards(ctx)
	require.NoError(t, err)
	assert.Equal(t, []transcript_repo.OpenAgrctlCard{{SessionID: 10, ToolCallID: "tu-open"}}, got)
}

// expectSharedCardLookup 是「最新那张卡已有结果」之后的第二次定位:列出本会话里共用这个
// tool_call_id 的全部卡,新卡在前(消息 id、块序号倒序)。
func expectSharedCardLookup(mock sqlmock.Sqlmock, sessionID int64, toolCallID string, rows *sqlmock.Rows) {
	const query = "SELECT .* FROM `chat_message_blocks` JOIN `chat_messages`.*`chat_message_blocks`.`tool_call_id` <> '' ORDER BY `chat_message_blocks`.`message_id` DESC,`chat_message_blocks`.`idx` DESC$"
	mock.ExpectQuery(query).
		WithArgs(sessionID, "subagent_state", toolCallID).
		WillReturnRows(rows)
}

// sharedCard 是共用 dup 这个 tool_call_id 的一张卡:它所在的消息与正文。
type sharedCard struct {
	messageID int64
	data      string
}

// sharedCardRows 是共用 dup 这个 tool_call_id 的几张卡(新卡在前)。
func sharedCardRows(cards ...sharedCard) *sqlmock.Rows {
	rows := emptyBlockRows()
	for _, c := range cards {
		rows.AddRow(c.messageID, 0, "subagent_state", "dup", transcript_entity.BlockCodecRaw, []byte(c.data))
	}
	return rows
}

// 同一会话里几张卡共用一个 tool_call_id 时(常见的是新的那张已完成、旧的那张仍在运行),按
// tool_call_id 的读写落到能合法接住这次改动的那张(规格 2026-12-01「之后又收到消息」与硬约束
// 「已有结果的任务不被改写」;计划 changes 30):优先最新的还没有结果的卡;收尾一类的结果不改写
// 已有结果的卡;明确的结果(已完成、失败)仍可替换「已停止」「结果未知」。只有一张卡时照旧。
func TestMessageRepo_SharedToolCallID_RoutesToTheCardThatCanTakeTheUpdate(t *testing.T) {
	const (
		newerCompleted = `{"parent_tool_call_id":"dup","task_id":"A","kind":"local_agent","status":"completed","summary":"A done"}`
		olderRunning   = `{"parent_tool_call_id":"dup","task_id":"B","kind":"local_agent","status":"running"}`
		olderUnknown   = `{"parent_tool_call_id":"dup","task_id":"B","kind":"local_bash","status":"unknown"}`
		olderCompleted = `{"parent_tool_call_id":"dup","task_id":"B","kind":"local_agent","status":"completed"}`
	)

	t.Run("Given a newer completed card and an older running one, When a completion is flipped, Then the older card takes it and the completed one is not rewritten", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "dup", subagentBlockRows(42, "dup", newerCompleted))
		expectSharedCardLookup(mock, 3, "dup", sharedCardRows(sharedCard{42, newerCompleted}, sharedCard{40, olderRunning}))
		expectBlockRewrite(mock, transcript_entity.BlockCodecRaw, blockDataContains{substrings: []string{
			`"task_id":"B"`, `"status":"completed"`, `"summary":"B done"`,
		}}, 40)

		got, err := transcript_repo.NewMessage().FlipSubagentStatus(ctx, 3, "dup", "", "completed", "B done")
		require.NoError(t, err)
		assert.Equal(t, "dup", got)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given every card sharing the id has a result, When a settle-shaped status is flipped, Then nothing is written and no task_id fallback runs", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "dup", subagentBlockRows(42, "dup", newerCompleted))
		expectSharedCardLookup(mock, 3, "dup", sharedCardRows(sharedCard{42, newerCompleted}, sharedCard{40, olderCompleted}))

		got, err := transcript_repo.NewMessage().FlipSubagentStatus(ctx, 3, "dup", "A", "canceled", "")
		require.NoError(t, err)
		assert.Equal(t, "dup", got, "located; nothing could take it")
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given a newer completed card and an older unknown one, When an explicit completion is flipped, Then it replaces the unknown card", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "dup", subagentBlockRows(42, "dup", newerCompleted))
		expectSharedCardLookup(mock, 3, "dup", sharedCardRows(sharedCard{42, newerCompleted}, sharedCard{40, olderUnknown}))
		expectBlockRewrite(mock, transcript_entity.BlockCodecRaw, blockDataContains{substrings: []string{
			`"task_id":"B"`, `"status":"completed"`,
		}}, 40)

		_, err := transcript_repo.NewMessage().FlipSubagentStatus(ctx, 3, "dup", "", "completed", "")
		require.NoError(t, err)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given a newer completed card and an older running one, When the card state is read (stop), Then the running card's task and status come back", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "dup", subagentBlockRows(42, "dup", newerCompleted))
		expectSharedCardLookup(mock, 3, "dup", sharedCardRows(sharedCard{42, newerCompleted}, sharedCard{40, olderRunning}))

		taskID, status, found, err := transcript_repo.NewMessage().FindSubagentState(ctx, 3, "dup")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, "B", taskID)
		assert.Equal(t, "running", status)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given a newer completed card and an older running one, When settled (stop with the agent gone), Then the running card is settled", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "dup", subagentBlockRows(42, "dup", newerCompleted))
		expectSharedCardLookup(mock, 3, "dup", sharedCardRows(sharedCard{42, newerCompleted}, sharedCard{40, olderRunning}))
		expectBlockRewrite(mock, transcript_entity.BlockCodecRaw, blockDataContains{substrings: []string{
			`"task_id":"B"`, `"status":"canceled"`,
		}}, 40)

		got, err := transcript_repo.NewMessage().SettleSubagentState(ctx, 3, "dup")
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "canceled", got.Status)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given a newer completed card and an older unknown one, When the host of an explicit completion is read, Then it is the unknown card's message", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "dup", subagentBlockRows(42, "dup", newerCompleted))
		expectSharedCardLookup(mock, 3, "dup", sharedCardRows(sharedCard{42, newerCompleted}, sharedCard{40, olderUnknown}))
		mock.ExpectQuery("SELECT \\* FROM `chat_messages` WHERE id = \\? ORDER BY `chat_messages`.`id` LIMIT \\?").
			WithArgs(int64(40), 1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role", "seq"}).AddRow(40, 3, "assistant", 2))
		mock.ExpectQuery("SELECT \\* FROM `chat_message_blocks` WHERE message_id IN \\(\\?\\)").
			WithArgs(int64(40)).
			WillReturnRows(emptyBlockRows())

		got, err := transcript_repo.NewMessage().FindAssistantForSubagentUpdate(ctx, 3, "dup", "completed")
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, int64(40), got.ID)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given only one card with the id and it has a result, When read, Then it is that card as before", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		expectSubagentBlockLookup(mock, 3, "dup", subagentBlockRows(42, "dup", newerCompleted))
		expectSharedCardLookup(mock, 3, "dup", sharedCardRows(sharedCard{42, newerCompleted}))

		taskID, status, found, err := transcript_repo.NewMessage().FindSubagentState(ctx, 3, "dup")
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, "A", taskID)
		assert.Equal(t, "completed", status)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestMessageRepo_FirstByRole(t *testing.T) {
	t.Run("Given a session with messages, When FirstByRole is called, Then it returns the lowest-seq message of that role with its blocks", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		mock.ExpectQuery("SELECT \\* FROM `chat_messages` WHERE session_id = \\? AND role = \\? ORDER BY seq ASC,`chat_messages`.`id` LIMIT \\?").
			WithArgs(int64(7), "user", 1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role", "seq"}).
				AddRow(101, 7, "user", 1))
		mock.ExpectQuery("SELECT \\* FROM `chat_message_blocks` WHERE message_id IN \\(\\?\\)").
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"message_id", "idx", "type", "tool_call_id", "codec", "data"}).
				AddRow(101, 0, "text", "", transcript_entity.BlockCodecRaw, []byte(`{"text":"hello","origin":{"kind":"plugin","name":"Bot"}}`)))

		msg, err := transcript_repo.NewMessage().FirstByRole(ctx, 7, "user")
		require.NoError(t, err)
		require.NotNil(t, msg)
		assert.Equal(t, int64(101), msg.ID)
		assert.Equal(t, 1, msg.Seq)
		assert.Contains(t, msg.BlocksJSON, `"origin":{"kind":"plugin","name":"Bot"}`)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given no matching message, When FirstByRole is called, Then it returns (nil, nil)", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		mock.ExpectQuery("SELECT \\* FROM `chat_messages` WHERE session_id = \\? AND role = \\? ORDER BY seq ASC,`chat_messages`.`id` LIMIT \\?").
			WithArgs(int64(8), "user", 1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role", "seq"}))

		msg, err := transcript_repo.NewMessage().FirstByRole(ctx, 8, "user")
		require.NoError(t, err)
		assert.Nil(t, msg)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Given a DB error, When FirstByRole is called, Then it propagates the error", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		dbErr := errors.New("boom")
		mock.ExpectQuery("SELECT \\* FROM `chat_messages` WHERE session_id = \\? AND role = \\? ORDER BY seq ASC,`chat_messages`.`id` LIMIT \\?").
			WithArgs(int64(9), "user", 1).
			WillReturnError(dbErr)

		msg, err := transcript_repo.NewMessage().FirstByRole(ctx, 9, "user")
		assert.ErrorIs(t, err, dbErr)
		assert.Nil(t, msg)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}
