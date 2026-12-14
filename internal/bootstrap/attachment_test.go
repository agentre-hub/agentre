package bootstrap

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre/internal/service/attachment_svc"
)

func TestInitWiresAttachmentServiceAndSQLiteTable(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	t.Setenv("AGENTRE_ENV", "test")

	rt, err := Init(context.Background())
	require.NoError(t, err)
	t.Cleanup(rt.Close)

	require.NotNil(t, attachment_repo.AttachmentStore())
	require.NotNil(t, attachment_svc.Default())

	ctx := context.Background()
	payload := []byte("bootstrap attachment roundtrip")
	ref, err := attachment_svc.Default().Put(ctx, bytes.NewReader(payload), "readme.txt", "text/plain")
	require.NoError(t, err)
	assert.Len(t, ref.SHA256, 64)

	blobPath := filepath.Join(dataDir, "review-attachments", ref.SHA256[:2], ref.SHA256)
	gotBytes, err := os.ReadFile(blobPath) //nolint:gosec // G304: 测试读取 t.TempDir() 下刚写入的临时附件文件
	require.NoError(t, err)
	assert.Equal(t, payload, gotBytes)

	resolved, err := attachment_svc.Default().ResolveID(ctx, ref.SHA256[:12])
	require.NoError(t, err)
	assert.Equal(t, ref.SHA256, resolved)

	text, err := attachment_svc.Default().ReadText(ctx, ref.SHA256)
	require.NoError(t, err)
	assert.Equal(t, string(payload), text)
}
