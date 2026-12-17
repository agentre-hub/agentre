package issue_svc_test

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/issue_entity"
	"github.com/agentre-hub/agentre/internal/service/issue_svc"
)

func TestReviewKickoffInstruction(t *testing.T) {
	Convey("Given 一个看板任务", t, func() {
		Convey("When 任务为空时，Then 返回空串", func() {
			So(issue_svc.ReviewKickoffInstruction(nil), ShouldEqual, "")
		})

		Convey("When 任务存在时，Then 返回包含 agrctl create review 与完成清单要求的开工说明", func() {
			got := issue_svc.ReviewKickoffInstruction(&issue_entity.Issue{
				ID:    42,
				Title: "补齐审阅闭环",
			})
			So(got, ShouldContainSubstring, "agrctl create review")
			So(got, ShouldContainSubstring, "--checklist")
			So(got, ShouldContainSubstring, "#42")
			So(got, ShouldContainSubstring, "分支")
		})
	})
}
