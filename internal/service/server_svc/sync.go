package server_svc

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件是工作区多端同步的网络出入口：只做 HTTP 与编解码，一切判定（冲突、墓碑、
// 暂缓、队列）在 sync_svc 里。它不 import sync_svc——线上结构住在叶子包 syncwire，
// 两边各自依赖它。
//
// 载荷内容一律不进日志：里面有项目路径、prompt 与 EnvJSON。

// 线上结构不在这里另写一份:契约归共享 module pkg/syncwire 所有,桌面端与服务端
// 消费同一份定义(Payload 是 json.RawMessage,直接 Marshal 即可)。

type syncPushReq struct {
	Items []syncwire.PushItem `json:"items"`
}

type syncPushResp struct {
	Results []syncwire.PushResult `json:"results"`
}

// SyncPush 把一批本地改动上行。未登录时不发任何网络请求（R12）。
//
// server 判「设备距上次成功同步已超过墓碑保留窗口」时返回 CodeResyncRequired，
// 这里翻成 localsync.ErrResyncRequired——调用方据此先拉一份全量快照（R6a）。
func (s *service) SyncPush(ctx context.Context, items []syncwire.PushItem) ([]syncwire.PushResult, error) {
	if len(items) == 0 {
		return nil, nil
	}
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}

	req := syncPushReq{Items: items}

	var out []syncwire.PushResult
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[syncPushResp]
		_, doErr := s.getClient().doGated(ctx, http.MethodPost, "/v1/sync/push", req, &env)
		if env.Code == syncwire.CodeResyncRequired {
			return localsync.ErrResyncRequired
		}
		if doErr != nil {
			return doErr
		}
		if env.Code != 0 {
			return fmt.Errorf("server: sync push rejected with code %d", env.Code)
		}
		out = env.Data.Results
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SyncPull 按版本游标增量下行；cursor = 0 拉全量（R6a 的重同步用它）。
//
// server 判「这个游标超出本账号版本序列的头」时返回 CodeCursorUnknown，这里翻成
// localsync.ErrCursorUnknown——调用方据此重建整份历史并把 server 不认识的本地行重新
// 上行。不翻的话它只是一句「rejected with code 30505」，与网络抖动无从区分，那台机器
// 会安静地一直重试同一个死游标。
func (s *service) SyncPull(ctx context.Context, cursor int64, limit int) (*syncwire.PullPage, error) {
	if err := s.requireLogin(ctx); err != nil {
		return nil, err
	}

	path := "/v1/sync/pull?cursor=" + strconv.FormatInt(cursor, 10)
	if limit > 0 {
		path += "&limit=" + strconv.Itoa(limit)
	}

	page := &syncwire.PullPage{}
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[syncwire.PullPage]
		_, doErr := s.getClient().doGated(ctx, http.MethodGet, path, nil, &env)
		if env.Code == syncwire.CodeCursorUnknown {
			return localsync.ErrCursorUnknown
		}
		if doErr != nil {
			return doErr
		}
		if env.Code != 0 {
			return fmt.Errorf("server: sync pull rejected with code %d", env.Code)
		}
		*page = env.Data
		// 空页交回空切片而不是 nil。
		if page.Items == nil {
			page.Items = []syncwire.PullItem{}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return page, nil
}

// ---------- 上报组：本机路径 ----------

type reportLocalPathsReq struct {
	Items []syncwire.LocalPathItem `json:"items"`
}

// ReportLocalPaths 把本机路径整份快照上报给 server（R16）；未登录不发任何请求
// （R12）。路径本身不进日志，出错时只把 server 的错误原样透出，调用方据此重试。
func (s *service) ReportLocalPaths(ctx context.Context, items []syncwire.LocalPathItem) error {
	if err := s.requireLogin(ctx); err != nil {
		return err
	}
	req := reportLocalPathsReq{Items: items}
	return s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[struct{}]
		_, doErr := s.getClient().doGated(ctx, http.MethodPost, "/v1/sync/local-paths", req, &env)
		if doErr != nil {
			return doErr
		}
		if env.Code != 0 {
			return fmt.Errorf("server: report local paths rejected with code %d", env.Code)
		}
		return nil
	})
}

// ---------- 上报组：设备情况 ----------

// DeviceFactsReporter 是设备情况的上报口,本包的 ServerSvc 实现满足它。
//
// 刻意不并进 ServerSvc:那是一张宽接口,别的包里有逐方法手写的测试替身,多一个方法就要
// 它们一起改;设备情况的消费方(device_facts_svc)只需要这一个方法,由 bootstrap 取出
// 装配。
type DeviceFactsReporter interface {
	ReportDeviceFacts(ctx context.Context, report *syncwire.DeviceFactsReport) error
}

