package ctlcmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// uploadReviewAttachments 先在本地校验数量与单个文件大小（≤ 25 MiB），再按
// wirelimits.CtlAttachmentChunkBytes（512 KiB）分块上传。
func uploadReviewAttachments(ctx context.Context, x *executor, paths []string, maxCount int) ([]*agentrewire.CtlAttachment, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if len(paths) > maxCount {
		return nil, usageErrorf("too many attachments (%d; max %d)", len(paths), maxCount)
	}
	seenNames := make(map[string]bool, len(paths))
	out := make([]*agentrewire.CtlAttachment, 0, len(paths))
	for _, p := range paths {
		att, err := uploadSingleAttachment(ctx, x, p, seenNames)
		if err != nil {
			return nil, err
		}
		out = append(out, att)
	}
	return out, nil
}

func uploadSingleAttachment(ctx context.Context, x *executor, path string, seenNames map[string]bool) (*agentrewire.CtlAttachment, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("cannot open attachment %q: %w", path, err)
	}
	if info.IsDir() {
		return nil, usageErrorf("attachment %q is a directory", path)
	}
	size := info.Size()
	if size <= 0 {
		return nil, usageErrorf("attachment %q is empty", path)
	}
	if size > sharedreview.MaxAttachmentBytes {
		return nil, usageErrorf("attachment %q is %d bytes (max %d bytes)", path, size, sharedreview.MaxAttachmentBytes)
	}
	name := filepath.Base(path)
	if len(name) > sharedreview.MaxNameBytes {
		return nil, usageErrorf("attachment name %q exceeds %d bytes", name, sharedreview.MaxNameBytes)
	}
	if seenNames[name] {
		return nil, usageErrorf("duplicate attachment name %q", name)
	}
	seenNames[name] = true

	// 第一遍算 sha256 与 MIME，避免传到一半才发现本地文件不可读。
	f, err := os.Open(path) //nolint:gosec // G304: 用户显式通过 --attach 传入的本地文件
	if err != nil {
		return nil, fmt.Errorf("open attachment %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	head := make([]byte, 512)
	hn, _ := io.ReadFull(f, head)
	mimeType := detectAttachmentMIME(name, head[:hn])

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, fmt.Errorf("hash attachment %q: %w", path, err)
	}
	shaHex := hex.EncodeToString(h.Sum(nil))

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	buf := make([]byte, wirelimits.CtlAttachmentChunkBytes)
	var uploadID string
	var offset int64
	var finalAtt *agentrewire.CtlAttachment
	for offset < size {
		n, rerr := io.ReadFull(f, buf)
		if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("read attachment %q: %w", path, rerr)
		}
		if n == 0 {
			break
		}
		resp, err := postCtlProtoRequest(ctx, x, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_AttachmentPut{AttachmentPut: &agentrewire.CtlAttachmentPut{
				UploadId: uploadID,
				Name:     name,
				Mime:     mimeType,
				Size:     size,
				Sha256:   shaHex,
				Offset:   offset,
				Data:     buf[:n],
			}},
		}, nil, nil)
		if err != nil {
			return nil, err
		}
		putResp := resp.GetAttachmentPut()
		if putResp == nil {
			return nil, errors.New("executor returned an empty attachment_put response")
		}
		uploadID = putResp.GetUploadId()
		offset += int64(n)
		if putResp.GetAttachment() != nil {
			finalAtt = putResp.GetAttachment()
		}
	}
	if finalAtt == nil {
		return nil, fmt.Errorf("upload of attachment %q did not complete", name)
	}
	return finalAtt, nil
}

func detectAttachmentMIME(name string, head []byte) string {
	if ext := strings.ToLower(filepath.Ext(name)); ext != "" {
		if t := mime.TypeByExtension(ext); t != "" {
			if semi := strings.IndexByte(t, ';'); semi >= 0 {
				t = strings.TrimSpace(t[:semi])
			}
			return t
		}
	}
	if len(head) > 0 {
		t := http.DetectContentType(head)
		if semi := strings.IndexByte(t, ';'); semi >= 0 {
			t = strings.TrimSpace(t[:semi])
		}
		return t
	}
	return "application/octet-stream"
}

var getAttachmentFlags = []*flagDef{
	{name: "o", value: "<path|->", usage: "destination file path, or - for stdout"},
	{name: "output", value: "<path|->", usage: "destination file path, or - for stdout"},
	{name: "force", usage: "overwrite an existing destination file"},
}

// runGetAttachment 实现 `agrctl get attachment <id> -o <path|-> [--force]`。
func runGetAttachment(args []string, s *sys) error {
	p, err := parseArgs(args, getAttachmentFlags)
	if err != nil {
		return err
	}
	if len(p.positional) != 1 {
		return usageErrorf("get attachment needs exactly one <id>")
	}
	outPath := last(p, "o")
	if v := last(p, "output"); v != "" {
		if outPath != "" {
			return usageErrorf("cannot combine -o and --output")
		}
		outPath = v
	}
	if outPath == "" {
		return usageErrorf("get attachment requires -o <path|->")
	}
	force := p.on("force")
	if outPath != "-" && !force {
		if _, err := os.Stat(outPath); err == nil {
			return fmt.Errorf("destination %q already exists (pass --force to overwrite)", outPath)
		}
	}

	x, err := selectExecutor(s, "", "")
	if err != nil {
		return err
	}

	ref := p.positional[0]
	var tmpDir string
	if outPath != "-" {
		tmpDir = filepath.Dir(outPath)
	}
	tmp, err := os.CreateTemp(tmpDir, ".agrctl-att-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		_ = tmp.Close()
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	var expectedHash string
	var offset int64
	for {
		resp, err := postCtlProtoRequest(context.Background(), x, &agentrewire.CtlRequest{
			Op: &agentrewire.CtlRequest_AttachmentGet{AttachmentGet: &agentrewire.CtlAttachmentGet{
				Ref:    ref,
				Offset: offset,
			}},
		}, nil, nil)
		if err != nil {
			return err
		}
		g := resp.GetAttachmentGet()
		if g == nil {
			return errors.New("executor returned an empty attachment_get response")
		}
		if expectedHash == "" && g.GetAttachment() != nil {
			expectedHash = strings.ToLower(strings.TrimSpace(g.GetAttachment().GetSha256()))
		}
		chunk := g.GetData()
		if len(chunk) > 0 {
			if _, err := tmp.Write(chunk); err != nil {
				return fmt.Errorf("write temp file: %w", err)
			}
			_, _ = hasher.Write(chunk)
			offset += int64(len(chunk))
		}
		if g.GetEof() || len(chunk) == 0 {
			break
		}
	}

	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if expectedHash != "" && actualHash != expectedHash {
		return fmt.Errorf("attachment hash mismatch: got %s, want %s", actualHash, expectedHash)
	}

	if outPath == "-" {
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return err
		}
		_, err = io.Copy(s.stdout, tmp)
		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		return fmt.Errorf("save attachment to %q: %w", outPath, err)
	}
	cleanupTmp = false
	return nil
}
