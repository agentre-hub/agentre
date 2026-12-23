package usage

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalize(t *testing.T) {
	cases := []struct {
		name string
		in   Report
		want Tokens
	}{
		{
			name: "不含缓存的输入直接用,两档缓存写入各归各",
			in:   Report{Input: 10, Output: 5, CacheRead: 100, CacheWrite: 50, CacheWrite5m: 20, CacheWrite1h: 30},
			want: Tokens{Input: 10, Output: 5, CacheRead: 100, CacheWrite5m: 20, CacheWrite1h: 30},
		},
		{
			name: "含缓存的输入减去缓存读写",
			in:   Report{Input: 160, Output: 5, CacheRead: 100, CacheWrite: 50, InputIncludesCache: true},
			want: Tokens{Input: 10, Output: 5, CacheRead: 100, CacheWrite5m: 50},
		},
		{
			name: "含缓存的输入比缓存还小(上报自相矛盾):不出现负数",
			in:   Report{Input: 80, CacheRead: 100, InputIncludesCache: true},
			want: Tokens{CacheRead: 100},
		},
		{
			name: "分不清档位的部分记为 5 分钟",
			in:   Report{CacheWrite: 50, CacheWrite1h: 30},
			want: Tokens{CacheWrite5m: 20, CacheWrite1h: 30},
		},
		{
			name: "完全不报档位:全记为 5 分钟",
			in:   Report{CacheWrite: 50},
			want: Tokens{CacheWrite5m: 50},
		},
		{
			name: "只报档位不报总量",
			in:   Report{CacheWrite5m: 7, CacheWrite1h: 3},
			want: Tokens{CacheWrite5m: 7, CacheWrite1h: 3},
		},
		{
			name: "负数按 0",
			in:   Report{Input: -1, Output: -2, CacheRead: -3, CacheWrite: -4, CacheWrite5m: -5, CacheWrite1h: -6},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Normalize(tc.in)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.want.IsZero(), got.Total() == 0)
		})
	}
}
