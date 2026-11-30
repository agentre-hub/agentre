// Package sessionengine 回答「一条已有会话用哪份引擎配置」的只读那一半（spec 2026-11-25
// 决策 10：会话第一轮钉住设备与引擎配置，此后不再改变）。会话在哪台设备、哪个目录不归它管，
// 由 dispatch_svc 的 SessionPlace / SessionCwd 回答。
//
// 单开一个叶子包而不是留在 chat_svc：chat_svc 的轮次入口、它的只读读者（工具审批、提问
// 应答、ctl 详情、会话头）与 chat_svc/peerstream 交给账号对端的会话摘要要同一份口径，
// 而 peerstream 是 chat_svc 的叶子，反向 import 不成立（与 projectsync 同一理由）。
//
// 写的那一半（第一轮按派发结果钉住）在 chat_svc：只有起一轮的入口才派发、才写库。
package sessionengine

import (
	"context"

	"github.com/cago-frame/cago/pkg/i18n"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/svcerr"
	"github.com/agentre-hub/agentre/internal/repository/agent_backend_repo"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

var sessionEngineErrors = svcerr.Reporter{LogMessage: "chat_svc.sessionengine: operation failed", CallerSkip: 1}

func operationFailedWithCause(ctx context.Context, cause error, fields ...zap.Field) error {
	return sessionEngineErrors.OperationFailedWithCause(ctx, cause, fields...)
}

// EffectiveFunc 成员生效的引擎配置（成员自己引用的 › 部门链 › 账号默认，agent_svc 的那条
// 继承链）；无处可用时为 nil。
type EffectiveFunc func(ctx context.Context, a *agent_entity.Agent) (*agent_backend_entity.EngineProfile, error)

var effective EffectiveFunc

// RegisterEffective 由 bootstrap 接上 agent_svc 的生效解析。未注册时一律视为「没有生效的
// 引擎配置」。
func RegisterEffective(fn EffectiveFunc) { effective = fn }

// Effective 成员此刻生效的引擎配置；没有（或未接线）时为 nil。
func Effective(ctx context.Context, a *agent_entity.Agent) (*agent_backend_entity.EngineProfile, error) {
	if effective == nil || a == nil {
		return nil, nil
	}
	return effective(ctx, a)
}

// EffectiveBatchFunc 一批成员各自生效的引擎配置，按成员 id 索引；无处可用的成员不在结果里。
// 读取次数与成员数无关（ListAgents 的 SQL 条数不随 agent 数增长）。
type EffectiveBatchFunc func(ctx context.Context, agents []*agent_entity.Agent) (map[int64]*agent_backend_entity.EngineProfile, error)

var effectiveBatch EffectiveBatchFunc

// RegisterEffectiveBatch 由 bootstrap 接上 department_svc 的批量生效解析。
func RegisterEffectiveBatch(fn EffectiveBatchFunc) { effectiveBatch = fn }

// EffectiveAll 一批成员各自生效的引擎配置。接了批量口就一次解析；没接时逐个走 Effective
// （单测与未装配的宿主）。
func EffectiveAll(ctx context.Context, agents []*agent_entity.Agent) (map[int64]*agent_backend_entity.EngineProfile, error) {
	if effectiveBatch != nil {
		return effectiveBatch(ctx, agents)
	}
	out := make(map[int64]*agent_backend_entity.EngineProfile, len(agents))
	for _, a := range agents {
		p, err := Effective(ctx, a)
		if err != nil {
			return nil, err
		}
		if a != nil && p != nil {
			out[a.ID] = p
		}
	}
	return out, nil
}

// View 把一份引擎配置摊成这一轮执行用的后端视图：设置全取自配置，设备是会话落在的那台
// （空 = 本机）。视图不是哪张表的一行（ID 为零），CLI 路径属于设备设置，由执行
// 入口按（运行时, 设备）另行补上。
func View(p *agent_backend_entity.EngineProfile, device devicefp.Carrier) *agent_backend_entity.AgentBackend {
	be := p.AsBackend()
	if be == nil {
		return nil
	}
	be.DeviceFingerprint = device
	return be
}

// Pinned 已钉住的会话用的引擎配置；ok=false 表示还没钉（第一轮由派发决定）。钉住的是那份配置
// 此刻的设置，被删的按最后的设置。
func Pinned(ctx context.Context, sess *chat_entity.Session) (*agent_backend_entity.EngineProfile, bool, error) {
	if !sess.Pinned() {
		return nil, false, nil
	}
	profile, err := agent_backend_repo.EngineProfile().FindAnyStatus(ctx, sess.EngineProfileID)
	if err != nil {
		return nil, false, operationFailedWithCause(ctx, err,
			zap.Int64("sessionId", sess.ID), zap.Int64("engineProfileId", sess.EngineProfileID))
	}
	if profile == nil {
		return nil, false, i18n.NewError(ctx, code.EngineProfileNotFound)
	}
	return profile, true, nil
}

// ForSession 会话的引擎配置，给只读的读者：已钉住就是钉住的那份；还没钉（建好还没跑过第一轮
// 的会话）时是成员此刻生效的那份。都没有时为 nil。
func ForSession(ctx context.Context, sess *chat_entity.Session, a *agent_entity.Agent) (*agent_backend_entity.EngineProfile, error) {
	profile, ok, err := Pinned(ctx, sess)
	if err != nil || ok {
		return profile, err
	}
	return Effective(ctx, a)
}
