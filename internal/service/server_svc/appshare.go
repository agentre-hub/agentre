package server_svc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// 服务端应用分享业务码（与 agentre-server/internal/pkg/code 保持一致）。
const (
	codeAppShareDomainNotConfigured = 31500
	codeAppShareNotFound            = 31501
	codeAppShareAgentAckRequired    = 31502
	codeAppSharePasswordTooShort    = 31503
	codeAppShareContentTooLarge     = 31504
	codeAppShareContentRequired     = 31505
	codeAppShareInvalidExpiry       = 31506
	codeAppSharePasswordTooLong     = 31507
	codeAppShareNotAllowed          = 31508
)

// 应用分享客户端的类型化哨兵错误。
var (
	ErrAppShareDomainNotConfigured = errors.New("server: app share domain not configured")
	ErrAppShareNotFound            = errors.New("server: app share not found")
	ErrAppShareAgentAckRequired    = errors.New("server: app share visitor agent acknowledgement required")
	ErrAppSharePasswordTooShort    = errors.New("server: app share password too short")
	ErrAppShareContentTooLarge     = errors.New("server: app share web content too large")
	ErrAppShareContentRequired     = errors.New("server: app share web content required")
	ErrAppShareInvalidExpiry       = errors.New("server: app share invalid expiry")
	ErrAppSharePasswordTooLong     = errors.New("server: app share password too long")
	ErrAppShareNotAllowed          = errors.New("server: app does not allow sharing")
)

// AppShare 对应服务端 /v1/app-shares 返回的单条应用分享摘要（不含密码摘要与网页正文）。
type AppShare struct {
	ID                int64  `json:"id"`
	Kind              string `json:"kind"`
	Ref               string `json:"ref"`
	DeviceFingerprint string `json:"device_fingerprint,omitempty"`
	MappingID         int64  `json:"mapping_id,omitempty"`
	Prefix            string `json:"prefix"`
	URL               string `json:"url"`
	Status            string `json:"status"`
	HasPassword       bool   `json:"has_password"`
	ExpiresAt         int64  `json:"expires_at"`
	OpenCount         int64  `json:"open_count"`
	VisitorAware      bool   `json:"visitor_aware"`
	UsesAgents        bool   `json:"uses_agents"`
	AgentAck          bool   `json:"agent_ack"`
	Title             string `json:"title"`
	ContentSHA256     string `json:"content_sha256,omitempty"`
	CreatedAt         int64  `json:"created_at"`
	UpdatedAt         int64  `json:"updated_at"`
}

// AppShareOpenRequest 对应 POST /v1/app-shares 的请求体。
type AppShareOpenRequest struct {
	Kind              string `json:"kind"`
	Ref               string `json:"ref"`
	DeviceFingerprint string `json:"device_fingerprint,omitempty"`
	MappingID         int64  `json:"mapping_id,omitempty"`
	Title             string `json:"title,omitempty"`
	Password          string `json:"password,omitempty"`
	Expiry            string `json:"expiry,omitempty"`
	VisitorAware      bool   `json:"visitor_aware,omitempty"`
	UsesAgents        bool   `json:"uses_agents,omitempty"`
	AgentAck          bool   `json:"agent_ack,omitempty"`
	HTML              string `json:"html,omitempty"`
}

// AppShareUpdateRequest 对应 PATCH /v1/app-shares/:id 的请求体。
type AppShareUpdateRequest struct {
	Status       *string `json:"status,omitempty"`
	RotatePrefix bool    `json:"rotate_prefix,omitempty"`
	Password     *string `json:"password,omitempty"`
	Expiry       *string `json:"expiry,omitempty"`
	Title        *string `json:"title,omitempty"`
	MappingID    *int64  `json:"mapping_id,omitempty"`
	VisitorAware *bool   `json:"visitor_aware,omitempty"`
	UsesAgents   *bool   `json:"uses_agents,omitempty"`
	AgentAck     *bool   `json:"agent_ack,omitempty"`
	HTML         *string `json:"html,omitempty"`
}

// AppShareClient 是 server_svc 暴露给应用域服务的分享管理窄接口。
type AppShareClient interface {
	ListAppShares(ctx context.Context) ([]AppShare, error)
	GetAppShareByRef(ctx context.Context, kind, ref, deviceFingerprint string) (*AppShare, error)
	OpenAppShare(ctx context.Context, req AppShareOpenRequest) (*AppShare, error)
	UpdateAppShare(ctx context.Context, id int64, req AppShareUpdateRequest) (*AppShare, error)
	UpdateAppShareContent(ctx context.Context, id int64, html string) (*AppShare, error)
	DeleteAppShare(ctx context.Context, id int64) error
}

type listAppSharesResp struct {
	Shares []AppShare `json:"shares"`
}

