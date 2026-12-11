package cmd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/aveline-ai/cli/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fresh gives each test its own empty config dir and resets the
// per-run globals.
func fresh(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AVELINE_API_URL", "")
	t.Setenv("AVELINE_TOKEN", "")
	flagAPIURL, flagWorkspace, flagHuman = "", "", false
	legacyWarning = sync.Once{}
	isTerminal = func() bool { return false }
	stdinScanner = bufio.NewScanner(strings.NewReader(""))
}

// run executes the CLI with args and returns stdout, the warnings written
// to stderr, and the command's error.
func run(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var warn bytes.Buffer
	oldErr := stderr
	stderr = &warn
	defer func() { stderr = oldErr }()

	r, w, err := os.Pipe()
	require.NoError(t, err)
	oldOut := os.Stdout
	os.Stdout = w

	root := Root("1.2.3")
	root.SetArgs(args)
	root.SetOut(w)
	root.SetErr(&warn)
	runErr := root.Execute()

	w.Close()
	os.Stdout = oldOut
	out, _ := io.ReadAll(r)
	return string(out), warn.String(), runErr
}

// server is a fake Aveline answering /api/me; it counts requests.
func server(t *testing.T) (*httptest.Server, *int32) {
	t.Helper()
	var hits int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if r.URL.Path != "/api/me" || r.Header.Get("Authorization") != "Bearer avl_test" {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"ok":false,"error":{"code":"unauthorized","message":"no"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ok":true,"user":{"username":"arie"}}`))
	}))
	t.Cleanup(s.Close)
	return s, &hits
}

func TestNoConfigSaysHowToLogInAndCallsNothing(t *testing.T) {
	fresh(t)
	out, warn, err := run(t, "whoami")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "aveline login --api-url <your instance>")
	assert.Equal(t, "", out)
	assert.Equal(t, "", warn)

	_, _, err = run(t, "heartbeat")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no Aveline address configured")
}

func TestLegacyConfigWarnsOnceOnStderrOnly(t *testing.T) {
	fresh(t)
	require.NoError(t, config.Save(config.Config{Token: "avl_test"}))

	var warn bytes.Buffer
	stderr = &warn
	defer func() { stderr = os.Stderr }()

	url1, err := resolveURL()
	require.NoError(t, err)
	url2, err := resolveURL()
	require.NoError(t, err)

	assert.Equal(t, config.LegacyAPIURL, url1)
	assert.Equal(t, url1, url2)
	assert.Equal(t,
		"This CLI is using the old default address https://app.aveline.ai, which is being retired. Run: aveline login --api-url <your instance>\n",
		warn.String(), "exactly one line, once per run")
}

func TestLegacyConfigKeepsWorkingWithCleanJSONOnStdout(t *testing.T) {
	fresh(t)
	s, hits := server(t)
	old := config.LegacyAPIURL
	config.LegacyAPIURL = s.URL // the old default, played by a local server
	defer func() { config.LegacyAPIURL = old }()
	require.NoError(t, config.Save(config.Config{Token: "avl_test"}))

	out, warn, err := run(t, "whoami")
	require.NoError(t, err)
	assert.Equal(t, int32(1), atomic.LoadInt32(hits), "the request went to the old default")
	assert.Contains(t, warn, "which is being retired. Run: aveline login --api-url <your instance>")
	assert.Equal(t, 1, strings.Count(warn, "\n"), "one line")
	var v map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &v), "stdout is one JSON value: %q", out)
	assert.NotContains(t, out, "retired")
}

func TestAnAddressSilencesTheWarning(t *testing.T) {
	fresh(t)
	s, _ := server(t)
	require.NoError(t, config.Save(config.Config{Token: "avl_test"}))
	t.Setenv("AVELINE_API_URL", s.URL)
	out, warn, err := run(t, "whoami")
	require.NoError(t, err)
	assert.Equal(t, "", warn)
	assert.Contains(t, out, `"api_url":"`+s.URL+`"`)
}

