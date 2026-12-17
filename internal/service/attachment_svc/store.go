package attachment_svc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/agentre-hub/agentre/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

func (s *service) PutFile(ctx context.Context, filePath, name, mimeType string) (sharedreview.Attachment, error) {
	f, err := os.Open(filePath) //nolint:gosec // 调用方传入已授权的本机用户文件路径；路径本身绝不写进日志
	if err != nil {
		return sharedreview.Attachment{}, err
	}
	defer func() { _ = f.Close() }()
	if name == "" {
		name = filepath.Base(filePath)
	}
	return s.Put(ctx, f, name, mimeType)
}

func (s *service) Put(ctx context.Context, r io.Reader, name, mimeType string) (sharedreview.Attachment, error) {
	if r == nil {
		return sharedreview.Attachment{}, errors.New("attachment: nil reader")
	}
	root, err := s.rootDir()
	if err != nil {
		return sharedreview.Attachment{}, err
	}
	tmpDir := s.tmpDir(root)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return sharedreview.Attachment{}, err
	}

	tmpFile, err := os.CreateTemp(tmpDir, "put-*.tmp")
	if err != nil {
		return sharedreview.Attachment{}, err
	}
	tmpPath := tmpFile.Name()
	untrackTmp := s.trackTemp(filepath.Base(tmpPath))
	defer untrackTmp()

	keepTmp := false
	defer func() {
		if !keepTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	var sniffBuf [512]byte
	sniffLen := 0

	// 最多读 MaxAttachmentBytes + 1 字节以检测超限，避免把超大流无限落盘。
	limited := io.LimitReader(r, sharedreview.MaxAttachmentBytes+1)
	buf := make([]byte, 32*1024)
	var total int64
	for {
		if ctx.Err() != nil {
			_ = tmpFile.Close()
			return sharedreview.Attachment{}, ctx.Err()
		}
		nr, rErr := limited.Read(buf)
		if nr > 0 {
			total += int64(nr)
			if total > sharedreview.MaxAttachmentBytes {
				_ = tmpFile.Close()
				return sharedreview.Attachment{}, ErrTooLarge
			}
			if sniffLen < len(sniffBuf) {
				copied := copy(sniffBuf[sniffLen:], buf[:nr])
				sniffLen += copied
			}
			if _, wErr := tmpFile.Write(buf[:nr]); wErr != nil {
				_ = tmpFile.Close()
				return sharedreview.Attachment{}, wErr
			}
			_, _ = hasher.Write(buf[:nr])
		}
		if errors.Is(rErr, io.EOF) {
			break
		}
		if rErr != nil {
			_ = tmpFile.Close()
			return sharedreview.Attachment{}, rErr
		}
	}

	hash := hex.EncodeToString(hasher.Sum(nil))
	detectedMIME := resolveMIME(mimeType, name, sniffBuf[:sniffLen])

	// 落盘前从临时文件头部解析图片宽高，不把整份 25 MiB 读进内存。
	width, height := detectImageDimensions(tmpFile)
	if err := tmpFile.Close(); err != nil {
		return sharedreview.Attachment{}, err
	}

	untrackWrite := s.trackWrite(hash)
	defer untrackWrite()

	unlock := s.lockHash(hash)
	defer unlock()

	dstPath := s.blobPath(root, hash)
	if err := commitTempFile(tmpPath, dstPath); err != nil {
		return sharedreview.Attachment{}, err
	}
	keepTmp = true

	if err := s.upsertRow(ctx, hash, total, detectedMIME, attachment_repo.StateLocal); err != nil {
		return sharedreview.Attachment{}, err
	}
	s.wakeWorker()

	return sharedreview.Attachment{
		SHA256: hash,
		Name:   strings.TrimSpace(name),
		MIME:   detectedMIME,
		Size:   total,
		Width:  width,
		Height: height,
	}, nil
}

