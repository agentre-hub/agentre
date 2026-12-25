package portforward

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/port_forward_entity"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// appSharing 是应用此刻的 shareable。
type appSharing struct{ allowed atomic.Bool }

func (s *appSharing) Shareable() bool { return s.allowed.Load() }

func sharing(allowed bool) *appSharing {
	s := &appSharing{}
	s.allowed.Store(allowed)
	return s
}

func visitorGate(t *testing.T, up *recordingUpstream, policy apphost.Sharing, dial Dialer) *Handlers {
	t.Helper()
	app := running(up.port, "real-key")
	app.Sharing = policy
	manual := &port_forward_entity.PortForward{
		ID: 9, Port: up.port, Name: "mine", Target: fmt.Sprintf("http://127.0.0.1:%d", up.port), Enabled: true,
	}
	apps := &fakeApps{running: map[string]apphost.RunningApp{"secret-app": app}}
	return NewHandlers(Options{Repo: mappingsRepo(t, appRow(5, "secret-app", true), manual), Dial: dial, Apps: apps.lookup})
}

func requireRefusedVisitor(t *testing.T, rec *recorder) *agentrewire.PortForwardResponseNotification {
	t.Helper()
	assert.Equal(t, "eof", rec.waitClosed(t).GetReason(), "403 是一份完整的应答")
	events := rec.snapshot()
	require.Equal(t, "head", events[0].kind)
	head := events[0].head
	assert.EqualValues(t, http.StatusForbidden, head.GetStatus())
	assert.False(t, head.GetUpgraded())
	assert.Equal(t, []string{"no-store"}, head.GetHeaders()["Cache-Control"].GetValues())
	said := fmt.Sprint(events)
	assert.NotContains(t, said, "secret-app")
	assert.NotContains(t, said, "real-key")
	assert.NotContains(t, said, "127.0.0.1")
	return head
}

// Given 应用不能分享，When 带访客标记的请求打开它的映射，Then 一律 403，连拨号都没有：标记怎么写、
// 写几遍、是不是升级请求、有没有请求体都一样。
func TestStreamOpen_GivenAnAppThatDisallowsSharing_WhenAVisitorOpensIt_ThenItIsForbidden(t *testing.T) {
	upgrade := map[string]*agentrewire.HeaderValues{
		"X-Agentre-Visitor": headerValues("1"), "Connection": headerValues("Upgrade"), "Upgrade": headerValues("websocket"),
	}
	for name, tc := range map[string]struct {
		headers map[string]*agentrewire.HeaderValues
		method  string
		hasBody bool
		policy  apphost.Sharing
	}{
		"plain":            {headers: map[string]*agentrewire.HeaderValues{"X-Agentre-Visitor": headerValues("1")}, policy: sharing(false)},
		"lower case":       {headers: map[string]*agentrewire.HeaderValues{"x-agentre-visitor": headerValues("1")}, policy: sharing(false)},
		"underscores":      {headers: map[string]*agentrewire.HeaderValues{"X_AGENTRE_VISITOR": headerValues("1")}, policy: sharing(false)},
		"repeated":         {headers: map[string]*agentrewire.HeaderValues{"X-Agentre-Visitor": headerValues("0", "", "1")}, policy: sharing(false)},
		"empty value":      {headers: map[string]*agentrewire.HeaderValues{"X-Agentre-Visitor": headerValues("")}, policy: sharing(false)},
		"no value":         {headers: map[string]*agentrewire.HeaderValues{"X-Agentre-Visitor": {}}, policy: sharing(false)},
		"upgrade":          {headers: upgrade, policy: sharing(false)},
		"with a body":      {headers: map[string]*agentrewire.HeaderValues{"X-Agentre-Visitor": headerValues("1")}, method: http.MethodPost, hasBody: true, policy: sharing(false)},
		"unknown manifest": {headers: map[string]*agentrewire.HeaderValues{"X-Agentre-Visitor": headerValues("1")}},
	} {
		t.Run(name, func(t *testing.T) {
			up := newRecordingUpstream(t, okResponse)
			dials := 0
			gate := visitorGate(t, up, tc.policy, func(ctx context.Context, target Target) (net.Conn, error) {
				dials++
				return DialTarget(ctx, target)
			})
			rec, streams, err := openApp(t, gate, &agentrewire.PortForwardOpenRequest{
				StreamId: "s1", MappingId: 5, Method: tc.method, Path: "/", Headers: tc.headers, HasBody: tc.hasBody,
			})
			require.NoError(t, err)
			streams.Upload(&agentrewire.PortForwardUploadNotification{StreamId: "s1", Seq: 1, Data: []byte("late body")})
			requireRefusedVisitor(t, rec)
			assert.Zero(t, dials)
			assert.Empty(t, up.seen())
			_, err = streams.Open(context.Background(), &agentrewire.PortForwardOpenRequest{StreamId: "s1", MappingId: 9})
			assert.NoError(t, err, "流号已经腾出来")
		})
	}
}

