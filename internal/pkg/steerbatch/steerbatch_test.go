package steerbatch_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/pkg/steerbatch"
)

func TestNext_SoloItemRunsAloneAndHoldsBackWhatFollows(t *testing.T) {
	solo := func(s string) bool { return s == "/compact" }
	cases := []struct {
		name        string
		items       []string
		batch, rest []string
	}{
		{"空队列", nil, nil, nil},
		{"没有单独执行的命令就一次取完", []string{"a", "b"}, []string{"a", "b"}, nil},
		{"命令前面的先走", []string{"a", "b", "/compact", "c"}, []string{"a", "b"}, []string{"/compact", "c"}},
		{"轮到命令时只取它自己", []string{"/compact", "c", "d"}, []string{"/compact"}, []string{"c", "d"}},
		{"连着两条命令各走各的", []string{"/compact", "/compact"}, []string{"/compact"}, []string{"/compact"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			batch, rest := steerbatch.Next(tc.items, solo)
			assert.ElementsMatch(t, tc.batch, batch)
			assert.ElementsMatch(t, tc.rest, rest)
		})
	}
}
