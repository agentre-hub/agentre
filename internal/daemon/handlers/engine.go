package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/daemon/syncgate"
	"github.com/agentre-hub/agentre/internal/pkg/cliprober"
	"github.com/agentre-hub/agentre/internal/pkg/llmurl"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// EngineProviderPort 交出「这个 providerKey + modelKey 指向哪个上游」。
//
// 它是端口而不是直接读 StatePort,因为两种执行端的供应商配置**不在同一处**:
// agentred 存在 daemon state 里,桌面端存在库里(llm_provider_svc)。engine.test 的
// 其余部分 —— 探测、计时,以及「未配置」与「上游失败」这两句话 —— 两侧必须逐字
// 相同(控制台把 message 原样显示给用户),所以那一段留在这里共用,只有取配置这一跳
// 换成端口。
//
// ok=false 表示「没配好」而不是出错:找不到、未启用、没有默认模型,在调用方眼里
// 都是同一件事 —— 去把它配上。
type EngineProviderPort interface {
	ProviderAndModel(ctx context.Context, providerKey, modelKey string) (llmurl.Provider, string, bool)
}

// ProviderCredential is the key (and, when the lease names one, the endpoint)
// an account provider runs with. Secret — never log or return it.
type ProviderCredential struct {
	APIKey  string
	BaseURL string
}

// ProviderCredentialPort hands out an account provider's credential for one
// purpose (syncwire.LeasePurpose*): agentred's state holds account providers as
// metadata only, so their key comes from an in-memory lease. It fails with an
// error wrapping rpcerror.ErrProviderLeaseUnavailable when none can be had.
type ProviderCredentialPort interface {
	ProviderCredential(ctx context.Context, providerKey, purpose string) (ProviderCredential, error)
}

// EngineDeps supplies the daemon-local capabilities used by engine RPCs.
type EngineDeps struct {
	State StatePort
	// Credentials 给 state 里账号供应商的 key(租约);本机添加的供应商自带 key 不经它。
	// nil = 账号供应商一律拿不到 key。
	Credentials ProviderCredentialPort
	// AccountRefusal 交回「与 server 的同步版本不一致」这条稳定错误,没有就是 nil。那时
	// state 里查不到账号供应商,答「没配好」会让人去查配置。nil = 从不拒绝。
	AccountRefusal func() error
	// Providers 不给时按 State 兜底(agentred 的装配),与 ScanAllCLIs 同一条规矩。
	Providers   EngineProviderPort
	HTTPClient  llmurl.HTTPDoer
	ScanAllCLIs func() []cliprober.CLIProbeResult
}

// EngineHandlers groups the engine.* RPC methods. It only reads credentials
// from daemon state; none of its response types contain a provider credential.
type EngineHandlers struct {
	state       StatePort
	stateSource stateProviders
	providers   EngineProviderPort
	// stateBacked: 供应商取自 daemon state(agentred)。桌面注入自己的端口时,
	// 「不在快照里」没有意义,保持原来的 OK:false 话术。
	stateBacked bool
	probes      *llmurl.Client
	scanAllCLIs func() []cliprober.CLIProbeResult
}

// NewEngineHandlers constructs the engine RPC handlers.
func NewEngineHandlers(deps EngineDeps) *EngineHandlers {
	scan := deps.ScanAllCLIs
	if scan == nil {
		scan = cliprober.ScanAllCLIs
	}
	fallback := stateProviders{state: deps.State, credentials: deps.Credentials, refusal: deps.AccountRefusal}
	providers := deps.Providers
	stateBacked := providers == nil
	if providers == nil {
		providers = fallback
	}
	return &EngineHandlers{
		state:       deps.State,
		stateSource: fallback,
		providers:   providers,
		stateBacked: stateBacked,
		probes:      llmurl.NewClient(deps.HTTPClient),
		scanAllCLIs: scan,
	}
}

// EngineTestParams is the engine.test request payload.
type EngineTestParams struct {
	ProviderKey string `json:"providerKey"`
	ModelKey    string `json:"modelKey,omitempty"`
}

// EngineTestResult is the privacy-safe engine.test response.
type EngineTestResult struct {
	OK        bool   `json:"ok"`
	Message   string `json:"message"`
	LatencyMs *int64 `json:"latencyMs,omitempty"`
}

// EngineDiscoverParams is the engine.discover request payload.
type EngineDiscoverParams struct {
	ProviderKey string `json:"providerKey"`
}

