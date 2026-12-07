// Package transcripttest 是各 runtime 的「转写导入基线」共用脚手架：把 Scan → Open → Turns
// 的全部可观察输出打成一段稳定的文本，由每个 runtime 自己的 golden 常量去比对。
//
// 三个 runtime（piagent / claudecode / codex）的基线测试原本各抄了一份逐字相同的脚手架，
// 共 ~240 行；脚手架描述的是「基线怎么采」，与被哪个 runtime 解析无关，只该有一份。
// golden 常量仍留在各自的测试文件里——那才是每个 runtime 的契约。
package transcripttest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcriptimport"
)

// ScaffoldBaseline 把 Scan → Open → Turns 的全部可观察输出（候选列表、元信息、每个
// turn 的文本/模型/时间/用量/图片/事件）按固定顺序打成一段文本，供 golden 比对。
func ScaffoldBaseline(t *testing.T, src transcriptimport.Source) string {
	t.Helper()
	ctx := context.Background()
	cands, err := src.Scan(ctx, transcriptimport.Filter{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	var b strings.Builder
	for i, c := range cands {
		fmt.Fprintf(&b, "candidate[%d] backend=%s sid=%s title=%q cwd=%q started=%s ended=%s turns=%d origin=%q locator=%q\n",
			i, c.Backend, c.ProviderSessionID, c.Title, c.Cwd, baselineTime(c.StartedAt), baselineTime(c.EndedAt), c.Turns, c.Origin, c.Locator)
	}
	for _, c := range cands {
		tr, err := src.Open(ctx, c.Locator)
		if err != nil {
			t.Fatalf("Open(%q): %v", c.Locator, err)
		}
		m := tr.Meta()
		fmt.Fprintf(&b, "meta[%s] backend=%s sid=%s title=%q cwd=%q model=%s turns=%d toolCalls=%d compactions=%d started=%s ended=%s origin=%q\n",
			c.Locator, m.Backend, m.ProviderSessionID, m.Title, m.Cwd, m.Model, m.Turns, m.ToolCalls, m.Compactions,
			baselineTime(m.StartedAt), baselineTime(m.EndedAt), m.Origin)
		for i, g := range m.Gaps {
			fmt.Fprintf(&b, "  gap[%d] kind=%s count=%d detail=%q\n", i, g.Kind, g.Count, g.Detail)
		}
		err = tr.Turns(ctx, func(turn transcriptimport.Turn) error {
			fmt.Fprintf(&b, "  turn[%d] userText=%q model=%s started=%s ended=%s fork=%q err=%q usage=%s\n",
				turn.Index, turn.UserText, turn.Model, baselineTime(turn.StartedAt), baselineTime(turn.EndedAt),
				turn.ForkAnchor, turn.ErrorText, baselineJSON(turn.Usage))
			for i, img := range turn.UserImages {
				fmt.Fprintf(&b, "    image[%d] mediaType=%s inline=%q url=%q\n", i, img.MediaType, img.Source.Inline, img.Source.URL)
			}
			for i, ev := range turn.Events {
				fmt.Fprintf(&b, "    event[%d] %s\n", i, baselineEvent(ev))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Turns(%q): %v", c.Locator, err)
		}
		if err := tr.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}
	return b.String()
}

func baselineTime(ts time.Time) string {
	if ts.IsZero() {
		return "-"
	}
	return ts.UTC().Format(time.RFC3339Nano)
}

func baselineJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return "<marshal error: " + err.Error() + ">"
	}
	return string(raw)
}

func baselineEvent(ev agentruntime.Event) string {
	out := fmt.Sprintf("%T", ev)
	if tc, ok := ev.(agentruntime.ToolCall); ok {
		out += fmt.Sprintf(" canonical=%T", tc.Canonical)
	}
	return out + " " + baselineJSON(ev)
}
