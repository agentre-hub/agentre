package handlers

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

func marshalCtlReq(t *testing.T, req *agentrewire.CtlRequest) string {
	t.Helper()
	b, err := protojson.Marshal(req)
	require.NoError(t, err)
	return string(b)
}

func TestCtlProxy_DesktopOwned_ReviewActionsAndAttachmentsPassThrough(t *testing.T) {
	c, tok := desktopOwned(t)
	fn := &fakeTunnelNotifier{resp: wire.MCPProxyResponse{Status: 200, Body: []byte(`{"reviewAction":{}}`)}}
	srv := httptest.NewServer(NewCtlProxyHandler(CtlProxyDeps{
		Sessions: c,
		Tunnel:   func(devicefp.Initiator, string) NotifierPort { return fn },
	}))
	defer srv.Close()

	t.Run("non-destructive review action forwards without 102 approval header", func(t *testing.T) {
		body := marshalCtlReq(t, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: &agentrewire.CtlReviewAction{
				Ref:    "1",
				Action: &agentrewire.CtlReviewAction_Comment{Comment: &agentrewire.CtlReviewCommentAction{Body: "lgtm"}},
			}},
		})
		status, _, pending := postCtl(t, srv.URL+"/ctl/v1/resources", tok, body)
		assert.Equal(t, http.StatusOK, status)
		assert.Empty(t, pending)
	})

	t.Run("destructive merge and close emit 102 approval header before forwarding", func(t *testing.T) {
		for name, act := range map[string]*agentrewire.CtlReviewAction{
			"merge": {Ref: "1", Action: &agentrewire.CtlReviewAction_Merge{Merge: &agentrewire.CtlReviewMergeAction{Method: "squash"}}},
			"close": {Ref: "1", Action: &agentrewire.CtlReviewAction_Close{Close: &agentrewire.CtlReviewCloseAction{}}},
		} {
			t.Run(name, func(t *testing.T) {
				body := marshalCtlReq(t, &agentrewire.CtlRequest{
					Op: &agentrewire.CtlRequest_ReviewAction{ReviewAction: act},
				})
				status, _, pending := postCtl(t, srv.URL+"/ctl/v1/resources", tok, body)
				assert.Equal(t, http.StatusOK, status)
				assert.Equal(t, []string{"session=55"}, pending)
			})
		}
	})

	t.Run("512 KiB CtlAttachmentPut chunk fits within ctlMaxBody and forwards", func(t *testing.T) {
		chunk := bytes.Repeat([]byte("a"), int(wirelimits.CtlAttachmentChunkBytes))
		sum := sha256.Sum256(chunk)
		fn.resp = wire.MCPProxyResponse{Status: 200, Body: []byte(`{"attachmentPut":{"received":"524288"}}`)}
		body := marshalCtlReq(t, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_AttachmentPut{AttachmentPut: &agentrewire.CtlAttachmentPut{
				Name:   "large.bin",
				Mime:   "application/octet-stream",
				Size:   wirelimits.CtlAttachmentChunkBytes,
				Sha256: hex.EncodeToString(sum[:]),
				Offset: 0,
				Data:   chunk,
			}},
		})
		require.Less(t, len(body), ctlMaxBody, "512 KiB base64 protojson must fit inside ctlMaxBody")
		status, _, pending := postCtl(t, srv.URL+"/ctl/v1/resources", tok, body)
		assert.Equal(t, http.StatusOK, status)
		assert.Empty(t, pending)
	})

	t.Run("CtlAttachmentGet forwards without 102", func(t *testing.T) {
		fn.resp = wire.MCPProxyResponse{Status: 200, Body: []byte(`{"attachmentGet":{"eof":true}}`)}
		body := marshalCtlReq(t, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_AttachmentGet{AttachmentGet: &agentrewire.CtlAttachmentGet{Ref: "0123456789ab"}},
		})
		status, _, pending := postCtl(t, srv.URL+"/ctl/v1/resources", tok, body)
		assert.Equal(t, http.StatusOK, status)
		assert.Empty(t, pending)
	})
}
