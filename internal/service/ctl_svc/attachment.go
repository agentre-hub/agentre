package ctl_svc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/service/attachment_svc"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

const (
	// maxActiveAttachmentUploads 限制同时进行的分块上传数量，防止临时文件无限增长。
	maxActiveAttachmentUploads = 32
	// attachmentUploadIdleTTL 分块上传空闲超时后自动回收临时文件。
	attachmentUploadIdleTTL = 10 * time.Minute
	// maxTrackedUploadedHashes 记录本进程经 ctl 上传的哈希上限，用于允许同一调用方在关联审阅前取回。
	maxTrackedUploadedHashes = 1024
)

// AttachmentService 是 ctl_svc 依赖的附件存取窄端口。
type AttachmentService interface {
	Put(ctx context.Context, r io.Reader, name, mimeType string) (sharedreview.Attachment, error)
	Open(ctx context.Context, sha256Hex string) (io.ReadCloser, *attachment_svc.StatInfo, error)
	ResolveID(ctx context.Context, ref string) (string, error)
	ReadText(ctx context.Context, sha256Hex string) (string, error)
}

type liveAttachments struct{}

func (liveAttachments) Put(ctx context.Context, r io.Reader, name, mimeType string) (sharedreview.Attachment, error) {
	svc := attachment_svc.Default()
	if svc == nil {
		return sharedreview.Attachment{}, errNotReady("attachment service not ready")
	}
	return svc.Put(ctx, r, name, mimeType)
}

func (liveAttachments) Open(ctx context.Context, sha256Hex string) (io.ReadCloser, *attachment_svc.StatInfo, error) {
	svc := attachment_svc.Default()
	if svc == nil {
		return nil, nil, errNotReady("attachment service not ready")
	}
	return svc.Open(ctx, sha256Hex)
}

func (liveAttachments) ResolveID(ctx context.Context, ref string) (string, error) {
	svc := attachment_svc.Default()
	if svc == nil {
		return "", errNotReady("attachment service not ready")
	}
	return svc.ResolveID(ctx, ref)
}

func (liveAttachments) ReadText(ctx context.Context, sha256Hex string) (string, error) {
	svc := attachment_svc.Default()
	if svc == nil {
		return "", errNotReady("attachment service not ready")
	}
	return svc.ReadText(ctx, sha256Hex)
}

// attachmentUpload 保存一次分块上传的临时文件与校验状态。
type attachmentUpload struct {
	id         string
	name       string
	mime       string
	size       int64
	sha256     string
	received   int64
	file       *os.File
	path       string
	hasher     hash.Hash
	lastActive time.Time
}

func (u *attachmentUpload) cleanup() {
	if u.file != nil {
		_ = u.file.Close()
		u.file = nil
	}
	if u.path != "" {
		_ = os.Remove(u.path)
		u.path = ""
	}
}

// attachmentUploadStore 管理正在进行的分块上传以及本进程上传过的附件名记录。
type attachmentUploadStore struct {
	mu           sync.Mutex
	uploads      map[string]*attachmentUpload
	uploaded     map[string]string // sha256 -> name
	uploadedList []string
}

func newAttachmentUploadStore() *attachmentUploadStore {
	return &attachmentUploadStore{
		uploads:  make(map[string]*attachmentUpload),
		uploaded: make(map[string]string),
	}
}

func (s *attachmentUploadStore) recordUploaded(sha256Hex, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.uploaded[sha256Hex]; !exists {
		if len(s.uploadedList) >= maxTrackedUploadedHashes {
			evict := s.uploadedList[0]
			s.uploadedList = s.uploadedList[1:]
			delete(s.uploaded, evict)
		}
		s.uploadedList = append(s.uploadedList, sha256Hex)
	}
	s.uploaded[sha256Hex] = name
}

func (s *attachmentUploadStore) lookupUploaded(sha256Hex string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name, ok := s.uploaded[sha256Hex]
	return name, ok
}

// sweepLocked 清理过期或超出上限的临时上传，调用方必须持有 s.mu。
func (s *attachmentUploadStore) sweepLocked(now time.Time) {
	for id, u := range s.uploads {
		if now.Sub(u.lastActive) > attachmentUploadIdleTTL {
			u.cleanup()
			delete(s.uploads, id)
		}
	}
	for len(s.uploads) >= maxActiveAttachmentUploads {
		var oldestID string
		var oldestTime time.Time
		for id, u := range s.uploads {
			if oldestID == "" || u.lastActive.Before(oldestTime) {
				oldestID = id
				oldestTime = u.lastActive
			}
		}
		if oldestID == "" {
			break
		}
		s.uploads[oldestID].cleanup()
		delete(s.uploads, oldestID)
	}
}

