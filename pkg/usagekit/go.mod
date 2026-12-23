// Module github.com/agentre-hub/agentre/pkg/usagekit 是 token 用量的共用规则:模型名整理与
// 系列匹配、取价算账、上下文长度、按日与维度分桶,供桌面端、agentred 守护进程与
// agentre-server 共用。同一账号、同一月份,各端必须算出相同的数字,因此规则只有这一份。
//
// 它作为独立嵌套 module 存在,保持零第三方依赖(仅依赖 Go 标准库),使 agentre-server
// 可以直接按版本引用而不引入桌面端主 module。它不带内置模型数据,也不碰数据库与界面。
module github.com/agentre-hub/agentre/pkg/usagekit

go 1.26
