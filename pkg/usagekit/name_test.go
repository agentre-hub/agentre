package usagekit_test

import (
	"errors"
	"testing"

	"github.com/agentre-hub/agentre/pkg/usagekit"
)

func TestGivenDecoratedModelNamesWhenNormalizedThenOnlyTheModelRemains(t *testing.T) {
	cases := map[string]string{
		" Claude-Opus-5-6 ":                 "claude-opus-5-6",
		"anthropic/claude-opus-5-6":         "claude-opus-5-6",
		"openrouter/anthropic/claude-opus":  "claude-opus",
		"agy-cli/gemini-4":                  "gemini-4",
		"claude-haiku-5-5-20251001":         "claude-haiku-5-5",
		"gpt-6-2025-10-01":                  "gpt-6",
		"claude-sonnet@20251001":            "claude-sonnet",
		"claude-sonnet@2025-10-01":          "claude-sonnet",
		"claude-opus-5-6[1m]":               "claude-opus-5-6",
		"gpt-5.5(xhigh)":                    "gpt-5.5",
		"gpt-5.5 (xhigh)":                   "gpt-5.5",
		"deepseek-r3:beta":                  "deepseek-r3",
		"claude-opus-5-6-20251001[1m]:beta": "claude-opus-5-6",
		"claude-opus-5-6[1m]-20251001":      "claude-opus-5-6",
		"glm-5.3-flash":                     "glm-5.3-flash",
		"qwen-3-0528":                       "qwen-3-0528",
		"model-20259999":                    "model-20259999",
		"":                                  "",
		// 系列写法只做大小写、空白与厂商前缀整理:去掉日期或标记会改变它的含义。
		" Anthropic/Claude-Opus* ": "claude-opus*",
		"*-20251001":               "*-20251001",
		"*:beta":                   "*:beta",
	}
	for in, want := range cases {
		if got := usagekit.Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGivenASeriesWhenMatchingThenTheWildcardRulesApply(t *testing.T) {
	cases := []struct {
		pattern, model string
		want           bool
	}{
		{"claude-opus*", "claude-opus-5-6", true},
		{"claude-opus*", "claude-opus", true},
		{"claude-opus*", "my-claude-opus", false},
		{"*sonnet*", "sonnet", true},
		{"*sonnet*", "claude-sonnet-5-6", true},
		{"*sonnet*", "claude-haiku-5-5", false},
		{"gpt-*-astra", "gpt-6-astra", true},
		{"gpt-*-astra", "gpt-6.2-astra", true},
		{"gpt-*-astra", "gpt-6.2-sol", false},
		{"gpt-*-astra", "gpt-astra", false},
		{"*-neon", "gemini-4-neon", true},
		{"*-neon", "gemini-4-neon-lite", false},
		{"ab*ab", "ab", false},
		{"a*b*c", "a-b-b-c", true},
		{"claude-[1]*", "claude-[1]", false},
		{"*", "anything", false},
	}
	for _, c := range cases {
		catalog := usagekit.Catalog{Models: []usagekit.ModelEntry{{Name: c.pattern, ContextLength: 1000}}}
		if _, ok := catalog.Context(c.model); ok != c.want {
			t.Errorf("series %q on %q = %v, want %v", c.pattern, c.model, ok, c.want)
		}
	}
}

func TestGivenSeveralSeriesWhenTheyMatchThenTheMostSpecificWinsThenAlphabetical(t *testing.T) {
	cases := []struct {
		names []string
		want  string
	}{
		{[]string{"gpt-*", "gpt-6*"}, "gpt-6*"},
		{[]string{"*-astra", "gpt-6*"}, "*-astra"},
		{[]string{"gpt-6*", "*astra"}, "*astra"},
		{[]string{"gpt*", "gpt-6-astra", "gpt-*-astra"}, "gpt-6-astra"},
	}
	for _, c := range cases {
		var catalog usagekit.Catalog
		for _, n := range c.names {
			catalog.Models = append(catalog.Models, usagekit.ModelEntry{Name: n, ContextLength: 1000})
		}
		if m, _ := catalog.Context("gpt-6-astra"); m.Entry != c.want {
			t.Errorf("%v: entry = %q, want %q", c.names, m.Entry, c.want)
		}
	}
}

func TestGivenASeriesWritingWhenValidatedThenTheFaultIsNamed(t *testing.T) {
	cases := map[string]usagekit.Reason{
		"claude-opus*":      "",
		"*ab*":              "",
		"Anthropic/claude*": "",
		"claude-2025*":      "",
		"claude-opus":       usagekit.ReasonNoWildcard,
		"*":                 usagekit.ReasonTooBroad,
		"*a*":               usagekit.ReasonTooBroad,
		"*-.-*":             usagekit.ReasonTooBroad,
		"ab/*":              usagekit.ReasonTooBroad,
		"*-20251001":        usagekit.ReasonNeverMatches,
		"claude*:beta":      usagekit.ReasonNeverMatches,
		"claude*[1m]":       usagekit.ReasonNeverMatches,
		"claude*(xhigh)":    usagekit.ReasonNeverMatches,
	}
	for in, want := range cases {
		err := usagekit.ValidatePattern(in)
		if want == "" {
			if err != nil {
				t.Errorf("ValidatePattern(%q) = %v, want nil", in, err)
			}
			continue
		}
		var fe *usagekit.FieldError
		if !errors.As(err, &fe) || fe.Field != usagekit.FieldName || fe.Reason != want {
			t.Errorf("ValidatePattern(%q) = %v, want %s", in, err, want)
		}
	}
}
