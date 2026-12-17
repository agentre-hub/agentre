// Module github.com/agentre-hub/agentre/pkg/gitkit 封装面向系统 git 二进制的只读查询、
// 无工作区合并与远端同步原语，供桌面端、agentred 守护进程与 agentre-server 共用。
//
// 它作为独立嵌套 module 存在，保持零第三方依赖（仅依赖 Go 标准库），使 agentre-server
// 可以直接按版本引用而不引入桌面端主 module。
module github.com/agentre-hub/agentre/pkg/gitkit

go 1.26
