package server_svc_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
)

func attachmentClient(svc server_svc.ServerSvc) server_svc.AttachmentClient {
	return svc.(server_svc.AttachmentClient)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestPutAttachment(t *testing.T) {
	payload := []byte("review attachment bytes")
	hash := sha256Hex(payload)

	Convey("PutAttachment 以原始字节 PUT 到 /v1/attachments/:sha256 并带上 Content-Length", t, func() {
		var gotMethod, gotPath, gotAuth string
		var gotContentLen int64
		var gotBody []byte
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			gotAuth = r.Header.Get("Authorization")
			gotContentLen = r.ContentLength
			gotBody, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		svc, mRepo, _ := setupIntrospectSvc(t, srv.URL, "tok-initial")
		mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

		err := attachmentClient(svc).PutAttachment(context.Background(), hash, bytes.NewReader(payload), int64(len(payload)))
		So(err, ShouldBeNil)
		So(gotMethod, ShouldEqual, http.MethodPut)
		So(gotPath, ShouldEqual, "/v1/attachments/"+hash)
		So(gotAuth, ShouldEqual, "Bearer tok-initial")
		So(gotContentLen, ShouldEqual, int64(len(payload)))
		So(gotBody, ShouldResemble, payload)
	})

	Convey("PutAttachment 遇到 401 时刷新令牌并把请求体倒回起点重试一次", t, func() {
		var putCalls atomic.Int32
		var secondBody []byte
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/oauth/token/refresh":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"access_token":"tok-refreshed","refresh_token":"rt-2","expires_in":3600}}`))
			case "/v1/attachments/" + hash:
				n := putCalls.Add(1)
				body, _ := io.ReadAll(r.Body)
				if n == 1 {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				secondBody = body
				w.WriteHeader(http.StatusCreated)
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

		err := attachmentClient(svc).PutAttachment(context.Background(), hash, bytes.NewReader(payload), int64(len(payload)))
		So(err, ShouldBeNil)
		So(putCalls.Load(), ShouldEqual, int32(2))
		So(secondBody, ShouldResemble, payload)

		Convey("上传队列传的是 *os.File：传输层发完会关掉请求体，重试前倒回不能失败", func() {
			putCalls.Store(0)
			secondBody = nil
			f, ferr := os.CreateTemp(t.TempDir(), "att-*")
			So(ferr, ShouldBeNil)
			defer func() { _ = f.Close() }()
			_, ferr = f.Write(payload)
			So(ferr, ShouldBeNil)
			_ = kc.Set(st.KeychainAccount, "rt-1")

			err := attachmentClient(svc).PutAttachment(context.Background(), hash, f, int64(len(payload)))
			So(err, ShouldBeNil)
			So(putCalls.Load(), ShouldEqual, int32(2))
			So(secondBody, ShouldResemble, payload)
		})
	})

	Convey("PutAttachment 正确映射 413 too_large、507 quota、未登录与不可达", t, func() {
		Convey("413 → ErrAttachmentTooLarge", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(http.StatusRequestEntityTooLarge)
			}))
			defer srv.Close()
			svc, mRepo, _ := setupServerSvc(t, srv.URL)
			mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

			err := attachmentClient(svc).PutAttachment(context.Background(), hash, bytes.NewReader(payload), int64(len(payload)))
			So(errors.Is(err, server_svc.ErrAttachmentTooLarge), ShouldBeTrue)
		})

		Convey("507 → ErrAttachmentQuotaExceeded", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(http.StatusInsufficientStorage)
			}))
			defer srv.Close()
			svc, mRepo, _ := setupServerSvc(t, srv.URL)
			mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

			err := attachmentClient(svc).PutAttachment(context.Background(), hash, bytes.NewReader(payload), int64(len(payload)))
			So(errors.Is(err, server_svc.ErrAttachmentQuotaExceeded), ShouldBeTrue)
		})

		Convey("未登录 → ErrNotLoggedIn 且不发网络请求", func() {
			called := false
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
			defer srv.Close()
			svc, mRepo, _ := setupServerSvc(t, srv.URL)
			mRepo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{ID: 1}, nil)

			err := attachmentClient(svc).PutAttachment(context.Background(), hash, bytes.NewReader(payload), int64(len(payload)))
			So(errors.Is(err, server_svc.ErrNotLoggedIn), ShouldBeTrue)
			So(called, ShouldBeFalse)
		})

		Convey("服务端不可达 → ErrServerUnreachable", func() {
			srv := httptest.NewServer(http.NotFoundHandler())
			closedURL := srv.URL
			srv.Close()
			svc, mRepo, _ := setupServerSvc(t, closedURL)
			mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(closedURL), nil)

			err := attachmentClient(svc).PutAttachment(context.Background(), hash, bytes.NewReader(payload), int64(len(payload)))
			So(errors.Is(err, server_svc.ErrServerUnreachable), ShouldBeTrue)
		})
	})
}

func TestGetAttachment(t *testing.T) {
	payload := []byte("downloaded attachment bytes")
	hash := sha256Hex(payload)

	Convey("GetAttachment 流式下载 /v1/attachments/:sha256 并交回内容长度", t, func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/v1/attachments/"+hash {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		svc, mRepo, _ := setupServerSvc(t, srv.URL)
		mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

		rc, size, err := attachmentClient(svc).GetAttachment(context.Background(), hash)
		So(err, ShouldBeNil)
		defer func() { _ = rc.Close() }()
		So(size, ShouldEqual, int64(len(payload)))
		got, err := io.ReadAll(rc)
		So(err, ShouldBeNil)
		So(got, ShouldResemble, payload)
	})

	Convey("GetAttachment 正确映射 404 not_found、507 quota、未登录与不可达", t, func() {
		Convey("404 → ErrAttachmentNotFound", func() {
			srv := httptest.NewServer(http.NotFoundHandler())
			defer srv.Close()
			svc, mRepo, _ := setupServerSvc(t, srv.URL)
			mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

			rc, _, err := attachmentClient(svc).GetAttachment(context.Background(), hash)
			So(rc, ShouldBeNil)
			So(errors.Is(err, server_svc.ErrAttachmentNotFound), ShouldBeTrue)
		})

		Convey("507 → ErrAttachmentQuotaExceeded", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInsufficientStorage)
			}))
			defer srv.Close()
			svc, mRepo, _ := setupServerSvc(t, srv.URL)
			mRepo.EXPECT().Get(gomock.Any()).Return(loggedInState(srv.URL), nil)

			rc, _, err := attachmentClient(svc).GetAttachment(context.Background(), hash)
			So(rc, ShouldBeNil)
			So(errors.Is(err, server_svc.ErrAttachmentQuotaExceeded), ShouldBeTrue)
		})

		Convey("未登录 → ErrNotLoggedIn", func() {
			called := false
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
			defer srv.Close()
			svc, mRepo, _ := setupServerSvc(t, srv.URL)
			mRepo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{ID: 1}, nil)

			rc, _, err := attachmentClient(svc).GetAttachment(context.Background(), hash)
			So(rc, ShouldBeNil)
			So(errors.Is(err, server_svc.ErrNotLoggedIn), ShouldBeTrue)
			So(called, ShouldBeFalse)
		})
	})
}
