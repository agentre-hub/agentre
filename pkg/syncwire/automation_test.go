package syncwire_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Given 一条完整的运行记录 When 编成上报 JSON Then 每个字段按契约的 snake_case 键出现,
// 解回来的与发出的相同:这条记录要在桌面端与网页端渲染。
func TestAutomationRunReport_GivenAFinishedRun_WhenEncoded_ThenItRoundTripsWithContractKeys(t *testing.T) {
	report := syncwire.AutomationRunReport{
		RunUID: "01RUN", Revision: 3, AutomationSyncID: "01AUTO", Status: "completed", Trigger: "webhook",
		FiredAt: 1700000000000, StartedAt: 1700000000100, FinishedAt: 1700000000900, DurationMs: 800,
		ItemCount: 2, Items: []syncwire.AutomationRunReportItem{{Title: "PR #1", DedupeKey: "k1"}, {Title: "PR #2"}},
		Prompt: "审查 PR #1", Reason: "", ConversationID: "conv-1", SessionTitle: "每日审查 · 12-10",
		SessionDeviceFingerprint: "sha256:box", SessionDeviceName: "build-box",
	}

	raw, err := json.Marshal(report)
	require.NoError(t, err)
	encoded := string(raw)
	for _, key := range []string{
		`"run_uid"`, `"revision"`, `"automation_sync_id"`, `"status"`, `"trigger"`, `"fired_at"`,
		`"started_at"`, `"finished_at"`, `"duration_ms"`, `"item_count"`, `"items"`, `"prompt"`,
		`"reason"`, `"conversation_id"`, `"session_title"`, `"session_device_fingerprint"`,
		`"session_device_name"`, `"dedupe_key"`,
	} {
		assert.Contains(t, encoded, key)
	}

	var decoded syncwire.AutomationRunReport
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, report, decoded)
}

// Given 收件箱的一条事件(请求头与 JSON 请求体) When 往返 Then body 保持 JSON 结构、
// 请求头原样保留:执行设备要把它原样交给数据源脚本的 stdin。
func TestAutomationInboxClaim_GivenEvents_WhenEncoded_ThenBodyAndHeadersRoundTrip(t *testing.T) {
	claim := syncwire.AutomationInboxClaim{
		Events: []syncwire.AutomationTriggerEvent{{
			EventID: "e1", AutomationSyncID: "01AUTO", Source: syncwire.AutomationEventSourceWebhook,
			ReceivedAt: 1700000000000,
			Headers:    map[string]string{"X-GitHub-Event": "issues"},
			Body:       json.RawMessage(`{"action":"opened","issue":{"number":7}}`),
		}},
		More: true,
	}
	raw, err := json.Marshal(claim)
	require.NoError(t, err)

	var decoded syncwire.AutomationInboxClaim
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Len(t, decoded.Events, 1)
	assert.Equal(t, "e1", decoded.Events[0].EventID)
	assert.Equal(t, "issues", decoded.Events[0].Headers["X-GitHub-Event"])
	assert.JSONEq(t, `{"action":"opened","issue":{"number":7}}`, string(decoded.Events[0].Body))
	assert.True(t, decoded.More)
}

// 上报请求 / 结果 / 运行记录读取都按 snake_case 键往返:server 侧实现照这几个键写。
func TestAutomationRunMessages_WhenEncoded_ThenUseContractKeys(t *testing.T) {
	req := syncwire.AutomationRunsRequest{Runs: []syncwire.AutomationRunReport{{RunUID: "01RUN", Revision: 2}}}
	raw, err := json.Marshal(req)
	require.NoError(t, err)
	assert.JSONEq(t, `{"runs":[{"run_uid":"01RUN","revision":2,"automation_sync_id":"","status":"","trigger":"","fired_at":0,"started_at":0,"finished_at":0,"duration_ms":0,"item_count":0,"items":null,"prompt":"","reason":"","conversation_id":"","session_title":"","session_device_fingerprint":"","session_device_name":""}]}`, string(raw))

	var result syncwire.AutomationRunsResult
	require.NoError(t, json.Unmarshal([]byte(`{"accepted":["01RUN"],"gone":["01OLD"]}`), &result))
	assert.Equal(t, []string{"01RUN"}, result.Accepted)
	assert.Equal(t, []string{"01OLD"}, result.Gone)

	var last syncwire.AutomationLastRunsList
	require.NoError(t, json.Unmarshal([]byte(`{"runs":[{"automation_sync_id":"01AUTO","status":"waiting","fired_at":1700}]}`), &last))
	assert.Equal(t, []syncwire.AutomationLastRun{{AutomationSyncID: "01AUTO", Status: "waiting", FiredAt: 1700}}, last.Runs)

	var run syncwire.AutomationRunResult
	require.NoError(t, json.Unmarshal([]byte(`{"event_id":"e9","device":{"fingerprint":"sha256:box","name":"build-box","online":false}}`), &run))
	assert.Equal(t, "e9", run.EventID)
	assert.Equal(t, "sha256:box", string(run.Device.Fingerprint))
	assert.Equal(t, "build-box", run.Device.Name)
	assert.False(t, run.Device.Online)

	var hook syncwire.AutomationWebhook
	require.NoError(t, json.Unmarshal([]byte(`{"url":"https://app.example/v1/automations/hook/tok","has_secret":true}`), &hook))
	assert.True(t, hook.HasSecret)
	assert.Contains(t, hook.URL, "/v1/automations/hook/")
}