func (s *service) Open(ctx context.Context, sha256Hex string) (io.ReadCloser, *StatInfo, error) {
	hash, err := normalizeValidHash(sha256Hex)
	if err != nil {
		return nil, nil, err
	}
	root, err := s.rootDir()
	if err != nil {
		return nil, nil, err
	}
	blob := s.blobPath(root, hash)
	if f, err := os.Open(blob); err == nil { //nolint:gosec // blob 由受控根目录与严格 64 位十六进制哈希拼出，无路径穿越
		st, _ := s.Stat(ctx, hash)
		return f, st, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}

	// 本机未命中缓存：按哈希去重后从服务端下载。
	if err := s.downloadDeduplicated(ctx, root, hash); err != nil {
		return nil, nil, err
	}

	f, err := os.Open(blob) //nolint:gosec // blob 由受控根目录与严格 64 位十六进制哈希拼出
	if err != nil {
		return nil, nil, err
	}
	st, _ := s.Stat(ctx, hash)
	return f, st, nil
}

func (s *service) Stat(ctx context.Context, sha256Hex string) (*StatInfo, error) {
	hash, err := normalizeValidHash(sha256Hex)
	if err != nil {
		return nil, err
	}
	root, err := s.rootDir()
	if err != nil {
		return nil, err
	}
	info := &StatInfo{SHA256: hash}
	if fi, err := os.Stat(s.blobPath(root, hash)); err == nil && !fi.IsDir() {
		info.Local = true
		info.Size = fi.Size()
	}
	if repo := s.repo(); repo != nil {
		row, err := repo.FindBySHA256(ctx, hash)
		if err != nil {
			return nil, err
		}
		if row != nil {
			if info.Size == 0 {
				info.Size = row.Size
			}
			info.MIME = row.MIME
			info.State = row.State
			info.UploadError = row.UploadError
			info.Attempts = row.Attempts
			info.NextRetryAt = row.NextRetryAt
			info.LastReferencedAt = row.LastReferencedAt
			info.QuotaBlocked = row.State == attachment_repo.StateQuota
		}
	}
	if !info.Local && info.State == "" {
		return nil, ErrNotFound
	}
	return info, nil
}

func (s *service) ResolveID(ctx context.Context, ref string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(ref))
	if len(norm) < sharedreview.MinAttachmentIDPrefix || !isHexString(norm) {
		return "", ErrNotFound
	}
	if len(norm) == 64 {
		if _, err := s.Stat(ctx, norm); err != nil {
			return "", err
		}
		return norm, nil
	}
	repo := s.repo()
	if repo == nil {
		return "", ErrNotFound
	}
	rows, err := repo.ListByPrefix(ctx, norm, 2)
	if err != nil {
		return "", err
	}
	switch len(rows) {
	case 0:
		return "", ErrNotFound
	case 1:
		return rows[0].SHA256, nil
	default:
		return "", ErrAmbiguousID
	}
}

