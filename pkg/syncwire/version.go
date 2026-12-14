package syncwire

import "fmt"

// 同步契约版本与 pkg/wire 的协议版本是**两条独立的协议**，各自声明、各自要求完全相同；
// 不从一个推导另一个，也不做 semver / 前缀 / 最低版本处理。
const (
	// ContractVersion 是桌面端与 server 的工作区同步契约版本。
	ContractVersion = "0.2.0"
	// HeaderContractVersion 是每个受版本约束的同步请求都要带的头。
	HeaderContractVersion = "X-Agentre-Sync-Version"
	// CodeVersionMismatch 是 server 在读取请求体之前拒绝版本不符时返回的业务码。
	CodeVersionMismatch = 30506
	// HealthzVersionField 是 /v1/healthz 的 data 里报告同步契约版本的字段名。
	// data.version 是另一回事，不能拿来代替它。
	HealthzVersionField = "sync_version"
)

// VersionMismatch 是 426 信封 {"code":30506,"msg":"...","data":{...}} 里的 data。
// 空字符串表示那一端没有报告版本。
type VersionMismatch struct {
	ServerVersion string `json:"server_version"`
	ClientVersion string `json:"client_version"`
}

// VersionMismatchError 是两端版本不一致（或任一端没有报告）时的错误。它只说出两端
// 的版本，不判断哪一端更旧，也不提示升级哪一端。
type VersionMismatchError struct {
	VersionMismatch
}

func (e *VersionMismatchError) Error() string {
	if e.ServerVersion == "" {
		return fmt.Sprintf("sync contract versions differ: the server did not report a version, this client uses %q; both sides must use the same version", e.ClientVersion)
	}
	if e.ClientVersion == "" {
		return fmt.Sprintf("sync contract versions differ: the server uses %q, this client did not report a version; both sides must use the same version", e.ServerVersion)
	}
	return fmt.Sprintf("sync contract versions differ: the server uses %q, this client uses %q; both sides must use the same version", e.ServerVersion, e.ClientVersion)
}

// CheckVersion 逐字比较两端报告的同步契约版本。没有报告（空串）永远不算匹配，
// 空与空也不匹配。
func CheckVersion(server, client string) error {
	if server != "" && client != "" && server == client {
		return nil
	}
	return &VersionMismatchError{VersionMismatch: VersionMismatch{
		ServerVersion: server,
		ClientVersion: client,
	}}
}
