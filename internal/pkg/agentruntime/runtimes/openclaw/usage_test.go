package openclaw

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/usagetest"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

const usageTestSession = 120

// usageRecord 是 sessions.describe 会话行里与用量有关的字段(OpenClaw 63778185 的行结构)。
func usageRecord(endedAt int64, input, output int, model string, extra map[string]any) map[string]any {
	row := map[string]any{"endedAt": endedAt, "inputTokens": input, "outputTokens": output, "modelProvider": "huu", "model": model}
	for key, value := range extra {
		row[key] = value
	}
	return row
}

type usageScript struct {
	// parent 依次应答父会话的 describe,最后一份一直重复;nil 表示这一次调用失败。
	// 第一份是开轮前的基线。
	parent   []map[string]any
	children map[string]map[string]any
	// history 依次应答某个会话的 chat.history,最后一份一直重复;非 nil 时网关才广播这个
	// 方法。某个会话没有列出按空历史应答,某一份为 nil 表示这一次调用失败。
	history map[string][]map[string]any
	// runtime 非 nil 时几轮共用它(跨轮状态只活在进程里)。
	runtime *Runtime
	// requests 记下收到的 chat.history 参数。
	requests *[]map[string]any
	// frames 在 chat.send 之后推给本轮;为空时只推一帧 lifecycle end。
	frames func(g *yieldGateway, runID, sessionKey string)
}