func (s *service) ReadText(ctx context.Context, sha256Hex string) (string, error) {
	rc, st, err := s.Open(ctx, sha256Hex)
	if err != nil {
		return "", err
	}
	defer func() { _ = rc.Close() }()

	data, err := io.ReadAll(io.LimitReader(rc, sharedreview.MaxTextAnchorBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > sharedreview.MaxTextAnchorBytes {
		return "", ErrNotText
	}
	mimeType := ""
	if st != nil {
		mimeType = st.MIME
	}
	if !sharedreview.IsTextAnchorable(mimeType, data) {
		return "", ErrNotText
	}
	return string(data), nil
}

// HTTPHandler 直接从本地缓存文件流式响应 GET /<sha256>，供前端图片预览与文件下载使用。
// 遵循安全约束：永远带 X-Content-Type-Options: nosniff 与 sandbox CSP；仅当实际字节
// 嗅探为 png/jpeg/webp/gif 时允许 inline，HTML/SVG 等其余类型一律强制 attachment。
func (s *service) HTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		hash := strings.TrimPrefix(r.URL.Path, "/")
		if idx := strings.IndexByte(hash, '/'); idx >= 0 {
			hash = hash[:idx]
		}
		if _, err := normalizeValidHash(hash); err != nil {
			http.Error(w, "invalid attachment hash", http.StatusBadRequest)
			return
		}

		rc, st, err := s.Open(r.Context(), hash)
		if err != nil {
			var uerr *UnavailableError
			if errors.As(err, &uerr) {
				switch uerr.State {
				case UnavailableNotUploaded:
					http.Error(w, "attachment not uploaded", http.StatusNotFound)
				case UnavailableQuota:
					http.Error(w, "storage quota exceeded", http.StatusInsufficientStorage)
				case UnavailableOffline:
					http.Error(w, "server offline", http.StatusServiceUnavailable)
				default:
					http.Error(w, "attachment unavailable", http.StatusBadGateway)
				}
				return
			}
			http.Error(w, "attachment error", http.StatusInternalServerError)
			return
		}
		defer func() { _ = rc.Close() }()

		f, ok := rc.(*os.File)
		if !ok {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		fi, err := f.Stat()
		if err != nil {
			http.Error(w, "stat failed", http.StatusInternalServerError)
			return
		}

		var head [512]byte
		n, _ := f.Read(head[:])
		_, _ = f.Seek(0, io.SeekStart)
		sniffed := http.DetectContentType(head[:n])

		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")

		if isSafeInlineImage(sniffed) {
			w.Header().Set("Content-Type", sniffed)
			w.Header().Set("Content-Disposition", "inline")
		} else {
			ct := "application/octet-stream"
			if st != nil && st.MIME != "" {
				ct = st.MIME
			}
			w.Header().Set("Content-Type", ct)
			name := sanitizeDispositionName(r.URL.Query().Get("name"))
			if name == "" {
				name = sharedreview.AttachmentID(hash)
			}
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		}
		http.ServeContent(w, r, "", fi.ModTime(), f)
	})
}

// downloadDeduplicated 让同时打开同一份远端附件的各处共用一次下载。下载不跟随某一处的
// ctx：谁先离开只是不再等，全部离开才取消。
func (s *service) downloadDeduplicated(ctx context.Context, root, hash string) error {
	s.dlMu.Lock()
	flight, exists := s.downloads[hash]
	if !exists {
		dlCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		flight = &dlFlight{done: make(chan struct{}), cancel: cancel}
		s.downloads[hash] = flight
		go func() {
			defer cancel()
			flight.err = s.downloadOnce(dlCtx, root, hash)
			s.dlMu.Lock()
			s.forgetDownload(hash, flight)
			s.dlMu.Unlock()
			close(flight.done)
		}()
	}
	flight.waiters++
	s.dlMu.Unlock()

	select {
	case <-flight.done:
		return flight.err
	case <-ctx.Done():
		s.dlMu.Lock()
		defer s.dlMu.Unlock()
		if flight.waiters--; flight.waiters == 0 {
			s.forgetDownload(hash, flight)
			flight.cancel()
		}
		return ctx.Err()
	}
}

// forgetDownload 要求持有 dlMu；只移除仍登记着的同一次下载，不碰后来者新起的那次。
func (s *service) forgetDownload(hash string, flight *dlFlight) {
	if s.downloads[hash] == flight {
		delete(s.downloads, hash)
	}
}

