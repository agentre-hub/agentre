package portforward

import (
	"context"
	"errors"
	"fmt"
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

// ParkedAppTargetPrefix 是应用离开 running 状态时的泊位目标前缀。
// 该协议不在 http/https 允许范围内且行本身 enabled=false，既绝不会被拨号，
// 又能按 appID 唯一占位以释放原先的 loopback 端口目标给其他程序。
const ParkedAppTargetPrefix = "agentre-app-stopped://"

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

// ParkedAppTarget 返回指定应用停机时的唯一不可拨号占位目标。
func ParkedAppTarget(appID string) string {
	return ParkedAppTargetPrefix + strings.TrimSpace(appID)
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

	name := AppPortForwardName(appID)
	target := fmt.Sprintf("http://127.0.0.1:%d", port)

	rows, err := m.repo.List(ctx)
	if err != nil {
		return 0, err
	}
	var existing *port_forward_entity.PortForward
	var colliding *port_forward_entity.PortForward
	for _, r := range rows {
		if r == nil {
			continue
		}
		if r.Name == name {
			existing = r
		} else if r.Target == target {
			colliding = r
		}
	}

	if colliding != nil {
		if otherAppID, isApp := AppIDFromPortForwardName(colliding.Name); isApp {
			// 新端口既然已分配给当前应用，先前占着该目标的其他应用不可能仍在运行；
			// 将其就地泊位以释放目标，绝不返回其他应用的映射 ID。
			if _, err := m.repo.UpdateTarget(ctx, colliding.ID, 0, ParkedAppTarget(otherAppID), false); err != nil {
				return 0, err
			}
		} else {
			// 该目标已被用户手动创建的映射占用：直接启用并复用该手动映射 ID 是可接受的。
			if existing != nil {
				if err := m.parkRowLocked(ctx, existing, appID); err != nil {
					return 0, err
				}
			}
			if !colliding.Enabled {
				if _, err := m.repo.SetEnabled(ctx, colliding.ID, true); err != nil {
					return 0, err
				}
			}
			return colliding.ID, nil
		}
	}

	if existing != nil {
		if existing.Target == target && existing.Port == port {
			if !existing.Enabled {
				if _, err := m.repo.SetEnabled(ctx, existing.ID, true); err != nil {
					return 0, err
				}
			}
			return existing.ID, nil
		}
		if _, err := m.repo.UpdateTarget(ctx, existing.ID, port, target, true); err != nil {
			return 0, err
		}
		return existing.ID, nil
	}

	row := &port_forward_entity.PortForward{
		Port:    port,
		Name:    name,
		Target:  target,
		Enabled: true,
	}
	if err := m.repo.Create(ctx, row); err != nil {
		return 0, err
	}
	return row.ID, nil
}

func (m *AppMapper) Sync(ctx context.Context, appID string, port int) error {
	if m == nil || m.repo == nil {
		return nil
	}
	appID = strings.TrimSpace(appID)
	if appID == "" || port <= 0 || port > 65535 {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	name := AppPortForwardName(appID)
	target := fmt.Sprintf("http://127.0.0.1:%d", port)

	rows, err := m.repo.List(ctx)
	if err != nil {
		return err
	}
	var existing *port_forward_entity.PortForward
	var colliding *port_forward_entity.PortForward
	for _, r := range rows {
		if r == nil {
			continue
		}
		if r.Name == name {
			existing = r
		} else if r.Target == target {
			colliding = r
		}
	}
	// 不存在映射时绝不隐式创建，遵守 apphost.Mapper 契约。
	if existing == nil {
		return nil
	}
	if colliding != nil {
		if otherAppID, isApp := AppIDFromPortForwardName(colliding.Name); isApp {
			if _, err := m.repo.UpdateTarget(ctx, colliding.ID, 0, ParkedAppTarget(otherAppID), false); err != nil {
				return err
			}
		} else {
			// 目标被用户手动映射占用时无法把应用映射迁入同一目标，保持泊位即可。
			return m.parkRowLocked(ctx, existing, appID)
		}
	}
	if existing.Target == target && existing.Port == port && existing.Enabled {
		return nil
	}
	_, err = m.repo.UpdateTarget(ctx, existing.ID, port, target, true)
	return err
}

func (m *AppMapper) Suspend(ctx context.Context, appID string) error {
	if m == nil || m.repo == nil {
		return nil
	}
	appID = strings.TrimSpace(appID)
	if appID == "" {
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
			if err := m.parkRowLocked(ctx, r, appID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *AppMapper) parkRowLocked(ctx context.Context, row *port_forward_entity.PortForward, appID string) error {
	parked := ParkedAppTarget(appID)
	if !row.Enabled && row.Port == 0 && row.Target == parked {
		return nil
	}
	_, err := m.repo.UpdateTarget(ctx, row.ID, 0, parked, false)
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
