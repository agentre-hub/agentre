package review

import (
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
}
