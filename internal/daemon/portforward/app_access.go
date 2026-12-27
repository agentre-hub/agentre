package portforward

import (
	"net/http"
	"strings"
)

// appAccessHeader 带着应用这一次启动的访问凭据。它只由设备在写给应用时加上，所以外来的同名头
// 在每一条映射上都删，手动映射也不例外：应用收到这个头，就一定是设备写的。
const appAccessHeader = "X-Agentre-App-Access"

// dropAppAccessHeader 删掉外来的凭据头，以及 Connection 里对它的点名——后者会让应用前面的代理
// 把随后加上的真凭据当逐跳头丢掉。
func dropAppAccessHeader(headers http.Header) {
	for name := range headers {
		if isAppAccessHeader(name) {
			delete(headers, name)
		}
	}
	connection := headers["Connection"]
	if len(connection) == 0 {
		return
	}
	delete(headers, "Connection")
	for _, value := range connection {
		var kept []string
		for _, token := range strings.Split(value, ",") {
			if token = strings.TrimSpace(token); token != "" && !isAppAccessHeader(token) {
				kept = append(kept, token)
			}
		}
		if len(kept) > 0 {
			headers.Add("Connection", strings.Join(kept, ", "))
		}
	}
}

// isAppAccessHeader 不区分大小写，并把字母数字以外的字符都当成连字符：CGI、WSGI 这类接口会把
// X_Agentre_App_Access 与 X-Agentre-App-Access 读成同一个变量。
func isAppAccessHeader(name string) bool { return readsAsHeader(name, appAccessHeader) }

func readsAsHeader(name, want string) bool {
	normalized := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, name)
	return strings.EqualFold(normalized, want)
}
