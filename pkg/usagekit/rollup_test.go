package usagekit_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/usagekit"
)

func TestGivenRecordsAroundMidnightWhenRolledUpThenDayZoneDimensionsAndSubagentSplitThem(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*3600)
	at := func(day, hour int) int64 { return time.Date(2026, 12, day, hour, 0, 0, 0, time.UTC).UnixMilli() }
	one := usagekit.Tokens{Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5}
	two := usagekit.Tokens{Input: 2, Output: 4, CacheRead: 6, CacheWrite5m: 8, CacheWrite1h: 10}
	base := usagekit.Record{AgentSyncID: "a", BackendType: "codex", ProviderKey: "p", ModelKey: "m", ProjectSyncID: "j", Tokens: one}
	with := func(ms int64, edit func(*usagekit.Record)) usagekit.Record {
		r := base
		r.At = ms
		if edit != nil {
			edit(&r)
		}
		return r
	}
	records := []usagekit.Record{
		with(at(2, 1), nil),
		with(at(1, 17), nil), // UTC+8 是 12-02
		with(at(1, 15), nil), // UTC+8 仍是 12-01
		with(at(2, 2), func(r *usagekit.Record) { r.Subagent = true }),
		with(at(2, 2), func(r *usagekit.Record) { r.AgentSyncID = "b" }),
		with(at(2, 2), func(r *usagekit.Record) { r.BackendType = "acp" }),
		with(at(2, 2), func(r *usagekit.Record) { r.ProviderKey = "" }),
		with(at(2, 2), func(r *usagekit.Record) { r.ModelKey = "n" }),
		with(at(2, 2), func(r *usagekit.Record) { r.ProjectSyncID = "" }),
		with(0, nil),
	}
	got := usagekit.Rollup(records, zone)

	bucket := func(day, agent, backend, provider, model, project string, sub bool, tk usagekit.Tokens) usagekit.Bucket {
		return usagekit.Bucket{Day: day, AgentSyncID: agent, BackendType: backend, ProviderKey: provider,
			ModelKey: model, ProjectSyncID: project, Subagent: sub, Tokens: tk}
	}
	want := []usagekit.Bucket{
		bucket("2026-12-01", "a", "codex", "p", "m", "j", false, one),
		bucket("2026-12-02", "a", "acp", "p", "m", "j", false, one),
		bucket("2026-12-02", "a", "codex", "", "m", "j", false, one),
		bucket("2026-12-02", "a", "codex", "p", "m", "", false, one),
		bucket("2026-12-02", "a", "codex", "p", "m", "j", false, two),
		bucket("2026-12-02", "a", "codex", "p", "m", "j", true, one),
		bucket("2026-12-02", "a", "codex", "p", "n", "j", false, one),
		bucket("2026-12-02", "b", "codex", "p", "m", "j", false, one),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buckets =\n%+v\nwant\n%+v", got, want)
	}

	var total int64
	for _, b := range got {
		total += b.Tokens.Total()
	}
	if total != 9*15 {
		t.Errorf("total = %d, want %d", total, 9*15)
	}
}

func TestGivenNoZoneWhenRolledUpThenUTCDaysAreUsed(t *testing.T) {
	at := time.Date(2026, 12, 1, 23, 0, 0, 0, time.UTC).UnixMilli()
	got := usagekit.Rollup([]usagekit.Record{{At: at}}, nil)
	if len(got) != 1 || got[0].Day != "2026-12-01" {
		t.Errorf("buckets = %+v", got)
	}
}
