package idgen_test

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/pkg/idgen"
)

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestNew(t *testing.T) {
	t.Run("Given 连取两次, When 比较, Then 是合法的 v4 UUID 且互不相同", func(t *testing.T) {
		a, b := idgen.New(), idgen.New()
		assert.Regexp(t, uuidV4, a)
		assert.Regexp(t, uuidV4, b)
		assert.NotEqual(t, a, b)
	})
}
