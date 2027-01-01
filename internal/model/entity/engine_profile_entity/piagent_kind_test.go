package engine_profile_entity

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
)

func TestPiAgentKind(t *testing.T) {
	Convey("Given pi-agent backend type", t, func() {
		kind := KindFor(TypePiAgent)

		Convey("When resolving kind metadata Then it is a CLI backend that can couple to any of the three provider types", func() {
			So(kind, ShouldNotBeNil)
			So(kind.KnownAliases(), ShouldBeEmpty)
			So(kind.AllowsCLIPath(), ShouldBeTrue)
			So(kind.RequiresProviderModel(), ShouldBeTrue)
			So(kind.ProviderTypeMatch(llm_provider_entity.TypeAnthropic), ShouldBeTrue)
			So(kind.ProviderTypeMatch(llm_provider_entity.TypeOpenAIChat), ShouldBeTrue)
			So(kind.ProviderTypeMatch(llm_provider_entity.TypeOpenAIResponse), ShouldBeTrue)
			So(kind.ProviderTypeMatch(llm_provider_entity.ProviderType("custom")), ShouldBeFalse)
		})
	})
}
