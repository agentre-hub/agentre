package wireversion_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
)

// 每一个都「看起来像」本 build,但没有一个是:前缀相同的旧号、多一段后缀、差一个补丁号。
// 它们与本 build 的关系不重要 —— 相等判据下「更新的」与「更旧的」都是同一件事:不是这个号。
var notThisBuild = []string{"", "0.1", "0.1.0-dev", "0.1.1", "0.100.0", "0.0.9", "0.3.0", "0.4.0", "0.5.0", "0.6.0", "0.7.0", "0.8.0", "0.9.0", "0.10.0", "0.11.0"}

// Given 兼容判据是两端 protocol_version 逐字相等,
// When  对端出示的号不是本 build 的那个(缺失、少一段、带后缀、补丁号不同、小版本不同),
// Then  每一个都必须被拒绝 —— 只有逐字相同才握手。
func TestMatch_GivenAPeerThatIsNotOnThisExactVersion_WhenItHandshakes_ThenItIsRejected(t *testing.T) {
	t.Parallel()

	for _, peer := range notThisBuild {
		require.NotEqual(t, wireversion.Protocol, peer,
			"fixture %q 必须真的不是本 build 的号,否则这条用例不再验它声称的东西", peer)
		require.False(t, wireversion.Match(peer), "对端版本 %q 必须被拒", peer)
	}
}

// Given 两端出自同一次发布,When 对端出示同一个号,Then 握手通过,且不产生拒绝理由。
// 这条钉的是上面那条不是靠「Match 恒为假」蒙对的。
func TestMatch_GivenAPeerOnThisSameProtocolVersion_WhenItHandshakes_ThenItIsAccepted(t *testing.T) {
	t.Parallel()

	require.True(t, wireversion.Match(wireversion.Protocol),
		"出示同一个号的对端必须握得上手")
	require.Empty(t, wireversion.Reject(wireversion.Protocol),
		"匹配的对端不产生拒绝理由")
}

// Given 握手被拒时用户看到的就是 Reject 这一句(桌面端把它裹进自己的哨兵错误,daemon
// 把它当 rpcerror.CodeProtocolVersion 放到线上),
// When  渲染一次拒绝理由,
// Then  它同时带上对端报出的号与本 build 的号,并要求两端使用同一版本;不判断哪一端
// 更旧、也不暗示该升级哪一端。
func TestReject_GivenAMismatchedPeer_WhenTheReasonIsRendered_ThenItNamesBothVersionsWithoutBlamingASide(t *testing.T) {
	t.Parallel()

	for _, peer := range notThisBuild {
		reason := wireversion.Reject(peer)

		require.NotEmpty(t, reason, "不匹配的对端必须有拒绝理由")
		require.Contains(t, reason, wireversion.Protocol, "拒绝理由要带上本 build 的版本")
		require.Contains(t, reason, "same version", "拒绝理由要说两端需要使用同一版本")
		if peer != "" {
			require.Contains(t, reason, peer, "对端报了版本时,拒绝理由也要带上它")
		}
		for _, blame := range []string{"upgrade", "older", "newer", "too old", "latest", "outdated"} {
			require.NotContains(t, reason, blame,
				"拒绝理由不判断哪一端更旧、也不提示升级:不该出现 %q", blame)
		}
	}
}

// Given 握手被对端拒了,拒绝只以那句话到达,
// When  对端拒绝原文被读回,
// Then  读得出两个版本号:peer 是我们出示的号,self 是对端自己那个 build 的号;认不出
// 的句子不猜。
func TestParseRejection_GivenTheSentenceRejectRenders_ThenBothVersionsAreReadBack(t *testing.T) {
	t.Parallel()

	peer, self, ok := wireversion.ParseRejection(wireversion.Rejection("0.1.1", "0.0.9"))
	require.True(t, ok)
	require.Equal(t, "0.1.1", peer)
	require.Equal(t, "0.0.9", self)

	peer, self, ok = wireversion.ParseRejection(wireversion.Reject("0.0.9"))
	require.True(t, ok)
	require.Equal(t, "0.0.9", peer)
	require.Equal(t, wireversion.Protocol, self, "Reject is Rejection spoken by this build")

	_, _, ok = wireversion.ParseRejection("handshake refused")
	require.False(t, ok, "an unrecognized sentence is not guessed at")
}
