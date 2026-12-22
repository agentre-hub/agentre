package engine_profile_svc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strconv"
	"sync"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// ListCLIModelsResponse 的 Error 保留 CLI 原始错误，供手输与重试状态展示。
type ListCLIModelsResponse struct {
	Models           []agentruntime.CLIModel `json:"models"`
	EffectiveValue   string                  `json:"effectiveValue"`
	EffectiveModelID string                  `json:"effectiveModelId"`
	Error            string                  `json:"error"`
}

type cliModelCacheEntry struct {
	mu      sync.Mutex
	config  [32]byte
	catalog *agentruntime.CLIModelCatalog
}

// ListEngineProfileCLIModelsRequest 查询引擎配置在某台设备上的 CLI 目录。Device 空 = 本机。
type ListEngineProfileCLIModelsRequest struct {
	EngineProfileID int64            `json:"engineProfileId"`
	Device          devicefp.Carrier `json:"device"`
	Refresh         bool             `json:"refresh"`
}

// ListEngineProfileCLIModels 查一份引擎配置的 CLI 模型目录（决策 10）：配置没有设备，
// 目录按「配置摊成的视图 × 执行它的设备上这种运行时的
// CLI 路径（device_cli_paths）」查，设备在远端时走远端查询。会话钉住的配置可能已被软删，
// 仍按它最后的设置作答。
func (s *engineDeviceSvc) ListEngineProfileCLIModels(ctx context.Context, req *ListEngineProfileCLIModelsRequest) (*ListCLIModelsResponse, error) {
	if req == nil || req.EngineProfileID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	profile, err := engine_profile_repo.EngineProfile().FindAnyStatus(ctx, req.EngineProfileID)
	if err != nil {
		return nil, err
	}
	if profile == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileNotFound)
	}
	backend := *engine_profile_entity.NewBackend(profile, req.Device)
	// 视图把行身份清零了；缓存键与日志按这条配置自己的 id。
	backend.ID = profile.ID
	if backend.CLIPath, err = pinnedCLIPath(ctx, backend.Type, req.Device); err != nil {
		return nil, err
	}
	return s.queryCLIModels(ctx, backend, req.Refresh), nil
}

// pinnedCLIPath 读用户在一台设备上给某种运行时固定的 CLI 路径（device_cli_paths）；
// device 空 = 本机，没固定过为空串。
func pinnedCLIPath(ctx context.Context, runtimeType string, device devicefp.Carrier) (string, error) {
	if device == "" {
		if rds := remote_device_svc.Default(); rds != nil {
			if fp, err := rds.DeviceFingerprint(); err == nil {
				device = fp
			}
		}
	}
	if device == "" {
		return "", nil
	}
	row, err := device_pref_repo.CLIPath().Find(ctx, runtimeType, device)
	if err != nil || row == nil {
		return "", err
	}
	return row.CLIPath, nil
}

// queryCLIModels 查询并缓存 CLI 目录：backend 已带上执行设备与该设备上的 CLI 路径。
// 缓存键是设备与配置 id，配置指纹变化时重新查询。
func (s *engineDeviceSvc) queryCLIModels(ctx context.Context, backend engine_profile_entity.Backend, refresh bool) *ListCLIModelsResponse {
	response := &ListCLIModelsResponse{Models: []agentruntime.CLIModel{}}
	remote := remote_device_svc.TargetsAnotherMachine(backend.DeviceFingerprint)
	querier := s.cliModelQuerier
	if remote {
		querier = s.remoteCLIModelQuerier
		if querier == nil {
			querier = remoteCLIModelQuerier{}
		}
	}
	if querier == nil {
		querier, _ = agentruntime.RuntimeFor(engine_profile_entity.BackendType(backend.Type)).(agentruntime.CLIModelQuerier)
	}
	if querier == nil {
		response.Error = "CLI model discovery is not supported for this backend yet"
		return response
	}
	key := string(backend.DeviceFingerprint) + "/" + strconv.FormatInt(backend.ID, 10)
	raw, _ := json.Marshal(backend)
	config := sha256.Sum256(raw)
	value, _ := s.cliModels.LoadOrStore(key, &cliModelCacheEntry{})
	entry := value.(*cliModelCacheEntry)
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if refresh || entry.config != config {
		entry.catalog = nil
	}
	if entry.catalog == nil {
		queryCtx, cancel := context.WithTimeout(ctx, agentruntime.CLIModelQueryTimeout)
		defer cancel()
		catalog, err := querier.QueryCLIModels(queryCtx, agentruntime.CLIModelQueryRequest{Backend: &backend})
		if err != nil {
			logger.Ctx(ctx).Warn("engine_profile_svc.queryCLIModels: CLI query failed", zap.Int64("engineProfileId", backend.ID), zap.Error(err))
			response.Error = err.Error()
			return response
		}
		catalog.Models = slices.Clone(catalog.Models)
		entry.catalog = &catalog
		entry.config = config
	}
	response.Models = append(response.Models, entry.catalog.Models...)
	response.EffectiveValue = entry.catalog.EffectiveValue
	response.EffectiveModelID = entry.catalog.EffectiveModelID
	return response
}
