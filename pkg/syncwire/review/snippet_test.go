package review

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLineSnippet(t *testing.T) {
	t.Run("extracts single and multi-line ranges with CRLF normalization", func(t *testing.T) {
		content := "line1\r\nline2\r\nline3\r\n"
		got, err := LineSnippet(content, "a.go", 2, 2)
		require.NoError(t, err)
		assert.Equal(t, "line2", got)

		got, err = LineSnippet(content, "a.go", 1, 3)
		require.NoError(t, err)
		assert.Equal(t, "line1\nline2\nline3", got)
	})

	t.Run("rejects invalid ranges, empty content and out-of-bounds lines", func(t *testing.T) {
		_, err := LineSnippet("a\nb\n", "a.go", 0, 1)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid line range")

		_, err = LineSnippet("a\nb\n", "a.go", 3, 2)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid line range")

		_, err = LineSnippet("", "note", 1, 1)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "outside note (0 lines)")

		_, err = LineSnippet("a\nb\n", "README.md", 2, 3)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "outside README.md (2 lines)")
	})

	t.Run("caps the snippet at MaxSnippetBytes on a whole-line boundary like the shared UI", func(t *testing.T) {
		line := strings.Repeat("x", 39)
		content := strings.Repeat(line+"\n", 1000)
		got, err := LineSnippet(content, "big.go", 1, 1000)
		require.NoError(t, err)
		assert.Equal(t, 16384, MaxSnippetBytes)
		assert.LessOrEqual(t, len(got), MaxSnippetBytes)
		// 16384 / 40 = 409 整行（408 个换行 + 409*39 = 16359 字节）。
		assert.Equal(t, 409, strings.Count(got, "\n")+1)
		assert.True(t, strings.HasSuffix(got, line))

		// 第一行本身就超过上限时不带片段。
		got, err = LineSnippet(strings.Repeat("y", MaxSnippetBytes+1)+"\nz\n", "min.js", 1, 2)
		require.NoError(t, err)
		assert.Zero(t, len(got))
	})
}
