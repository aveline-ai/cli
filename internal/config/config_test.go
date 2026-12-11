package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPathXDG(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	p, err := Path()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "aveline", "config.toml"), p)
}

func TestPathHomeFallback(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	p, err := Path()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".config", "aveline", "config.toml"), p)
}

func TestSaveLoadRoundTrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	in := Config{APIURL: "http://localhost:4000", Token: "avl_x", Workspace: "stable-pod"}
	require.NoError(t, Save(in))

	p, _ := Path()
	info, err := os.Stat(p)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	out, err := Load()
	require.NoError(t, err)
	assert.Equal(t, in, out)
}

func TestLoadMissingIsZero(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c, err := Load()
	require.NoError(t, err)
	assert.Equal(t, Config{}, c)
}

func TestResolvePrecedence(t *testing.T) {
	c := Config{APIURL: "http://from-config"}
	t.Setenv("AVELINE_API_URL", "")
	url, src := c.Resolve("")
	assert.Equal(t, "http://from-config", url)
	assert.Equal(t, SourceConfig, src)

	t.Setenv("AVELINE_API_URL", "http://from-env")
	url, src = c.Resolve("")
	assert.Equal(t, "http://from-env", url)
	assert.Equal(t, SourceEnv, src)

	url, src = c.Resolve("http://from-flag/")
	assert.Equal(t, "http://from-flag", url)
	assert.Equal(t, SourceFlag, src)
}

func TestResolveNoAddress(t *testing.T) {
	t.Setenv("AVELINE_API_URL", "")

	// No config at all: no address, and never the old default.
	url, src := Config{}.Resolve("")
	assert.Equal(t, "", url)
	assert.Equal(t, SourceNone, src)

	// A workspace but no token: still nothing to fall back on.
	url, src = Config{Workspace: "w"}.Resolve("")
	assert.Equal(t, "", url)
	assert.Equal(t, SourceNone, src)
}

func TestResolveTokenWithoutAddressHasNoDefault(t *testing.T) {
	// A login saved by an older CLI: a token but no api_url. No fallback.
	t.Setenv("AVELINE_API_URL", "")
	url, src := Config{Token: "avl_x"}.Resolve("")
	assert.Equal(t, "", url)
	assert.Equal(t, SourceNone, src)
}

func TestValidateURL(t *testing.T) {
	for _, ok := range []string{"https://wiki.example.com", "https://wiki.example.com:8443", "http://localhost:4000", "http://127.0.0.1:4790", "http://[::1]:4000"} {
		assert.Equal(t, "", ValidateURL(ok), ok)
	}
	for _, bad := range []string{"http://wiki.example.com", "ftp://wiki.example.com", "https://", "https://wiki.example.com/w/team", "https://u:p@wiki.example.com", "https://wiki.example.com?x=1", "not a url at all"} {
		assert.NotEqual(t, "", ValidateURL(bad), bad)
	}
}

func TestNormalizeURL(t *testing.T) {
	assert.Equal(t, "https://wiki.example.com", NormalizeURL(" wiki.example.com/ "))
	assert.Equal(t, "http://localhost:4000", NormalizeURL("http://localhost:4000//"))
	assert.Equal(t, "", NormalizeURL("  "))
}
