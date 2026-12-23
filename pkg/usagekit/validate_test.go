package usagekit_test

import (
	"encoding/json"
	"errors"
	"math"
	"testing"

	"github.com/agentre-hub/agentre/pkg/usagekit"
)

func ptr(v float64) *float64 { return &v }

func assertFieldError(t *testing.T, err error, field usagekit.Field, reason usagekit.Reason) {
	t.Helper()
	var fe *usagekit.FieldError
	if !errors.As(err, &fe) || fe.Field != field || fe.Reason != reason {
		t.Errorf("err = %v, want %s %s", err, field, reason)
	}
}

func TestGivenAValidPriceWhenValidatedThenItIsExactAndBlankCacheStaysBlank(t *testing.T) {
	p, err := usagekit.ValidatePrice(usagekit.PriceDraft{Input: ptr(0), Output: ptr(10000), CacheRead: ptr(0.000001)})
	if err != nil {
		t.Fatalf("ValidatePrice: %v", err)
	}
	if p.Input != 0 || p.Output != 10_000_000_000 || p.CacheRead == nil || *p.CacheRead != 1 ||
		p.CacheWrite5m != nil || p.CacheWrite1h != nil {
		t.Errorf("price = %+v", p)
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if got, want := string(b), `{"input":0,"output":10000,"cacheRead":0.000001}`; got != want {
		t.Errorf("json = %s, want %s", got, want)
	}
	var back usagekit.Price
	if err := json.Unmarshal([]byte(`{"input":0.3,"output":2.5}`), &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.Input != 300_000 || back.Output != 2_500_000 || back.Input.Float64() != 0.3 {
		t.Errorf("back = %+v", back)
	}
	if err := json.Unmarshal([]byte(`{"input":-1,"output":1}`), &back); err == nil {
		t.Error("负数单价应当读不进来")
	}
	if err := json.Unmarshal([]byte(`{"output":1}`), &back); err == nil {
		t.Error("缺输入价不应当读成 0")
	}
}

func TestGivenAnInvalidPriceWhenValidatedThenTheWrongFieldIsNamed(t *testing.T) {
	ok := ptr(1)
	cases := []struct {
		draft  usagekit.PriceDraft
		field  usagekit.Field
		reason usagekit.Reason
	}{
		{usagekit.PriceDraft{Output: ok}, usagekit.FieldInput, usagekit.ReasonRequired},
		{usagekit.PriceDraft{Input: ok}, usagekit.FieldOutput, usagekit.ReasonRequired},
		{usagekit.PriceDraft{Input: ptr(-0.5), Output: ok}, usagekit.FieldInput, usagekit.ReasonOutOfRange},
		{usagekit.PriceDraft{Input: ok, Output: ptr(10000.000001)}, usagekit.FieldOutput, usagekit.ReasonOutOfRange},
		{usagekit.PriceDraft{Input: ok, Output: ptr(1e300)}, usagekit.FieldOutput, usagekit.ReasonOutOfRange},
		{usagekit.PriceDraft{Input: ok, Output: ok, CacheRead: ptr(0.0000001)}, usagekit.FieldCacheRead, usagekit.ReasonTooManyDecimals},
		{usagekit.PriceDraft{Input: ok, Output: ok, CacheWrite5m: ptr(math.NaN())}, usagekit.FieldCacheWrite5m, usagekit.ReasonNotFinite},
		{usagekit.PriceDraft{Input: ok, Output: ok, CacheWrite1h: ptr(math.Inf(1))}, usagekit.FieldCacheWrite1h, usagekit.ReasonNotFinite},
	}
	for _, c := range cases {
		_, err := usagekit.ValidatePrice(c.draft)
		assertFieldError(t, err, c.field, c.reason)
	}
}

func TestGivenAContextLengthWhenValidatedThenOnlyIntegersInRangePass(t *testing.T) {
	for _, v := range []float64{1000, 200000, 100_000_000} {
		if got, err := usagekit.ValidateContextLength(v); err != nil || got != int(v) {
			t.Errorf("ValidateContextLength(%v) = %d, %v", v, got, err)
		}
	}
	for v, reason := range map[float64]usagekit.Reason{
		999:          usagekit.ReasonOutOfRange,
		100_000_001:  usagekit.ReasonOutOfRange,
		-1:           usagekit.ReasonOutOfRange,
		1000.5:       usagekit.ReasonNotInteger,
		math.Inf(-1): usagekit.ReasonNotFinite,
	} {
		_, err := usagekit.ValidateContextLength(v)
		assertFieldError(t, err, usagekit.FieldContextLength, reason)
	}
	_, err := usagekit.ValidateContextLength(math.NaN())
	assertFieldError(t, err, usagekit.FieldContextLength, usagekit.ReasonNotFinite)
}
