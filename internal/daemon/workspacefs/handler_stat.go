package workspacefs

import (
	"context"
	"errors"
	"path/filepath"

	pkgworkspacefs "github.com/agentre-hub/agentre/internal/pkg/workspacefs"
	"github.com/agentre-hub/agentre/internal/pkg/workspacefs/wire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// Stat 在 req.Root 下按顺序探测 req.RelPaths，返回第一个存在的候选及其目录标志。
//   - root 为空 → wire.ErrNoCwd；非空但非绝对路径 → rpcerror.ErrInvalidParams。
//   - 任一候选越界或超限 → wire.ErrPathRefused。
func (h *Handlers) Stat(ctx context.Context, req wire.StatReq) (*wire.StatResp, error) {
	if req.Root != "" && !filepath.IsAbs(req.Root) {
		return nil, rpcerror.ErrInvalidParams
	}

	res, err := pkgworkspacefs.Stat(ctx, req.Root, req.RelPaths)
	if err != nil {
		if errors.Is(err, pkgworkspacefs.ErrPathRefused) {
			return nil, wire.ErrPathRefused
		}
		if errors.Is(err, pkgworkspacefs.ErrNoCwd) {
			return nil, wire.ErrNoCwd
		}
		return nil, err
	}
	return &wire.StatResp{
		Exists:  res.Exists,
		RelPath: res.RelPath,
		IsDir:   res.IsDir,
	}, nil
}
