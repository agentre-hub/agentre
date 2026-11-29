package remote_device_svc_test

import (
	"context"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
)

func TestDeviceViewRevokesOnRemove(t *testing.T) {
	Convey("DeviceView.RevokesOnRemove follows what Remove will actually do", t, func() {
		cases := []struct {
			name string
			row  paired_agentred_entity.PairedAgentred
			want bool
		}{
			{"LAN-paired row asks the agentred to revoke", paired_agentred_entity.PairedAgentred{ID: 1, Origin: "manual", URL: "wss://a:7456/rpc"}, true},
			{"relay-only row has nothing to revoke", paired_agentred_entity.PairedAgentred{ID: 1, Origin: "account", URL: ""}, false},
			{"account-direct row has nothing to revoke", paired_agentred_entity.PairedAgentred{ID: 1, Origin: "account", URL: "wss://a:7456/rpc"}, false},
		}
		for _, c := range cases {
			Convey(c.name, func() {
				repo, _, _, _, svc := setupSvc(t)
				row := c.row
				repo.EXPECT().Get(gomock.Any(), int64(1)).Return(&row, nil)
				got, err := svc.Get(context.Background(), 1)
				So(err, ShouldBeNil)
				So(got.RevokesOnRemove, ShouldEqual, c.want)
			})
		}
	})
}
