package bootstrap

// Step 是桌面端启动初始化的一步，由 InitWithProgress 在进入该步时上报。
// 取值是与前端约定的稳定字符串（启动页按它选文案）。
type Step string

const (
	// StepDataDir 解析数据目录、建日志目录、初始化配置与日志。
	StepDataDir Step = "dataDir"
	// StepDatabase 打开 SQLite 数据库。
	StepDatabase Step = "database"
	// StepKeychain 打开系统钥匙串。
	StepKeychain Step = "keychain"
	// StepMigrate 执行待执行的迁移；没有待执行的迁移时不上报。
	StepMigrate Step = "migrate"
	// StepServices 装配仓储、服务、账号同步与远端设备等其余部分。
	StepServices Step = "services"
)
