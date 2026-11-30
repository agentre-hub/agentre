package rpcerror

import (
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

// CodeSyncVersionMismatch 的 Details 是一条 google.protobuf.Struct，两个字符串字段就是这
// 两个键；空串表示那一端没有报告版本。消费方从这里取版本，不解析文案。
const (
	syncServerVersionField   = "server_version"
	syncAgentredVersionField = "agentred_version"
)

// SyncVersionMismatch 造一条 CodeSyncVersionMismatch。它只摆出两端的版本与「需要使用同一
// 版本」，不判断哪一端更旧。
func SyncVersionMismatch(serverVersion, agentredVersion string) *Error {
	message := fmt.Sprintf("agentred and the account server use different sync versions: the server uses %q, agentred uses %q; both sides must use the same version",
		serverVersion, agentredVersion)
	if serverVersion == "" {
		message = fmt.Sprintf("the account server did not report a sync version and agentred uses %q; both sides must use the same version", agentredVersion)
	}
	// 只有两个字符串字段，编码不会失败。
	details, _ := proto.MarshalOptions{Deterministic: true}.Marshal(&structpb.Struct{Fields: map[string]*structpb.Value{
		syncServerVersionField:   structpb.NewStringValue(serverVersion),
		syncAgentredVersionField: structpb.NewStringValue(agentredVersion),
	}})
	return &Error{Code: CodeSyncVersionMismatch, Message: message, Details: details}
}

// AsSyncVersionMismatch 从错误链里取出 CodeSyncVersionMismatch 那一条，没有就是 nil。
func AsSyncVersionMismatch(err error) *Error {
	var rpcErr *Error
	if errors.As(err, &rpcErr) && rpcErr.Code == CodeSyncVersionMismatch {
		return rpcErr
	}
	return nil
}

// SyncVersions 读出 CodeSyncVersionMismatch 带的两端版本；不是这个错误，或 Details 读不出
// 来，ok 为 false。
func SyncVersions(err error) (serverVersion, agentredVersion string, ok bool) {
	mismatch := AsSyncVersionMismatch(err)
	if mismatch == nil || len(mismatch.Details) == 0 {
		return "", "", false
	}
	var details structpb.Struct
	if proto.Unmarshal(mismatch.Details, &details) != nil {
		return "", "", false
	}
	server, hasServer := details.GetFields()[syncServerVersionField].GetKind().(*structpb.Value_StringValue)
	agentred, hasAgentred := details.GetFields()[syncAgentredVersionField].GetKind().(*structpb.Value_StringValue)
	if !hasServer || !hasAgentred {
		return "", "", false
	}
	return server.StringValue, agentred.StringValue, true
}
