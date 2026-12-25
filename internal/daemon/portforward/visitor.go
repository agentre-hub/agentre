package portforward

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// visitorHeader 标出经分享链接来的访客请求。它由 server 写入：server 先删掉请求里全部
// X-Agentre-* 头（不分大小写与分隔符）再写这一个，所以访客去不掉它；自己带着它来的请求只会被
// 当成访客，拿不到更多。
const visitorHeader = "X-Agentre-Visitor"

// errVisitorForbidden 表示访客要打开的应用此刻不能分享。它只在这个包里用，对端看到的是 403。
//
// 判定只发生在打开流的这一刻。已经打开的流不在这里断：server 每 15 秒复查一次分享还能不能用。
var errVisitorForbidden = errors.New("port forward: the app does not allow sharing")

// fromVisitor 只看有没有这个头，不看值，也不看它写得合不合法。
func fromVisitor(request *agentrewire.PortForwardOpenRequest) bool {
	for name := range request.GetHeaders() {
		if readsAsHeader(name, visitorHeader) {
			return true
		}
	}
	return false
}

// forbidVisitor 由设备自己答一份完整的 403，不说是哪个应用、为什么。
func (s *Streams) forbidVisitor(id string, plan *openPlan) (*agentrewire.PortForwardOpenResponse, error) {
	message := "This link is unavailable.\n"
	if strings.HasPrefix(strings.ToLower(plan.headers.Get("Accept-Language")), "zh") {
		message = "这个链接不可用。\n"
	}
	notifications := []*agentrewire.RpcNotification{{
		Payload: &agentrewire.RpcNotification_PortForwardResponse{
			PortForwardResponse: &agentrewire.PortForwardResponseNotification{
				StreamId: id, Status: http.StatusForbidden,
				Headers: wireHeaderValues(http.Header{
					"Content-Type":           {"text/plain; charset=utf-8"},
					"Content-Length":         {strconv.Itoa(len(message))},
					"Cache-Control":          {"no-store"},
					"X-Content-Type-Options": {"nosniff"},
				}),
			},
		},
	}}
	if plan.method != http.MethodHead {
		notifications = append(notifications, &agentrewire.RpcNotification{
			Payload: &agentrewire.RpcNotification_PortForwardData{
				PortForwardData: &agentrewire.PortForwardDataNotification{StreamId: id, Data: []byte(message)},
			},
		})
	}
	notifications = append(notifications, &agentrewire.RpcNotification{
		Payload: &agentrewire.RpcNotification_PortForwardClosed{
			PortForwardClosed: &agentrewire.PortForwardClosedNotification{StreamId: id, Reason: "eof"},
		},
	})
	for _, notification := range notifications {
		if s.notify == nil {
			break
		}
		if err := s.notify(notification); err != nil {
			return nil, err
		}
	}
	return &agentrewire.PortForwardOpenResponse{StreamId: id}, nil
}
