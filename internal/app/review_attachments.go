package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/agentre-hub/agentre/internal/service/attachment_svc"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

// reviewSaveFileDialog 弹出系统保存对话框；单测可替换。
var reviewSaveFileDialog = func(ctx context.Context, suggestedName string) (string, error) {
	return wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		DefaultFilename: suggestedName,
	})
}

type reviewAttachmentServer struct {
	addr   string
	server *http.Server
}

type reviewUploadState struct {
	name    string
	mime    string
	path    string
	file    *os.File
	written int64
}

func randomHexToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ensureReviewAttachmentServer 按需启动本机回环 HTTP 服务，通过每进程随机令牌前缀把
// attachment_svc.HTTPHandler() 暴露给 WebView，避免 25 MiB 附件经 IPC base64 膨胀。
func (a *App) ensureReviewAttachmentServer() (string, string, error) {
	a.reviewAttachmentsMu.Lock()
	defer a.reviewAttachmentsMu.Unlock()

	if a.reviewAttServer != nil {
		return a.reviewAttServer.addr, a.reviewAttToken, nil
	}
	svc := attachment_svc.Default()
	if svc == nil {
		return "", "", errors.New("attachment service unavailable")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", fmt.Errorf("listen attachment loopback: %w", err)
	}
	token := randomHexToken(16)
	prefix := "/" + token
	handler := svc.HTTPHandler()
	srv := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, prefix+"/") {
				http.NotFound(w, r)
				return
			}
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
			handler.ServeHTTP(w, r2)
		}),
	}
	go func() {
		_ = srv.Serve(ln)
	}()

	a.reviewAttServer = &reviewAttachmentServer{
		addr:   ln.Addr().String(),
		server: srv,
	}
	a.reviewAttToken = token
	return a.reviewAttServer.addr, token, nil
}

func (a *App) closeReviewAttachments() {
	a.reviewAttachmentsMu.Lock()
	srv := a.reviewAttServer
	a.reviewAttServer = nil
	uploads := a.reviewUploads
	a.reviewUploads = nil
	a.reviewAttachmentsMu.Unlock()

	if srv != nil && srv.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.server.Shutdown(ctx)
		cancel()
	}
	for _, st := range uploads {
		if st.file != nil {
			_ = st.file.Close()
		}
		if st.path != "" {
			_ = os.Remove(st.path)
		}
	}
}

// ReviewAttachmentBeginUpload 启动一次分块上传，在临时目录建文件并返回句柄。
func (a *App) ReviewAttachmentBeginUpload(name, mimeType string) (string, error) {
	f, err := os.CreateTemp("", "agentre-rev-att-*")
	if err != nil {
		return "", err
	}
	id := randomHexToken(12)
	a.reviewAttachmentsMu.Lock()
	if a.reviewUploads == nil {
		a.reviewUploads = make(map[string]*reviewUploadState)
	}
	a.reviewUploads[id] = &reviewUploadState{
		name: name,
		mime: mimeType,
		path: f.Name(),
		file: f,
	}
	a.reviewAttachmentsMu.Unlock()
	return id, nil
}

// ReviewAttachmentAppendChunk 追加一块 base64 编码的附件字节；超 25 MiB 立即拒绝并清理。
func (a *App) ReviewAttachmentAppendChunk(uploadID, chunkBase64 string) error {
	raw, err := base64.StdEncoding.DecodeString(chunkBase64)
	if err != nil {
		return fmt.Errorf("invalid chunk encoding: %w", err)
	}
	a.reviewAttachmentsMu.Lock()
	st := a.reviewUploads[uploadID]
	if st == nil {
		a.reviewAttachmentsMu.Unlock()
		return errors.New("upload session not found")
	}
	if st.written+int64(len(raw)) > sharedreview.MaxAttachmentBytes {
		delete(a.reviewUploads, uploadID)
		f, p := st.file, st.path
		a.reviewAttachmentsMu.Unlock()
		if f != nil {
			_ = f.Close()
		}
		if p != "" {
			_ = os.Remove(p)
		}
		return attachment_svc.ErrTooLarge
	}
	n, werr := st.file.Write(raw)
	st.written += int64(n)
	a.reviewAttachmentsMu.Unlock()
	return werr
}

