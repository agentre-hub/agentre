package memory_svc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/service/memory_svc"
	"github.com/agentre-hub/agentre/internal/service/memory_svc/mock_memory_svc"
)

// 测试里的判档与 chat_svc.MemoryTier 同一规则：有 CapMemory 为完整，内置只读摘要，其余不带。
func stubTier(caps capability.Capabilities, runtimeType string) string {
	switch {
	case caps.Has(capability.CapMemory):
		return memory_svc.TierFull
	case runtimeType == "builtin":
		return memory_svc.TierSummaries
	default:
		return memory_svc.TierNone
	}
}

func memCaps() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{capability.CapMemory: true}}
}

func TestEngineAdvisor_Restriction(t *testing.T) {
	convey.Convey("agent 头部的记忆限制", t, func() {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		src := mock_memory_svc.NewMockEngineSource(ctrl)
		ctx := context.Background()
		advisor := memory_svc.NewEngineAdvisor(src, stubTier)
		given := func(e *memory_svc.EffectiveEngine) {
			src.EXPECT().EffectiveEngine(ctx, int64(5)).Return(e, nil)
		}

		convey.Convey("完整支持：没有限制", func() {
			given(&memory_svc.EffectiveEngine{
				ID: 1, Name: "Claude", RuntimeType: "claudecode", Caps: memCaps(),
			})
			got, err := advisor.Restriction(ctx, 5)
			convey.So(err, convey.ShouldBeNil)
			convey.So(got, convey.ShouldBeNil)
		})

		convey.Convey("没有生效的引擎配置：没有限制", func() {
			given(nil)
			got, err := advisor.Restriction(ctx, 5)
			convey.So(err, convey.ShouldBeNil)
			convey.So(got, convey.ShouldBeNil)
		})

		convey.Convey("内置：只能读摘要", func() {
			given(&memory_svc.EffectiveEngine{ID: 3, Name: "内置", RuntimeType: "builtin"})
			got, err := advisor.Restriction(ctx, 5)
			convey.So(err, convey.ShouldBeNil)
			convey.So(got, convey.ShouldResemble, &memory_svc.EngineRestriction{
				EngineID: 3, EngineName: "内置", Level: memory_svc.TierSummaries, Reason: memory_svc.ReasonBuiltinSummaries,
			})
		})

		convey.Convey("acp / openclaw / hermes：这个运行时不支持", func() {
			for _, rt := range []string{"acp", "openclaw", "hermes"} {
				src.EXPECT().EffectiveEngine(ctx, int64(5)).Return(&memory_svc.EffectiveEngine{
					ID: 4, Name: rt, RuntimeType: rt,
				}, nil)
				got, err := advisor.Restriction(ctx, 5)
				convey.So(err, convey.ShouldBeNil)
				convey.So(got, convey.ShouldResemble, &memory_svc.EngineRestriction{
					EngineID: 4, EngineName: rt, Level: memory_svc.TierNone, Reason: memory_svc.ReasonUnsupportedBackend,
				})
			}
		})

		convey.Convey("引擎配置来源出错：原样上报", func() {
			boom := errors.New("boom")
			src.EXPECT().EffectiveEngine(ctx, int64(5)).Return(nil, boom)
			got, err := advisor.Restriction(ctx, 5)
			convey.So(err, convey.ShouldEqual, boom)
			convey.So(got, convey.ShouldBeNil)
		})
	})
}
