package usagekit

import (
	"encoding/json"
	"math/big"
	"strconv"
	"strings"
)

// Rate 是一格单价:美元 / 百万 token 的 100 万倍,即最多 6 位小数的精确整数。
type Rate int64

// Float64 返回美元 / 百万 token 的数值,只用于展示与传输。
func (r Rate) Float64() float64 { return float64(r) / ratePerDollar }

// MarshalJSON 把 Rate 写成美元数。
func (r Rate) MarshalJSON() ([]byte, error) {
	return []byte(strconv.FormatFloat(r.Float64(), 'f', -1, 64)), nil
}

// Price 是五格单价。缓存三格留空(nil)时按输入价计。
type Price struct {
	Input        Rate  `json:"input"`
	Output       Rate  `json:"output"`
	CacheRead    *Rate `json:"cacheRead,omitempty"`
	CacheWrite5m *Rate `json:"cacheWrite5m,omitempty"`
	CacheWrite1h *Rate `json:"cacheWrite1h,omitempty"`
}

// UnmarshalJSON 读入单价,校验规则与 ValidatePrice 相同:缺输入或输出时报错,
// 不会把缺的那格当成 0。
func (p *Price) UnmarshalJSON(b []byte) error {
	var d PriceDraft
	if err := json.Unmarshal(b, &d); err != nil {
		return err
	}
	v, err := ValidatePrice(d)
	if err != nil {
		return err
	}
	*p = v
	return nil
}

// Amount 是一个精确的美元金额,零值即 $0。
type Amount struct {
	// pico 以 1e-12 美元为单位:token 数 × Rate 正好是整数,累加没有误差。nil 即 0。
	// 运算总是返回新值,从不原地改写。
	pico *big.Int
}

var (
	picoPerDollar = big.NewInt(1_000_000_000_000)
	picoPerCent   = big.NewInt(10_000_000_000)
)

func (a Amount) int() *big.Int {
	if a.pico == nil {
		return new(big.Int)
	}
	return a.pico
}

// Add 返回两个金额之和。
func (a Amount) Add(o Amount) Amount { return Amount{pico: new(big.Int).Add(a.int(), o.int())} }

// Cmp 比较两个金额,返回 -1、0 或 1。
func (a Amount) Cmp(o Amount) int { return a.int().Cmp(o.int()) }

// Cents 返回四舍五入到分的金额,只用于显示。
func (a Amount) Cents() int64 {
	half := new(big.Int).Rsh(picoPerCent, 1)
	return half.Add(half, a.int()).Quo(half, picoPerCent).Int64()
}

// UnderOneCent 表示金额大于 0 但不足 1 分(显示为「<$0.01」)。
func (a Amount) UnderOneCent() bool { return a.int().Sign() > 0 && a.int().Cmp(picoPerCent) < 0 }

// String 返回不丢精度的美元小数。
func (a Amount) String() string {
	s := new(big.Rat).SetFrac(a.int(), picoPerDollar).FloatString(12)
	return strings.TrimRight(strings.TrimRight(s, "0"), ".")
}

// MarshalText 让金额以精确小数跨边界传递。
func (a Amount) MarshalText() ([]byte, error) { return []byte(a.String()), nil }

// Bill 按取到的价格算这份用量的金额;未定价的用量金额为 0。
func Bill(q Quote, t Tokens) Amount {
	if q.Source != SourceCustom && q.Source != SourceOfficial {
		return Amount{}
	}
	var total Amount
	add := func(tokens int64, rate *Rate) {
		if rate == nil {
			rate = &q.Price.Input
		}
		cost := new(big.Int).Mul(big.NewInt(tokens), big.NewInt(int64(*rate)))
		total = total.Add(Amount{pico: cost})
	}
	add(t.Input, &q.Price.Input)
	add(t.Output, &q.Price.Output)
	add(t.CacheRead, q.Price.CacheRead)
	add(t.CacheWrite5m, q.Price.CacheWrite5m)
	add(t.CacheWrite1h, q.Price.CacheWrite1h)
	return total
}
