package server_svc_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func gitHostingClient(svc server_svc.ServerSvc) server_svc.GitHostingClient {
	return svc.(server_svc.GitHostingClient)
}

func TestGitHostingClient_ReposAndErrors(t *testing.T) {
	Convey("Given server_svc.GitHostingClient", t, func() {
		Convey("When 未登录调用 ListGitRepos，Then 返回 ErrNotLoggedIn 且不发网络请求", func() {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			svc, mRepo, _ := setupIntrospectSvc(t, srv.URL, "")
			mRepo.EXPECT().Get(gomock.Any()).Return(nil, nil)

			_, err := gitHostingClient(svc).ListGitRepos(context.Background())
			So(errors.Is(err, server_svc.ErrNotLoggedIn), ShouldBeTrue)
			So(calls.Load(), ShouldEqual, 0)
		})

		Convey("When 已登录调用 ListGitRepos，Then 解码托管仓库清单并带上契约版本头", func() {
			var gotVersion, gotAuth string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotVersion = r.Header.Get(syncwire.HeaderContractVersion)
				gotAuth = r.Header.Get("Authorization")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"items":[{"project_sync_id":"proj-1","url":"https://hub.example/git/proj-1.git","upstream_url":"https://github.com/org/repo.git","upstream_token_set":true,"default_branch":"main","size_bytes":4096,"quota_bytes":1048576,"last_sync_at":1700000000000,"last_sync_ok":true,"empty":false,"enabled":true}]}}`))
			}))
			defer srv.Close()

			svc, mRepo, _ := setupIntrospectSvc(t, srv.URL, "tok-git")
			mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

			items, err := gitHostingClient(svc).ListGitRepos(context.Background())
			So(err, ShouldBeNil)
			So(gotVersion, ShouldEqual, syncwire.ContractVersion)
			So(gotAuth, ShouldEqual, "Bearer tok-git")
			So(items, ShouldHaveLength, 1)
			So(items[0].ProjectSyncID, ShouldEqual, "proj-1")
			So(items[0].URL, ShouldEqual, "https://hub.example/git/proj-1.git")
			So(items[0].Enabled, ShouldBeTrue)
			So(items[0].UpstreamTokenSet, ShouldBeTrue)
		})

		Convey("When 请求遇到 401，Then 刷新令牌并重试一次", func() {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/oauth/token/refresh":
					_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"access_token":"tok-fresh","refresh_token":"rt-2","expires_in":3600}}`))
				case "/v1/git/repos":
					if calls.Add(1) == 1 {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"items":[{"project_sync_id":"proj-2","enabled":true}]}}`))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			svc, mRepo, kc := setupServerSvc(t, srv.URL)
			st := loggedInState(srv.URL)
			_ = kc.Set(st.KeychainAccount, "rt-1")
			mRepo.EXPECT().Get(gomock.Any()).Return(st, nil).AnyTimes()
			mRepo.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

			items, err := gitHostingClient(svc).ListGitRepos(context.Background())
			So(err, ShouldBeNil)
			So(calls.Load(), ShouldEqual, 2)
			So(items, ShouldHaveLength, 1)
			So(items[0].ProjectSyncID, ShouldEqual, "proj-2")
		})

		Convey("When 服务端返回 426 契约版本不一致，Then 返回 VersionMismatchError", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUpgradeRequired)
				_, _ = w.Write([]byte(`{"code":30506,"msg":"upgrade","data":{"server_version":"9.9.9","client_version":"0.3.0"}}`))
			}))
			defer srv.Close()

			svc, mRepo, _ := setupIntrospectSvc(t, srv.URL, "tok-1")
			mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

			_, err := gitHostingClient(svc).ListGitRepos(context.Background())
			var vmErr *syncwire.VersionMismatchError
			So(errors.As(err, &vmErr), ShouldBeTrue)
			So(vmErr.ServerVersion, ShouldEqual, "9.9.9")
		})

		Convey("When 服务端返回 500，Then 返回带状态码的错误", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"code":500,"msg":"internal"}`))
			}))
			defer srv.Close()

			svc, mRepo, _ := setupIntrospectSvc(t, srv.URL, "tok-1")
			mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

			_, err := gitHostingClient(svc).ListGitRepos(context.Background())
			So(err, ShouldNotBeNil)
			var gitErr *server_svc.GitHostingError
			So(errors.As(err, &gitErr), ShouldBeTrue)
			So(gitErr.Status, ShouldEqual, http.StatusInternalServerError)
		})
	})
}

