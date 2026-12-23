package plugin_entity

// Preinstall 记录一个随产品附带的插件已经在这台设备上预装过：有这条记录就不再创建它。它不随插件行
// 或同步删除记录消失，停用、卸载后重启与升级因此都不会把插件装回来。
type Preinstall struct {
	ID         int64  `gorm:"column:id;primaryKey;autoIncrement"`
	PluginKey  string `gorm:"column:plugin_key;type:text;not null"`
	Createtime int64  `gorm:"column:createtime;type:bigint;not null;default:0"`
}

func (*Preinstall) TableName() string { return "plugin_preinstalls" }
