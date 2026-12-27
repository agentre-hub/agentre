package supervise

import (
	"bytes"
	"sort"
	"sync"
	"time"
	"unicode/utf8"
)

// Clock 是退避等待与崩溃窗口用的时间来源。测试注入自己的实现,就不必真的等上几分钟。
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// defaultBackoff 是 1、2、4…秒,封顶 60 秒:连不上时先给一次几乎立刻的重试,之后把
// 间隔拉开,免得一个起不来的进程把机器刷满。
func defaultBackoff(attempt int) time.Duration {
	const maxShift = 6 // 1<<6 秒 = 64 秒,再封到 60
	shift := attempt - 1
	if shift < 0 {
		shift = 0
	}
	if shift > maxShift {
		shift = maxShift
	}
	d := time.Second << uint(shift)
	if d > maxBackoff {
		return maxBackoff
	}
	return d
}

// secretFilter 在字节流上把密钥换成统一的遮盖标记。
//
// 它按字节而不是按行工作:进程的输出没有行边界保证,密钥也可能正好跨在两次写入之间。
type secretFilter struct {
	secrets []string
	// maxLen 是最长密钥的字节数,决定「还不敢下结论」的尾巴要多长。
	maxLen int
}

func newSecretFilter(secrets []string) secretFilter {
	r := secretFilter{}
	for _, secret := range secrets {
		// 太短的值替换掉只会把正常输出撕成碎片,而它们也当不成凭据。
		if len(secret) < minSecretLen {
			continue
		}
		r.secrets = append(r.secrets, secret)
		if len(secret) > r.maxLen {
			r.maxLen = len(secret)
		}
	}
	// 按长度降序排:当两个密钥互为前缀("abcd" 与 "abcdefgh")时先匹配更长的,
	// 防止先吃掉短前缀把长密钥的后半截漏出来。
	sort.Slice(r.secrets, func(i, j int) bool {
		return len(r.secrets[i]) > len(r.secrets[j])
	})
	return r
}

// matchAt 报告 data[i:] 是不是以某个密钥开头,以及那个密钥的长度。
func (r secretFilter) matchAt(data []byte, i int) int {
	for _, secret := range r.secrets {
		if len(data)-i >= len(secret) && string(data[i:i+len(secret)]) == secret {
			return len(secret)
		}
	}
	return 0
}

// redact 把 data 里的密钥全部换掉,不保留任何尾巴:调用方已经确定没有后续写入。
func (r secretFilter) redact(data []byte) []byte {
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); {
		if n := r.matchAt(data, i); n > 0 {
			out = append(out, redactedMark...)
			i += n
			continue
		}
		out = append(out, data[i])
		i++
	}
	return out
}

// logBuffer 是并发安全的输出尾巴:只留最近 limit 字节,写入时顺手遮盖密钥。
//
// 只留尾巴不是省内存的小聪明:插件进程可以活很久,整段输出既是无界增长,也让后来的
// 报错更容易把很久以前的凭据原样带出来。
type logBuffer struct {
	mu     sync.Mutex
	limit  int
	filter secretFilter
	// secrets 是一直要遮盖的那部分,不随 useSecrets 换掉。
	secrets []string
	// held 是还没法下结论的尾巴:它可能正是某个密钥的前半截,要等下一次写入。
	held []byte
	// body 是已经遮盖好、可以直接交出去的最近 limit 字节。
	body []byte
}

func newLogBuffer(limit int, secrets []string) *logBuffer {
	return &logBuffer{limit: limit, filter: newSecretFilter(secrets), secrets: secrets}
}

// useSecrets 换掉只属于上一次启动的密钥。上一次的输出到此为止,没定论的尾巴先按旧的遮盖。
func (b *logBuffer) useSecrets(perStart []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.body = trimTail(append(b.body, b.filter.redact(b.held)...), b.limit)
	b.held = nil
	b.filter = newSecretFilter(append(append([]string(nil), b.secrets...), perStart...))
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.held = append(b.held, p...)
	b.flushLocked()
	return len(p), nil
}

// String 交出日志:已经能确定的尾巴加上还没等来后续写入的那一小段(它也得遮盖),
// 并保证截断或非 UTF-8 字节不会产出非法 UTF-8 字符串。
func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, 0, len(b.body)+len(b.held))
	out = append(out, b.body...)
	out = append(out, b.filter.redact(b.held)...)
	out = trimTail(out, b.limit)
	if !utf8.Valid(out) {
		out = bytes.ToValidUTF8(out, []byte(string(utf8.RuneError)))
	}
	return string(out)
}

// flushLocked 把 held 里已经能定论的部分遮盖后并进 body,剩下的继续等。
//
// 必须先确认剩余字节够长(>= maxLen)再做匹配:如果只剩 "abcd" 而密钥列表里同时有
// "abcd" 和 "abcdefgh",提前把 "abcd" 替换掉就会在下次写入 "efgh" 时把后半截漏出去。
func (b *logBuffer) flushLocked() {
	data := b.held
	out := make([]byte, 0, len(data))
	i := 0
	for i < len(data) {
		if b.filter.maxLen > 0 && len(data)-i < b.filter.maxLen {
			break
		}
		if n := b.filter.matchAt(data, i); n > 0 {
			out = append(out, redactedMark...)
			i += n
			continue
		}
		out = append(out, data[i])
		i++
	}
	b.held = append(b.held[:0], data[i:]...)
	if len(out) == 0 {
		return
	}
	b.body = append(b.body, out...)
	b.body = trimTail(b.body, b.limit)
}

// trimTail 只保留最后 limit 字节;如果截断正好落在多字节 UTF-8 字符中间,把开头残余的续字节丢掉。
func trimTail(buf []byte, limit int) []byte {
	if len(buf) <= limit {
		return buf
	}
	buf = buf[len(buf)-limit:]
	for len(buf) > 0 && !utf8.RuneStart(buf[0]) {
		buf = buf[1:]
	}
	return append([]byte(nil), buf...)
}
