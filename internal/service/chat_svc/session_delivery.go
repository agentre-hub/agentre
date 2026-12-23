package chat_svc

import (
	"context"
	"errors"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
)

// SessionDelivery 答这条会话运行中能用哪些送达方式(ipc.SessionDeliveryPort)。
//
// 在另一台设备上跑的会话问那台设备,只用本机已开着的那条连接:查能力不拨号。没有连接时按
// 这个后端通常的情况答 —— 两端协议版本相同,答法来自同一份代码。
func (s *chatSvc) SessionDelivery(ctx context.Context, sess *chat_entity.Session, bt engine_profile_entity.BackendType) agentruntime.DeliveryProfile {
	local := agentruntime.RuntimeFor(bt)
	if !remote_device_svc.TargetsAnotherMachine(sess.ExecDeviceFingerprint) {
		return agentruntime.DeliveryProfileOf(local, sess.ID)
	}
	deviceID, ok := localPairedDeviceID(ctx, sess.ExecDeviceFingerprint)
	if !ok {
		return agentruntime.DeliveryProfileOf(local, 0)
	}
	rt := s.peekRemoteRuntime(deviceID)
	if rt == nil {
		return agentruntime.DeliveryProfileOf(local, 0)
	}
	profile, err := rt.SessionDeliveryProfile(ctx, sess.ID, bt)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.SessionDelivery: ask the executing device failed",
			zap.Int64("sessionId", sess.ID), zap.Int64("deviceId", deviceID), zap.Error(err))
	}
	return profile
}

// PeerSessionDelivery 是 SessionDelivery 的对端入口;本机不认识这条对话时按这个后端通常的情况答。
func (s *chatSvc) PeerSessionDelivery(ctx context.Context, conversationID string, bt engine_profile_entity.BackendType) (agentruntime.DeliveryProfile, error) {
	usual := agentruntime.DeliveryProfileOf(agentruntime.RuntimeFor(bt), 0)
	sessionID, err := ResolvePeerConversation(ctx, conversationID)
	if errors.Is(err, ErrPeerSessionNotFound) {
		return usual, nil
	}
	if err != nil {
		return agentruntime.DeliveryProfile{}, err
	}
	sess, err := chat_repo.Session().Find(ctx, sessionID)
	if err != nil {
		return agentruntime.DeliveryProfile{}, err
	}
	if sess == nil {
		return usual, nil
	}
	return s.SessionDelivery(ctx, sess, bt), nil
}
