package usagekit_test

import (
	"testing"

	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/usagekit/usagekittest"
)

func loadExamples(t *testing.T) usagekittest.Examples {
	t.Helper()
	e, err := usagekittest.Load()
	if err != nil {
		t.Fatalf("load examples: %v", err)
	}
	if len(e.Bills) == 0 || len(e.Context) == 0 {
		t.Fatal("样例表是空的")
	}
	return e
}

func TestGivenTheSharedExamplesWhenBillingThenSourceEntryAndAmountMatch(t *testing.T) {
	e := loadExamples(t)
	for _, c := range e.Bills {
		t.Run(c.Name, func(t *testing.T) {
			q := e.Catalog.Price(c.ProviderKey, c.Model, c.Day)
			if q.Source != c.Source || q.Entry != c.Entry || q.Series != c.Series {
				t.Errorf("quote = %s %q series=%v, want %s %q series=%v", q.Source, q.Entry, q.Series, c.Source, c.Entry, c.Series)
			}
			if got := usagekit.Bill(q, c.Tokens).String(); got != c.Amount {
				t.Errorf("amount = %q, want %q", got, c.Amount)
			}
		})
	}
}

func TestGivenTheSharedExamplesWhenLookingUpContextThenLengthAndEntryMatch(t *testing.T) {
	e := loadExamples(t)
	for _, c := range e.Context {
		t.Run(c.Model, func(t *testing.T) {
			m, ok := e.Catalog.Context(c.Model)
			want := usagekit.ContextMatch{Length: c.Length, Entry: c.Entry, Series: c.Series}
			if ok != (c.Length > 0) || m != want {
				t.Errorf("Context(%q) = %+v %v, want %+v", c.Model, m, ok, want)
			}
		})
	}
}

func TestGivenEntriesInAnyOrderWhenLookingUpThenTheResultIsTheSame(t *testing.T) {
	e := loadExamples(t)
	reversed := usagekit.Catalog{}
	for i := len(e.Catalog.Models) - 1; i >= 0; i-- {
		reversed.Models = append(reversed.Models, e.Catalog.Models[i])
	}
	for i := len(e.Catalog.Custom) - 1; i >= 0; i-- {
		reversed.Custom = append(reversed.Custom, e.Catalog.Custom[i])
	}
	for _, c := range e.Bills {
		if got := reversed.Price(c.ProviderKey, c.Model, c.Day); got.Entry != c.Entry || got.Source != c.Source {
			t.Errorf("%s: reversed quote = %s %q, want %s %q", c.Name, got.Source, got.Entry, c.Source, c.Entry)
		}
	}
}
