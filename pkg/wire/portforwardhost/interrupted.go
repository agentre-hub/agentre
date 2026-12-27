package portforwardhost

import "net/http"

// abortResponse 断开浏览器的连接,不写响应的收尾。
//
// 正文没送完时不能只是从 ServeHTTP 返回:不带 Content-Length 的响应会照样写出收尾分片,
// 浏览器把一份缺了后半截的文件当成下载完成。
//
// 先试最里层的 ResponseWriter,而不是直接 panic(http.ErrAbortHandler):控制台那一侧外面
// 套着 gin,它的 Recovery 会吞掉这个 panic 再正常收尾,而它自己的 Hijack 在写过正文之后
// 一律拒绝。拿不到连接的(HTTP/2)才用标准库约定的那个 panic。
func abortResponse(w http.ResponseWriter) {
	for {
		wrapped, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		w = wrapped.Unwrap()
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		panic(http.ErrAbortHandler)
	}
	conn, _, err := hijacker.Hijack()
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	_ = conn.Close()
}