func (s *service) downloadOnce(ctx context.Context, root, hash string) error {
	if s.opts.Server == nil {
		return &UnavailableError{State: UnavailableOffline, Err: server_svc.ErrNotLoggedIn}
	}

	rc, expectedSize, err := s.opts.Server.GetAttachment(ctx, hash)
	if err != nil {
		return s.classifyDownloadErr(ctx, hash, err)
	}
	defer func() { _ = rc.Close() }()

	if expectedSize > sharedreview.MaxAttachmentBytes {
		return &UnavailableError{State: UnavailableErrorState, Err: ErrTooLarge}
	}

	tmpDir := s.tmpDir(root)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return &UnavailableError{State: UnavailableErrorState, Err: err}
	}
	tmpFile, err := os.CreateTemp(tmpDir, "get-*.tmp")
	if err != nil {
		return &UnavailableError{State: UnavailableErrorState, Err: err}
	}
	tmpPath := tmpFile.Name()
	untrackTmp := s.trackTemp(filepath.Base(tmpPath))
	defer untrackTmp()

	keepTmp := false
	defer func() {
		if !keepTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	var sniffBuf [512]byte
	sniffLen := 0
	buf := make([]byte, 32*1024)
	limited := io.LimitReader(rc, sharedreview.MaxAttachmentBytes+1)
	var written int64
	for {
		nr, rErr := limited.Read(buf)
		if nr > 0 {
			written += int64(nr)
			if written > sharedreview.MaxAttachmentBytes {
				_ = tmpFile.Close()
				return &UnavailableError{State: UnavailableErrorState, Err: ErrTooLarge}
			}
			if sniffLen < len(sniffBuf) {
				copied := copy(sniffBuf[sniffLen:], buf[:nr])
				sniffLen += copied
			}
			if _, wErr := tmpFile.Write(buf[:nr]); wErr != nil {
				_ = tmpFile.Close()
				return &UnavailableError{State: UnavailableErrorState, Err: wErr}
			}
			_, _ = hasher.Write(buf[:nr])
		}
		if errors.Is(rErr, io.EOF) {
			break
		}
		if rErr != nil {
			_ = tmpFile.Close()
			return &UnavailableError{State: UnavailableErrorState, Err: rErr}
		}
	}
	if err := tmpFile.Close(); err != nil {
		return &UnavailableError{State: UnavailableErrorState, Err: err}
	}

	if expectedSize >= 0 && written != expectedSize {
		return &UnavailableError{State: UnavailableErrorState, Err: ErrTruncated}
	}
	if actual := hex.EncodeToString(hasher.Sum(nil)); actual != hash {
		return &UnavailableError{State: UnavailableErrorState, Err: ErrHashMismatch}
	}

	untrackWrite := s.trackWrite(hash)
	defer untrackWrite()

	unlock := s.lockHash(hash)
	defer unlock()

	if err := commitTempFile(tmpPath, s.blobPath(root, hash)); err != nil {
		return &UnavailableError{State: UnavailableErrorState, Err: err}
	}
	keepTmp = true

	detectedMIME := resolveMIME("", "", sniffBuf[:sniffLen])
	_ = s.upsertRow(ctx, hash, written, detectedMIME, attachment_repo.StateUploaded)
	return nil
}

func (s *service) classifyDownloadErr(ctx context.Context, hash string, err error) error {
	switch {
	case errors.Is(err, server_svc.ErrAttachmentNotFound):
		origin := ""
		if repo := s.repo(); repo != nil {
			origin, _ = repo.FindOriginDevice(ctx, hash)
		}
		return &UnavailableError{State: UnavailableNotUploaded, OriginDevice: origin, Err: err}
	case errors.Is(err, server_svc.ErrAttachmentQuotaExceeded):
		return &UnavailableError{State: UnavailableQuota, Err: err}
	case errors.Is(err, server_svc.ErrServerUnreachable), errors.Is(err, server_svc.ErrNotLoggedIn):
		return &UnavailableError{State: UnavailableOffline, Err: err}
	default:
		return &UnavailableError{State: UnavailableErrorState, Err: err}
	}
}

