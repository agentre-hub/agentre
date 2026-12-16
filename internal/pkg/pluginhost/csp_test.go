package pluginhost

import "testing"

// Given 页面写的各种域名写法，When 归一成隔离框要的 origin，Then 只留裸 https 主机与端口。
func TestHTTPSOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"api.example.com":                         "https://api.example.com",
		"https://API.example.com/":                "https://api.example.com",
		"https://api.example.com:8443/v1":         "https://api.example.com:8443",
		"http://api.example.com":                  "",
		"https://u:p@api.example.com":             "",
		"https://api.example.com/; connect-src *": "https://api.example.com",
		"https://api.example.com;script-src":      "",
		"javascript:alert(1)":                     "",
	} {
		if got := httpsOrigin(raw); got != want {
			t.Errorf("httpsOrigin(%q) = %q, want %q", raw, got, want)
		}
	}
}
