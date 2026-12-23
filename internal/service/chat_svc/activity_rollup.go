package chat_svc

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/activityrollup"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/projectsync"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// ActivityRollup 交出这台电脑上按 (天 × 维度组合) 的会话计数。
//
// 它是活跃统计上报在桌面端这一侧的取数口:回包里只有天、几个账号级标识和一个计数 ——
// 标题、cwd、对话内容一个字都不出去。那条边界是这个开关向用户承诺的东西,所以摊平在
// 这里一次做完(见 activityrollup.Aggregate 的入参类型),调用方拿不到原始会话行。
//
// sinceDay 是闭区间下界("YYYY-MM-DD",按 timeZone 切),空串 = 有多少给多少。回填不是
// 另一种模式,就是一次不带下界的调用。timeZone 由服务端给,解不开时落回 UTC。
//
// 三张查询表(Agent / 引擎配置 / 项目)各读一次就够:它们在一次上报里不会变,而下面是「每个
// Agent × 它的每条会话」两层循环,逐条回库就是几百次往返。
func (s *chatSvc) ActivityRollup(ctx context.Context, sinceDay, timeZone string) ([]activityrollup.Bucket, error) {
	agents, err := agent_repo.Agent().List(ctx)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	engineTypes, err := engineTypeByID(ctx)
	if err != nil {
		return nil, err
	}
	// 还没钉住引擎配置的会话(建好还没跑过一轮)按成员此刻生效的那份算,与会话头同一口径。
	effective, err := sessionengine.EffectiveAll(ctx, agents)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	projectSyncIDs, err := projectsync.ByProjectID(ctx)
	if err != nil {
		return nil, err
	}

	loc := activityrollup.Location(timeZone)

	agentByID := make(map[int64]*agent_entity.Agent, len(agents))
	for _, agent := range agents {
		if agent != nil {
			agentByID[agent.ID] = agent
		}
	}

	// 一条查询,而不是「每个 agent 各查一遍、每次不设上限」:统计问的是整台机器的
	// 会话,按 agent 分段取回来只是把同一张表读了 N 次。窗口下推到 SQL —— 界面问的
	// 通常只是最近 30 天,在内存里丢掉不要的那些等于为一张 30 天的图读三年的会话。
	sessions, err := chat_repo.Session().ListForRollup(ctx, activityrollup.DayStartMillis(sinceDay, loc))
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	sessions, err = s.sessionsReportedHere(ctx, sessions)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	items := make([]activityrollup.Activity, 0, len(sessions))
	for _, session := range sessions {
		if session == nil {
			continue
		}
		agent := agentByID[session.AgentID]
		if agent == nil {
			// Agent 档已经不在了:这条会话说不出 agent 身份,计进去只会得到一个空维度。
			continue
		}
		items = append(items, activityrollup.Activity{
			CreatedAt:     session.Createtime,
			LastMessageAt: session.LastMessageAt,
			// 本地自增 id 换成账号级同步标识:对端拿本机主键毫无用处。
			AgentSyncID:   agent.SyncID,
			BackendType:   sessionBackendType(session, effective[agent.ID], engineTypes),
			ProviderKey:   session.ProviderKey,
			ModelKey:      session.ModelKey,
			ProjectSyncID: projectSyncIDs[session.ProjectID],
		})
	}
	return activityrollup.Aggregate(items, loc, sinceDay), nil
}

// sessionsReportedHere 留下归这台桌面端向账号上报的会话(谁执行谁上报)。在本机执行的归本机。
// 派到别的机器上的,账本里有记录就照它第一笔记账时定下的归属(空 = 本机代报),与用量同一条
// 线;没有记录的(升级前建的、后端不报用量的)只能看那台机器此刻在不在本账号里:在就由它
// 自己报。判不出时报错,不交缺斤少两的数。
func (s *chatSvc) sessionsReportedHere(ctx context.Context, sessions []*chat_entity.Session) ([]*chat_entity.Session, error) {
	var self devicefp.Carrier
	here := make([]*chat_entity.Session, 0, len(sessions))
	var away []*chat_entity.Session
	for _, session := range sessions {
		if session == nil {
			continue
		}
		if session.ExecDeviceFingerprint != "" && self == "" {
			if self = s.ownFingerprint(); self == "" {
				return nil, errors.New("activity rollup: this device's fingerprint is unavailable")
			}
		}
		if session.ExecDeviceFingerprint == "" || session.ExecDeviceFingerprint == self {
			here = append(here, session)
			continue
		}
		away = append(away, session)
	}
	if len(away) == 0 {
		return here, nil
	}
	ids := make([]string, len(away))
	for i, session := range away {
		ids[i] = session.ConversationID
	}
	reporters, err := usage_svc.Report().FirstReporters(ctx, ids)
	if err != nil {
		return nil, err
	}
	var account map[devicefp.Carrier]bool
	for _, session := range away {
		reporter, booked := reporters[session.ConversationID]
		if !booked {
			if account == nil {
				if account, err = accountFingerprints(ctx); err != nil {
					return nil, err
				}
			}
			if account[session.ExecDeviceFingerprint] {
				continue
			}
		} else if reporter != "" {
			continue
		}
		here = append(here, session)
	}
	return here, nil
}

// accountFingerprints 读本账号此刻的设备清单。
func accountFingerprints(ctx context.Context) (map[devicefp.Carrier]bool, error) {
	srv := server_svc.Server()
	if srv == nil {
		return nil, errors.New("activity rollup: the account device list is unavailable")
	}
	devices, err := srv.ListDevices(ctx)
	if err != nil {
		return nil, fmt.Errorf("list account devices: %w", err)
	}
	out := make(map[devicefp.Carrier]bool, len(devices))
	for _, device := range devices {
		out[device.Fingerprint] = true
	}
	return out, nil
}

// sessionBackendType 会话的运行时类型:钉住了引擎配置就是那份的(被删了解出空串,如实留空 ——
// 空是「这条会话说不出后端类型」,不是某个默认后端);没钉住时是成员此刻生效的那份。
func sessionBackendType(sess *chat_entity.Session, effective *engine_profile_entity.EngineProfile, engineTypes map[int64]string) string {
	if sess.EngineProfileID > 0 {
		return engineTypes[sess.EngineProfileID]
	}
	if effective == nil {
		return ""
	}
	return effective.Type
}

// engineTypeByID 把引擎配置表压成 id → 运行时类型 的查询表。
func engineTypeByID(ctx context.Context) (map[int64]string, error) {
	profiles, err := engine_profile_repo.EngineProfile().List(ctx)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	out := make(map[int64]string, len(profiles))
	for _, p := range profiles {
		if p != nil {
			out[p.ID] = p.Type
		}
	}
	return out, nil
}