type appShareResp struct {
	Share AppShare `json:"share"`
}

type updateAppShareContentReq struct {
	HTML string `json:"html"`
}

func mapAppShareError(status int, bizCode int, err error) error {
	// 401 必须原样交回给 withAuth，由其执行一次性令牌刷新与重试。
	if status == http.StatusUnauthorized {
		return err
	}
	switch bizCode {
	case codeAppShareDomainNotConfigured:
		return ErrAppShareDomainNotConfigured
	case codeAppShareNotFound:
		return ErrAppShareNotFound
	case codeAppShareAgentAckRequired:
		return ErrAppShareAgentAckRequired
	case codeAppSharePasswordTooShort:
		return ErrAppSharePasswordTooShort
	case codeAppShareContentTooLarge:
		return ErrAppShareContentTooLarge
	case codeAppShareContentRequired:
		return ErrAppShareContentRequired
	case codeAppShareInvalidExpiry:
		return ErrAppShareInvalidExpiry
	case codeAppSharePasswordTooLong:
		return ErrAppSharePasswordTooLong
	case codeAppShareNotAllowed:
		return ErrAppShareNotAllowed
	}
	if err != nil {
		if status == http.StatusNotFound {
			return ErrAppShareNotFound
		}
		if status == http.StatusRequestEntityTooLarge {
			return ErrAppShareContentTooLarge
		}
		return err
	}
	if bizCode != 0 {
		return fmt.Errorf("server: app share request rejected with code %d", bizCode)
	}
	return nil
}

// ListAppShares 列出当前账号的全部应用分享。
func (s *service) ListAppShares(ctx context.Context) ([]AppShare, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	var out []AppShare
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[listAppSharesResp]
		status, doErr := s.getClient().do(ctx, http.MethodGet, "/v1/app-shares", nil, &env)
		if mapped := mapAppShareError(status, env.Code, doErr); mapped != nil {
			return mapped
		}
		out = append([]AppShare(nil), env.Data.Shares...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// GetAppShareByRef 按 (kind, ref, deviceFingerprint) 查询单条分享；不存在返回 ErrAppShareNotFound。
func (s *service) GetAppShareByRef(ctx context.Context, kind, ref, deviceFingerprint string) (*AppShare, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("kind", kind)
	q.Set("ref", ref)
	if deviceFingerprint != "" {
		q.Set("device_fingerprint", deviceFingerprint)
	}
	path := "/v1/app-shares/by-ref?" + q.Encode()

	var out AppShare
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[appShareResp]
		status, doErr := s.getClient().do(ctx, http.MethodGet, path, nil, &env)
		if mapped := mapAppShareError(status, env.Code, doErr); mapped != nil {
			return mapped
		}
		out = env.Data.Share
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// OpenAppShare 创建或重新打开一条应用分享。
func (s *service) OpenAppShare(ctx context.Context, req AppShareOpenRequest) (*AppShare, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	var out AppShare
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[appShareResp]
		status, doErr := s.getClient().do(ctx, http.MethodPost, "/v1/app-shares", req, &env)
		if mapped := mapAppShareError(status, env.Code, doErr); mapped != nil {
			return mapped
		}
		out = env.Data.Share
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateAppShare 更新分享配置（启停、换地址、改密码、改有效期、改映射或网页正文）。
func (s *service) UpdateAppShare(ctx context.Context, id int64, req AppShareUpdateRequest) (*AppShare, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	path := "/v1/app-shares/" + strconv.FormatInt(id, 10)
	var out AppShare
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[appShareResp]
		status, doErr := s.getClient().do(ctx, http.MethodPatch, path, req, &env)
		if mapped := mapAppShareError(status, env.Code, doErr); mapped != nil {
			return mapped
		}
		out = env.Data.Share
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateAppShareContent 刷新已分享网页应用的 HTML 内容快照（地址不变）。
func (s *service) UpdateAppShareContent(ctx context.Context, id int64, html string) (*AppShare, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}
	path := "/v1/app-shares/" + strconv.FormatInt(id, 10) + "/content"
	var out AppShare
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[appShareResp]
		status, doErr := s.getClient().do(ctx, http.MethodPut, path, updateAppShareContentReq{HTML: html}, &env)
		if mapped := mapAppShareError(status, env.Code, doErr); mapped != nil {
			return mapped
		}
		out = env.Data.Share
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteAppShare 永久删除一条应用分享。
func (s *service) DeleteAppShare(ctx context.Context, id int64) error {
	if err := s.requireLogin(ctx); err != nil {
		return err
	}
	path := "/v1/app-shares/" + strconv.FormatInt(id, 10)
	return s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[struct{}]
		status, doErr := s.getClient().do(ctx, http.MethodDelete, path, nil, &env)
		return mapAppShareError(status, env.Code, doErr)
	})
}