// 两端共享的上限被钉死:server 照这些数字拒绝超限请求,桌面端照这些数字裁剪与分批。
func TestAutomationLimits_AreSharedWithTheServer(t *testing.T) {
	assert.Equal(t, 256*1024, syncwire.AutomationEventBodyLimit)
	assert.Equal(t, 256*1024, syncwire.AutomationReportTextLimit)
	assert.Equal(t, 20, syncwire.AutomationReportMaxRuns)
	assert.Equal(t, 2*1024*1024, syncwire.AutomationReportRequestLimit)
	assert.Equal(t, 50, syncwire.AutomationInboxClaimLimit)
	assert.Equal(t, int64(24*60*60*1000), syncwire.AutomationEventRetentionMs)
	assert.Equal(t, int64(10*60*1000), syncwire.AutomationClaimLeaseMs)
	assert.Equal(t, 200, syncwire.AutomationRunsKeptPerAutomation)
}

// Given 一段超过上限的提示词 When 裁剪 Then 结果不超上限、是合法 UTF-8、末尾有可见标记,
// 且没有把标记前面的正常内容丢掉。
func TestTruncateAutomationReportText_GivenLongText_ThenRuneBoundaryAndVisibleMarker(t *testing.T) {
	head := strings.Repeat("审查", 1000) // 每字 3 字节
	text := head + strings.Repeat("a", syncwire.AutomationReportTextLimit)
	out := syncwire.TruncateAutomationReportText(text)

	assert.LessOrEqual(t, len(out), syncwire.AutomationReportTextLimit)
	assert.True(t, utf8.ValidString(out), "按 rune 边界裁剪后仍是合法 UTF-8")
	assert.True(t, strings.HasSuffix(out, syncwire.AutomationTruncatedMarker), "裁剪要留下可见标记")
	assert.True(t, strings.HasPrefix(out, head), "标记之前的内容原样保留")
}

// Given 未超限的文本 When 裁剪 Then 原样返回(不无故加标记)。
func TestTruncateAutomationReportText_GivenShortText_ThenUnchanged(t *testing.T) {
	assert.Equal(t, "审查 PR #1", syncwire.TruncateAutomationReportText("审查 PR #1"))
}

// 运行记录上报**不能**携带执行环境:守卫按字段名与类型钉住「没有环境变量值、脚本正文、
// 事件请求体 / 请求头、签名或密钥」。加字段时若名字或类型像这几种,这里就红。
func TestAutomationRunReport_GivenTheContractType_ThenItCarriesNoExecutionEnvironment(t *testing.T) {
	banned := []string{"env", "script", "payload", "secret", "token", "credential", "header", "body", "state", "webhook", "cookie", "password", "signature"}

	assertNoBannedField := func(typ reflect.Type) {
		t.Helper()
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			name := strings.ToLower(field.Name + " " + field.Tag.Get("json"))
			for _, word := range banned {
				assert.NotContains(t, name, word, "运行记录上报类型不能有承载执行环境的字段")
			}
			switch field.Type.Kind() {
			case reflect.Map, reflect.Interface:
				t.Fatalf("字段 %s 是自由键值表 / 任意值,可以夹带执行环境", field.Name)
			}
			assert.NotEqual(t, reflect.TypeOf(json.RawMessage{}), field.Type, "字段 %s 是任意 JSON,可以夹带执行环境", field.Name)
		}
	}

	report := reflect.TypeOf(syncwire.AutomationRunReport{})
	assertNoBannedField(report)
	itemsField, ok := report.FieldByName("Items")
	require.True(t, ok)
	item := itemsField.Type.Elem()
	assertNoBannedField(item)

	// 只允许契约里那几个字段,避免以后悄悄加一个「备注」把环境值带上去。
	var fields []string
	for i := 0; i < report.NumField(); i++ {
		fields = append(fields, report.Field(i).Name)
	}
	assert.ElementsMatch(t, []string{
		"RunUID", "Revision", "AutomationSyncID", "Status", "Trigger", "FiredAt", "StartedAt",
		"FinishedAt", "DurationMs", "ItemCount", "Items", "Prompt", "Reason", "ConversationID",
		"SessionTitle", "SessionDeviceFingerprint", "SessionDeviceName",
	}, fields)

	var itemFields []string
	for i := 0; i < item.NumField(); i++ {
		itemFields = append(itemFields, item.Field(i).Name)
	}
	assert.ElementsMatch(t, []string{"Title", "DedupeKey"}, itemFields)
}
