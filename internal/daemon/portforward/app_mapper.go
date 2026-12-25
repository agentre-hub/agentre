package portforward

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/agentre-hub/agentre/internal/model/entity/port_forward_entity"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/repository/port_forward_repo"
)

// AppPortForwardNamePrefix 标记由程序应用自动创建的端口转发映射。
// Handlers.List 会按此前缀隐藏这些映射，避免污染用户的手动端口转发列表，
// 同时 DialDeclared 仍按映射 ID 正常放行，供 APP_OPEN 与应用分享转发使用。
const AppPortForwardNamePrefix = "__agentre_app__:"

// appTargetPrefix 开头的目标不是地址：应用在哪个端口、是不是还在运行，打开时才向应用宿主
// 现查（见 Handlers.dialApp）。它按 appID 唯一，所以和指着同一个端口的手动映射互不相干。
const appTargetPrefix = "agentre-app://"

// AppPortForwardName 返回指定应用在 port_forwards 表中使用的保留名称。
func AppPortForwardName(appID string) string {
	return AppPortForwardNamePrefix + strings.TrimSpace(appID)
}

// IsAppOwnedPortForwardName 报告一条端口转发声明是否归程序应用自动管理。
func IsAppOwnedPortForwardName(name string) bool {
	return strings.HasPrefix(name, AppPortForwardNamePrefix)
}

// AppIDFromPortForwardName 从应用保留名称中还原 appID。
func AppIDFromPortForwardName(name string) (string, bool) {
	if !IsAppOwnedPortForwardName(name) {
		return "", false
	}
	return strings.TrimPrefix(name, AppPortForwardNamePrefix), true
}

// AppTarget 是应用映射在 port_forwards 表里的目标。
func AppTarget(appID string) string {
	return appTargetPrefix + strings.TrimSpace(appID)
}

// AppMapper 将 apphost.Mapper 适配到设备本地的 port_forward_repo.PortForwardRepo，
// 桌面端与 agentred 共用同一份实现，确保映射 ID 在应用整个生命周期内稳定不变。
type AppMapper struct {
	repo port_forward_repo.PortForwardRepo
	mu   sync.Mutex
}

var _ apphost.Mapper = (*AppMapper)(nil)

// NewAppMapper 构造应用端口映射适配器。
func NewAppMapper(repo port_forward_repo.PortForwardRepo) *AppMapper {
	return &AppMapper{repo: repo}
}

func (m *AppMapper) Ensure(ctx context.Context, appID string, port int) (int64, error) {
	if m == nil || m.repo == nil {
		return 0, errors.New("portforward: repository unavailable")
	}
	appID = strings.TrimSpace(appID)
	if appID == "" || port <= 0 || port > 65535 {
		return 0, errors.New("portforward: invalid app port mapping target")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, err := m.findLocked(ctx, appID)
	if err != nil {
		return 0, err
	}
	if existing != nil {
		return existing.ID, m.writeLocked(ctx, existing, appID, port, true)
	}
	row := &port_forward_entity.PortForward{
		Port:    port,
		Name:    AppPortForwardName(appID),
		Target:  AppTarget(appID),
		Enabled: true,
	}
	if err := m.repo.Create(ctx, row); err != nil {
		return 0, err
	}
	return row.ID, nil
}

func (m *AppMapper) Sync(ctx context.Context, appID string, port int) error {
	if port <= 0 || port > 65535 {
		return nil
	}
	return m.update(ctx, appID, port, true)
}

func (m *AppMapper) Suspend(ctx context.Context, appID string) error {
	return m.update(ctx, appID, 0, false)
}

// update 就地改写已有的映射；不存在时绝不创建，遵守 apphost.Mapper 契约。
func (m *AppMapper) update(ctx context.Context, appID string, port int, enabled bool) error {
	appID = strings.TrimSpace(appID)
	if m == nil || m.repo == nil || appID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, err := m.findLocked(ctx, appID)
	if err != nil || existing == nil {
		return err
	}
	return m.writeLocked(ctx, existing, appID, port, enabled)
}

func (m *AppMapper) findLocked(ctx context.Context, appID string) (*port_forward_entity.PortForward, error) {
	rows, err := m.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	name := AppPortForwardName(appID)
	for _, r := range rows {
		if r != nil && r.Name == name {
			return r, nil
		}
	}
	return nil, nil
}

func (m *AppMapper) writeLocked(ctx context.Context, row *port_forward_entity.PortForward, appID string, port int, enabled bool) error {
	target := AppTarget(appID)
	if row.Port == port && row.Target == target && row.Enabled == enabled {
		return nil
	}
	_, err := m.repo.UpdateTarget(ctx, row.ID, port, target, enabled)
	return err
}

func (m *AppMapper) Remove(ctx context.Context, appID string) error {
	if m == nil || m.repo == nil || strings.TrimSpace(appID) == "" {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	name := AppPortForwardName(appID)
	rows, err := m.repo.List(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r != nil && r.Name == name {
			if _, err := m.repo.Delete(ctx, r.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
