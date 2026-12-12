package syncwire

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReasoningEfforts(t *testing.T) {
	assert.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, ReasoningEfforts())
}

func TestReasoningEfforts_ReturnsACopy(t *testing.T) {
	got := ReasoningEfforts()
	got[0] = "banana"
	assert.Equal(t, "low", ReasoningEfforts()[0])
}

func TestValidReasoningEffort(t *testing.T) {
	for _, s := range []string{"low", "medium", "high", "xhigh", "max"} {
		assert.True(t, ValidReasoningEffort(s), s)
	}
	for _, s := range []string{"", "banana", "LOW", " low", "low "} {
		assert.False(t, ValidReasoningEffort(s), "%q", s)
	}
}
