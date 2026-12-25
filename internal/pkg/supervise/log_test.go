package supervise

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Given 一个密钥被拆在两次写入里, When 两半都写进来, Then 日志里不出现完整密钥。
//
// 进程是一条一条 write 出来的,密钥正好跨在两次写之间是常态;只按单次写入做替换等于
// 没遮盖。
func TestLogBuffer_GivenASecretSplitAcrossWrites_WhenReading_ThenItIsRedacted(t *testing.T) {
	buf := newLogBuffer(logLimit, []string{"token-abcdef"})

	_, err := buf.Write([]byte("before tok"))
	require.NoError(t, err)
	_, err = buf.Write([]byte("en-abcdef after\n"))
	require.NoError(t, err)

	assert.Equal(t, "before "+string(redactedMark)+" after\n", buf.String())
}

// Given 一个超过 1 MiB 的输出, When 读日志, Then 只留最近 1 MiB 的尾巴。
func TestLogBuffer_GivenMoreThanTheLimit_WhenReading_ThenOnlyTheRecentTailRemains(t *testing.T) {
	buf := newLogBuffer(logLimit, nil)

	_, err := buf.Write([]byte(strings.Repeat("x", logLimit) + "tail-marker"))
	require.NoError(t, err)

	out := buf.String()
	assert.LessOrEqual(t, len(out), logLimit)
	assert.True(t, strings.HasSuffix(out, "tail-marker"))
}

// Given 一段 1 字节 1 字节写出来的输出, When 累计超过上限, Then 尾巴依然有界且是最新的。
func TestLogBuffer_GivenManySmallWritesPastTheLimit_WhenReading_ThenTheTailIsBounded(t *testing.T) {
	buf := newLogBuffer(8, nil)

	for _, chunk := range []string{"ab", "cd", "ef", "gh", "ij"} {
		_, err := buf.Write([]byte(chunk))
		require.NoError(t, err)
	}

	assert.Equal(t, "cdefghij", buf.String())
}

// Given 短于 4 个字节的「密钥」, When 写进日志, Then 原样保留:太短的值替换掉只会把
// 正常输出撕成碎片。
func TestLogBuffer_GivenASecretShorterThanFourBytes_WhenWriting_ThenItIsKept(t *testing.T) {
	buf := newLogBuffer(logLimit, []string{"ab"})

	_, err := buf.Write([]byte("ab is everywhere\n"))
	require.NoError(t, err)

	assert.Equal(t, "ab is everywhere\n", buf.String())
}

// Given 非 UTF-8 字节, When 写进日志, Then 不 panic 且交出合法 UTF-8:子进程的输出不保证
// 是合法文本,收日志的一方不能崩掉,也不能把非法字节带进后续 JSON/界面层。
func TestLogBuffer_GivenInvalidUTF8_WhenReading_ThenItReturnsValidUTF8WithoutPanicking(t *testing.T) {
	buf := newLogBuffer(logLimit, []string{"token-abcdef"})

	_, err := buf.Write([]byte{0xff, 0xfe, 'o', 'k', '\n'})
	require.NoError(t, err)

	out := buf.String()
	assert.True(t, utf8.ValidString(out))
	assert.True(t, strings.HasSuffix(out, "ok\n"))
}

// Given 两个密钥互为前缀("abcd" 与 "abcdefgh"), When 整段写入或跨两次写入, Then 较长密钥
// 的后半截不会泄漏,较短密钥单独出现时照常遮盖。
func TestLogBuffer_GivenPrefixSecrets_WhenWrittenTogetherOrSplit_ThenLongerSecretDoesNotLeak(t *testing.T) {
	t.Run("single write", func(t *testing.T) {
		buf := newLogBuffer(logLimit, []string{"abcd", "abcdefgh"})
		_, err := buf.Write([]byte("pre abcdefgh post\n"))
		require.NoError(t, err)
		assert.Equal(t, "pre "+string(redactedMark)+" post\n", buf.String())
	})

	t.Run("split across writes", func(t *testing.T) {
		buf := newLogBuffer(logLimit, []string{"abcd", "abcdefgh"})
		_, err := buf.Write([]byte("pre abcd"))
		require.NoError(t, err)
		_, err = buf.Write([]byte("efgh post\n"))
		require.NoError(t, err)
		assert.Equal(t, "pre "+string(redactedMark)+" post\n", buf.String())
	})

	t.Run("shorter secret alone", func(t *testing.T) {
		buf := newLogBuffer(logLimit, []string{"abcd", "abcdefgh"})
		_, err := buf.Write([]byte("pre abcd post\n"))
		require.NoError(t, err)
		assert.Equal(t, "pre "+string(redactedMark)+" post\n", buf.String())
	})
}

// Given 尾部截断正好落在多字节 UTF-8 字符中间, When 读日志, Then 返回合法 UTF-8。
func TestLogBuffer_GivenCutInsideMultiByteRune_WhenReading_ThenLogIsValidUTF8(t *testing.T) {
	buf := newLogBuffer(10, nil)

	_, err := buf.Write([]byte(strings.Repeat("中", 10)))
	require.NoError(t, err)

	out := buf.String()
	assert.True(t, utf8.ValidString(out))
	assert.LessOrEqual(t, len(out), 10)
	assert.Equal(t, "中中中", out)
}

// Given 一次写入里出现多次同一个密钥, When 读日志, Then 每一处都被遮盖。
func TestLogBuffer_GivenRepeatedSecrets_WhenReading_ThenEveryOccurrenceIsRedacted(t *testing.T) {
	buf := newLogBuffer(logLimit, []string{"token-abcdef"})

	_, err := buf.Write([]byte("a token-abcdef b token-abcdef\n"))
	require.NoError(t, err)

	assert.Equal(t, "a "+string(redactedMark)+" b "+string(redactedMark)+"\n", buf.String())
}

// Given 换了一次启动专用的密钥，When 上一次的输出还留着半截没定论，Then 旧密钥照旧遮盖，此后按新
// 密钥遮盖；固定的密钥一直有效。
func TestLogBuffer_GivenPerStartSecretsAreReplaced_WhenReading_ThenBothStartsAreRedacted(t *testing.T) {
	const base, first, second = "sk-base-0000", "first-start-1111", "second-start-2222"
	b := newLogBuffer(logLimit, []string{base})
	b.useSecrets([]string{first})
	_, _ = b.Write([]byte("a " + first + " b " + first))
	b.useSecrets([]string{second})
	_, _ = b.Write([]byte(" c " + second[:7]))
	_, _ = b.Write([]byte(second[7:] + " d " + base))
	assert.Equal(t, "a •••• b •••• c •••• d ••••", b.String())
}
