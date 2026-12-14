package apphost

import "context"

// Records 是宿主提供的应用记录持久化端口（桌面端落在 SQLite，agentred 落在 state.json）。
type Records interface {
	List(ctx context.Context) ([]Record, error)
	Save(ctx context.Context, rec Record) error
	Delete(ctx context.Context, appID string) error
}

// SecretStore 是宿主提供的应用密钥存储端口。
// 密钥值永不进入 Record、日志、状态快照或接口返回值。
type SecretStore interface {
	Get(appID, key string) (string, bool, error)
	Set(appID, key, value string) error
	Delete(appID, key string) error
	Keys(appID string) ([]string, error)
}

// IdentityIssuer 为运行中的应用签发和收回专用身份环境变量
// （例如 AGENTRE_CTL_ENDPOINT、AGENTRE_CTL_TOKEN）。
type IdentityIssuer interface {
	Issue(appID string) ([]string, error)
	Revoke(appID string)
}

// Mapper 维护应用本机端口到端口转发映射的关系，供控制台打开与分享复用。
type Mapper interface {
	Ensure(ctx context.Context, appID string, port int) (int64, error)
	// Sync 仅在应用已存在端口映射且目标端口变化（或处于泊位停用）时就地恢复到新端口；不存在映射时绝不创建。
	Sync(ctx context.Context, appID string, port int) error
	// Suspend 在应用离开 running 状态时把已有映射就地泊位（停用并改写为不可拨号的占位目标），
	// 防止端口被其他进程复用后经由分享链接暴露出去，同时保留原映射 ID 供下次启动恢复。
	Suspend(ctx context.Context, appID string) error
	Remove(ctx context.Context, appID string) error
}
