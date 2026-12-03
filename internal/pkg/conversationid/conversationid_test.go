package conversationid_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/conversationid"
)

// Given 同一进程连铸两个新对话 id,When 检查它们,Then 两个都是合法的 UUIDv7 且互不相同。
// v7 的价值就是无需协调即全局唯一(决策 1),所以"能铸出来"与"不撞"是它唯一要证的事。
func TestNew_GivenTwoMints_ThenBothAreDistinctVersion7UUIDs(t *testing.T) {
	first, err := conversationid.New()
	require.NoError(t, err)
	second, err := conversationid.New()
	require.NoError(t, err)

	assert.NotEqual(t, first, second)
	for _, id := range []string{first, second} {
		parsed, parseErr := uuid.Parse(id)
		require.NoError(t, parseErr, id)
		assert.Equal(t, uuid.Version(7), parsed.Version(), id)
		assert.NoError(t, conversationid.Validate(id))
	}
}

// Given 一个铸出来的新对话 id,When 校验,Then 它通过;各式各样的非规范取值一律拒绝。
// daemon 侧 7 处 `sessionID <= 0` 的合法性判据整体换成它,所以"旧的 int64 会话号"
// 必须落在拒绝一侧 —— 否则换判据等于没换。
func TestValidate_GivenNonCanonicalValues_ThenRejectsThem(t *testing.T) {
	valid, err := conversationid.New()
	require.NoError(t, err)
	assert.NoError(t, conversationid.Validate(valid))
	assert.NoError(t, conversationid.Validate("dd5414f5-0877-5e9d-9656-b3b44e49697f"))

	for _, bad := range []string{
		"",
		"0",
		"42",
		"-1",
		"not-a-uuid",
		"DD5414F5-0877-5E9D-9656-B3B44E49697F",   // 大写:线上只认小写规范形式
		"{dd5414f5-0877-5e9d-9656-b3b44e49697f}", // 花括号变体
		"urn:uuid:dd5414f5-0877-5e9d-9656-b3b44e49697f", // urn 变体
		"dd5414f508775e9d9656b3b44e49697f",              // 无连字符变体
		"dd5414f5-0877-5e9d-9656-b3b44e49697f ",         // 尾随空白
		"00000000-0000-0000-0000-000000000000",          // 全零:能解析,但不指称任何对话
	} {
		assert.Error(t, conversationid.Validate(bad), "%q", bad)
	}
}
