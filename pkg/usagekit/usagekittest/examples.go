// Package usagekittest 带一张共用的样例表:桌面端与 agentre-server 的测试用同一组输入,
// 核对取价、算账与上下文长度得到同一组结果。
package usagekittest

import (
	_ "embed"
	"encoding/json"

	"github.com/agentre-hub/agentre/pkg/usagekit"
)

//go:embed testdata/examples.json
var examplesJSON []byte

// Examples 是样例表:一份模型资料,以及在它之上的取价与上下文长度用例。
type Examples struct {
	Catalog usagekit.Catalog `json:"catalog"`
	Bills   []BillCase       `json:"bills"`
	Context []ContextCase    `json:"context"`
}

// BillCase 是一笔用量与它应得的单价来源和金额。
type BillCase struct {
	Name        string          `json:"name"`
	ProviderKey string          `json:"providerKey"`
	Model       string          `json:"model"`
	Day         string          `json:"day"`
	Tokens      usagekit.Tokens `json:"tokens"`
	Source      usagekit.Source `json:"source"`
	Entry       string          `json:"entry"`
	Series      bool            `json:"series"`
	// Amount 是精确的美元小数。
	Amount string `json:"amount"`
}

// ContextCase 是一个模型名与它应得的上下文长度;Length 为 0 表示不知道。
type ContextCase struct {
	Model  string `json:"model"`
	Length int    `json:"length"`
	Entry  string `json:"entry"`
	Series bool   `json:"series"`
}

// Load 读出样例表。
func Load() (Examples, error) {
	var e Examples
	err := json.Unmarshal(examplesJSON, &e)
	return e, err
}
