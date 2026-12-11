package cmd

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/aveline-ai/cli/internal/api"
	"github.com/aveline-ai/cli/internal/config"
	"github.com/aveline-ai/cli/internal/output"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fixCommand = "aveline login --api-url https://<your instance>"

// fresh gives each test its own empty config dir (a fresh install) and
// resets the per-run globals.
func fresh(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AVELINE_API_URL", "")
	t.Setenv("AVELINE_TOKEN", "")
	flagAPIURL, flagWorkspace, flagHuman = "", "", false
	isTerminal = func() bool { return false }
	stdinScanner = bufio.NewScanner(strings.NewReader(""))
}

// run executes the CLI with args and returns stdout and the command's error.
func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	oldOut := os.Stdout
	os.Stdout = w

	root := Root("1.2.3")
	root.SetArgs(args)
	root.SetOut(w)
	root.SetErr(io.Discard)
	runErr := root.Execute()

	w.Close()
	os.Stdout = oldOut
	out, _ := io.ReadAll(r)
	return string(out), runErr
}

// apiErr asserts err is an API-style error (printed by Execute as the
// JSON envelope on stderr) with the given code and exit code.
func apiErr(t *testing.T, err error, code string, exit int) *api.Error {
	t.Helper()
	var e *api.Error
	require.True(t, errors.As(err, &e), "want an *api.Error, got %v", err)
	assert.Equal(t, code, e.Code)
	assert.Equal(t, exit, exitCode(e))
	return e
}

// exitCode is what Execute would exit with (output.PrintError's mapping),
// without printing.
func exitCode(e *api.Error) int {
	old := os.Stderr
	devnull, _ := os.Open(os.DevNull)
	os.Stderr = devnull
	defer func() { os.Stderr = old; devnull.Close() }()
	return output.PrintError(e)
}

// server is a fake Aveline: /api/heartbeat, and /api/me for the key
// avl_good. It records each request's path.
func server(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var paths []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/heartbeat":
			w.Write([]byte(`{"ok":true,"service":"aveline","version":"0.1.0"}`))
		case r.URL.Path == "/api/me" && r.Header.Get("Authorization") == "Bearer avl_good":
			w.Write([]byte(`{"ok":true,"user":{"username":"arie"},"workspaces":[{"slug":"team"}]}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"ok":false,"error":{"code":"unauthorized","message":"Invalid token."}}`))
		}
	}))
	t.Cleanup(s.Close)
	return s, &paths
}

func TestFreshInstallSaysWhatToRunAndCallsNothing(t *testing.T) {
	fresh(t)
	for _, verb := range []string{"whoami", "heartbeat", "list-workspaces"} {
		out, err := run(t, verb)
		e := apiErr(t, err, "no_api_url", 3)
		assert.Equal(t, "No Aveline address is configured. Run: "+fixCommand, e.Message, verb)
		assert.Equal(t, "", out, verb)
	}
}

func TestOldConfigWithTokenButNoAddressFailsNamingTheCommand(t *testing.T) {
	fresh(t)
	require.NoError(t, config.Save(config.Config{Token: "avl_good", Workspace: "team"}))
	out, err := run(t, "whoami")
	e := apiErr(t, err, "no_api_url", 3)
	assert.Contains(t, e.Message, "Run: "+fixCommand+" (your saved API key is kept)")
	assert.Contains(t, e.Message, "no longer assumes https://app.aveline.ai")
	assert.Equal(t, "", out)

	// The envelope Execute prints is one JSON line an agent can parse.
	b, _ := json.Marshal(map[string]any{"ok": false, "error": map[string]any{"code": e.Code, "message": e.Message}})
	assert.NotContains(t, string(b), "\n")
}

func TestTheOneCommandFixKeepsTheSavedKey(t *testing.T) {
	fresh(t)
	s, paths := server(t)
	require.NoError(t, config.Save(config.Config{Token: "avl_good", Workspace: "team"}))

	out, err := run(t, "login", "--api-url", s.URL+"/") // no --token, no prompt
	require.NoError(t, err)

	cfg, _ := config.Load()
	assert.Equal(t, config.Config{APIURL: s.URL, Token: "avl_good", Workspace: "team"}, cfg)
	assert.Equal(t, []string{"/api/heartbeat", "/api/me"}, *paths)
	var v map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &v), out)
	assert.Equal(t, s.URL, v["api_url"])
	assert.Equal(t, "arie", v["user"].(map[string]any)["username"])
	assert.NotNil(t, v["workspaces"], "prints the workspaces you see")

	// ...and every verb works again.
	out, err = run(t, "whoami")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(out, `{"api_url":"`+s.URL+`",`), out)
}

