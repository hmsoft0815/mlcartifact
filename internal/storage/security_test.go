// Copyright (c) 2026 Michael Lechner. All rights reserved.

package storage

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A JSON artifact has the same suffix as a metadata sidecar. Its content is
// client-controlled and must never be read as metadata.
func TestStore_JSONArtifactIsNotMetadata(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		content  string
	}{
		{"empty object", "data.json", `{}`},
		{"expired lookalike", "old.json", `{"id":"x","expires_at":"2000-01-01T00:00:00Z"}`},
		{"double suffix", "report.json.json", `{"a":1}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := NewStore(t.TempDir())
			meta, err := store.Write(tt.filename, []byte(tt.content), "", 1, "test", "alice", "", nil, "")
			require.NoError(t, err)

			store.Cleanup()

			data, _, err := store.Read(meta.ID, "alice")
			require.NoError(t, err, "Cleanup must not delete a JSON artifact")
			assert.Equal(t, tt.content, string(data))

			items, err := store.List("alice", 0, 0, "")
			require.NoError(t, err)
			require.Len(t, items, 1, "artifact content must not show up as a second entry")
			assert.Equal(t, meta.ID, items[0].ID)

			deleted, err := store.Delete(meta.ID, "alice")
			require.NoError(t, err)
			assert.True(t, deleted)
			left, err := os.ReadDir(filepath.Join(store.BaseDir, "users", "alice"))
			require.NoError(t, err)
			assert.Empty(t, left, "Delete must remove data and sidecar")
		})
	}
}

func TestStore_CleanupRemovesExpired(t *testing.T) {
	store := NewStore(t.TempDir())
	meta, err := store.Write("old.txt", []byte("x"), "", 1, "test", "alice", "", nil, "")
	require.NoError(t, err)

	dir := filepath.Join(store.BaseDir, "users", "alice")
	sidecar := filepath.Join(dir, meta.ID+"_old.txt.json")
	require.NoError(t, os.WriteFile(sidecar, []byte(`{"id":"`+meta.ID+`","filename":"old.txt","expires_at":"2000-01-01T00:00:00Z"}`), 0o600))

	store.Cleanup()

	_, _, err = store.Read(meta.ID, "alice")
	assert.ErrorIs(t, err, ErrArtifactNotFound)
}

// The index is rebuilt from disk at start-up. An artifact whose content looks
// like metadata of another user must not redirect that user's virtual paths.
func TestStore_RebuildIndexIgnoresArtifactContent(t *testing.T) {
	base := t.TempDir()
	store := NewStore(base)

	victim, err := store.Write("secret.txt", []byte("victim data"), "", 1, "test", "victim", "", nil, "/docs/secret.txt")
	require.NoError(t, err)
	_, err = store.Write("evil.json", []byte(`{"id":"bogus","user_id":"victim","virtual_path":"/docs/secret.txt"}`), "", 1, "test", "zz_mallory", "", nil, "")
	require.NoError(t, err)

	restarted := NewStore(base)
	data, meta, err := restarted.Read("/docs/secret.txt", "victim")
	require.NoError(t, err)
	assert.Equal(t, victim.ID, meta.ID)
	assert.Equal(t, "victim data", string(data))
}

// "global" is a valid user ID and must not share an index with the global scope.
func TestStore_UserNamedGlobalIsSeparate(t *testing.T) {
	store := NewStore(t.TempDir())
	_, err := store.Write("a.txt", []byte("shared"), "", 1, "test", "", "", nil, "/internal/plans/a.txt")
	require.NoError(t, err)

	items, err := store.List("global", 0, 0, "/")
	require.NoError(t, err)
	assert.Empty(t, items, "user 'global' must not see the global scope's directories")

	_, err = store.Write("b.txt", []byte("mine"), "", 1, "test", "global", "", nil, "/internal/plans/a.txt")
	require.NoError(t, err)
	data, _, err := store.Read("/internal/plans/a.txt", "")
	require.NoError(t, err)
	assert.Equal(t, "shared", string(data), "user 'global' must not overwrite a global path mapping")
}

func TestStore_FilesArePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
	store := NewStore(filepath.Join(t.TempDir(), "store"))
	meta, err := store.Write("a.txt", []byte("x"), "", 1, "test", "alice", "", nil, "")
	require.NoError(t, err)
	_, err = store.Patch(meta.ID, "alice", []byte("y"), 0, 0, true)
	require.NoError(t, err)

	dir := filepath.Join(store.BaseDir, "users", "alice")
	fi, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), fi.Mode().Perm())

	for _, name := range []string{meta.ID + "_a.txt", meta.ID + "_a.txt.json"} {
		fi, err := os.Stat(filepath.Join(dir, name))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm(), name)
	}
}
