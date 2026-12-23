// Package syncwiretest 是 syncwire 契约的共用样例:桌面端、agentred 与 agentre-server 用同一批
// 字节验证各自的编解码。
package syncwiretest

import _ "embed"

// ModelCatalog 是一份完整的 syncwire.ModelCatalog 应答(信封里的 data)。
//
//go:embed testdata/model_catalog.json
var ModelCatalog string

// ModelCatalogUnchanged 是请求带着当前版本号时的应答。
//
//go:embed testdata/model_catalog_unchanged.json
var ModelCatalogUnchanged string