func TestEnvAndFlagOverrideTheSavedAddress(t *testing.T) {
	fresh(t)
	saved, savedPaths := server(t)
	env, envPaths := server(t)
	flag, flagPaths := server(t)
	require.NoError(t, config.Save(config.Config{APIURL: saved.URL, Token: "avl_good"}))

	out, err := run(t, "whoami")
	require.NoError(t, err)
	assert.Contains(t, out, `"api_url":"`+saved.URL+`"`)

	t.Setenv("AVELINE_API_URL", env.URL)
	out, err = run(t, "whoami")
	require.NoError(t, err)
	assert.Contains(t, out, `"api_url":"`+env.URL+`"`)

	out, err = run(t, "whoami", "--api-url", flag.URL)
	require.NoError(t, err)
	assert.Contains(t, out, `"api_url":"`+flag.URL+`"`)

	assert.Len(t, *savedPaths, 1)
	assert.Len(t, *envPaths, 1)
	assert.Len(t, *flagPaths, 1)

	// An address from the environment works even with no saved address.
	fresh(t)
	require.NoError(t, config.Save(config.Config{Token: "avl_good"}))
	t.Setenv("AVELINE_API_URL", env.URL)
	_, err = run(t, "whoami")
	require.NoError(t, err)
}

func TestABadAddressIsRefusedAndNothingIsSaved(t *testing.T) {
	for _, bad := range []string{"http://wiki.example.com", "ftp://wiki.example.com", "https://wiki.example.com/w/team"} {
		fresh(t)
		require.NoError(t, config.Save(config.Config{Token: "avl_good"}))
		_, err := run(t, "login", "--api-url", bad)
		e := apiErr(t, err, "invalid_api_url", 2)
		assert.Contains(t, e.Message, fixCommand, bad)
		cfg, _ := config.Load()
		assert.Equal(t, config.Config{Token: "avl_good"}, cfg, bad)
	}
}

func TestAnAddressThatIsNotAnAvelineIsRefused(t *testing.T) {
	fresh(t)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html>hello</html>`))
	}))
	defer other.Close()
	require.NoError(t, config.Save(config.Config{Token: "avl_good"}))
	_, err := run(t, "login", "--api-url", other.URL)
	e := apiErr(t, err, "not_aveline", 1)
	assert.Contains(t, e.Message, "did not answer as an Aveline instance")
	cfg, _ := config.Load()
	assert.Equal(t, "", cfg.APIURL)
}

func TestAnAddressThatRejectsTheKeyIsNotSaved(t *testing.T) {
	fresh(t)
	s, paths := server(t)
	require.NoError(t, config.Save(config.Config{Token: "avl_stale", Workspace: "team"}))
	_, err := run(t, "login", "--api-url", s.URL)
	e := apiErr(t, err, "unauthorized", 3)
	assert.Contains(t, e.Message, s.URL+" rejected this API key")
	assert.Contains(t, e.Message, "aveline login --api-url "+s.URL+" --token avl_...")
	assert.Equal(t, []string{"/api/heartbeat", "/api/me"}, *paths)
	cfg, _ := config.Load()
	assert.Equal(t, config.Config{Token: "avl_stale", Workspace: "team"}, cfg, "nothing changed")
}

func TestLoginWithANewKeyAndAddress(t *testing.T) {
	fresh(t)
	s, _ := server(t)
	_, err := run(t, "login", "--api-url", s.URL, "--token", "avl_good")
	require.NoError(t, err)
	cfg, _ := config.Load()
	assert.Equal(t, config.Config{APIURL: s.URL, Token: "avl_good"}, cfg)
}

func TestLoginWithoutAnyAddressWhenNotInteractive(t *testing.T) {
	fresh(t)
	_, err := run(t, "login", "--token", "avl_good")
	apiErr(t, err, "no_api_url", 3)
	cfg, _ := config.Load()
	assert.Equal(t, config.Config{}, cfg)
}

func TestLoginPromptsForAddressAndKeyInATerminal(t *testing.T) {
	fresh(t)
	s, _ := server(t)
	isTerminal = func() bool { return true }
	stdinScanner = bufio.NewScanner(strings.NewReader(s.URL + "\navl_good\n"))
	_, err := run(t, "login")
	require.NoError(t, err)
	cfg, _ := config.Load()
	assert.Equal(t, config.Config{APIURL: s.URL, Token: "avl_good"}, cfg)
}

func TestVersionShowsTheAddressAndWhereItCameFrom(t *testing.T) {
	fresh(t)
	out, err := run(t, "--version")
	require.NoError(t, err)
	assert.Contains(t, out, "version 1.2.3")
	assert.Contains(t, out, "api_url: not set (run `"+fixCommand+"`)")

	require.NoError(t, config.Save(config.Config{Token: "avl_x", APIURL: "https://wiki.example.com"}))
	out, err = run(t, "--version")
	require.NoError(t, err)
	assert.Contains(t, out, "api_url: https://wiki.example.com (from config)")
}
