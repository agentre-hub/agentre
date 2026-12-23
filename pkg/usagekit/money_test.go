package usagekit_test

import (
	"testing"

	"github.com/agentre-hub/agentre/pkg/usagekit"
)

func inputBill(rate usagekit.Rate, tokens int64) usagekit.Amount {
	q := usagekit.Quote{Source: usagekit.SourceOfficial, Price: usagekit.Price{Input: rate}}
	return usagekit.Bill(q, usagekit.Tokens{Input: tokens})
}

func TestGivenManyTinyAmountsWhenAddedThenNothingDrifts(t *testing.T) {
	var sum usagekit.Amount
	for range 1000 {
		sum = sum.Add(inputBill(100_000, 10)) // 每笔 $0.000001
	}
	if sum.String() != "0.001" || sum.Cmp(inputBill(1_000_000, 1000)) != 0 {
		t.Errorf("sum = %s", sum)
	}
}

func TestGivenAmountsAroundACentWhenDisplayedThenTheyRoundAndSubCentIsDistinct(t *testing.T) {
	cases := []struct {
		tokens int64 // 单价 $1 / 百万,即每个 token $0.000001
		cents  int64
		under  bool
		text   string
	}{
		{0, 0, false, "0"},
		{1, 0, true, "0.000001"},
		{9999, 1, true, "0.009999"},
		{10000, 1, false, "0.01"},
		{14999, 1, false, "0.014999"},
		{15000, 2, false, "0.015"},
		{1_000_000, 100, false, "1"},
	}
	for _, c := range cases {
		a := inputBill(1_000_000, c.tokens)
		b, _ := a.MarshalText()
		if a.Cents() != c.cents || a.UnderOneCent() != c.under || a.String() != c.text || string(b) != c.text {
			t.Errorf("%d tokens: cents=%d under=%v text=%q", c.tokens, a.Cents(), a.UnderOneCent(), a)
		}
	}
}

func TestGivenAnUnpricedQuoteWhenBilledThenItAddsNoAmount(t *testing.T) {
	q := usagekit.Quote{Source: usagekit.SourceUnpriced, Price: usagekit.Price{Input: 1_000_000}}
	if got := usagekit.Bill(q, usagekit.Tokens{Input: 1_000_000}); got.String() != "0" {
		t.Errorf("amount = %s", got)
	}
}