func (s *service) upsertRow(ctx context.Context, hash string, size int64, mimeType, defaultState string) error {
	repo := s.repo()
	if repo == nil {
		return nil
	}
	nowMs := s.now().UnixMilli()
	existing, err := repo.FindBySHA256(ctx, hash)
	if err != nil {
		return err
	}
	if existing == nil {
		return repo.Create(ctx, &attachment_repo.Attachment{
			SHA256:           hash,
			Size:             size,
			MIME:             mimeType,
			State:            defaultState,
			LastReferencedAt: nowMs,
			Createtime:       nowMs,
			Updatetime:       nowMs,
		})
	}
	changed := false
	if existing.Size == 0 && size > 0 {
		existing.Size = size
		changed = true
	}
	if existing.MIME == "" && mimeType != "" {
		existing.MIME = mimeType
		changed = true
	}
	if defaultState == attachment_repo.StateUploaded && existing.State != attachment_repo.StateUploaded {
		existing.State = attachment_repo.StateUploaded
		existing.UploadError = ""
		existing.NextRetryAt = 0
		changed = true
	}
	if nowMs > existing.LastReferencedAt {
		existing.LastReferencedAt = nowMs
		changed = true
	}
	if !changed {
		return nil
	}
	existing.Updatetime = nowMs
	return repo.Update(ctx, existing)
}

func commitTempFile(tmpPath, dstPath string) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		// Windows 上目标已存在时 Rename 可能失败；内容寻址下目标文件字节必然一致。
		if fi, statErr := os.Stat(dstPath); statErr == nil && !fi.IsDir() {
			_ = os.Remove(tmpPath)
			return nil
		}
		return err
	}
	return nil
}

func normalizeValidHash(h string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(h))
	if len(norm) != 64 || !isHexString(norm) {
		return "", ErrInvalidHash
	}
	return norm, nil
}

func isHexString(s string) bool {
	if s == "" {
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

func resolveMIME(explicit, name string, head []byte) string {
	if m := strings.TrimSpace(explicit); m != "" {
		return m
	}
	if ext := filepath.Ext(name); ext != "" {
		if m := mime.TypeByExtension(ext); m != "" {
			if idx := strings.IndexByte(m, ';'); idx >= 0 {
				m = strings.TrimSpace(m[:idx])
			}
			return m
		}
	}
	if len(head) > 0 {
		m := http.DetectContentType(head)
		if idx := strings.IndexByte(m, ';'); idx >= 0 {
			m = strings.TrimSpace(m[:idx])
		}
		return m
	}
	return "application/octet-stream"
}

func isSafeInlineImage(sniffed string) bool {
	switch sniffed {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

func sanitizeDispositionName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	if name == "." || name == "/" || name == `\` {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' {
			return -1
		}
		return r
	}, name)
}

func detectImageDimensions(f *os.File) (int, int) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, 0
	}
	if cfg, _, err := image.DecodeConfig(f); err == nil && cfg.Width > 0 && cfg.Height > 0 {
		return cfg.Width, cfg.Height
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, 0
	}
	var hdr [32]byte
	n, _ := io.ReadFull(f, hdr[:])
	return parseWebPDimensions(hdr[:n])
}

// parseWebPDimensions 用纯标准库解析 RIFF/WEBP（VP8 / VP8L / VP8X）头部的宽高，
// 避免为此引入 golang.org/x/image 外部依赖。
func parseWebPDimensions(b []byte) (int, int) {
	if len(b) < 30 || !bytes.Equal(b[0:4], []byte("RIFF")) || !bytes.Equal(b[8:12], []byte("WEBP")) {
		return 0, 0
	}
	chunk := string(b[12:16])
	switch chunk {
	case "VP8X":
		if len(b) < 30 {
			return 0, 0
		}
		w := int(uint32(b[24])|uint32(b[25])<<8|uint32(b[26])<<16) + 1
		h := int(uint32(b[27])|uint32(b[28])<<8|uint32(b[29])<<16) + 1
		return w, h
	case "VP8L":
		if len(b) < 25 || b[20] != 0x2f {
			return 0, 0
		}
		bits := binary.LittleEndian.Uint32(b[21:25])
		w := int(bits&0x3fff) + 1
		h := int((bits>>14)&0x3fff) + 1
		return w, h
	case "VP8 ":
		if len(b) < 30 || b[23] != 0x9d || b[24] != 0x01 || b[25] != 0x2a {
			return 0, 0
		}
		w := int(binary.LittleEndian.Uint16(b[26:28]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(b[28:30]) & 0x3fff)
		return w, h
	default:
		return 0, 0
	}
}
