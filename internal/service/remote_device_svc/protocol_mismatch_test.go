package remote_device_svc_test

import (
	"context"
	"errors"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
)

// otherProtocol 是一个与本端协议版本必然不同的对端版本：从当前版本派生（主版本号前补一位），
// 协议升版本时不会撞上本端版本。
var otherProtocol = "1" + wireversion.Protocol

// `make agentred-deploy` pushes agentred to a machine on its own schedule, so a
// remote box running a different release is routine. The device panel reads
// LastError and nothing else, so a protocol disagreement has to arrive there as
// its own token — folded into "dial_failed:" it reads as a network problem and
// sends the user to check the port.
func TestRefresh_GivenProtocolDisagreement_WhenRefreshing_ThenRecordsItsOwnLastError(t *testing.T) {
	Convey("远端不认识这套协议:落 protocol_unsupported", t, func() {
		repo, dial, kc, _, svc := setupSvc(t)
		repo.EXPECT().Get(gomock.Any(), int64(1)).Return(storedRow(), nil)
		kc.EXPECT().Get("agentre-daemon-token-1").Return("tok", nil)
		kc.EXPECT().Get("agentre-device-fingerprint").Return("fp", nil)
		dial.EXPECT().Connect(gomock.Any(), gomock.Any()).
			Return(remote_device_svc.ConnectResult{}, remote_device_svc.ErrProtocolUnsupported)
		repo.EXPECT().UpdateLastSeen(gomock.Any(), int64(1), int64(0), "protocol_unsupported").Return(nil)

		got, err := svc.Refresh(context.Background(), 1)

		So(err, ShouldBeNil)
		So(got.LastError, ShouldEqual, "protocol_unsupported")
		So(got.Online, ShouldBeFalse)
	})

	// 经真实的翻译走一遍:设备面板要显示两端的版本,对端报来的那个版本必须跟着落库。
	for _, tc := range []struct{ name, peer, want string }{
		{"远端说这套协议但版本对不上:连同对端版本落库", otherProtocol, "protocol_mismatch:" + otherProtocol},
		{"远端没报版本:只落 protocol_mismatch", "", "protocol_mismatch"},
	} {
		Convey(tc.name, t, func() {
			repo, dial, kc, _, svc := setupSvc(t)
			repo.EXPECT().Get(gomock.Any(), int64(1)).Return(storedRow(), nil)
			kc.EXPECT().Get("agentre-daemon-token-1").Return("tok", nil)
			kc.EXPECT().Get("agentre-device-fingerprint").Return("fp", nil)
			dial.EXPECT().Connect(gomock.Any(), gomock.Any()).
				Return(remote_device_svc.ConnectResult{},
					remote_device_svc.TranslatePairRPCErrorForTest(client.PeerProtocolVersionError(tc.peer)))
			repo.EXPECT().UpdateLastSeen(gomock.Any(), int64(1), int64(0), tc.want).Return(nil)

			got, err := svc.Refresh(context.Background(), 1)

			So(err, ShouldBeNil)
			So(got.LastError, ShouldEqual, tc.want)
		})
	}
}

// Pairing is where a freshly deployed agentred is met for the first time, so the
// version skew shows up there before anywhere else. "could not reach agentred,
// check network and port" is the wrong instruction for it.
func TestAdd_GivenProtocolDisagreement_WhenPairing_ThenReportsTheProtocolCodeNotDialFailed(t *testing.T) {
	Convey("远端不认识这套协议", t, func() {
		repo, dial, kc, _, svc := setupSvc(t)
		repo.EXPECT().FindByURL(gomock.Any(), gomock.Any()).Return(nil, nil)
		kc.EXPECT().Get("agentre-device-fingerprint").Return("fp", nil)
		dial.EXPECT().Pair(gomock.Any(), gomock.Any()).
			Return(remote_device_svc.PairResult{}, remote_device_svc.ErrProtocolUnsupported)

		_, err := svc.Add(context.Background(), validAddReq())

		So(err, ShouldNotBeNil)
		So(err.Error(), ShouldContainSubstring, "agentred")
		So(err.Error(), ShouldContainSubstring, wireversion.Protocol)
		So(err.Error(), ShouldContainSubstring, "两端需要使用同一版本")
		So(err.Error(), ShouldNotContainSubstring, "网络与端口")
	})

	// 经真实的翻译走一遍:client 层错误里的两个版本号不能在半路丢掉。
	for name, tc := range map[string]struct {
		peer string
		want string
	}{
		"远端版本对不上": {peer: otherProtocol, want: "agentred 使用 " + otherProtocol + "，桌面端使用 " + wireversion.Protocol},
		"远端没报版本":  {peer: "", want: "agentred 没有报告协议版本，桌面端使用 " + wireversion.Protocol},
	} {
		Convey(name, t, func() {
			repo, dial, kc, _, svc := setupSvc(t)
			repo.EXPECT().FindByURL(gomock.Any(), gomock.Any()).Return(nil, nil)
			kc.EXPECT().Get("agentre-device-fingerprint").Return("fp", nil)
			pairErr := remote_device_svc.TranslatePairRPCErrorForTest(client.PeerProtocolVersionError(tc.peer))
			So(errors.Is(pairErr, remote_device_svc.ErrProtocolVersionMismatch), ShouldBeTrue)
			dial.EXPECT().Pair(gomock.Any(), gomock.Any()).
				Return(remote_device_svc.PairResult{}, pairErr)

			_, err := svc.Add(context.Background(), validAddReq())

			So(err, ShouldNotBeNil)
			So(err.Error(), ShouldContainSubstring, tc.want)
			So(err.Error(), ShouldContainSubstring, "两端需要使用同一版本")
			for _, oneSided := range []string{"升级", "与桌面端相同的版本", "网络与端口"} {
				So(err.Error(), ShouldNotContainSubstring, oneSided)
			}
		})
	}
}
