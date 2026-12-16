// Package extidentity 提供应用与插件回调使用的专用身份签发、策略判定、绑定码与首次授权协调。
// 本包纯内存运行且并发安全，不涉及 HTTP、日志输出或持久化，宿主状态通过端口接口实时注入。
package extidentity

import "errors"

// SubjectKind 区分专用身份的归属类型：应用或插件。
type SubjectKind string

const (
	KindApp    SubjectKind = "app"
	KindPlugin SubjectKind = "plugin"
)

// Subject 唯一标识一个本机运行的专用身份主体（应用 ID 或插件同步标识）。
type Subject struct {
	Kind SubjectKind
	ID   string
}

// Valid 判断主体是否包含合法类型与非空标识。
func (s Subject) Valid() bool {
	return (s.Kind == KindApp || s.Kind == KindPlugin) && s.ID != ""
}

// Person 表示已绑定到某插件的外部账号记录，由宿主持久化。
type Person struct {
	ExternalID string
	Name       string
	BoundAt    int64
}

// Error 是带有稳定机器可读错误码的领域错误，不含任何令牌、验证码或外部账号。
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string {
	if e.Message != "" {
		return e.Code + ": " + e.Message
	}
	return e.Code
}

// Is 按错误码匹配，支持 errors.Is 判定。
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	if !ok {
		return false
	}
	return e.Code == t.Code
}

// CodeOf 提取错误携带的稳定错误码；非本包错误返回空字符串。
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

var (
	ErrNotBound          = &Error{Code: "not_bound", Message: "external account is not bound"}
	ErrNotAllowed        = &Error{Code: "not_allowed", Message: "operation not allowed"}
	ErrAgentNotAllowed   = &Error{Code: "agent_not_allowed", Message: "agent not allowed"}
	ErrNotYourSession    = &Error{Code: "not_your_session", Message: "session does not belong to caller"}
	ErrBusy              = &Error{Code: "busy", Message: "too many concurrent sessions"}
	ErrNotGranted        = &Error{Code: "not_granted", Message: "agent access not granted"}
	ErrApprovalForbidden = &Error{Code: "approval_forbidden", Message: "approval is not permitted"}
	ErrCodeInvalid       = &Error{Code: "code_invalid", Message: "binding code is invalid"}
	ErrCodeExpired       = &Error{Code: "code_expired", Message: "binding code has expired"}
)
