package agentruntime

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
)

func TestCLIModelChoiceValue(t *testing.T) {
	Convey("Given the three session choices, When resolving the value handed to the CLI, Then fixed uses its value, cli-default is empty and follow-agent uses the trimmed backend default", t, func() {
		backend := &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				DefaultModel: " opus ",
			},
		}
		for _, tc := range []struct {
			mode, value, want string
			backend           *engine_profile_entity.Backend
		}{
			{"fixed", " sonnet ", "sonnet", backend},
			{"cli-default", "", "", backend},
			{"", "", "opus", backend},
			{"", "", "", nil},
		} {
			So(RunRequest{CLIModelMode: tc.mode, CLIModel: tc.value, Backend: tc.backend}.CLIModelChoiceValue(), ShouldEqual, tc.want)
		}
	})
}
