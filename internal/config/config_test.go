package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// isolate gives a test its own folders: $XDG_CONFIG_HOME a temp dir,
// $AVELINE_CONFIG_DIR unset, $HOME another temp dir (never the real one).
func isolate(t *testing.T) string {
	t.Helper()
	xdg := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("AVELINE_CONFIG_DIR", "")
	return filepath.Join(xdg, "aveline")
}

var acme = Config{Default: "acme", Profiles: map[string]Profile{
	"acme": {APIURL: "https://a.example", Workspace: "acme", Token: "wsa_x"},
}}

func mode(t *testing.T, p string) os.FileMode {
	t.Helper()
	info, err := os.Stat(p)
	require.NoError(t, err)
	return info.Mode().Perm()
}

func TestAFreshWrite(t *testing.T) {
	dir := isolate(t)
	kept, err := Save(acme)
	require.NoError(t, err)
	assert.Empty(t, kept)

	assert.Equal(t, os.FileMode(0o600), mode(t, filepath.Join(dir, "config.toml")))
	assert.Equal(t, os.FileMode(0o700), mode(t, dir))
	c, err := Load()
	require.NoError(t, err)
	assert.Equal(t, acme, c)
	_, err = os.Stat(filepath.Join(dir, OldName))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestAV2FileIsRewrittenInPlace(t *testing.T) {
	dir := isolate(t)
	_, err := Save(acme)
	require.NoError(t, err)

	next := Config{Default: "b", Profiles: map[string]Profile{"b": {APIURL: "https://b.example", Workspace: "b", Token: "wsa_y"}}}
	kept, err := Save(next)
	require.NoError(t, err)
	assert.Empty(t, kept)
	c, err := Load()
	require.NoError(t, err)
	assert.Equal(t, next, c)
	entries, _ := os.ReadDir(dir)
	assert.Len(t, entries, 1, "config.toml alone: nothing moved aside, no temp file left")

	// A v2 file with no profile left (after the last logout) is still v2.
	kept, err = Save(Config{Profiles: map[string]Profile{}})
	require.NoError(t, err)
	assert.Empty(t, kept)
	kept, err = Save(acme)
	require.NoError(t, err)
	assert.Empty(t, kept)
}

func TestAnOldCLIsFileIsMovedAsideNotLost(t *testing.T) {
	dir := isolate(t)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	old := []byte("api_url = \"https://old.example\"\ntoken = \"avl_secret\"\nworkspace = \"mine\"\n")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), old, 0o644))

	kept, err := Save(acme)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, OldName), kept)
	got, err := os.ReadFile(kept)
	require.NoError(t, err)
	assert.Equal(t, old, got, "byte for byte")
	assert.Equal(t, os.FileMode(0o600), mode(t, kept))
	assert.Equal(t, os.FileMode(0o600), mode(t, filepath.Join(dir, "config.toml")))
	c, err := Load()
	require.NoError(t, err)
	assert.Equal(t, acme, c)

	// Another old file later (the old CLI logged in again) never
	// overwrites the first one kept.
	old2 := []byte("token = \"avl_second\"\n")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), old2, 0o600))
	kept2, err := Save(acme)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "config.v0.1.toml"), kept2)
	got, _ = os.ReadFile(kept)
	assert.Equal(t, old, got)
	got2, _ := os.ReadFile(kept2)
	assert.Equal(t, old2, got2)
}

func TestIsOldFormat(t *testing.T) {
	for _, tc := range []struct {
		file string
		old  bool
	}{
		{"api_url = \"https://a\"\ntoken = \"avl_x\"\n", true},
		{"workspace = \"w\"\n", true},
		{"token = \"avl_x\"\n", true},
		{"default = \"a\"\n[profiles.a]\napi_url = \"https://a\"\n", false},
		{"default = \"a\"\n", false},
		{"", false},
		{"api_url = \"https://a\"\n[profiles.a]\ntoken = \"t\"\n", false},
		{"not toml [", false},
	} {
		assert.Equal(t, tc.old, IsOldFormat([]byte(tc.file)), tc.file)
	}
}

func TestAVELINE_CONFIG_DIROverridesTheFolder(t *testing.T) {
	xdgDir := isolate(t)
	own := filepath.Join(t.TempDir(), "v2")
	t.Setenv("AVELINE_CONFIG_DIR", own)

	d, err := Dir()
	require.NoError(t, err)
	assert.Equal(t, own, d)
	p, err := Path()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(own, "config.toml"), p)

	_, err = Save(acme)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), mode(t, filepath.Join(own, "config.toml")))
	assert.Equal(t, os.FileMode(0o700), mode(t, own))
	_, err = os.Stat(xdgDir)
	assert.ErrorIs(t, err, os.ErrNotExist, "the XDG folder is untouched")

	require.NoError(t, WriteState("cursor", "acme", "7"))
	assert.Equal(t, "7", ReadState("cursor", "acme"))
	assert.Equal(t, os.FileMode(0o600), mode(t, filepath.Join(own, "state", "acme.cursor")))

	t.Setenv("AVELINE_CONFIG_DIR", "")
	d, _ = Dir()
	assert.Equal(t, xdgDir, d)
}
