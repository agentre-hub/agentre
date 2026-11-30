package syncwire_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 同步契约版本是与 pkg/wire 的协议版本**各自独立**的一条声明；线上请求头、426
// 业务码与 healthz 字段名都是两端逐字对齐的字面量。
func TestSyncContract_WireNamesAndValues(t *testing.T) {
	assert.Equal(t, "0.1.0", syncwire.ContractVersion)
	assert.Equal(t, "X-Agentre-Sync-Version", syncwire.HeaderContractVersion)
	assert.Equal(t, 30506, syncwire.CodeVersionMismatch)
	assert.Equal(t, "sync_version", syncwire.HealthzVersionField)
}

func TestCheckVersion(t *testing.T) {
	cases := []struct {
		name   string
		server string
		client string
		ok     bool
	}{
		{name: "Given the same version, Then they match", server: "0.1.0", client: "0.1.0", ok: true},
		{name: "Given another server version, Then they differ", server: "0.2.0", client: "0.1.0"},
		{name: "Given an unreported server version, Then they differ", server: "", client: "0.1.0"},
		{name: "Given an unreported client version, Then they differ", server: "0.1.0", client: ""},
		{name: "Given both unreported, Then even empty does not match", server: "", client: ""},
		// 不做 trim / semver / v 前缀：线上契约要求字符串完全相同。
		{name: "Given a v prefix, Then it is another version", server: "v0.1.0", client: "0.1.0"},
		{name: "Given surrounding spaces, Then it is another version", server: "0.1.0 ", client: "0.1.0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := syncwire.CheckVersion(tc.server, tc.client)
			if tc.ok {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			var mismatch *syncwire.VersionMismatchError
			require.True(t, errors.As(err, &mismatch))
			assert.Equal(t, tc.server, mismatch.ServerVersion)
			assert.Equal(t, tc.client, mismatch.ClientVersion)
		})
	}
}

// 错误文案要同时说出两端版本，但不判断哪一端更旧、也不暗示该升级哪一端。
func TestVersionMismatchError_NamesBothVersionsWithoutRankingThem(t *testing.T) {
	err := &syncwire.VersionMismatchError{VersionMismatch: syncwire.VersionMismatch{
		ServerVersion: "0.2.0", ClientVersion: "0.1.0",
	}}
	msg := err.Error()
	assert.Contains(t, msg, "0.2.0")
	assert.Contains(t, msg, "0.1.0")
	assert.NotContains(t, strings.ToLower(msg), "older")
	assert.NotContains(t, strings.ToLower(msg), "newer")
	assert.NotContains(t, strings.ToLower(msg), "upgrade")
}

func TestVersionMismatchError_GivenUnreportedServerSaysSo(t *testing.T) {
	err := &syncwire.VersionMismatchError{VersionMismatch: syncwire.VersionMismatch{
		ClientVersion: "0.1.0",
	}}
	msg := err.Error()
	assert.Contains(t, msg, "did not report")
	assert.Contains(t, msg, "0.1.0")
	assert.NotContains(t, strings.ToLower(msg), "older")
}