func TestWhoamiShowsTheAddressInUse(t *testing.T) {
	fresh(t)
	s, hits := server(t)
	require.NoError(t, config.Save(config.Config{Token: "avl_test", APIURL: s.URL}))

	out, warn, err := run(t, "whoami")
	require.NoError(t, err)
	assert.Equal(t, "", warn)
	assert.True(t, strings.HasPrefix(out, `{"api_url":"`+s.URL+`",`), out)
	var v map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &v))
	assert.Equal(t, s.URL, v["api_url"])
	assert.Equal(t, "arie", v["user"].(map[string]any)["username"])
	assert.Equal(t, int32(1), atomic.LoadInt32(hits))
}

func TestVersionShowsTheAddressAndWhereItCameFrom(t *testing.T) {
	fresh(t)
	out, _, err := run(t, "--version")
	require.NoError(t, err)
	assert.Contains(t, out, "version 1.2.3")
	assert.Contains(t, out, "api_url: not set (run `aveline login --api-url <your instance>`)")

	fresh(t)
	require.NoError(t, config.Save(config.Config{Token: "avl_x", APIURL: "https://wiki.example.com"}))
	out, _, err = run(t, "--version")
	require.NoError(t, err)
	assert.Contains(t, out, "api_url: https://wiki.example.com (from config)")

	fresh(t)
	require.NoError(t, config.Save(config.Config{Token: "avl_x"}))
	out, _, err = run(t, "--version")
	require.NoError(t, err)
	assert.Contains(t, out, "api_url: https://app.aveline.ai (from old default)")
}

func TestLoginRequiresAnAddressWhenNotInteractive(t *testing.T) {
	fresh(t) // stdin is not a terminal: no prompt
	_, _, err := run(t, "login", "--token", "avl_test")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "aveline login --api-url <your instance>")
	cfg, _ := config.Load()
	assert.Equal(t, config.Config{}, cfg, "nothing saved")
}

func TestLoginSavesTheAddress(t *testing.T) {
	fresh(t)
	s, _ := server(t)
	out, _, err := run(t, "login", "--api-url", s.URL+"/", "--token", "avl_test")
	require.NoError(t, err)
	cfg, _ := config.Load()
	assert.Equal(t, s.URL, cfg.APIURL)
	assert.Equal(t, "avl_test", cfg.Token)
	assert.Contains(t, out, `"api_url":"`+s.URL+`"`)
}

func TestLoginTakesTheAddressFromTheEnvironment(t *testing.T) {
	fresh(t)
	s, _ := server(t)
	t.Setenv("AVELINE_API_URL", s.URL)
	_, _, err := run(t, "login", "--token", "avl_test")
	require.NoError(t, err)
	cfg, _ := config.Load()
	assert.Equal(t, s.URL, cfg.APIURL)
}

func TestReLoginKeepsTheSavedAddress(t *testing.T) {
	fresh(t)
	s, _ := server(t)
	require.NoError(t, config.Save(config.Config{APIURL: s.URL, Workspace: "team"}))
	_, _, err := run(t, "login", "--token", "avl_test")
	require.NoError(t, err)
	cfg, _ := config.Load()
	assert.Equal(t, config.Config{APIURL: s.URL, Token: "avl_test", Workspace: "team"}, cfg)
}

func TestLoginPromptsForTheAddressInATerminal(t *testing.T) {
	fresh(t)
	s, _ := server(t)
	isTerminal = func() bool { return true }
	stdinScanner = bufio.NewScanner(strings.NewReader(s.URL + "\navl_test\n"))
	_, _, err := run(t, "login")
	require.NoError(t, err)
	cfg, _ := config.Load()
	assert.Equal(t, s.URL, cfg.APIURL)
	assert.Equal(t, "avl_test", cfg.Token)
}