// uploadStore 优先用服务注入的跨请求存储（生产路径）；直接构造的 handler 才懒建一份自用。
func (h *ctlHandler) uploadStore() *attachmentUploadStore {
	h.uploadsOnce.Do(func() {
		if h.uploads == nil {
			h.uploads = newAttachmentUploadStore()
		}
	})
	return h.uploads
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (h *ctlHandler) serveAttachmentPut(w http.ResponseWriter, r *http.Request, req *agentrewire.CtlAttachmentPut) {
	if h.resources.Attachments == nil {
		writeErr(w, http.StatusServiceUnavailable, "attachment service not ready")
		return
	}
	if req == nil {
		writeErr(w, http.StatusBadRequest, "empty attachment_put request")
		return
	}
	data := req.GetData()
	if int64(len(data)) > wirelimits.CtlAttachmentChunkBytes {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("chunk size %d exceeds %d bytes limit", len(data), wirelimits.CtlAttachmentChunkBytes))
		return
	}
	store := h.uploadStore()
	uploadID := strings.TrimSpace(req.GetUploadId())

	if uploadID == "" {
		size := req.GetSize()
		shaHex := strings.ToLower(strings.TrimSpace(req.GetSha256()))
		name := strings.TrimSpace(req.GetName())
		mimeType := strings.TrimSpace(req.GetMime())
		if size <= 0 || size > sharedreview.MaxAttachmentBytes {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("attachment size %d out of range (1..%d)", size, sharedreview.MaxAttachmentBytes))
			return
		}
		if !isValidSHA256Hex(shaHex) {
			writeErr(w, http.StatusBadRequest, "invalid sha256")
			return
		}
		if req.GetOffset() != 0 {
			writeErr(w, http.StatusBadRequest, "initial chunk must have offset 0")
			return
		}
		if int64(len(data)) > size {
			writeErr(w, http.StatusBadRequest, "chunk exceeds declared size")
			return
		}

		// 单块完成：直接在内存校验并落盘，不建临时文件。
		if int64(len(data)) == size {
			sum := sha256.Sum256(data)
			if hex.EncodeToString(sum[:]) != shaHex {
				writeErr(w, http.StatusBadRequest, "attachment content hash mismatch")
				return
			}
			att, err := h.resources.Attachments.Put(r.Context(), bytes.NewReader(data), name, mimeType)
			if err != nil {
				h.writeAttachmentErr(w, r, err)
				return
			}
			store.recordUploaded(att.SHA256, att.Name)
			writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_AttachmentPut{
				AttachmentPut: &agentrewire.CtlAttachmentPutResponse{
					Received:   size,
					Attachment: ctlAttachmentFromShared(att),
				},
			}})
			return
		}

		tmp, err := os.CreateTemp("", "agentre-ctl-att-*")
		if err != nil {
			logger.Ctx(r.Context()).Warn("ctl_svc.serveAttachmentPut: create temp file failed", zap.Error(err))
			writeErr(w, http.StatusInternalServerError, "create temp upload failed")
			return
		}
		hasher := sha256.New()
		if len(data) > 0 {
			if _, err := tmp.Write(data); err != nil {
				_ = tmp.Close()
				_ = os.Remove(tmp.Name())
				writeErr(w, http.StatusInternalServerError, "write temp upload failed")
				return
			}
			_, _ = hasher.Write(data)
		}
		id := uuid.NewString()
		u := &attachmentUpload{
			id:         id,
			name:       name,
			mime:       mimeType,
			size:       size,
			sha256:     shaHex,
			received:   int64(len(data)),
			file:       tmp,
			path:       tmp.Name(),
			hasher:     hasher,
			lastActive: time.Now(),
		}
		store.mu.Lock()
		store.sweepLocked(u.lastActive)
		store.uploads[id] = u
		store.mu.Unlock()
		writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_AttachmentPut{
			AttachmentPut: &agentrewire.CtlAttachmentPutResponse{
				UploadId: id,
				Received: u.received,
			},
		}})
		return
	}

	// 后续分块：按 upload_id 追加，收齐后校验哈希并落盘。
	store.mu.Lock()
	u, ok := store.uploads[uploadID]
	if !ok {
		store.mu.Unlock()
		writeErr(w, http.StatusNotFound, "upload session not found or expired")
		return
	}
	if req.GetOffset() != u.received {
		store.mu.Unlock()
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("unexpected offset %d, want %d", req.GetOffset(), u.received))
		return
	}
	if u.received+int64(len(data)) > u.size {
		u.cleanup()
		delete(store.uploads, uploadID)
		store.mu.Unlock()
		writeErr(w, http.StatusBadRequest, "uploaded bytes exceed declared size")
		return
	}
	if len(data) > 0 {
		if _, err := u.file.Write(data); err != nil {
			u.cleanup()
			delete(store.uploads, uploadID)
			store.mu.Unlock()
			writeErr(w, http.StatusInternalServerError, "write temp upload failed")
			return
		}
		_, _ = u.hasher.Write(data)
		u.received += int64(len(data))
	}
	u.lastActive = time.Now()
	complete := u.received == u.size
	if !complete {
		rec := u.received
		store.mu.Unlock()
		writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_AttachmentPut{
			AttachmentPut: &agentrewire.CtlAttachmentPutResponse{
				UploadId: uploadID,
				Received: rec,
			},
		}})
		return
	}
	delete(store.uploads, uploadID)
	store.mu.Unlock()
	defer u.cleanup()

	if hex.EncodeToString(u.hasher.Sum(nil)) != u.sha256 {
		writeErr(w, http.StatusBadRequest, "attachment content hash mismatch")
		return
	}
	if _, err := u.file.Seek(0, io.SeekStart); err != nil {
		writeErr(w, http.StatusInternalServerError, "seek temp upload failed")
		return
	}
	att, err := h.resources.Attachments.Put(r.Context(), u.file, u.name, u.mime)
	if err != nil {
		h.writeAttachmentErr(w, r, err)
		return
	}
	store.recordUploaded(att.SHA256, att.Name)
	writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_AttachmentPut{
		AttachmentPut: &agentrewire.CtlAttachmentPutResponse{
			UploadId:   uploadID,
			Received:   u.received,
			Attachment: ctlAttachmentFromShared(att),
		},
	}})
}