// ReviewAttachmentFinishUpload 结束分块上传，把临时文件交给 attachment_svc.PutFile 并清理。
func (a *App) ReviewAttachmentFinishUpload(uploadID string) (*ReviewAttachmentDTO, error) {
	a.reviewAttachmentsMu.Lock()
	st := a.reviewUploads[uploadID]
	delete(a.reviewUploads, uploadID)
	a.reviewAttachmentsMu.Unlock()
	if st == nil {
		return nil, errors.New("upload session not found")
	}
	defer func() {
		if st.path != "" {
			_ = os.Remove(st.path)
		}
	}()
	if st.file != nil {
		if err := st.file.Close(); err != nil {
			return nil, err
		}
	}
	return a.ReviewAttachmentPutFile(st.path, st.name, st.mime)
}

// ReviewAttachmentAbortUpload 取消并清理一次未完成的分块上传。
func (a *App) ReviewAttachmentAbortUpload(uploadID string) error {
	a.reviewAttachmentsMu.Lock()
	st := a.reviewUploads[uploadID]
	delete(a.reviewUploads, uploadID)
	a.reviewAttachmentsMu.Unlock()
	if st == nil {
		return nil
	}
	if st.file != nil {
		_ = st.file.Close()
	}
	if st.path != "" {
		_ = os.Remove(st.path)
	}
	return nil
}

// ReviewAttachmentPutFile 从本机路径直接导入附件，避免大文件过前端内存。
func (a *App) ReviewAttachmentPutFile(filePath, name, mimeType string) (*ReviewAttachmentDTO, error) {
	svc := attachment_svc.Default()
	if svc == nil {
		return nil, errors.New("attachment service unavailable")
	}
	att, err := svc.PutFile(a.ctx, filePath, name, mimeType)
	if err != nil {
		return nil, codedError(err)
	}
	attURL, _ := a.ReviewAttachmentURL(att.SHA256, att.Name)
	return &ReviewAttachmentDTO{
		ID:       sharedreview.AttachmentID(att.SHA256),
		SHA256:   att.SHA256,
		Name:     att.Name,
		MIME:     att.MIME,
		Size:     att.Size,
		Width:    att.Width,
		Height:   att.Height,
		Uploaded: true,
		URL:      attURL,
	}, nil
}

// ReviewAttachmentURL 返回本机回环附件服务的只读访问地址（含进程令牌）。
func (a *App) ReviewAttachmentURL(sha256Hex, name string) (string, error) {
	hash := strings.TrimSpace(sha256Hex)
	if hash == "" {
		return "", errors.New("empty attachment hash")
	}
	addr, token, err := a.ensureReviewAttachmentServer()
	if err != nil {
		return "", err
	}
	q := ""
	if strings.TrimSpace(name) != "" {
		q = "?name=" + url.QueryEscape(name)
	}
	return fmt.Sprintf("http://%s/%s/%s%s", addr, token, url.PathEscape(hash), q), nil
}

// ReviewAttachmentText 读取可按行评论的 UTF-8 文本附件（≤ 1 MiB）。
func (a *App) ReviewAttachmentText(sha256Hex string) (string, error) {
	svc := attachment_svc.Default()
	if svc == nil {
		return "", errors.New("attachment service unavailable")
	}
	text, err := svc.ReadText(a.ctx, sha256Hex)
	if err != nil {
		return "", codedError(err)
	}
	return text, nil
}

// ReviewAttachmentDownload 弹出系统保存对话框并把附件流式写到用户选择的位置。
func (a *App) ReviewAttachmentDownload(sha256Hex, suggestedName string) (bool, error) {
	svc := attachment_svc.Default()
	if svc == nil {
		return false, errors.New("attachment service unavailable")
	}
	dstPath, err := reviewSaveFileDialog(a.ctx, suggestedName)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(dstPath) == "" {
		return false, nil
	}
	rc, _, err := svc.Open(a.ctx, sha256Hex)
	if err != nil {
		return false, codedError(err)
	}
	defer func() { _ = rc.Close() }()

	out, err := os.Create(dstPath) //nolint:gosec // 用户通过系统保存对话框显式选择的目标路径
	if err != nil {
		return false, err
	}
	if _, err := io.Copy(out, rc); err != nil {
		_ = out.Close()
		return false, err
	}
	if err := out.Close(); err != nil {
		return false, err
	}
	return true, nil
}