// EngineModel is one privacy-safe discovered model.
type EngineModel struct {
	ModelID string `json:"modelId"`
	Name    string `json:"name"`
}

// EngineDiscoverResult is the engine.discover response.
type EngineDiscoverResult struct {
	Models []EngineModel `json:"models"`
}

// EngineScanItem is one privacy-safe CLI scan result.
type EngineScanItem struct {
	BackendType string `json:"backendType"`
	Status      string `json:"status"`
}

// EngineScanResult is the engine.scan response.
type EngineScanResult struct {
	Items []EngineScanItem `json:"items"`
}

// Test runs one minimal upstream request using the provider held in daemon
// state. Provider and model keys are inputs only and never occur in the result.
func (h *EngineHandlers) Test(ctx context.Context, params EngineTestParams) (EngineTestResult, error) {
	if h.stateBacked {
		// 账号供应商只差一份租约时,与「没配好」分开报:稍后账号服务器连上就好了;版本不一致
		// 再另外报。
		_, err := h.stateSource.provider(ctx, params.ProviderKey, syncwire.LeasePurposeTest)
		if refusal := providerKeyRefusal(err); refusal != nil {
			return EngineTestResult{}, refusal
		}
	}
	provider, modelID, ok := h.providers.ProviderAndModel(withPurpose(ctx, syncwire.LeasePurposeTest), params.ProviderKey, params.ModelKey)
	if !ok {
		if h.stateBacked {
			if _, err := h.stateSource.lookup(params.ProviderKey); err != nil {
				return EngineTestResult{}, missingProvider(err)
			}
		}
		return EngineTestResult{OK: false, Message: "provider or model is not configured"}, nil
	}
	started := time.Now()
	err := h.probes.Test(ctx, provider, modelID)
	latencyMs := time.Since(started).Milliseconds()
	result := EngineTestResult{LatencyMs: &latencyMs}
	if err != nil {
		result.Message = err.Error()
		return result, nil //nolint:nilerr // upstream failure is returned as the caller-visible OK:false probe result
	}
	result.OK = true
	result.Message = "connection succeeded"
	return result, nil
}

// Discover lists the upstream models for a provider held in daemon state.
func (h *EngineHandlers) Discover(ctx context.Context, params EngineDiscoverParams) (EngineDiscoverResult, error) {
	provider, err := h.stateSource.provider(ctx, params.ProviderKey, syncwire.LeasePurposeDiscover)
	if err != nil {
		if refusal := providerKeyRefusal(err); refusal != nil {
			return EngineDiscoverResult{}, refusal
		}
		if _, err := h.stateSource.lookup(params.ProviderKey); err != nil {
			return EngineDiscoverResult{}, missingProvider(err)
		}
		return EngineDiscoverResult{}, errors.New("provider is not configured")
	}
	models, err := h.probes.Discover(ctx, provider)
	if err != nil {
		return EngineDiscoverResult{}, err
	}
	result := EngineDiscoverResult{Models: make([]EngineModel, 0, len(models))}
	for _, model := range models {
		result.Models = append(result.Models, EngineModel{ModelID: model.ModelID, Name: model.Name})
	}
	return result, nil
}

// Scan checks local CLI availability. Paths are deliberately discarded: the
// browser only receives recognized or unchecked status.
func (h *EngineHandlers) Scan(context.Context) (EngineScanResult, error) {
	probes := h.scanAllCLIs()
	items := make([]EngineScanItem, 0, len(probes))
	for _, probe := range probes {
		items = append(items, EngineScanItem{BackendType: probe.BackendType, Status: wireinbound.EngineScanStatus(probe.Found)})
	}
	return EngineScanResult{Items: items}, nil
}

// missingProvider 把「查不到这个供应商」换成过线的错误:版本不一致时原样报它,否则是「还没
// 同步到这台设备」—— 与「配置不完整」在调用方眼里是两件事,前者稍后重试即可。
func missingProvider(err error) error {
	if refusal := providerKeyRefusal(err); refusal != nil {
		return refusal
	}
	return rpcerror.ErrProviderMissing
}

// providerKeyRefusal 从错误链里取出「供应商在,只是此刻拿不到 key」的两条稳定错误:租约不可用、
// 同步版本不一致。都不是就是 nil。遇到它们不降级、不回退到别的供应商,原样报给发起方。
func providerKeyRefusal(err error) error {
	if mismatch := rpcerror.AsSyncVersionMismatch(err); mismatch != nil {
		return mismatch
	}
	if errors.Is(err, rpcerror.ErrProviderLeaseUnavailable) {
		return rpcerror.ErrProviderLeaseUnavailable
	}
	return nil
}

