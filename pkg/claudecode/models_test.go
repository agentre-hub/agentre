package claudecode

import (
	"bufio"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/require"
)

func TestQueryModels(t *testing.T) {
	Convey("Given a query-only Claude CLI, When models are requested, Then initialize and applied settings are returned without a user turn or model argument", t, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var requests []string
		exited := make(chan struct{})
		c := New(WithModel("must-not-send"), pipeSpawner(t, func(stdin io.Reader, stdout io.Writer) {
			defer close(exited)
			sc := bufio.NewScanner(stdin)
			for sc.Scan() {
				line := sc.Text()
				requests = append(requests, extractStringField(line, "subtype"))
				id := extractStringField(line, "request_id")
				switch extractStringField(line, "subtype") {
				case "initialize":
					writeFrame(stdout, `{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"models":[{"value":"default","displayName":"Default Opus","resolvedModel":"claude-opus"},{"value":"sonnet","displayName":"Sonnet","resolvedModel":"claude-sonnet"}]}}}`, id)
				case "get_settings":
					writeFrame(stdout, `{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"applied":{"model":"claude-sonnet"}}}}`, id)
				default:
					return
				}
			}
		}))
		spawn := c.spawner
		c.spawner = func(ctx context.Context, spec processSpec) (*process, error) {
			require.NotContains(t, spec.args, "--model")
			return spawn(ctx, spec)
		}
		got, err := c.QueryModels(ctx)
		require.NoError(t, err)
		<-exited
		So(requests, ShouldResemble, []string{"initialize", "get_settings"})
		So(got.Models, ShouldHaveLength, 2)
		So(got.Models[1].Value, ShouldEqual, "sonnet")
		So(got.Models[1].ResolvedModel, ShouldEqual, "claude-sonnet")
		So(got.EffectiveModel, ShouldEqual, "claude-sonnet")
	})
	Convey("Given an old CLI, When initialize is rejected, Then the original error is reported and the process closes", t, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		c := New(pipeSpawner(t, func(stdin io.Reader, stdout io.Writer) {
			sc := bufio.NewScanner(stdin)
			for sc.Scan() {
				writeFrame(stdout, `{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"unsupported initialize"}}`, extractStringField(sc.Text(), "request_id"))
			}
		}))
		_, err := c.QueryModels(ctx)
		So(err, ShouldNotBeNil)
		So(strings.Contains(err.Error(), "unsupported initialize"), ShouldBeTrue)
	})
}