func (h *ctlHandler) serveAttachmentGet(w http.ResponseWriter, r *http.Request, req *agentrewire.CtlAttachmentGet) {
	if h.resources.Attachments == nil {
		writeErr(w, http.StatusServiceUnavailable, "attachment service not ready")
		return
	}
	if req == nil || strings.TrimSpace(req.GetRef()) == "" {
		writeErr(w, http.StatusBadRequest, "attachment ref is required")
		return
	}
	if req.GetOffset() < 0 {
		writeErr(w, http.StatusBadRequest, "offset must be non-negative")
		return
	}
	fullHash, err := h.resources.Attachments.ResolveID(r.Context(), req.GetRef())
	if err != nil {
		h.writeAttachmentErr(w, r, err)
		return
	}
	// 只返回被某条审阅引用或经 ctl 上传的附件，防止枚举本机未关联文件。
	name, ok := h.uploadStore().lookupUploaded(fullHash)
	if !ok && h.resources.Reviews != nil {
		var lerr error
		name, ok, lerr = h.resources.Reviews.LookupAttachment(r.Context(), fullHash)
		if lerr != nil {
			h.writeResourceErr(w, r, lerr)
			return
		}
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "attachment not found")
		return
	}
	rc, stat, err := h.resources.Attachments.Open(r.Context(), fullHash)
	if err != nil {
		h.writeAttachmentErr(w, r, err)
		return
	}
	defer func() { _ = rc.Close() }()

	offset := req.GetOffset()
	if offset > 0 {
		if seeker, ok := rc.(io.Seeker); ok {
			if _, err := seeker.Seek(offset, io.SeekStart); err != nil {
				writeErr(w, http.StatusInternalServerError, "seek attachment failed")
				return
			}
		} else {
			if _, err := io.CopyN(io.Discard, rc, offset); err != nil && !errors.Is(err, io.EOF) {
				writeErr(w, http.StatusInternalServerError, "skip attachment offset failed")
				return
			}
		}
	}
	buf := make([]byte, wirelimits.CtlAttachmentChunkBytes)
	n, readErr := io.ReadFull(rc, buf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		writeErr(w, http.StatusInternalServerError, "read attachment failed")
		return
	}
	chunk := buf[:n]
	var totalSize int64
	var mimeType string
	if stat != nil {
		totalSize = stat.Size
		mimeType = stat.MIME
	}
	eof := errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) || (totalSize > 0 && offset+int64(n) >= totalSize)
	writeCtl(w, &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_AttachmentGet{
		AttachmentGet: &agentrewire.CtlAttachmentGetResponse{
			Attachment: &agentrewire.CtlAttachment{
				Id:     sharedreview.AttachmentID(fullHash),
				Sha256: fullHash,
				Name:   name,
				Mime:   mimeType,
				Size:   totalSize,
			},
			Data: chunk,
			Eof:  eof,
		},
	}})
}

func (h *ctlHandler) writeAttachmentErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, attachment_svc.ErrNotFound):
		writeErr(w, http.StatusNotFound, "attachment not found")
	case errors.Is(err, attachment_svc.ErrAmbiguousID):
		writeErr(w, http.StatusBadRequest, "attachment id prefix matches multiple attachments; provide a longer prefix")
	case errors.Is(err, attachment_svc.ErrTooLarge):
		writeErr(w, http.StatusRequestEntityTooLarge, "attachment exceeds 25 MiB limit")
	case errors.Is(err, attachment_svc.ErrInvalidHash), errors.Is(err, attachment_svc.ErrHashMismatch):
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		h.writeResourceErr(w, r, err)
	}
}

func ctlAttachmentFromShared(a sharedreview.Attachment) *agentrewire.CtlAttachment {
	return &agentrewire.CtlAttachment{
		Id:     sharedreview.AttachmentID(a.SHA256),
		Sha256: a.SHA256,
		Name:   a.Name,
		Mime:   a.MIME,
		Size:   a.Size,
		Width:  int32(a.Width),
		Height: int32(a.Height),
	}
}
