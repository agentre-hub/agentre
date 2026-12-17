package app_svc_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/service/app_svc"
	"github.com/agentre-hub/agentre/internal/service/ctl_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

func TestCtlCreateApp_DoesNotStartBeforeApprovalAndSupportsWebApp(t *testing.T) {
	ctx := context.Background()
	svc := newTestAppService(t, app_svc.Deps{})

	ctl := ctl_svc.Default()
	ctl.RegisterApps(svc.CtlAppGateway())
	t.Cleanup(func() {
		ctl.RegisterApps(nil)
		ctl.RegisterExternalApprovals(nil)
	})

	approvalCh := make(chan []ctl_svc.DesktopApprovalItem, 4)
	ctl.RegisterExternalApprovals(ctl_svc.NewDesktopApprovalQueue(
		ctl_svc.DesktopApprovalEmitterFunc(func(items []ctl_svc.DesktopApprovalItem) {
			if len(items) > 0 {
				select {
				case approvalCh <- items:
				default:
				}
			}
		}),
	))

	srv := httptest.NewServer(ctl.ControlHandler())
	defer srv.Close()

	// 1. 程序应用：审批通过前绝不启动子进程，审批卡包含 run 字段，审批通过后才登记并启动。
	pidFile := filepath.Join(t.TempDir(), "ctl-app.pid")
	appDir := writeHelperProgramAppDir(t, "ctl-prog", "CTL Prog", "serve", false, pidFile)

	reqBody, err := protojson.Marshal(&agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Write{
			Write: &agentrewire.CtlWriteRequest{
				Op:     agentrewire.CtlOp_CTL_OP_CREATE,
				Kind:   agentrewire.CtlKind_CTL_KIND_APP,
				Caller: agentrewire.CtlCaller_CTL_CALLER_EXTERNAL,
				Resource: &agentrewire.CtlResource{
					Doc: &agentrewire.CtlResource_App{
						App: &agentrewire.CtlApp{Dir: appDir},
					},
				},
			},
		},
	})
	require.NoError(t, err)

	doneCh := make(chan int, 1)
	go func() {
		req, rerr := http.NewRequest(http.MethodPost, srv.URL+"/ctl/v1/resources", bytes.NewReader(reqBody))
		if rerr != nil {
			doneCh <- 0
			return
		}
		req.Header.Set("Authorization", "Bearer "+ctl.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, derr := http.DefaultClient.Do(req)
		if derr != nil {
			doneCh <- 0
			return
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		doneCh <- resp.StatusCode
	}()

	var pending []ctl_svc.DesktopApprovalItem
	select {
	case pending = <-approvalCh:
	case <-time.After(2 * time.Second):
		t.Fatal("未收到 create app 审批请求")
	}
	require.Len(t, pending, 1)

	// 审批前：子进程绝不能已启动，应用也不在列表中。
	_, statErr := os.Stat(pidFile)
	assert.True(t, os.IsNotExist(statErr), "审批通过前绝不能启动应用子进程")
	gotBefore, err := svc.GetApp(ctx, "ctl-prog", "")
	require.NoError(t, err)
	assert.Nil(t, gotBefore, "审批通过前不应登记该应用")

	// 批准后：登记并启动程序应用。
	require.NoError(t, ctl.AnswerExternalApproval(pending[0].RequestID, true))
	select {
	case status := <-doneCh:
		assert.Equal(t, http.StatusOK, status)
	case <-time.After(5 * time.Second):
		t.Fatal("批准后 create app 未在时限内完成")
	}
	gotAfter, err := svc.GetApp(ctx, "ctl-prog", "")
	require.NoError(t, err)
	require.NotNil(t, gotAfter)
	assert.Equal(t, "running", gotAfter.State)

	// 2. kind=web 目录：经 ctl create app 同样创建网页应用。
	webDir := writeWebAppDir(t, "ctl-web-2", "CTL Web 2", "<main>ok</main>")
	webBody, err := protojson.Marshal(&agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Write{
			Write: &agentrewire.CtlWriteRequest{
				Op:     agentrewire.CtlOp_CTL_OP_CREATE,
				Kind:   agentrewire.CtlKind_CTL_KIND_APP,
				Caller: agentrewire.CtlCaller_CTL_CALLER_HUMAN,
				Resource: &agentrewire.CtlResource{
					Doc: &agentrewire.CtlResource_App{
						App: &agentrewire.CtlApp{Dir: webDir},
					},
				},
			},
		},
	})
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/ctl/v1/resources", bytes.NewReader(webBody))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+ctl.Token())
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	gotWeb, err := svc.GetApp(ctx, "ctl-web-2", "")
	require.NoError(t, err)
	require.NotNil(t, gotWeb)
	assert.Equal(t, "web", gotWeb.Kind)
	assert.Equal(t, "<main>ok</main>", gotWeb.HTML)

	// 3. 对网页应用调 Control / Update 应返回 ErrUnsupportedKind，而非误报 ErrNotFound。
	gw := svc.CtlAppGateway()
	_, err = gw.Control(ctx, "ctl-web-2", apphost.ActionRestart)
	assert.ErrorIs(t, err, apphost.ErrUnsupportedKind)
	auto := true
	_, err = gw.Update(ctx, "ctl-web-2", apphost.UpdateRequest{Autostart: &auto})
	assert.ErrorIs(t, err, apphost.ErrUnsupportedKind)
}