// ReportDeviceFacts 把这台桌面端的设备情况整份上报给 server(规格「设备情况上报」);
// 未登录不发任何请求。server 还没有这个端点时就是一个 404 错误,调用方下次触发时重试。
// 情况里有本机路径,不进日志。
func (s *service) ReportDeviceFacts(ctx context.Context, report *syncwire.DeviceFactsReport) error {
	if err := s.requireLogin(ctx); err != nil {
		return err
	}
	return s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[struct{}]
		_, doErr := s.getClient().doGated(ctx, http.MethodPost, syncwire.PathDeviceFacts, report, &env)
		if doErr != nil {
			return doErr
		}
		if env.Code != 0 {
			return fmt.Errorf("server: report device facts rejected with code %d", env.Code)
		}
		return nil
	})
}

// DeviceFactsReader 是读账号下各设备最后一次上报的口(与 DeviceFactsReporter 同理不并进
// ServerSvc)。
type DeviceFactsReader interface {
	ListDeviceFacts(ctx context.Context) (syncwire.DeviceFactsList, error)
}

// ListDeviceFacts 读账号下全部设备最后一次上报与上报时间;未登录不发请求。server 不可达
// 或还没有这个端点(404)就是一个错误,调用方据此保留已缓存的情况。
func (s *service) ListDeviceFacts(ctx context.Context) (syncwire.DeviceFactsList, error) {
	if err := s.requireLogin(ctx); err != nil {
		return syncwire.DeviceFactsList{}, err
	}
	var out syncwire.DeviceFactsList
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[syncwire.DeviceFactsList]
		if _, doErr := s.getClient().do(ctx, http.MethodGet, syncwire.PathDeviceFactsList, nil, &env); doErr != nil {
			return doErr
		}
		if env.Code != 0 {
			return fmt.Errorf("server: list device facts rejected with code %d", env.Code)
		}
		out = env.Data
		return nil
	})
	if err != nil {
		return syncwire.DeviceFactsList{}, err
	}
	return out, nil
}

// ---------- 头像 ----------

type putAvatarReq struct {
	ContentHash string `json:"content_hash"`
	ContentType string `json:"content_type"`
	Content     string `json:"content"`
}

// PutAvatar 把本机持有的头像正文按内容哈希推给对端（R16a）；server 端按哈希幂等
// 落库，重复上传同一份内容不产生额外开销。
func (s *service) PutAvatar(ctx context.Context, contentHash, contentType, content string) error {
	if err := s.requireLogin(ctx); err != nil {
		return err
	}
	return s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[struct{}]
		_, doErr := s.getClient().doGated(ctx, http.MethodPost, "/v1/sync/avatars",
			putAvatarReq{ContentHash: contentHash, ContentType: contentType, Content: content}, &env)
		if doErr != nil {
			return doErr
		}
		if env.Code != 0 {
			return fmt.Errorf("server: put avatar rejected with code %d", env.Code)
		}
		return nil
	})
}

type getAvatarResp struct {
	ContentHash string `json:"content_hash"`
	ContentType string `json:"content_type"`
	Content     string `json:"content"`
}

// GetAvatar 取一份尚未持有的头像正文（R16a）；取不到时把 server 的错误原样透出，
// 调用方（agentAdapter）据此降级为占位字母头像，不重试到无限。
func (s *service) GetAvatar(ctx context.Context, contentHash string) (string, string, error) {
	if err := s.requireLogin(ctx); err != nil {
		return "", "", err
	}
	var content, contentType string
	err := s.withAuth(ctx, func(ctx context.Context) error {
		var env envelope[getAvatarResp]
		path := "/v1/sync/avatars?content_hash=" + url.QueryEscape(contentHash)
		_, doErr := s.getClient().doGated(ctx, http.MethodGet, path, nil, &env)
		if doErr != nil {
			return doErr
		}
		if env.Code != 0 {
			return fmt.Errorf("server: get avatar rejected with code %d", env.Code)
		}
		content = env.Data.Content
		contentType = env.Data.ContentType
		return nil
	})
	if err != nil {
		return "", "", err
	}
	return content, contentType, nil
}

// requireLogin 未登录时挡在网络请求之前（R12：未登录不产生任何同步网络请求）。
func (s *service) requireLogin(ctx context.Context) error {
	row, err := server_state_repo.ServerState().Get(ctx)
	if err != nil {
		return err
	}
	if row == nil || !row.IsLoggedIn() {
		return ErrNotLoggedIn
	}
	return nil
}
