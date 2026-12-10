package workspacefs_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/workspacefs"
	"github.com/agentre-hub/agentre/internal/pkg/workspacefs/wire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

func TestStat_HappyAndFallback(t *testing.T) {
	h := workspacefs.NewHandlers(workspacefs.Options{})
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "docs", "shots"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "docs", "spec.md"), []byte("hi"), 0o600))

	resp, err := h.Stat(context.Background(), wire.StatReq{
		Root:     root,
		RelPaths: []string{"docs/docs/shots", "docs/shots"},
	})
	require.NoError(t, err)
	assert.Equal(t, &wire.StatResp{Exists: true, RelPath: "docs/shots", IsDir: true}, resp)

	miss, err := h.Stat(context.Background(), wire.StatReq{
		Root:     root,
		RelPaths: []string{"nope/a.md", "nope/b.md"},
	})
	require.NoError(t, err)
	assert.Equal(t, &wire.StatResp{Exists: false}, miss)
}

func TestStat_ErrorMapping(t *testing.T) {
	h := workspacefs.NewHandlers(workspacefs.Options{})
	root := t.TempDir()

	_, err := h.Stat(context.Background(), wire.StatReq{Root: "", RelPaths: []string{"a.txt"}})
	require.ErrorIs(t, err, wire.ErrNoCwd)

	_, err = h.Stat(context.Background(), wire.StatReq{Root: "relative/root", RelPaths: []string{"a.txt"}})
	require.ErrorIs(t, err, rpcerror.ErrInvalidParams)

	_, err = h.Stat(context.Background(), wire.StatReq{Root: root, RelPaths: []string{"../etc/passwd"}})
	require.ErrorIs(t, err, wire.ErrPathRefused)
}