// Given 应用不能分享，When 账号主人打开它、或访客打开同一端口上的手动映射，Then 照常转发；应用允许
// 分享时访客也照常。
func TestStreamOpen_GivenTheSharingRuleDoesNotApply_WhenOpening_ThenItIsForwarded(t *testing.T) {
	visitor := map[string]*agentrewire.HeaderValues{"X-Agentre-Visitor": headerValues("1")}
	for name, tc := range map[string]struct {
		mapping int64
		headers map[string]*agentrewire.HeaderValues
		allowed bool
	}{
		"owner":                    {mapping: 5, headers: map[string]*agentrewire.HeaderValues{"X-Agentre-Visitors": headerValues("1")}},
		"visitor, manual mapping":  {mapping: 9, headers: visitor},
		"visitor, shareable app":   {mapping: 5, headers: visitor, allowed: true},
		"owner, header value only": {mapping: 5, headers: map[string]*agentrewire.HeaderValues{"X-Note": headerValues("X-Agentre-Visitor")}},
	} {
		t.Run(name, func(t *testing.T) {
			up := newRecordingUpstream(t, okResponse)
			rec, _, err := openApp(t, visitorGate(t, up, sharing(tc.allowed), DialTarget),
				&agentrewire.PortForwardOpenRequest{StreamId: "s1", MappingId: tc.mapping, Headers: tc.headers})
			require.NoError(t, err)
			rec.waitClosed(t)
			assert.EqualValues(t, http.StatusOK, rec.snapshot()[0].head.GetStatus())
			assert.NotEmpty(t, up.seen())
		})
	}
}

// Given 拨号期间应用改成不能分享，When 访客的连接已经建立，Then 一个字节都不写，答 403。
func TestStreamOpen_GivenSharingIsTurnedOffWhileDialing_WhenAVisitorOpens_ThenNothingIsSent(t *testing.T) {
	up := newRecordingUpstream(t, okResponse)
	policy := sharing(true)
	gate := visitorGate(t, up, policy, func(ctx context.Context, target Target) (net.Conn, error) {
		conn, err := DialTarget(ctx, target)
		policy.allowed.Store(false)
		return conn, err
	})
	rec, _, err := openApp(t, gate, &agentrewire.PortForwardOpenRequest{
		StreamId: "s1", MappingId: 5, Headers: map[string]*agentrewire.HeaderValues{"X-Agentre-Visitor": headerValues("1")},
	})
	require.NoError(t, err)
	requireRefusedVisitor(t, rec)
	assert.Empty(t, up.seen())
}

// 403 的正文按访客的语言，长度与头里说的一致；HEAD 没有正文。
func TestStreamOpen_WhenAVisitorIsForbidden_ThenTheBodyIsWellFormed(t *testing.T) {
	for name, tc := range map[string]struct{ method, language, body string }{
		"zh":   {http.MethodGet, "zh-CN,zh;q=0.9", "这个链接不可用。\n"},
		"en":   {http.MethodGet, "en-US", "This link is unavailable.\n"},
		"head": {http.MethodHead, "en-US", ""},
	} {
		t.Run(name, func(t *testing.T) {
			rec, _, err := openApp(t, visitorGate(t, newRecordingUpstream(t, okResponse), nil, DialTarget),
				&agentrewire.PortForwardOpenRequest{
					StreamId: "s1", MappingId: 5, Method: tc.method, Headers: map[string]*agentrewire.HeaderValues{
						"X-Agentre-Visitor": headerValues("1"), "Accept-Language": headerValues(tc.language),
					},
				})
			require.NoError(t, err)
			head := requireRefusedVisitor(t, rec)
			assert.Equal(t, tc.body, string(rec.dataBytes()))
			if tc.body != "" {
				assert.Equal(t, fmt.Sprint(len(tc.body)), strings.Join(head.GetHeaders()["Content-Length"].GetValues(), ","))
			}
		})
	}
}

// 不拨号的那几种失败对访客不变：没在运行、已停用、没声明的映射各自的说法照旧。
func TestStreamOpen_GivenTheAppIsNotRunning_WhenAVisitorOpensIt_ThenItIsTheUsualRefusal(t *testing.T) {
	gate := NewHandlers(Options{Repo: mappingsRepo(t, appRow(5, "secret-app", true)), Dial: DialTarget, Apps: (&fakeApps{}).lookup})
	_, _, err := openApp(t, gate, &agentrewire.PortForwardOpenRequest{
		StreamId: "s1", MappingId: 5, Headers: map[string]*agentrewire.HeaderValues{"X-Agentre-Visitor": headerValues("1")},
	})
	var refused *rpcerror.Error
	require.ErrorAs(t, err, &refused)
	assert.EqualValues(t, rpcerror.CodePortForwardNoListener, refused.Code)
}
