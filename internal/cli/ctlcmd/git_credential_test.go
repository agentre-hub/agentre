package ctlcmd

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/ctlendpoint"
	"github.com/agentre-hub/agentre/internal/pkg/workspacefs"
)

func TestGitCredential_ProtocolAndSecurity(t *testing.T) {
	t.Run("store 与 erase 是空操作且退出 0", func(t *testing.T) {
		for _, op := range []string{"store", "erase"} {
			var stdout, stderr bytes.Buffer
			s := &sys{
				stdin:     strings.NewReader("protocol=https\nhost=app.agentrehub.com\npath=git/p1.git\nusername=agentre\npassword=secret\n\n"),
				stdout:    &stdout,
				stderr:    &stderr,
				lookupEnv: func(string) (string, bool) { return "", false },
			}
			code := run([]string{"git-credential", op}, s)
			if code != exitOK {
				t.Fatalf("%s exit = %d, stderr = %s", op, code, stderr.String())
			}
			if stdout.Len() != 0 || stderr.Len() != 0 {
				t.Fatalf("%s expected empty output, got stdout=%q stderr=%q", op, stdout.String(), stderr.String())
			}
		}
	})

	t.Run("会话网关：精确匹配源站与 /git/ 前缀才输出凭据", func(t *testing.T) {
		gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/ctl/v1/git-credential" || r.Method != http.MethodPost {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if r.Header.Get("Authorization") != "Bearer sess-tok-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			//nolint:gosec // G101: 单测假凭据，非真实密钥
			_ = json.NewEncoder(w).Encode(map[string]any{
				"server_url": "https://app.agentrehub.com",
				"username":   "agentre",
				"password":   "agr_git_sess_secret",
				"expires_at": time.Now().Add(time.Hour).UnixMilli(),
			})
		}))
		defer gw.Close()

		env := map[string]string{
			"AGENTRE_CTL_ENDPOINT": gw.URL,
			"AGENTRE_CTL_TOKEN":    "sess-tok-1",
		}
		lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }

		// 匹配源站与 /git/ 前缀
		var stdout, stderr bytes.Buffer
		code := run([]string{"git-credential", "get"}, &sys{
			stdin:     strings.NewReader("protocol=https\nhost=app.agentrehub.com\npath=git/proj-1.git\n\n"),
			stdout:    &stdout,
			stderr:    &stderr,
			lookupEnv: lookup,
		})
		if code != exitOK {
			t.Fatalf("match exit = %d, stderr = %s", code, stderr.String())
		}
		want := "username=agentre\npassword=agr_git_sess_secret\n"
		if stdout.String() != want {
			t.Fatalf("stdout = %q, want %q", stdout.String(), want)
		}

		// 异站（如重定向到其它 host）静默退出 0，不输出凭据
		stdout.Reset()
		stderr.Reset()
		code = run([]string{"git-credential", "get"}, &sys{
			stdin:     strings.NewReader("protocol=https\nhost=evil.example\npath=git/proj-1.git\n\n"),
			stdout:    &stdout,
			stderr:    &stderr,
			lookupEnv: lookup,
		})
		if code != exitOK || stdout.Len() != 0 {
			t.Fatalf("foreign host: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}

		// 同站但非 /git/ 路径（或目录穿越）静默退出 0，不输出凭据
		for _, badPath := range []string{"v1/reviews", "git/../v1/secret", ""} {
			stdout.Reset()
			stderr.Reset()
			code = run([]string{"git-credential", "get"}, &sys{
				stdin:     strings.NewReader("protocol=https\nhost=app.agentrehub.com\npath=" + badPath + "\n\n"),
				stdout:    &stdout,
				stderr:    &stderr,
				lookupEnv: lookup,
			})
			if code != exitOK || stdout.Len() != 0 {
				t.Fatalf("bad path %q: code=%d stdout=%q stderr=%q", badPath, code, stdout.String(), stderr.String())
			}
		}
	})

	t.Run("网关公开地址：登录源站与 server 上报的公开源站都认，其它源站仍拒绝", func(t *testing.T) {
		gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/ctl/v1/git-credential" || r.Method != http.MethodPost {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if r.Header.Get("Authorization") != "Bearer sess-tok-pub" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			//nolint:gosec // G101: 单测假凭据，非真实密钥
			_ = json.NewEncoder(w).Encode(map[string]any{
				"server_url":  "http://192.168.8.141:8443",
				"public_urls": []string{"http://docker.local:8443"},
				"username":    "agentre",
				"password":    "agr_git_pub_secret",
				"expires_at":  time.Now().Add(time.Hour).UnixMilli(),
			})
		}))
		defer gw.Close()

		//nolint:gosec // G101: 单测假会话令牌，非真实密钥
		env := map[string]string{
			"AGENTRE_CTL_ENDPOINT": gw.URL,
			"AGENTRE_CTL_TOKEN":    "sess-tok-pub",
		}
		lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
		want := "username=agentre\npassword=agr_git_pub_secret\n"

		// 登录源站与 server 上报的公开源站都匹配。
		for _, host := range []string{"192.168.8.141:8443", "docker.local:8443"} {
			var stdout, stderr bytes.Buffer
			code := run([]string{"git-credential", "get"}, &sys{
				stdin:     strings.NewReader("protocol=http\nhost=" + host + "\npath=git/proj-pub.git\n\n"),
				stdout:    &stdout,
				stderr:    &stderr,
				lookupEnv: lookup,
			})
			if code != exitOK {
				t.Fatalf("host %s exit = %d, stderr = %s", host, code, stderr.String())
			}
			if stdout.String() != want {
				t.Fatalf("host %s stdout = %q, want %q", host, stdout.String(), want)
			}
		}

		// 其它主机、不同端口、不同协议都不输出凭据。
		for _, req := range []string{
			"protocol=http\nhost=evil.example\npath=git/proj-pub.git\n\n",
			"protocol=http\nhost=docker.local:9443\npath=git/proj-pub.git\n\n",
			"protocol=https\nhost=docker.local:8443\npath=git/proj-pub.git\n\n",
		} {
			var stdout, stderr bytes.Buffer
			code := run([]string{"git-credential", "get"}, &sys{
				stdin:     strings.NewReader(req),
				stdout:    &stdout,
				stderr:    &stderr,
				lookupEnv: lookup,
			})
			if code != exitOK || stdout.Len() != 0 {
				t.Fatalf("foreign origin %q: code=%d stdout=%q stderr=%q", req, code, stdout.String(), stderr.String())
			}
		}
	})

	t.Run("AGENTRE_TOKEN 个人令牌：只答对应源站与 /git/ 路径", func(t *testing.T) {
		env := map[string]string{
			"AGENTRE_TOKEN":      "agr_pat_personal_secret",
			"AGENTRE_SERVER_URL": "https://hub.example:8443",
		}
		lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }

		var stdout, stderr bytes.Buffer
		code := run([]string{"git-credential", "get"}, &sys{
			stdin:     strings.NewReader("protocol=https\nhost=hub.example:8443\npath=git/p2.git\n\n"),
			stdout:    &stdout,
			stderr:    &stderr,
			lookupEnv: lookup,
		})
		if code != exitOK {
			t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
		}
		if stdout.String() != "username=agentre\npassword=agr_pat_personal_secret\n" {
			t.Fatalf("stdout = %q", stdout.String())
		}

		// 不同端口视为不同源站
		stdout.Reset()
		code = run([]string{"git-credential", "get"}, &sys{
			stdin:     strings.NewReader("protocol=https\nhost=hub.example\npath=git/p2.git\n\n"),
			stdout:    &stdout,
			stderr:    &stderr,
			lookupEnv: lookup,
		})
		if code != exitOK || stdout.Len() != 0 {
			t.Fatalf("different port: code=%d stdout=%q", code, stdout.String())
		}
	})

	t.Run("本机桌面握手文件：无会话时从桌面网关换取短期凭据", func(t *testing.T) {
		dataDir := t.TempDir()
		t.Setenv("AGENTRE_DATA_DIR", dataDir)

		gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer desk-handshake" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			//nolint:gosec // G101: 单测假凭据，非真实密钥
			_ = json.NewEncoder(w).Encode(map[string]any{
				"server_url": "https://app.agentrehub.com",
				"username":   "agentre",
				"password":   "agr_git_desktop_secret",
				"expires_at": time.Now().Add(time.Hour).UnixMilli(),
			})
		}))
		defer gw.Close()
		if err := ctlendpoint.Write(dataDir, ctlendpoint.Endpoint{URL: gw.URL, Token: "desk-handshake"}); err != nil {
			t.Fatalf("write handshake: %v", err)
		}

		var stdout, stderr bytes.Buffer
		code := run([]string{"git-credential", "get"}, &sys{
			stdin:     strings.NewReader("protocol=https\nhost=app.agentrehub.com\npath=git/p3.git\n\n"),
			stdout:    &stdout,
			stderr:    &stderr,
			lookupEnv: func(string) (string, bool) { return "", false },
		})
		if code != exitOK {
			t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
		}
		if stdout.String() != "username=agentre\npassword=agr_git_desktop_secret\n" {
			t.Fatalf("stdout = %q", stdout.String())
		}
	})

	t.Run("缺少执行者时返回非零并输出清晰 stderr", func(t *testing.T) {
		t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
		var stdout, stderr bytes.Buffer
		code := run([]string{"git-credential", "get"}, &sys{
			stdin:     strings.NewReader("protocol=https\nhost=app.agentrehub.com\npath=git/p4.git\n\n"),
			stdout:    &stdout,
			stderr:    &stderr,
			lookupEnv: func(string) (string, bool) { return "", false },
		})
		if code == exitOK {
			t.Fatalf("expected non-zero exit when no executor exists")
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout, got %q", stdout.String())
		}
		if stderr.Len() == 0 {
			t.Fatalf("expected diagnostic stderr line")
		}
	})

	t.Run("网关超时（如沙箱阻断回环）在 5 秒内快速失败并报清晰 stderr", func(t *testing.T) {
		prev := gitCredentialTimeout
		gitCredentialTimeout = 150 * time.Millisecond
		t.Cleanup(func() { gitCredentialTimeout = prev })

		block := make(chan struct{})
		gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			<-block
		}))
		defer func() {
			close(block)
			gw.Close()
		}()

		//nolint:gosec // G101: 单测假会话令牌，非真实密钥
		env := map[string]string{
			"AGENTRE_CTL_ENDPOINT": gw.URL,
			"AGENTRE_CTL_TOKEN":    "sess-tok-slow",
		}
		var stdout, stderr bytes.Buffer
		started := time.Now()
		code := run([]string{"git-credential", "get"}, &sys{
			stdin:     strings.NewReader("protocol=https\nhost=app.agentrehub.com\npath=git/p5.git\n\n"),
			stdout:    &stdout,
			stderr:    &stderr,
			lookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		})
		elapsed := time.Since(started)
		if code == exitOK {
			t.Fatalf("expected non-zero exit on timeout")
		}
		if elapsed > 2*time.Second {
			t.Fatalf("took too long: %v", elapsed)
		}
		if stderr.Len() == 0 || strings.Contains(stderr.String(), "sess-tok-slow") {
			t.Fatalf("unexpected stderr: %q", stderr.String())
		}
	})
}

