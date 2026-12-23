// Module github.com/agentre-hub/agentre/pkg/pluginspec 解析并校验插件、应用与市场索引的
// 清单，供桌面端、agentred 与 agentre-server 共用，使三端对同一个目录得出相同的结论。
//
// 它依赖兄弟 module pkg/syncwire（清单规范化后的同步形状）。下面的 replace 只在本仓库
// 里生效，消费方会忽略它，因此 require 必须指向一个已推送、含有所需类型的真实版本：
// 改用了 syncwire 的新类型，就要在那次提交推送后把这里的版本一起升上去。
module github.com/agentre-hub/agentre/pkg/pluginspec

go 1.27.4

require (
	github.com/agentre-hub/agentre/pkg/syncwire v0.0.0-20261222151641-a1720729bdfa
	gopkg.in/yaml.v3 v3.0.1
)

replace github.com/agentre-hub/agentre/pkg/syncwire => ../syncwire