// purposeKey 把申请租约的用途带过 EngineProviderPort(它的签名不认用途)。
type purposeKey struct{}

func withPurpose(ctx context.Context, purpose string) context.Context {
	return context.WithValue(ctx, purposeKey{}, purpose)
}

func purposeFrom(ctx context.Context) string {
	if purpose, ok := ctx.Value(purposeKey{}).(string); ok && purpose != "" {
		return purpose
	}
	return syncwire.LeasePurposeTest
}

// stateProviders 是 agentred 这一侧的供应商来源:daemon state 里的元数据,key 来自本机
// 添加时给的那份或一份租约。
type stateProviders struct {
	state       StatePort
	credentials ProviderCredentialPort
	refusal     func() error
}

var errProviderNotConfigured = errors.New("provider is not configured")

// lookup 查一个供应商的元数据(账号快照或本机添加)。
func (h stateProviders) lookup(key string) (state.ProviderEntry, error) {
	key = strings.TrimSpace(key)
	if key == "" || h.state == nil {
		return state.ProviderEntry{}, errProviderNotConfigured
	}
	entry, found, err := syncgate.Find(h.refusal, func() (state.ProviderEntry, bool) {
		return h.state.Snapshot().LookupProvider(key)
	})
	if err == nil && !found {
		err = errProviderNotConfigured
	}
	return entry, err
}

func (h stateProviders) provider(ctx context.Context, key, purpose string) (llmurl.Provider, error) {
	key = strings.TrimSpace(key)
	entry, err := h.lookup(key)
	if err != nil {
		return llmurl.Provider{}, err
	}
	credential, err := ResolveProviderCredential(ctx, key, entry, purpose, h.credentials)
	if err != nil {
		return llmurl.Provider{}, err
	}
	if strings.TrimSpace(credential.APIKey) == "" {
		return llmurl.Provider{}, errProviderNotConfigured
	}
	return llmurl.Provider{Type: entry.Type, BaseURL: credential.BaseURL, APIKey: credential.APIKey}, nil
}

// ResolveProviderCredential is the one place agentred decides which key and
// endpoint a provider it found runs with: a provider added on this machine
// carries its own key; an account provider's comes from a lease (whose endpoint,
// when it names one, overrides the metadata's). The API key may come back empty
// for a local provider added without one — callers decide what that means. It
// fails with an error wrapping rpcerror.ErrProviderLeaseUnavailable when a lease
// cannot be had (credentials nil included).
func ResolveProviderCredential(ctx context.Context, key string, entry state.ProviderEntry, purpose string, credentials ProviderCredentialPort) (ProviderCredential, error) {
	if entry.Local {
		return ProviderCredential{APIKey: entry.APIKey, BaseURL: entry.BaseURL}, nil
	}
	if credentials == nil {
		return ProviderCredential{}, fmt.Errorf("provider %q: %w", key, rpcerror.ErrProviderLeaseUnavailable)
	}
	credential, err := credentials.ProviderCredential(ctx, key, purpose)
	if err != nil {
		return ProviderCredential{}, err
	}
	if credential.BaseURL == "" {
		credential.BaseURL = entry.BaseURL
	}
	return credential, nil
}

func (h stateProviders) ProviderAndModel(ctx context.Context, providerKey, modelKey string) (llmurl.Provider, string, bool) {
	provider, err := h.provider(ctx, providerKey, purposeFrom(ctx))
	if err != nil {
		return llmurl.Provider{}, "", false
	}
	entry, err := h.lookup(providerKey)
	if err != nil {
		return llmurl.Provider{}, "", false
	}
	meta := entry.LLMProviderMeta
	modelKey = strings.TrimSpace(modelKey)
	if modelKey == "" {
		modelKey = meta.DefaultModelKey
	}
	for _, model := range meta.Models {
		if model.ModelKey == modelKey && model.Enabled && strings.TrimSpace(model.ModelID) != "" {
			return provider, model.ModelID, true
		}
	}
	// A provider added locally with one Model string (no catalog) keeps its
	// executable configuration.
	if modelKey == "" && strings.TrimSpace(meta.Model) != "" {
		return provider, meta.Model, true
	}
	return llmurl.Provider{}, "", false
}