func TestGitHostingClient_HeadsRangeFileMergeUpstreamCredentials(t *testing.T) {
	Convey("Given server_svc.GitHostingClient 的 git 托管读写接口", t, func() {
		Convey("When 调用 Heads / Range / File / Merge / PushUpstream / MintGitCredentials，Then 路径参数与响应字段均符合 C5 契约", func() {
			fileBytes := []byte("hello world\n")
			var gotMergeReq server_svc.GitMergeRequest
			var gotPushReq server_svc.GitPushUpstreamRequest
			var gotRangeQuery string
			var gotFileQuery string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/git/repos/proj-sync-1/heads":
					_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"heads":[{"name":"main","sha":"aaa111","current":true},{"name":"feat","sha":"bbb222"}],"default_base":"main"}}`))
				case "/v1/git/repos/proj-sync-1/range":
					gotRangeQuery = r.URL.RawQuery
					_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"merge_base":"aaa111","base_sha":"aaa111","head":"bbb222","files":[{"path":"a.go","status":"M","added":3,"deleted":1}],"commits":[{"sha":"bbb222","subject":"feat: add","author":"dev","at":1700000000000}]}}`))
				case "/v1/git/repos/proj-sync-1/file":
					gotFileQuery = r.URL.RawQuery
					enc := base64.StdEncoding.EncodeToString(fileBytes)
					_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"content":"` + enc + `","exists":true,"too_large":false}}`))
				case "/v1/git/repos/proj-sync-1/merge":
					_ = json.NewDecoder(r.Body).Decode(&gotMergeReq)
					_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"merged_sha":"ccc333","pushed":true,"upstream":{"state":"failed","code":"diverged","detail":"upstream moved"}}}`))
				case "/v1/git/repos/proj-sync-1/push-upstream":
					_ = json.NewDecoder(r.Body).Decode(&gotPushReq)
					_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"upstream":{"state":"ok"}}}`))
				case "/v1/git/credentials":
					_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"username":"agentre","password":"secret-git-token","expires_at":1700003600000}}`))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			svc, mRepo, _ := setupIntrospectSvc(t, srv.URL, "tok-1")
			mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()
			cli := gitHostingClient(svc)

			heads, err := cli.GitRepoHeads(context.Background(), "proj-sync-1")
			So(err, ShouldBeNil)
			So(heads.DefaultBase, ShouldEqual, "main")
			So(heads.Heads, ShouldHaveLength, 2)

			rng, err := cli.GitRepoRange(context.Background(), "proj-sync-1", "main", "feat", true)
			So(err, ShouldBeNil)
			So(gotRangeQuery, ShouldContainSubstring, "base=main")
			So(gotRangeQuery, ShouldContainSubstring, "head=feat")
			So(gotRangeQuery, ShouldContainSubstring, "direct=true")
			So(rng.MergeBase, ShouldEqual, "aaa111")
			So(rng.BaseSHA, ShouldEqual, "aaa111")
			So(rng.Head, ShouldEqual, "bbb222")
			So(rng.Files, ShouldHaveLength, 1)
			So(rng.Commits, ShouldHaveLength, 1)

			file, err := cli.GitRepoFile(context.Background(), "proj-sync-1", "bbb222", "dir/a.go")
			So(err, ShouldBeNil)
			So(gotFileQuery, ShouldContainSubstring, "commit=bbb222")
			So(gotFileQuery, ShouldContainSubstring, "path=dir%2Fa.go")
			So(file.Exists, ShouldBeTrue)
			So(file.Content, ShouldResemble, fileBytes)

			mergeRes, err := cli.GitRepoMerge(context.Background(), "proj-sync-1", server_svc.GitMergeRequest{
				Review:         "rev-1",
				Base:           "main",
				Source:         "feat",
				ExpectedSource: "bbb222",
				Method:         "squash",
				Title:          "My Review",
				Body:           "feat: add",
			})
			So(err, ShouldBeNil)
			So(gotMergeReq.Review, ShouldEqual, "rev-1")
			So(gotMergeReq.Method, ShouldEqual, "squash")
			So(mergeRes.MergedSHA, ShouldEqual, "ccc333")
			So(mergeRes.Pushed, ShouldBeTrue)
			So(mergeRes.Upstream, ShouldResemble, server_svc.GitUpstreamPush{
				State: server_svc.GitUpstreamFailed, Code: "diverged", Detail: "upstream moved",
			})

			upRes, err := cli.GitRepoPushUpstream(context.Background(), "proj-sync-1", server_svc.GitPushUpstreamRequest{Base: "release"})
			So(err, ShouldBeNil)
			So(gotPushReq.Base, ShouldEqual, "release")
			So(upRes.Upstream.State, ShouldEqual, server_svc.GitUpstreamOK)

			cred, err := cli.MintGitCredentials(context.Background())
			So(err, ShouldBeNil)
			So(cred.Username, ShouldEqual, "agentre")
			So(cred.Password, ShouldEqual, "secret-git-token")
			So(cred.ExpiresAt, ShouldEqual, int64(1700003600000))
		})

		Convey("When Merge 返回冲突错误信封（data 里带 {code, detail, files}），Then 还原为结构化 GitHostingError", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"code":-1,"msg":"merge conflict","data":{"code":"conflict","detail":"merge conflict","files":["a.go","b.go"]}}`))
			}))
			defer srv.Close()

			svc, mRepo, _ := setupIntrospectSvc(t, srv.URL, "tok-1")
			mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

			_, err := gitHostingClient(svc).GitRepoMerge(context.Background(), "proj-1", server_svc.GitMergeRequest{
				Base: "main", Source: "feat", ExpectedSource: "bbb", Method: "squash", Title: "T",
			})
			var gitErr *server_svc.GitHostingError
			So(errors.As(err, &gitErr), ShouldBeTrue)
			So(gitErr.Status, ShouldEqual, http.StatusConflict)
			So(gitErr.Code, ShouldEqual, "conflict")
			So(gitErr.Files, ShouldResemble, []string{"a.go", "b.go"})
		})
	})
}

func TestGitHostingAdminClient_EnableSyncDisableDelete(t *testing.T) {
	Convey("Given server_svc.GitHostingAdminClient", t, func() {
		Convey("When 调用 Enable / UpdateUpstream(省略与清空令牌) / Sync / Disable / Delete，Then 按 C5 契约发送请求并解析响应", func() {
			var (
				enableBodies []map[string]any
				gotSync      bool
				gotDisable   bool
				gotDelete    bool
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodPut && r.URL.Path == "/v1/git/repos/proj-1":
					var body map[string]any
					_ = json.NewDecoder(r.Body).Decode(&body)
					enableBodies = append(enableBodies, body)
					tokenSet := false
					if tok, ok := body["upstream_token"].(string); ok && tok != "" {
						tokenSet = true
					} else if _, present := body["upstream_token"]; !present {
						tokenSet = true // 省略保持原令牌
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 0,
						"msg":  "ok",
						"data": map[string]any{
							"project_sync_id":    "proj-1",
							"url":                "https://hub.example/git/proj-1.git",
							"upstream_url":       body["upstream_url"],
							"upstream_token_set": tokenSet,
							"default_branch":     "main",
							"size_bytes":         1024,
							"quota_bytes":        1048576,
							"last_sync_at":       1700000000000,
							"last_sync_ok":       true,
							"empty":              false,
							"enabled":            true,
						},
					})
				case r.Method == http.MethodPost && r.URL.Path == "/v1/git/repos/proj-1/sync":
					gotSync = true
					_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"project_sync_id":"proj-1","url":"https://hub.example/git/proj-1.git","upstream_url":"https://github.com/org/repo.git","upstream_token_set":false,"default_branch":"main","last_sync_at":1700000001000,"last_sync_ok":true,"enabled":true}}`))
				case r.Method == http.MethodPost && r.URL.Path == "/v1/git/repos/proj-1/disable":
					gotDisable = true
					_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
				case r.Method == http.MethodDelete && r.URL.Path == "/v1/git/repos/proj-1":
					gotDelete = true
					_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			svc, mRepo, _ := setupIntrospectSvc(t, srv.URL, "tok-admin")
			mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil).AnyTimes()

			admin := svc.(server_svc.GitHostingAdminClient)

			// 1. 启用并带上令牌
			tok := "ghp_secret"
			info, err := admin.EnableGitRepo(context.Background(), "proj-1", server_svc.EnableGitRepoRequest{
				UpstreamURL:   "https://github.com/org/repo.git",
				UpstreamToken: &tok,
			})
			So(err, ShouldBeNil)
			So(info.Enabled, ShouldBeTrue)
			So(info.UpstreamTokenSet, ShouldBeTrue)

			// 2. 更新上游且省略令牌（nil 指针不出现在 JSON 里，保留旧令牌）
			info, err = admin.EnableGitRepo(context.Background(), "proj-1", server_svc.EnableGitRepoRequest{
				UpstreamURL: "https://github.com/org/repo2.git",
			})
			So(err, ShouldBeNil)
			So(info.UpstreamTokenSet, ShouldBeTrue)

			// 3. 显式清空令牌（空串指针必须出现在 JSON 里）
			empty := ""
			info, err = admin.EnableGitRepo(context.Background(), "proj-1", server_svc.EnableGitRepoRequest{
				UpstreamURL:   "https://github.com/org/repo2.git",
				UpstreamToken: &empty,
			})
			So(err, ShouldBeNil)
			So(info.UpstreamTokenSet, ShouldBeFalse)

			So(enableBodies, ShouldHaveLength, 3)
			So(enableBodies[0]["upstream_token"], ShouldEqual, "ghp_secret")
			_, hasTokInSecond := enableBodies[1]["upstream_token"]
			So(hasTokInSecond, ShouldBeFalse)
			vThird, hasTokInThird := enableBodies[2]["upstream_token"]
			So(hasTokInThird, ShouldBeTrue)
			So(vThird, ShouldEqual, "")

			// 4. 手动同步 / 停用 / 删除
			synced, err := admin.SyncGitRepo(context.Background(), "proj-1")
			So(err, ShouldBeNil)
			So(gotSync, ShouldBeTrue)
			So(synced.LastSyncAt, ShouldEqual, int64(1700000001000))

			So(admin.DisableGitRepo(context.Background(), "proj-1"), ShouldBeNil)
			So(gotDisable, ShouldBeTrue)

			So(admin.DeleteGitRepo(context.Background(), "proj-1"), ShouldBeNil)
			So(gotDelete, ShouldBeTrue)
		})

		Convey("When 未登录调用 EnableGitRepo，Then 返回 ErrNotLoggedIn", func() {
			svc, mRepo, _ := setupIntrospectSvc(t, "http://127.0.0.1:1", "")
			mRepo.EXPECT().Get(gomock.Any()).Return(nil, nil)

			admin := svc.(server_svc.GitHostingAdminClient)
			_, err := admin.EnableGitRepo(context.Background(), "proj-1", server_svc.EnableGitRepoRequest{})
			So(errors.Is(err, server_svc.ErrNotLoggedIn), ShouldBeTrue)
		})
	})
}
