package handlers

import (
	"context"
	"testing"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

func TestModelFallbackHandler(t *testing.T) {
	Convey("Given the CLI switched models mid-turn", t, func() {
		ev := agentruntime.ModelFallback{From: "claude-opus-5-6", To: "claude-opus-4-8", Reason: "cyber"}
		acc := turn.New()
		em := &fakeEmit{}

		So(ModelFallbackHandler{}.Apply(context.Background(), ev, acc, em, nil), ShouldBeNil)

		Convey("Then a warning notice is stored at that point and shown live with the same payload", func() {
			final := acc.Finalize()
			So(final, ShouldHaveLength, 1)
			notice, ok := final[0].(*cagoblocks.NoticeBlock)
			So(ok, ShouldBeTrue)
			So(*notice, ShouldResemble, cagoblocks.NoticeBlock{Level: "warning", Text: ev.NoticeText()})
			So(em.events, ShouldHaveLength, 1)
			So(em.events[0].payload, ShouldResemble, map[string]any{"kind": "notice", "level": "warning", "text": ev.NoticeText()})
		})
	})
}
