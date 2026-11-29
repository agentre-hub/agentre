package remote_device_watcher_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

//go:generate mockgen -source ports.go -destination mock_remote_device_watcher_svc/mock_ports.go

// DaemonDialPort 与 remote_device_svc.DaemonDialPort 同语义,watcher_svc 单独声明
// 以走自己的 consumer-side interface(避免反向依赖)。生产实现是同一份。
type DaemonDialPort interface {
	Open(ctx context.Context, args OpenArgs) (client.ProtobufConnection, error)
}

// OpenArgs 复用 remote_device_svc 的 ConnectArgs 字段集。watcher 单独命名是为了
// 防止跨包字段漂移时被静默打中。生产 adapter 把这两个结构互相平铺。
type OpenArgs struct {
	// DeviceID 是被探活的那一行;适配器用它记下直连赢下的地址(RecordDirectSuccess)。
	DeviceID                  int64
	URL                       string
	TLSMode                   string
	TLSCertPEM                string
	DeviceFingerprint         string
	DeviceToken               string
	ExpectedDaemonFingerprint devicefp.Carrier

	// AccountDirect 标记「来自账号的直连」行(PairedAgentred.IsAccountDirect)。这类行的
	// 钥匙串槽里放的是本地直连凭据而不是配对令牌,所以 DeviceToken 恒空、凭据在
	// DirectCredential(槽为空时也为空);DirectURLs 是账号下发的全部地址,TLSCertPEM
	// 是固定校验用的证书。
	AccountDirect    bool
	DirectURLs       []string
	DirectCredential string
}

// KeychainPort 抽象 OS keychain 读取(与 remote_device_svc.KeychainPort 同语义)。
type KeychainPort interface {
	Get(account string) (string, error)
}

// PairedAgentredReader 是 watcher 需要的 repo 子集(读+写 last_seen)。
type PairedAgentredReader interface {
	List(ctx context.Context) ([]*paired_agentred_entity.PairedAgentred, error)
	Get(ctx context.Context, id int64) (*paired_agentred_entity.PairedAgentred, error)
	UpdateLastSeen(ctx context.Context, id int64, lastSeenAtMs int64, lastError string) error
}

// Emitter 把状态变更推给上层(生产是 Wails EventsEmit,单测是 spy)。
type Emitter interface {
	Emit(payload StateEvent)
}

// EmitterFunc 适配 func 风格 emitter。
type EmitterFunc func(payload StateEvent)

func (f EmitterFunc) Emit(p StateEvent) { f(p) }

// StateEvent 是 watcher → 前端的事件 payload(JSON 序列化通过 Wails)。
type StateEvent struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Online     bool   `json:"online"`
	LastSeenAt int64  `json:"lastSeenAt"`
	LastError  string `json:"lastError"`
}

// EventName 是 Wails event 通道名,前端 EventsOn 用同名订阅。
const EventName = "remote.device.state"

// ProviderSummary mirrors remote_device_svc.ProviderSummary so the watcher
// package stays free of a direct dependency on remote_device_svc.
type ProviderSummary struct {
	Key             string         `json:"key"`
	Name            string         `json:"name"`
	Type            string         `json:"type"`
	DefaultModelKey string         `json:"defaultModelKey,omitempty"`
	Models          []ModelSummary `json:"models,omitempty"`
}

// ModelSummary mirrors remote_device_svc.ModelSummary（非敏感模型摘要）。
type ModelSummary struct {
	Key     string `json:"key"`
	ModelID string `json:"modelId"`
	Name    string `json:"name,omitempty"`
	Enabled bool   `json:"enabled"`
}

// ProviderRecorder is the narrow interface watcher calls after each successful
// health.ping to stash the daemon's provider list and capability bits.
// Production implementation is remote_device_svc.RemoteDeviceSvc; tests may
// inject a spy or nil (no-op).
type ProviderRecorder interface {
	RecordDeviceProviders(deviceID int64, ps []ProviderSummary)
	// RecordDeviceCapabilities 记下 daemon 公布的 llm-model-target-v1 能力位（决策 11），
	// 桌面端据此决定是否允许选择远端 fixed-model。
	RecordDeviceCapabilities(deviceID int64, caps []string)
	// RecordDeviceBuild 记下 daemon 自报的版本号与短 commit（决策 4），设备行据此
	// 显示真版本、判定要不要出「可升级」弱徽标。commit 为空串 = 非发布构建（决策 5）。
	RecordDeviceBuild(deviceID int64, version, commit string)
	// RecordDeviceOS 记下 daemon 自报的系统(GOOS/GOARCH);未登录账号时设备行据此显示
	// 系统。旧 daemon 不报 = 空串,照记不误(不留着上一次的值)。
	RecordDeviceOS(deviceID int64, os string)
}
