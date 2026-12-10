package workspacefs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStat_CandidatesInOrder(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "frontend", "src"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".dev-kit", "shots"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "frontend", "src", "app.ts"), []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "src.txt"), []byte("root"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "frontend", "src.txt"), []byte("sub"), 0o600))

	t.Run("Given first candidate exists, When Stat runs, Then first candidate wins", func(t *testing.T) {
		res, err := Stat(context.Background(), root, []string{"frontend/src/app.ts", "src/app.ts"})
		require.NoError(t, err)
		assert.Equal(t, &StatResult{Exists: true, RelPath: "frontend/src/app.ts", IsDir: false}, res)
	})

	t.Run("Given both candidates exist, When Stat runs, Then earlier candidate has priority", func(t *testing.T) {
		res, err := Stat(context.Background(), root, []string{"frontend/src.txt", "src.txt"})
		require.NoError(t, err)
		assert.Equal(t, &StatResult{Exists: true, RelPath: "frontend/src.txt", IsDir: false}, res)
	})

	t.Run("Given first candidate misses and second candidate is a directory, When Stat runs, Then second candidate matches with IsDir=true", func(t *testing.T) {
		res, err := Stat(context.Background(), root, []string{
			".dev-kit/mockups/.dev-kit/shots",
			".dev-kit/shots",
		})
		require.NoError(t, err)
		assert.Equal(t, &StatResult{Exists: true, RelPath: ".dev-kit/shots", IsDir: true}, res)
	})

	t.Run("Given first candidate traverses through a regular file (ENOTDIR), When second candidate exists, Then second candidate still matches", func(t *testing.T) {
		res, err := Stat(context.Background(), root, []string{"src.txt/nested/file.go", ".dev-kit/shots"})
		require.NoError(t, err)
		assert.Equal(t, &StatResult{Exists: true, RelPath: ".dev-kit/shots", IsDir: true}, res)
	})

	t.Run("Given candidate has trailing slash pointing to a regular file, When Stat runs, Then it does not match as a directory", func(t *testing.T) {
		res, err := Stat(context.Background(), root, []string{"src.txt/"})
		require.NoError(t, err)
		assert.Equal(t, &StatResult{Exists: false}, res)
	})

	t.Run("Given no candidate exists or list is empty, When Stat runs, Then Exists is false without error", func(t *testing.T) {
		res, err := Stat(context.Background(), root, []string{"nope/a.ts", "nope/b.ts"})
		require.NoError(t, err)
		assert.Equal(t, &StatResult{Exists: false}, res)

		empty, err := Stat(context.Background(), root, nil)
		require.NoError(t, err)
		assert.Equal(t, &StatResult{Exists: false}, empty)
	})
}

func TestStat_BoundariesAndSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "ok.txt"), []byte("ok"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(root, "ok.txt"), filepath.Join(root, "in-link.txt")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "out-link.txt")))
	require.NoError(t, os.Symlink(filepath.Join(root, "missing.txt"), filepath.Join(root, "broken-link.txt")))

	t.Run("Given empty root, Then ErrNoCwd", func(t *testing.T) {
		_, err := Stat(context.Background(), "", []string{"ok.txt"})
		require.ErrorIs(t, err, ErrNoCwd)
	})

	t.Run("Given any candidate escapes root even after an existing one, Then ErrPathRefused", func(t *testing.T) {
		_, err := Stat(context.Background(), root, []string{"ok.txt", "../secret.txt"})
		require.ErrorIs(t, err, ErrPathRefused)

		_, err = Stat(context.Background(), root, []string{"/etc/passwd"})
		require.ErrorIs(t, err, ErrPathRefused)
	})

	t.Run("Given symlink staying inside root, Then Exists is true", func(t *testing.T) {
		res, err := Stat(context.Background(), root, []string{"in-link.txt"})
		require.NoError(t, err)
		assert.Equal(t, &StatResult{Exists: true, RelPath: "in-link.txt", IsDir: false}, res)
	})

	t.Run("Given symlink escaping root, Then ErrPathRefused", func(t *testing.T) {
		_, err := Stat(context.Background(), root, []string{"out-link.txt"})
		require.ErrorIs(t, err, ErrPathRefused)
	})

	t.Run("Given broken symlink inside root, Then treated as missing and falls through", func(t *testing.T) {
		res, err := Stat(context.Background(), root, []string{"broken-link.txt", "ok.txt"})
		require.NoError(t, err)
		assert.Equal(t, &StatResult{Exists: true, RelPath: "ok.txt", IsDir: false}, res)
	})

	t.Run("Given more candidates than MaxStatCandidates, Then ErrPathRefused", func(t *testing.T) {
		tooMany := make([]string, MaxStatCandidates+1)
		for i := range tooMany {
			tooMany[i] = "ok.txt"
		}
		_, err := Stat(context.Background(), root, tooMany)
		require.ErrorIs(t, err, ErrPathRefused)
	})
}
