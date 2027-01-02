package sync_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// accountFirst 是「登录前在本机填的，账号里已有同一条时以账号的为准」的对象类型（只有
// 自定义单价）。「同一条」按账号内自然键认，两边的同步标识不同。
//
// 别的类型登录时先认领、先上行，再下行。这类对象照那个次序走，本机那条会在 server 上按
// 「后到者胜」盖掉账号的，所以它们换一个次序：先完整拉一遍账号，撞键的由 adapter.apply 让
// 本机那一行改成账号的，剩下的才认领、上行（claimAccountFirst）。
//
// 登录之后在本机做的修改不受影响：它在出站队列里，照常以最后一次为准。
type accountFirst interface {
	// localTwin 是本机占着 in 的自然键、同步标识却不同的那一行；没有时返回空串。
	localTwin(ctx context.Context, in *inbound) (string, error)
}

// heldByQueuedEdit 报告 in 是不是撞上了本机一条还没上行的修改（请求在路上时用户又改了它，或上行
// 一直不通）。撞上就先不落地：那条修改更晚，落地会把它盖掉，随后上行的也就成了别人的那一份。
// 它上行之后 server 按基版本判冲突、交回被盖掉的那一版，in 在暂缓队列里随之过时；万一没推成，
// in 还在那里等着。
func (s *service) heldByQueuedEdit(ctx context.Context, accountID int64, ad adapter, in *inbound) (bool, error) {
	if !s.snapshotWins {
		queued, err := syncqueue_repo.OutboundQueue().ExistsForEntity(ctx, accountID, in.Kind, in.SyncID)
		if err != nil || queued {
			return queued, err
		}
	}
	kind, ok := ad.(accountFirst)
	if !ok {
		return false, nil
	}
	twin, err := kind.localTwin(ctx, in)
	if err != nil || twin == "" {
		return false, err
	}
	return syncqueue_repo.OutboundQueue().ExistsForEntity(ctx, accountID, in.Kind, twin)
}

// tombstoneHeldByQueuedEdit 是 heldByQueuedEdit 对删除的那一半：先删的话，用户那份内容既上不了行、
// 也进不了「没能同步的改动」。等它上行被 server 以「已删除」拒掉，删除与留存一起落实
// （acceptRemoteTombstone）。本机也删了它、或它是带密钥的对象（setAsideEdits）时不用等。
func (s *service) tombstoneHeldByQueuedEdit(ctx context.Context, accountID int64, in *inbound, found bool) (bool, error) {
	if !found || s.snapshotWins || carriesKey(in.Kind) {
		return false, nil
	}
	queued, err := syncqueue_repo.OutboundQueue().ExistsForEntity(ctx, accountID, in.Kind, in.SyncID)
	if err != nil || !queued {
		return false, err
	}
	out, err := s.adapters[in.Kind].load(ctx, in.SyncID)
	return out != nil, err
}

// claimAccountFirst 认领账号里没有的那些行并当场上行。**只能排在一次完整的下行之后**：没拉全
// 就认领，等于没跟账号比对过。
func (s *service) claimAccountFirst(ctx context.Context, accountID int64, origin devicefp.LastWriter) error {
	claimed := 0
	for _, kind := range syncKinds {
		if _, ok := s.adapters[kind].(accountFirst); !ok {
			continue
		}
		n, err := s.claimKind(ctx, kind, accountID)
		if err != nil {
			return err
		}
		claimed += n
	}
	if claimed == 0 {
		return nil
	}
	logger.Ctx(ctx).Debug("sync_svc.claimAccountFirst: uploading rows the account does not have",
		zap.Int("count", claimed))
	return s.flush(ctx, accountID, origin)
}
