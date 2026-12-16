package pluginspec

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// LoadIconDataURI 将插件或应用目录内的 .svg/.png 图标转为不超过 MaxIconBytes（64 KiB）的 data URI。
// 路径必须保持在 dir 目录边界内且不穿越越界符号链接。
func LoadIconDataURI(dir, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", nil
	}
	ext := strings.ToLower(filepath.Ext(rel))
	var mime string
	switch ext {
	case ".svg":
		mime = "image/svg+xml"
	case ".png":
		mime = "image/png"
	default:
		return "", fmt.Errorf("unsupported icon extension %q", ext)
	}
	rootReal, err := resolveRootDir(dir)
	if err != nil {
		return "", err
	}
	cleaned, err := validateRelativePath(rel, dir, "icon")
	if err != nil {
		return "", err
	}
	full := filepath.Join(rootReal, cleaned)
	if err := checkSymlinkWithin(rootReal, full, dir, "icon"); err != nil {
		return "", err
	}
	f, err := os.Open(full) //nolint:gosec // G304: 路径已经过目录边界与符号链接校验
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, MaxIconBytes+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > MaxIconBytes {
		return "", fmt.Errorf("icon file exceeds %d bytes", MaxIconBytes)
	}
	if len(data) == 0 {
		return "", fmt.Errorf("icon file is empty")
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

// IsValidIconDataURI 校验图标字符串是否为合法且解码后不超过 MaxIconBytes 的 svg/png data URI。
func IsValidIconDataURI(uri string) bool {
	var encoded string
	switch {
	case strings.HasPrefix(uri, "data:image/svg+xml;base64,"):
		encoded = strings.TrimPrefix(uri, "data:image/svg+xml;base64,")
	case strings.HasPrefix(uri, "data:image/png;base64,"):
		encoded = strings.TrimPrefix(uri, "data:image/png;base64,")
	default:
		return false
	}
	if base64.StdEncoding.DecodedLen(len(encoded)) > MaxIconBytes+3 {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	return err == nil && len(decoded) > 0 && len(decoded) <= MaxIconBytes
}
