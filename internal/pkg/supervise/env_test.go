package supervise

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Given 宿主环境混着白名单变量与敏感凭据, When 构造子进程环境, Then 只保留白名单并叠上 Spec.Env。
func TestBuildChildEnv_GivenUnixAndWindowsHostVars_WhenBuilding_ThenOnlyAllowListAndSpecSurvive(t *testing.T) {
	t.Run("unix allow-list", func(t *testing.T) {
		host := []string{
			"PATH=/usr/bin",
			"HOME=/home/alice",
			"USER=alice",
			"LOGNAME=alice",
			"SHELL=/bin/zsh",
			"LANG=en_US.UTF-8",
			"LC_CTYPE=UTF-8",
			"TZ=Asia/Shanghai",
			"TMPDIR=/tmp",
			"HTTP_PROXY=http://proxy:8080",
			"https_proxy=http://proxy:8443",
			"NO_PROXY=localhost",
			"all_proxy=socks5://proxy:1080",
			"SSL_CERT_FILE=/etc/ssl/cert.pem",
			"SSL_CERT_DIR=/etc/ssl/certs",
			"XDG_CONFIG_HOME=/home/alice/.config",
			"AGENTRE_CTL_TOKEN=secret-ctl",
			"ANTHROPIC_API_KEY=secret-key",
			"SystemRoot=C:\\Windows",
		}
		got := buildChildEnv(host, []string{"CUSTOM_KEY=val", "LANG=C"}, "node", false)
		m := envSliceToMap(got)

		assert.Equal(t, "/home/alice", m["HOME"])
		assert.Equal(t, "alice", m["USER"])
		assert.Equal(t, "alice", m["LOGNAME"])
		assert.Equal(t, "/bin/zsh", m["SHELL"])
		assert.Equal(t, "C", m["LANG"], "Spec.Env 覆盖白名单同名变量")
		assert.Equal(t, "UTF-8", m["LC_CTYPE"])
		assert.Equal(t, "Asia/Shanghai", m["TZ"])
		assert.Equal(t, "/tmp", m["TMPDIR"])
		assert.Equal(t, "http://proxy:8080", m["HTTP_PROXY"])
		assert.Equal(t, "http://proxy:8443", m["https_proxy"])
		assert.Equal(t, "localhost", m["NO_PROXY"])
		assert.Equal(t, "socks5://proxy:1080", m["all_proxy"])
		assert.Equal(t, "/etc/ssl/cert.pem", m["SSL_CERT_FILE"])
		assert.Equal(t, "/etc/ssl/certs", m["SSL_CERT_DIR"])
		assert.Equal(t, "/home/alice/.config", m["XDG_CONFIG_HOME"])
		assert.Equal(t, "val", m["CUSTOM_KEY"])
		assert.Contains(t, m["PATH"], "/usr/bin")

		assert.NotContains(t, m, "AGENTRE_CTL_TOKEN")
		assert.NotContains(t, m, "ANTHROPIC_API_KEY")
		assert.NotContains(t, m, "SystemRoot", "非 Windows 不放行 Windows 系统变量")
	})

	t.Run("windows allow-list", func(t *testing.T) {
		host := []string{
			"Path=C:\\Windows\\System32",
			"SystemRoot=C:\\Windows",
			"windir=C:\\Windows",
			"ComSpec=C:\\Windows\\System32\\cmd.exe",
			"PATHEXT=.COM;.EXE;.BAT",
			"APPDATA=C:\\Users\\a\\AppData\\Roaming",
			"LOCALAPPDATA=C:\\Users\\a\\AppData\\Local",
			"USERPROFILE=C:\\Users\\a",
			"HOMEDRIVE=C:",
			"HOMEPATH=\\Users\\a",
			"TEMP=C:\\Temp",
			"TMP=C:\\Temp",
			"ProgramData=C:\\ProgramData",
			"ProgramFiles=C:\\Program Files",
			"ProgramFiles(x86)=C:\\Program Files (x86)",
			"OPENAI_API_KEY=secret-key",
		}
		got := buildChildEnv(host, []string{"CUSTOM=1"}, "node", true)
		m := envSliceToMap(got)

		for _, k := range []string{
			"SystemRoot", "windir", "ComSpec", "PATHEXT", "APPDATA", "LOCALAPPDATA",
			"USERPROFILE", "HOMEDRIVE", "HOMEPATH", "TEMP", "TMP",
			"ProgramData", "ProgramFiles", "ProgramFiles(x86)", "CUSTOM", "PATH",
		} {
			assert.Contains(t, m, k)
		}
		assert.NotContains(t, m, "Path", "Windows 下 Path 与 PATH 归一成一份 PATH")
		assert.NotContains(t, m, "OPENAI_API_KEY")
	})
}

func envSliceToMap(items []string) map[string]string {
	out := make(map[string]string, len(items))
	for _, item := range items {
		for i := 0; i < len(item); i++ {
			if item[i] == '=' {
				out[item[:i]] = item[i+1:]
				break
			}
		}
	}
	return out
}