// runUsageTurns 对同一个脚本跑 n 轮(网关每轮回同一个 runId,等于原样重放),交回全部事件。
func runUsageTurns(t *testing.T, script usageScript, n int) []agentruntime.Event {
	t.Helper()
	previous := sessionUsagePollInterval
	sessionUsagePollInterval = time.Millisecond
	t.Cleanup(func() { sessionUsagePollInterval = previous })

	parentKey := runtimeAdoptedSessionKey(usageTestSession)
	all := make([]agentruntime.Event, 0, n)
	for range n {
		gatewayURL := runtimeGateway(t, func(conn *websocket.Conn, connection int) {
			methods := []string{"sessions.describe"}
			if script.history != nil {
				methods = append(methods, "chat.history")
			}
			runtimeHandshakeWithMethods(t, conn, connection, methods...)
			reads := 0
			historyReads := map[string]int{}
			startupServe(conn, func(req runtimeRequestFrame) map[string]any {
				ok := func(payload any) map[string]any {
					return map[string]any{"type": "res", "id": req.ID, "ok": true, "payload": payload}
				}
				switch req.Method {
				case "exec.approval.list":
					return ok([]any{})
				case "sessions.messages.subscribe":
					return ok(map[string]any{"subscribed": true, "key": parentKey})
				case "chat.send":
					g := &yieldGateway{t: t, conn: conn, seq: 1}
					if script.frames != nil {
						script.frames(g, "run-1", parentKey)
					} else {
						g.agent("run-1", parentKey, 1, "lifecycle", map[string]any{"phase": "end"})
					}
					return ok(map[string]any{"runId": "run-1", "status": "started"})
				case "chat.history":
					var params map[string]any
					require.NoError(t, json.Unmarshal(req.Params, &params))
					if script.requests != nil {
						*script.requests = append(*script.requests, params)
					}
					key, _ := params["sessionKey"].(string)
					pages := script.history[key]
					if len(pages) == 0 {
						return ok(map[string]any{"messages": []any{}})
					}
					page := pages[min(historyReads[key], len(pages)-1)]
					historyReads[key]++
					if page == nil {
						return map[string]any{"type": "res", "id": req.ID, "ok": false, "error": map[string]any{"code": "UNAVAILABLE", "message": "no"}}
					}
					return ok(page)
				case "sessions.describe":
					var params struct {
						Key string `json:"key"`
					}
					require.NoError(t, json.Unmarshal(req.Params, &params))
					if params.Key != parentKey {
						return ok(map[string]any{"session": script.children[params.Key]})
					}
					record := script.parent[min(reads, len(script.parent)-1)]
					reads++
					if record == nil {
						return map[string]any{"type": "res", "id": req.ID, "ok": false, "error": map[string]any{"code": "UNAVAILABLE", "message": "no"}}
					}
					return ok(map[string]any{"session": record})
				default:
					return ok(map[string]any{})
				}
			})
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		rt := script.runtime
		if rt == nil {
			rt = New(nil)
		}
		rt.SetConfigResolver(runtimeResolver(t, gatewayURL))
		events, _, err := rt.Run(ctx, agentruntime.RunRequest{
			Backend: runtimeBackend(), EngineProfileID: runtimeEngineProfileID, SessionID: usageTestSession,
			ConversationID: runtimeConversationID(usageTestSession), UserText: "usage",
		})
		require.NoError(t, err)
		all = append(all, collectRuntimeEvents(t, events)...)
		cancel()
	}
	return all
}

func usageEntries(events []agentruntime.Event) []usage.Entry {
	var out []usage.Entry
	for _, ev := range events {
		if r, ok := ev.(agentruntime.UsageReported); ok {
			out = append(out, r.Entries...)
		}
	}
	return out
}

func TestUsageContract(t *testing.T) {
	const child, grandchild = "agent:main:subagent:c1", "agent:main:subagent:g1"
	previous := usageRecord(1000, 11, 1, "big", nil)
	usagetest.Run(t, New(nil),
		usagetest.Case{
			Name: "会话历史里的每条助手消息记一笔,子会话读它自己的历史",
			Report: func(t *testing.T, n int) []agentruntime.Event {
				return runUsageTurns(t, historyScript(), n)
			},
			Want: []usagetest.Call{
				{Model: "huu/big", Tokens: usage.Tokens{Input: 10, Output: 5, CacheRead: 900, CacheWrite5m: 40}},
				{Model: "huu/other", Tokens: usage.Tokens{Input: 20, Output: 6, CacheRead: 950}},
				{Model: "huu/small", Subagent: true, Tokens: usage.Tokens{Input: 7, Output: 3, CacheRead: 70}},
			},
		},
		usagetest.Case{
			Name: "让出后每个 run 各记一次,缓存读写照记",
			Report: func(t *testing.T, n int) []agentruntime.Event {
				return runUsageTurns(t, usageScript{
					parent: []map[string]any{
						previous,
						usageRecord(2000, 100, 10, "big", map[string]any{"cacheRead": 900, "cacheWrite": 40}),
						usageRecord(3000, 200, 20, "other", nil),
					},
					frames: func(g *yieldGateway, runID, sessionKey string) {
						g.agent(runID, sessionKey, 1, "lifecycle", yieldedEnd())
						follow := followUpRunID(sessionKey, "c1")
						g.agent(follow, sessionKey, 1, "assistant", map[string]any{"delta": "done"})
						g.agent(follow, sessionKey, 2, "lifecycle", map[string]any{"phase": "end"})
					},
				}, n)
			},
			Want: []usagetest.Call{
				{Model: "huu/big", Tokens: usage.Tokens{Input: 100, Output: 10, CacheRead: 900, CacheWrite5m: 40}},
				{Model: "huu/other", Tokens: usage.Tokens{Input: 200, Output: 20}},
			},
		},
		usagetest.Case{
			Name: "子会话与孙会话按各自的记录与模型记为子代理",
			Report: func(t *testing.T, n int) []agentruntime.Event {
				return runUsageTurns(t, usageScript{
					parent: []map[string]any{
						previous,
						usageRecord(5000, 100, 10, "big", map[string]any{"childSessions": []string{child}}),
					},
					children: map[string]map[string]any{
						// 在父 run 结束之后才跑完的子会话。
						child: usageRecord(6000, 70, 7, "small", map[string]any{
							"spawnedBy": "agent:main:parent", "childSessions": []string{grandchild},
						}),
						grandchild: usageRecord(4000, 5, 2, "tiny", map[string]any{"spawnedBy": child, "childSessions": []string{child}}),
					},
				}, n)
			},
			Want: []usagetest.Call{
				{Model: "huu/big", Tokens: usage.Tokens{Input: 100, Output: 10}},
				{Model: "huu/small", Subagent: true, Tokens: usage.Tokens{Input: 70, Output: 7}},
				{Model: "huu/tiny", Subagent: true, Tokens: usage.Tokens{Input: 5, Output: 2}},
			},
		},
	)
}

// 上一轮之前就结束的、还在跑的、不是派生出来的会话都不算本轮的子代理。
func TestUsage_GivenChildrenThatAreNotThisSpend_ThenTheyAreNotBooked(t *testing.T) {
	children := map[string]map[string]any{
		"agent:main:subagent:old":     usageRecord(900, 70, 7, "small", map[string]any{"spawnedBy": "p"}),
		"agent:main:subagent:running": usageRecord(0, 70, 7, "small", map[string]any{"spawnedBy": "p", "status": "running"}),
		"agent:main:dashboard:fork":   usageRecord(9000, 70, 7, "small", nil),
	}
	events := runUsageTurns(t, usageScript{
		parent: []map[string]any{
			usageRecord(1000, 1, 1, "big", nil),
			usageRecord(2000, 100, 10, "big", map[string]any{"childSessions": []string{
				"agent:main:subagent:old", "agent:main:subagent:running", "agent:main:dashboard:fork",
			}}),
		},
		children: children,
	}, 1)
	require.Len(t, usageEntries(events), 1)
	assert.False(t, usageEntries(events)[0].Subagent)
}

func TestUsage_GivenTheRecordIsWrittenAfterTheRunEnds_ThenTheNewNumbersAreBooked(t *testing.T) {
	events := runUsageTurns(t, usageScript{parent: []map[string]any{
		usageRecord(1000, 11, 1, "big", nil),
		// 终态时间已经刷新,用量还是上一轮的。
		usageRecord(2000, 11, 1, "big", nil),
		usageRecord(2000, 300, 30, "big", nil),
	}}, 1)
	require.Len(t, usageEntries(events), 1)
	assert.Equal(t, usage.Tokens{Input: 300, Output: 30}, usageEntries(events)[0].Tokens)
}

// 停止或出错的 run 没写用量时,记录里还是上一轮的数字,不能再记一次;写了的照记。
func TestUsage_GivenAStoppedOrFailedRun_ThenOnlyWhatItWroteIsBooked(t *testing.T) {
	for _, state := range []string{"aborted", "error"} {
		t.Run(state, func(t *testing.T) {
			frames := func(g *yieldGateway, runID, sessionKey string) {
				g.chat(runID, sessionKey, 1, map[string]any{"state": state, "errorMessage": "boom"})
			}
			unwritten := runUsageTurns(t, usageScript{frames: frames, parent: []map[string]any{
				usageRecord(1000, 11, 1, "big", nil), usageRecord(2000, 11, 1, "big", nil),
			}}, 1)
			assert.Empty(t, usageEntries(unwritten))

			written := runUsageTurns(t, usageScript{frames: frames, parent: []map[string]any{
				usageRecord(1000, 11, 1, "big", nil), usageRecord(2000, 40, 4, "big", nil),
			}}, 1)
			require.Len(t, usageEntries(written), 1)
			assert.Equal(t, usage.Tokens{Input: 40, Output: 4}, usageEntries(written)[0].Tokens)
		})
	}
}

// 开轮前读不到记录就认不出哪些数字是这一轮的。
func TestUsage_GivenNoBaseline_ThenNothingIsBooked(t *testing.T) {
	events := runUsageTurns(t, usageScript{parent: []map[string]any{nil, usageRecord(2000, 40, 4, "big", nil)}}, 1)
	assert.Empty(t, usageEntries(events))
}

// historyReply 是 chat.history 里一条助手消息(63778185:用量已归一成 input / output /
// cacheRead / cacheWrite,写入时间与记录 id 在 __openclaw 里)。counts 为空表示不带 usage。
func historyReply(id string, at int64, model string, counts ...int) map[string]any {
	message := map[string]any{
		"role": "assistant", "provider": "huu", "model": model, "timestamp": at,
		"__openclaw": map[string]any{"id": id, "seq": at, "recordTimestampMs": at},
	}
	if len(counts) == 4 {
		message["usage"] = map[string]any{"input": counts[0], "output": counts[1], "cacheRead": counts[2], "cacheWrite": counts[3]}
	}
	return message
}

func historyPage(messages ...map[string]any) map[string]any {
	return map[string]any{"sessionId": "s", "messages": messages}
}

const historyChild = "agent:main:subagent:h1"

// historyScript 是一台照 63778185 的网关:会话行不带缓存读写,历史里的消息带。
func historyScript() usageScript {
	parentKey := runtimeAdoptedSessionKey(usageTestSession)
	before := historyReply("m0", 100, "big", 1, 1, 1, 1)
	return usageScript{
		parent: []map[string]any{
			usageRecord(1000, 1, 1, "big", nil),
			usageRecord(2000, 30, 11, "other", map[string]any{"childSessions": []string{historyChild}}),
		},
		children: map[string]map[string]any{historyChild: usageRecord(1900, 7, 3, "small", map[string]any{"spawnedBy": parentKey})},
		history: map[string][]map[string]any{
			parentKey: {
				historyPage(before),
				historyPage(before,
					map[string]any{"role": "user", "timestamp": 1100, "__openclaw": map[string]any{"id": "u1", "recordTimestampMs": 1100}},
					historyReply("m1", 1200, "big", 10, 5, 900, 40),
					historyReply("m2", 1300, "other", 20, 6, 950, 0),
				),
			},
			historyChild: {historyPage(
				historyReply("c0", 50, "small", 9, 9, 9, 9),
				historyReply("c1", 1500, "small", 7, 3, 70, 0),
			)},
		},
	}
}

// 旧网关的历史消息不带用量:照旧按会话行记,一轮只走一条路。
func TestUsage_GivenHistoryWithoutUsage_ThenTheSessionRowIsBooked(t *testing.T) {
	parentKey := runtimeAdoptedSessionKey(usageTestSession)
	script := historyScript()
	script.history = map[string][]map[string]any{
		parentKey:    {historyPage(), historyPage(historyReply("m1", 1200, "big"))},
		historyChild: {historyPage(historyReply("c1", 1500, "small"))},
	}
	got := usageEntries(runUsageTurns(t, script, 1))
	require.Len(t, got, 2)
	assert.ElementsMatch(t, []usage.Tokens{{Input: 30, Output: 11}, {Input: 7, Output: 3}},
		[]usage.Tokens{got[0].Tokens, got[1].Tokens})
}

func TestUsage_GivenTheHistoryReadFails_ThenTheSessionRowIsBooked(t *testing.T) {
	parentKey := runtimeAdoptedSessionKey(usageTestSession)
	for name, pages := range map[string][]map[string]any{
		"开轮前就读不到": {nil},
		"收轮时读不到":  {historyPage(), nil},
	} {
		t.Run(name, func(t *testing.T) {
			got := usageEntries(runUsageTurns(t, usageScript{
				parent:  []map[string]any{usageRecord(1000, 1, 1, "big", nil), usageRecord(2000, 30, 11, "big", nil)},
				history: map[string][]map[string]any{parentKey: pages},
			}, 1))
			require.Len(t, got, 1)
			assert.Equal(t, usage.Tokens{Input: 30, Output: 11}, got[0].Tokens)
		})
	}
}

// 长会话不整份下载:从新往旧翻页,翻到开轮前见过的消息就停。
func TestUsage_GivenALongHistory_ThenPagingStopsAtWhatWasAlreadyThere(t *testing.T) {
	parentKey := runtimeAdoptedSessionKey(usageTestSession)
	old := historyReply("m0", 100, "big", 1, 1, 0, 0)
	page := func(next int, messages ...map[string]any) map[string]any {
		out := historyPage(messages...)
		out["hasMore"], out["nextOffset"] = true, next
		return out
	}
	var requests []map[string]any
	got := usageEntries(runUsageTurns(t, usageScript{
		requests: &requests,
		parent:   []map[string]any{usageRecord(1000, 1, 1, "big", nil), usageRecord(2000, 30, 11, "big", nil)},
		history: map[string][]map[string]any{parentKey: {
			page(1, old),
			page(1, historyReply("m2", 1300, "big", 2, 2, 0, 0)),
			page(2, old, historyReply("m1", 1200, "big", 3, 3, 0, 0)),
		}},
	}, 1))
	require.Len(t, got, 2)
	require.Len(t, requests, 3, "开轮前一次,收轮两页")
	assert.NotContains(t, requests[1], "offset")
	assert.EqualValues(t, 1, requests[2]["offset"])
	for _, params := range requests {
		assert.Equal(t, parentKey, params["sessionKey"])
		assert.EqualValues(t, 1, params["maxChars"], "只要用量,不要正文")
		assert.LessOrEqual(t, params["limit"], float64(1000))
		for key := range params {
			// chat.history 的参数是封闭结构,多一个字段整次调用就被拒。
			assert.Contains(t, []string{"sessionKey", "limit", "offset", "maxChars"}, key)
		}
	}
}

// 子会话在父会话最后一次读取之后才写完的消息,下一轮读得到;Agentre 第一次运行这条会话之前
// 就有的永远不算。
func TestUsage_GivenAChildThatFinishesLate_ThenTheNextTurnPicksItUp(t *testing.T) {
	parentKey := runtimeAdoptedSessionKey(usageTestSession)
	row := usageRecord(2000, 30, 11, "big", map[string]any{"childSessions": []string{historyChild}})
	final := historyPage(historyReply("m1", 1200, "big", 10, 5, 900, 40))
	runtime := New(nil)
	script := usageScript{
		runtime:  runtime,
		parent:   []map[string]any{usageRecord(1000, 1, 1, "big", nil), row},
		children: map[string]map[string]any{historyChild: usageRecord(0, 0, 0, "small", map[string]any{"spawnedBy": parentKey})},
		history: map[string][]map[string]any{
			parentKey: {historyPage(historyReply("m0", 500, "big", 1, 1, 1, 1)), final},
		},
	}
	require.Len(t, usageEntries(runUsageTurns(t, script, 1)), 1)

	script.parent = []map[string]any{row, usageRecord(9000, 31, 12, "big", map[string]any{"childSessions": []string{historyChild}})}
	script.history = map[string][]map[string]any{
		parentKey: {final, historyPage(historyReply("m1", 1200, "big", 10, 5, 900, 40), historyReply("m2", 8000, "big", 11, 6, 0, 0))},
		historyChild: {historyPage(
			historyReply("c0", 100, "small", 9, 9, 9, 9),
			// 早于本轮开轮,上一轮读的时候还没有。
			historyReply("c1", 1100, "small", 7, 3, 70, 0),
		)},
	}
	var subagent []usage.Entry
	for _, entry := range usageEntries(runUsageTurns(t, script, 1)) {
		if entry.Subagent {
			subagent = append(subagent, entry)
		}
	}
	require.Len(t, subagent, 1)
	assert.Equal(t, usage.Tokens{Input: 7, Output: 3, CacheRead: 70}, subagent[0].Tokens)
}

// 按消息记过账的子会话,之后某一轮开轮前读历史失败,也不能再按会话行记一遍。
func TestUsage_GivenAChildAlreadyBookedFromHistory_ThenALaterFailedBaselineDoesNotBookItsRow(t *testing.T) {
	parentKey := runtimeAdoptedSessionKey(usageTestSession)
	script := historyScript()
	script.runtime = New(nil)
	require.Len(t, usageEntries(runUsageTurns(t, script, 1)), 3)

	script.parent = []map[string]any{
		usageRecord(1000, 1, 1, "big", nil),
		usageRecord(3000, 31, 12, "big", map[string]any{"childSessions": []string{historyChild}}),
	}
	script.history[parentKey] = []map[string]any{nil}
	for _, entry := range usageEntries(runUsageTurns(t, script, 1)) {
		if entry.Subagent {
			assert.Equal(t, "openclaw:msg:"+historyChild+":c1", entry.DedupeID)
		}
	}
}

// 收轮时事件缓冲可能正满着(消费方还在写库),花掉的不能因此丢掉:用户点了停止,在收轮预算之内
// 等;没停的一轮和其它事件一样一直等,预算用完也不丢。
func TestUsage_GivenTheEventBufferIsFull_ThenTheSpendIsStillReported(t *testing.T) {
	done, cancel := context.WithCancel(context.Background())
	cancel()
	for name, ctxs := range map[string]struct{ turn, budget context.Context }{
		"用户已停止":      {turn: done, budget: context.Background()},
		"没停,收轮预算用完了": {turn: context.Background(), budget: done},
	} {
		t.Run(name, func(t *testing.T) {
			a := &activeTurn{ctx: ctxs.turn, out: make(chan agentruntime.Event, 1)}
			a.out <- agentruntime.TextDelta{Text: "still queued"}
			spent := []usage.Entry{{DedupeID: "openclaw:run:run-1", Tokens: usage.Tokens{Input: 3, Output: 4}}}
			go func() {
				defer close(a.out)
				a.report(ctxs.budget, spent)
			}()
			time.Sleep(20 * time.Millisecond) // 让它先撞上满着的缓冲
			events := make([]agentruntime.Event, 0, 2)
			for ev := range a.out {
				events = append(events, ev)
			}
			assert.Equal(t, spent, usageEntries(events))
		})
	}
}
