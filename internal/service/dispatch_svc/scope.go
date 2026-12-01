package dispatch_svc

import (
	"context"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func millis(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

func (s *dispatchSvc) ResolveLocalCommandScope(ctx context.Context, req *ScopeRequest) (*CommandScope, error) {
	sess, err := s.scopeSession(ctx, req)
	if err != nil {
		return nil, err
	}
	place, err := s.SessionPlace(ctx, sess)
	if err != nil {
		return nil, err
	}
	pairedID, err := s.pairedID(ctx, place.Device)
	if err != nil {
		return nil, err
	}
	if place.Device != "" && pairedID <= 0 {
		return nil, i18n.NewError(ctx, code.EngineProfileInvalidDevice)
	}
	cwd, err := s.SessionCwd(ctx, sess, place.Device)
	if err != nil {
		return nil, err
	}
	return &CommandScope{DeviceID: place.Device, Cwd: cwd}, nil
}

func (s *dispatchSvc) ResolveSessionWorkspace(ctx context.Context, sessionID int64) (int64, string, error) {
	if sessionID <= 0 {
		return 0, "", i18n.NewError(ctx, code.InvalidParameter)
	}
	sess, err := s.findSession(ctx, sessionID)
	if err != nil {
		return 0, "", err
	}
	place, err := s.SessionPlace(ctx, sess)
	if err != nil {
		return 0, "", err
	}
	pairedID, err := s.pairedID(ctx, place.Device)
	if err != nil {
		return 0, "", err
	}
	// 远端会话没在本机配对时直接报错，不回落本机 —— 那会拿远端机器上的路径去列本机文件。
	if place.Device != "" && pairedID <= 0 {
		return 0, "", i18n.NewError(ctx, code.RemoteDeviceNotFound)
	}
	cwd, err := s.SessionCwd(ctx, sess, place.Device)
	if err != nil {
		return 0, "", err
	}
	return pairedID, cwd, nil
}

// scopeSession 已有会话取库里那一行；预会话只构造值对象，不建会话。
func (s *dispatchSvc) scopeSession(ctx context.Context, req *ScopeRequest) (*chat_entity.Session, error) {
	if req == nil || req.SessionID < 0 || req.AgentID < 0 || req.ProjectID < 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if req.SessionID > 0 {
		if req.AgentID != 0 || req.ProjectID != 0 {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		return s.findSession(ctx, req.SessionID)
	}
	if req.AgentID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	return &chat_entity.Session{AgentID: req.AgentID, ProjectID: req.ProjectID}, nil
}

func (s *dispatchSvc) findSession(ctx context.Context, id int64) (*chat_entity.Session, error) {
	sess, err := s.Sessions.Find(ctx, id)
	if err != nil {
		return nil, operationFailed(ctx, err, zap.Int64("sessionId", id))
	}
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	return sess, nil
}

// pairedID 交回 device 在本机配对表里的行号；本机、没配对都是 0，读不出配对表报错。
func (s *dispatchSvc) pairedID(ctx context.Context, device devicefp.Carrier) (int64, error) {
	if device == "" {
		return 0, nil
	}
	paired, err := s.Devices.Paired(ctx)
	if err != nil {
		return 0, operationFailed(ctx, err)
	}
	for _, d := range paired {
		if d.Fingerprint == device {
			return d.ID, nil
		}
	}
	return 0, nil
}