func TestGitCredential_EndToEndRealGitPush(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}

	// 1. 构建真实 agrctl 二进制到临时目录。
	binDir := t.TempDir()
	agrctlBin := filepath.Join(binDir, "agrctl")
	buildCmd := exec.Command("go", "build", "-o", agrctlBin, "../../../cmd/agrctl") //nolint:gosec // G204: 测试中构建本仓 cmd/agrctl 二进制
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build agrctl: %v\n%s", err, string(out))
	}

	// 2. 初始化本地裸仓库并通过 HTTP Basic + git-http-backend 提供 smart HTTP 服务。
	bareRoot := t.TempDir()
	projectDir := filepath.Join(bareRoot, "git")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bareRepo := filepath.Join(projectDir, "proj-e2e.git")
	runTestGit(t, bareRoot, nil, "init", "--bare", bareRepo)
	runTestGit(t, bareRepo, nil, "config", "http.receivepack", "true")

	const (
		wantUser = "agentre"
		//nolint:gosec // G101: 端到端单测假短期凭据，非真实密钥
		wantPass = "agr_git_e2e_short_lived_secret"
	)
	var authChallenges atomic.Int32
	var authedPushes atomic.Int32

	gitExecPathOut, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatalf("git --exec-path: %v", err)
	}
	httpBackend := filepath.Join(strings.TrimSpace(string(gitExecPathOut)), "git-http-backend")
	if _, err := os.Stat(httpBackend); err != nil {
		t.Skipf("git-http-backend not found at %s", httpBackend)
	}

	gitSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Basic ") {
			authChallenges.Add(1)
			w.Header().Set("WWW-Authenticate", `Basic realm="agentre"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(auth, "Basic "))
		if err != nil || string(raw) != wantUser+":"+wantPass {
			w.Header().Set("WWW-Authenticate", `Basic realm="agentre"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		authedPushes.Add(1)

		// 交由真实 git-http-backend 处理 smart HTTP CGI。
		cmd := exec.Command(httpBackend)
		cmd.Env = append(os.Environ(),
			"GIT_PROJECT_ROOT="+bareRoot,
			"GIT_HTTP_EXPORT_ALL=1",
			"PATH_INFO="+r.URL.Path,
			"QUERY_STRING="+r.URL.RawQuery,
			"REQUEST_METHOD="+r.Method,
			"CONTENT_TYPE="+r.Header.Get("Content-Type"),
			"REMOTE_USER="+wantUser,
		)
		cmd.Stdin = r.Body
		out, err := cmd.Output()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		sep := bytes.Index(out, []byte("\r\n\r\n"))
		headLen := 4
		if sep < 0 {
			sep = bytes.Index(out, []byte("\n\n"))
			headLen = 2
		}
		if sep < 0 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		status := http.StatusOK
		for _, line := range strings.Split(string(out[:sep]), "\n") {
			line = strings.TrimRight(line, "\r")
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if strings.EqualFold(k, "Status") {
				_, _ = fmt.Sscanf(v, "%d", &status)
				continue
			}
			w.Header().Add(k, v)
		}
		w.WriteHeader(status)
		_, _ = w.Write(out[sep+headLen:])
	}))
	defer gitSrv.Close()

	// 3. 假 ctl 网关：验证会话 token 后只返回短期 git 凭据。
	var gwCalls atomic.Int32
	gwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ctl/v1/git-credential" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer e2e-session-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		gwCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"server_url": gitSrv.URL,
			"username":   wantUser,
			"password":   wantPass,
			"expires_at": time.Now().Add(time.Hour).UnixMilli(),
		})
	}))
	defer gwSrv.Close()

	// 4. 在隔离 HOME / GIT_CONFIG_GLOBAL 的临时工作仓库中配置 agentre remote + helper 并 git push。
	fakeHome := t.TempDir()
	fakeGlobalConfig := filepath.Join(fakeHome, "gitconfig")
	if err := os.WriteFile(fakeGlobalConfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	baseEnv := []string{
		"HOME=" + fakeHome,
		"GIT_CONFIG_GLOBAL=" + fakeGlobalConfig,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"AGENTRE_CTL_ENDPOINT=" + gwSrv.URL,
		"AGENTRE_CTL_TOKEN=e2e-session-tok",
		"GIT_AUTHOR_NAME=E2E Tester",
		"GIT_AUTHOR_EMAIL=e2e@example.com",
		"GIT_COMMITTER_NAME=E2E Tester",
		"GIT_COMMITTER_EMAIL=e2e@example.com",
	}

	workDir := t.TempDir()
	runTestGit(t, workDir, baseEnv, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(workDir, "hello.txt"), []byte("hello hosting\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, workDir, baseEnv, "add", "hello.txt")
	runTestGit(t, workDir, baseEnv, "commit", "-m", "initial commit")

	u, err := url.Parse(gitSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	origin := u.Scheme + "://" + u.Host
	remoteURL := gitSrv.URL + "/git/proj-e2e.git"

	// 通过真实 workspacefs.GitSyncRemote 配置 agentre remote、credential.<origin>.helper 与 useHttpPath。
	syncRes, err := workspacefs.GitSyncRemote(t.Context(), workspacefs.GitSyncRemoteRequest{
		Root:       workDir,
		RemoteName: "agentre",
		URL:        remoteURL,
	}, agrctlBin)
	if err != nil {
		t.Fatalf("GitSyncRemote: %v", err)
	}
	if syncRes.Conflict || syncRes.ErrorCode != "" {
		t.Fatalf("GitSyncRemote unexpected result: %+v", syncRes)
	}
	if got := runTestGit(t, workDir, baseEnv, "config", "--local", "--get", "credential."+origin+".useHttpPath"); got != "true" {
		t.Fatalf("useHttpPath = %q, want true", got)
	}

	// 执行真实 git push agentre main！
	runTestGit(t, workDir, baseEnv, "push", "agentre", "main")

	if gwCalls.Load() == 0 {
		t.Fatal("expected agrctl git-credential to call gateway")
	}
	if authChallenges.Load() == 0 || authedPushes.Load() == 0 {
		t.Fatalf("expected Basic auth challenge & authenticated push, got challenges=%d authed=%d",
			authChallenges.Load(), authedPushes.Load())
	}

	// 验证第二个指向其它主机的 remote 绝不会拿到任何凭据（即使路径也是 /git/proj-e2e.git）。
	var foreignGotAuth atomic.Bool
	foreignSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			foreignGotAuth.Store(true)
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="other"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer foreignSrv.Close()

	runTestGit(t, workDir, baseEnv, "remote", "add", "other", foreignSrv.URL+"/git/proj-e2e.git")
	// 即便在全局配置把 agrctl 挂为通用 helper，异站也绝不吐出凭据。
	//nolint:gosec // G204: 测试固定 git 子命令
	cmdForeign := exec.Command("git", "-c", "credential.helper=!'"+filepath.ToSlash(agrctlBin)+"' git-credential",
		"-c", "credential.useHttpPath=true", "ls-remote", "other")
	cmdForeign.Dir = workDir
	cmdForeign.Env = append(os.Environ(), baseEnv...)
	_ = cmdForeign.Run()
	if foreignGotAuth.Load() {
		t.Fatal("credential was sent to a foreign host!")
	}

	// 验证裸仓库已收到 main 分支的提交，且 git config 中绝无密码明文。
	wantSHA := runTestGit(t, workDir, baseEnv, "rev-parse", "HEAD")
	gotSHA := runTestGit(t, bareRepo, baseEnv, "rev-parse", "refs/heads/main")
	if gotSHA != wantSHA {
		t.Fatalf("bare repo main = %s, want %s", gotSHA, wantSHA)
	}
	cfgBytes, err := os.ReadFile(filepath.Join(workDir, ".git", "config")) //nolint:gosec // G304: 读取测试临时目录内的 .git/config
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cfgBytes), wantPass) {
		t.Fatal("secret leaked into .git/config")
	}
}

func runTestGit(t *testing.T, dir string, extraEnv []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...) //nolint:gosec // G204: 测试辅助函数只执行固定 git 子命令
	cmd.Dir = dir
	if extraEnv != nil {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}
