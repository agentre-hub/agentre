// Package steerbatch 是「排队插话按什么次序送达」的唯一规则:每个攒插话的队列
// (claudecode 的 hook 收件箱、codex / pi 留给下一轮的那一份)都按它切批。
package steerbatch

// Next 从队首切出下一批,剩下的原样留在 rest。
//
// solo 的条目(压缩上下文这类命令)必须自己占一轮:它前面的先一起走,轮到它时只取它
// 自己,后面的等它那一轮结束。
func Next[T any](items []T, solo func(T) bool) (batch, rest []T) {
	if len(items) == 0 {
		return nil, nil
	}
	if solo(items[0]) {
		return items[:1:1], items[1:]
	}
	n := 1
	for n < len(items) && !solo(items[n]) {
		n++
	}
	return items[:n:n], items[n:]
}
