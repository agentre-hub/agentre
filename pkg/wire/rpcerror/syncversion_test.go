package rpcerror_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// 两端版本在 Details 里是 google.protobuf.Struct 的字节，键名与 server 426 应答的 data 相同：
// 控制台不从文案里解析版本。
func TestSyncVersionMismatch_CarriesBothVersionsInDetailsAndText(t *testing.T) {
	t.Parallel()

	err := rpcerror.SyncVersionMismatch("0.2.0", "0.1.0")
	require.Equal(t, rpcerror.CodeSyncVersionMismatch, err.Code)
	require.Contains(t, err.Message, `"0.2.0"`)
	require.Contains(t, err.Message, `"0.1.0"`)
	require.Contains(t, err.Message, "both sides must use the same version")
	var details structpb.Struct
	require.NoError(t, proto.Unmarshal(err.Details, &details))
	require.Equal(t, map[string]any{"server_version": "0.2.0", "agentred_version": "0.1.0"}, details.AsMap())

	server, agentred, ok := rpcerror.SyncVersions(fmt.Errorf("runtime.run: %w", err))
	require.True(t, ok)
	require.Equal(t, "0.2.0", server)
	require.Equal(t, "0.1.0", agentred)
}

func TestSyncVersionMismatch_GivenTheServerReportedNone_ThenSaysSo(t *testing.T) {
	t.Parallel()

	err := rpcerror.SyncVersionMismatch("", "0.1.0")
	require.Contains(t, err.Message, "did not report")
	server, agentred, ok := rpcerror.SyncVersions(err)
	require.True(t, ok)
	require.Empty(t, server)
	require.Equal(t, "0.1.0", agentred)
}

func TestSyncVersions_GivenAnotherErrorOrBrokenDetails_ThenNotOK(t *testing.T) {
	t.Parallel()

	withDetails := func(fields map[string]any) error {
		value, err := structpb.NewStruct(fields)
		require.NoError(t, err)
		details, err := proto.Marshal(value)
		require.NoError(t, err)
		return &rpcerror.Error{Code: rpcerror.CodeSyncVersionMismatch, Details: details}
	}
	for name, err := range map[string]error{
		"nil":                 nil,
		"plain":               errors.New("boom"),
		"another code":        rpcerror.ErrProviderLeaseUnavailable,
		"no details":          &rpcerror.Error{Code: rpcerror.CodeSyncVersionMismatch, Message: "m"},
		"broken details":      &rpcerror.Error{Code: rpcerror.CodeSyncVersionMismatch, Details: []byte{0xff}},
		"no agentred version": withDetails(map[string]any{"server_version": "0.2.0"}),
		"no server version":   withDetails(map[string]any{"agentred_version": "0.1.0"}),
		"not strings":         withDetails(map[string]any{"server_version": 2, "agentred_version": true}),
	} {
		_, _, ok := rpcerror.SyncVersions(err)
		require.False(t, ok, name)
	}
	require.NotNil(t, rpcerror.AsSyncVersionMismatch(fmt.Errorf("x: %w", rpcerror.SyncVersionMismatch("a", "b"))))
	require.Nil(t, rpcerror.AsSyncVersionMismatch(rpcerror.ErrProviderLeaseUnavailable))
	require.Nil(t, rpcerror.AsSyncVersionMismatch(nil))
}
