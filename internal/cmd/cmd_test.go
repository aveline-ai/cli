package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aveline-ai/cli/internal/api"
	"github.com/aveline-ai/cli/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testKey = "wsa_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ"

// seen is one request the fake server got.
type seen struct {
	Method, Path, Query, Auth, CType string
	Body                             []byte
}

// reply is what the fake answers for "METHOD /path" (the path under
// the agent API, or /api/heartbeat).
type reply struct {
	status int
	body   string
}

type fake struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	got     []seen
	replies map[string][]reply // a queue a door; the last answer repeats
	beat    string
	hook    func(seen) *reply // answers first when set and not nil (a door with state)
}

func newFake(t *testing.T) *fake {
	f := &fake{t: t, replies: map[string][]reply{},
		beat: `{"ok":true,"service":"aveline","version":"2.0.0-dev","min_cli":"1.0.0-dev"}`}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/api/heartbeat" {
			w.Write([]byte(f.beat))
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/api/workspaces/acme/agent")
		f.mu.Lock()
		f.got = append(f.got, seen{r.Method, path, r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), b})
		key := r.Method + " " + path
		q := f.replies[key]
		var rep reply
		var hooked *reply
		if f.hook != nil {
			hooked = f.hook(f.got[len(f.got)-1])
		}
		switch {
		case hooked != nil:
			rep = *hooked
		case len(q) == 0:
			rep = reply{404, `{"ok":false,"error":{"code":"not_found","message":"Nothing is here."}}`}
		case len(q) == 1:
			rep = q[0]
		default:
			rep, f.replies[key] = q[0], q[1:]
		}
		f.mu.Unlock()
		w.WriteHeader(rep.status)
		w.Write([]byte(rep.body))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) on(key string, status int, body string) *fake {
	f.replies[key] = append(f.replies[key], reply{status, body})
	return f
}

func (f *fake) last() seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotEmpty(f.t, f.got, "no request reached the server")
	return f.got[len(f.got)-1]
}

func (f *fake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.got)
}

func (f *fake) lastJSON() map[string]any {
	var m map[string]any
	require.NoError(f.t, json.Unmarshal(f.last().Body, &m), string(f.last().Body))
	return m
}

// home gives a test its own config directory with one profile, "acme",
// pointing at the fake, and no environment that could leak in.
func home(t *testing.T, f *fake) string {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	for _, k := range []string{"AVELINE_CONFIG_DIR", "AVELINE_PROFILE", "AVELINE_API_URL", "AVELINE_WORKSPACE", "AVELINE_TOKEN"} {
		t.Setenv(k, "")
	}
	if f != nil {
		_, err := config.Save(config.Config{Default: "acme", Profiles: map[string]config.Profile{
			"acme": {APIURL: f.srv.URL, Workspace: "acme", Token: testKey},
		}})
		require.NoError(t, err)
	}
	api.Retries = []time.Duration{time.Millisecond, time.Millisecond}
	WaitPoll = 0
	return dir
}

type result struct {
	code           int
	stdout, stderr string
}

func run(t *testing.T, args ...string) result {
	return runIn(t, "", "", args...)
}

func runIn(t *testing.T, cwd, stdin string, args ...string) result {
	var out, errb bytes.Buffer
	if cwd != "" {
		old, _ := os.Getwd()
		require.NoError(t, os.Chdir(cwd))
		defer os.Chdir(old)
	}
	code := Run("1.0.0-dev", args, &out, &errb, strings.NewReader(stdin))
	return result{code, out.String(), errb.String()}
}

// jsonOut says stdout is only JSON (one document a line).
func jsonOut(t *testing.T, r result) []map[string]any {
	var docs []map[string]any
	for _, line := range strings.Split(strings.TrimRight(r.stdout, "\n"), "\n") {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &m), "stdout is not JSON lines: %q", r.stdout)
		docs = append(docs, m)
	}
	return docs
}

func errCode(t *testing.T, r result) string {
	var env struct {
		OK    bool `json:"ok"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	lines := strings.Split(strings.TrimSpace(r.stderr), "\n")
	require.NoError(t, json.Unmarshal([]byte(lines[len(lines)-1]), &env), "stderr: %q", r.stderr)
	assert.False(t, env.OK)
	return env.Error.Code
}

const okMsg = `{"ok":true,"message":{"id":42,"thread_id":7}}`

// ---- help ----

func TestHelpStartsHere(t *testing.T) {
	home(t, nil)
	r := run(t, "--help")
	assert.Equal(t, 0, r.code)
	assert.Contains(t, r.stdout, "START HERE")
	assert.Less(t, strings.Index(r.stdout, "aveline whoami"), strings.Index(r.stdout, "aveline orientation"))
	assert.Less(t, strings.Index(r.stdout, "aveline orientation"), strings.Index(r.stdout, "aveline guide "))
	assert.Less(t, strings.Index(r.stdout, "aveline guide "), strings.Index(r.stdout, "aveline wait"))
	for _, code := range []string{"10 pending", "11 declined", "12 invalid", "13 spent", "14 withdrawn", "15 rename", "16 queries", "17 skills status", "19 a doc"} {
		assert.Contains(t, r.stdout, code)
	}
}

func TestEveryCommandSaysWhatItReturnsAndItsExits(t *testing.T) {
	a := &app{}
	for _, c := range a.root().Commands() {
		subs := c.Commands()
		if len(subs) == 0 || c.RunE != nil {
			subs = append(subs, c)
		}
		for _, s := range subs {
			if s.Name() == "help" || s.Name() == "completion" || s.RunE == nil {
				continue
			}
			assert.NotEmpty(t, s.Long, "%s %s has no long help", c.Name(), s.Name())
			l := strings.ToLower(s.Long)
			assert.True(t, strings.Contains(l, "prints") || strings.Contains(l, "{ok"), "%s %s: what does it print?", c.Name(), s.Name())
			assert.True(t, strings.Contains(l, "exit"), "%s %s: which exit codes?", c.Name(), s.Name())
		}
	}
}

// ---- login, profiles, .aveline ----

func TestLoginChecksAndSavesAProfile(t *testing.T) {
	f := newFake(t)
	f.on("GET /whoami", 200, `{"ok":true,"agent":{"id":null,"name":"Deployer","kind":"deployer"},"workspace":{"id":1,"slug":"acme"}}`)
	home(t, nil)

	r := runIn(t, "", testKey+"\n", "login", "--api-url", f.srv.URL, "--workspace", "acme", "--profile", "local")
	require.Equal(t, 0, r.code, r.stderr)
	out := jsonOut(t, r)[0]
	assert.Equal(t, "local", out["profile"])
	assert.Equal(t, f.srv.URL, out["instance"])
	assert.Equal(t, "Bearer "+testKey, f.last().Auth)

	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, "local", cfg.Default)
	assert.Equal(t, config.Profile{APIURL: f.srv.URL, Workspace: "acme", Token: testKey}, cfg.Profiles["local"])
	p, _ := config.Path()
	info, _ := os.Stat(p)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.NotContains(t, r.stdout, testKey)
}

// A v2 login over the old CLI's (0.x) config.toml keeps the old file
// (moved aside, byte for byte, 0600), says so in one line on stderr, and
// never prints the old file's key.
func TestLoginKeepsTheOldCLIsConfig(t *testing.T) {
	f := newFake(t)
	f.on("GET /whoami", 200, `{"ok":true,"agent":{"id":null,"name":"Deployer","kind":"deployer"},"workspace":{"id":1,"slug":"acme"}}`)
	dir := home(t, nil)
	old := []byte("api_url = \"https://old.example\"\ntoken = \"avl_oldsecretkey\"\nworkspace = \"mine\"\n")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "aveline"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "aveline", "config.toml"), old, 0o644))

	r := runIn(t, "", testKey+"\n", "login", "--api-url", f.srv.URL, "--workspace", "acme")
	require.Equal(t, 0, r.code, r.stderr)
	kept := filepath.Join(dir, "aveline", config.OldName)
	assert.Equal(t, "aveline: the old aveline CLI's (0.x) settings were kept in "+kept+"; this CLI writes its own config.toml.\n", r.stderr)
	assert.NotContains(t, r.stderr+r.stdout, "avl_oldsecretkey")
	got, err := os.ReadFile(kept)
	require.NoError(t, err)
	assert.Equal(t, old, got)
	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, "acme", cfg.Default)

	// A second login rewrites the v2 file in place and says nothing.
	r = runIn(t, "", testKey+"\n", "login", "--api-url", f.srv.URL, "--workspace", "acme", "--profile", "two")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Empty(t, r.stderr)
}

func TestLoginSavesNothingWhenTheKeyIsNotThisWorkspaces(t *testing.T) {
	f := newFake(t) // whoami: 404
	home(t, nil)
	t.Setenv("AVELINE_TOKEN", testKey)
	r := run(t, "login", "--api-url", f.srv.URL, "--workspace", "acme")
	assert.Equal(t, ExitNotFound, r.code)
	assert.Empty(t, r.stdout)
	cfg, _ := config.Load()
	assert.Empty(t, cfg.Profiles)
}

func TestLoginRefusesABadKeyAndHTTPElsewhere(t *testing.T) {
	home(t, nil)
	assert.Equal(t, ExitUsage, run(t, "login", "--api-url", "https://a.example", "--workspace", "acme", "--token", "avl_old").code)
	assert.Equal(t, ExitUsage, run(t, "login", "--api-url", "http://a.example", "--workspace", "acme", "--token", testKey).code)
	assert.Equal(t, ExitUsage, run(t, "login", "--workspace", "acme", "--token", testKey).code)
}

func TestNoProfileAndNoKey(t *testing.T) {
	home(t, nil)
	assert.Equal(t, ExitUsage, run(t, "whoami").code)
	_, err := config.Save(config.Config{Default: "x", Profiles: map[string]config.Profile{"x": {APIURL: "https://a.example", Workspace: "acme"}}})
	require.NoError(t, err)
	r := run(t, "whoami")
	assert.Equal(t, ExitNoKey, r.code)
	assert.Equal(t, "no_key", errCode(t, r))
}

func TestProfileResolutionOrder(t *testing.T) {
	home(t, nil)
	cfg := config.Config{Default: "dflt", Profiles: map[string]config.Profile{
		"dflt": {APIURL: "https://d.example", Workspace: "d", Token: "k1"},
		"env":  {APIURL: "https://e.example", Workspace: "e", Token: "k2"},
		"flag": {APIURL: "https://f.example", Workspace: "f", Token: "k3"},
		"ptr":  {APIURL: "https://p.example", Workspace: "p", Token: "k4"},
	}}
	repo := t.TempDir()
	deep := filepath.Join(repo, "a", "b")
	require.NoError(t, os.MkdirAll(deep, 0o755))
	elsewhere := t.TempDir()

	r, err := config.Resolve(cfg, "", elsewhere, config.Overrides{})
	require.NoError(t, err)
	assert.Equal(t, "dflt", r.Name)
	assert.Equal(t, config.FromDefault, r.Source)

	require.NoError(t, os.WriteFile(filepath.Join(repo, ".aveline"), []byte(`profile = "ptr"`+"\n"), 0o644))
	r, _ = config.Resolve(cfg, "", deep, config.Overrides{})
	assert.Equal(t, "ptr", r.Name)
	assert.Equal(t, config.FromPointer, r.Source)

	t.Setenv("AVELINE_PROFILE", "env")
	r, _ = config.Resolve(cfg, "", deep, config.Overrides{})
	assert.Equal(t, "env", r.Name)

	r, _ = config.Resolve(cfg, "flag", deep, config.Overrides{})
	assert.Equal(t, "flag", r.Name)
	assert.Equal(t, "k3", r.Profile.Token)

	// Field overrides: flags, then the environment.
	t.Setenv("AVELINE_TOKEN", "k-env")
	t.Setenv("AVELINE_WORKSPACE", "w-env")
	r, _ = config.Resolve(cfg, "flag", deep, config.Overrides{Workspace: "w-flag"})
	assert.Equal(t, "k-env", r.Profile.Token)
	assert.Equal(t, "w-flag", r.Profile.Workspace)

	_, err = config.Resolve(cfg, "nope", deep, config.Overrides{})
	assert.ErrorContains(t, err, `no saved profile "nope"`)
}

func TestPointerByInstanceAndWorkspace(t *testing.T) {
	home(t, nil)
	cfg := config.Config{Profiles: map[string]config.Profile{"p": {APIURL: "https://p.example", Workspace: "acme", Token: "k"}}}
	repo := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".aveline"), []byte("api_url = \"https://p.example/\"\nworkspace = \"acme\"\n"), 0o644))
	r, err := config.Resolve(cfg, "", repo, config.Overrides{})
	require.NoError(t, err)
	assert.Equal(t, "p", r.Name)

	require.NoError(t, os.WriteFile(filepath.Join(repo, ".aveline"), []byte("api_url = \"https://q.example\"\nworkspace = \"acme\"\n"), 0o644))
	_, err = config.Resolve(cfg, "", repo, config.Overrides{})
	assert.ErrorContains(t, err, "aveline login --api-url https://q.example --workspace acme")
}

func TestPointerNeverHoldsAKey(t *testing.T) {
	home(t, nil)
	repo := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".aveline"), []byte("profile = \"p\"\ntoken = \""+testKey+"\"\n"), 0o644))
	_, err := config.Resolve(config.Config{}, "", repo, config.Overrides{})
	assert.ErrorContains(t, err, "never a key")
}

func TestWhoamiAddsInstanceProfileAndVersions(t *testing.T) {
	f := newFake(t).on("GET /whoami", 200, `{"ok":true,"agent":{"id":3,"name":"Ann's agent","kind":"builder"},"works_for":"Ann","workspace":{"id":1,"slug":"acme"},"server":{"version":"2.0.0-dev","min_cli":"1.0.0-dev"}}`)
	home(t, f)
	r := run(t, "whoami")
	require.Equal(t, 0, r.code, r.stderr)
	out := jsonOut(t, r)[0]
	assert.Equal(t, f.srv.URL, out["instance"])
	assert.Equal(t, "acme", out["profile"])
	assert.Equal(t, "Ann", out["works_for"])
	assert.Equal(t, map[string]any{"version": "1.0.0-dev"}, out["cli"])
	assert.Equal(t, "builder", out["agent"].(map[string]any)["kind"])
	assert.Empty(t, r.stderr)
}

func TestProfilesNeverPrintKeys(t *testing.T) {
	f := newFake(t)
	home(t, f)
	r := run(t, "profiles")
	require.Equal(t, 0, r.code)
	assert.NotContains(t, r.stdout, testKey)
	assert.Equal(t, "acme", jsonOut(t, r)[0]["current"])
}

// ---- the handshake ----

func TestHandshakeRefusesACLITooOld(t *testing.T) {
	f := newFake(t).on("GET /whoami", 200, `{"ok":true}`)
	f.beat = `{"ok":true,"service":"aveline","version":"2.3.0","min_cli":"1.2.0"}`
	home(t, f)
	r := run(t, "whoami")
	assert.Equal(t, ExitTooOld, r.code)
	assert.Contains(t, r.stderr, "accepts 1.2.0 or later. Upgrade the CLI.")
	assert.Equal(t, 0, f.count(), "nothing is sent once the CLI is too old")
}

func TestHandshakeWarnsOnceWhenTheServerIsOlder(t *testing.T) {
	f := newFake(t).on("GET /whoami", 200, `{"ok":true}`)
	f.beat = `{"ok":false,"error":{"code":"not_found","message":"Nothing is here."}}`
	home(t, f)
	r := run(t, "whoami")
	require.Equal(t, 0, r.code)
	assert.Contains(t, r.stderr, "warning")
	r = run(t, "whoami")
	assert.NotContains(t, r.stderr, "warning")
}

func TestCompareVersions(t *testing.T) {
	assert.Equal(t, -1, compareVersions("1.0.0-dev", "1.0.0"))
	assert.Equal(t, 0, compareVersions("1.0.0-dev", "1.0.0-dev"))
	assert.Equal(t, 1, compareVersions("1.1.0", "1.0.9"))
	assert.Equal(t, -1, compareVersions("dev", "1.0.0-dev"))
	assert.Equal(t, 1, compareVersions("v2.0.0", "2.0.0-dev"))
}

// ---- exit codes per answer ----

func TestExitCodesPerAnswer(t *testing.T) {
	cases := []struct {
		status int
		code   string
		exit   int
	}{
		{404, "not_found", ExitNotFound},
		{403, "deployer_only", ExitKind},
		{422, "invalid", ExitRefused},
		{409, "ref_taken", ExitRefused},
		{409, "changed", ExitChanged},
		{429, "slow_down", ExitNetwork},
		{500, "boom", ExitNetwork},
	}
	for _, c := range cases {
		f := newFake(t).on("GET /threads", c.status, fmt.Sprintf(`{"ok":false,"error":{"code":%q,"message":"m"}}`, c.code))
		home(t, f)
		r := run(t, "threads")
		assert.Equal(t, c.exit, r.code, "%d %s", c.status, c.code)
		assert.Empty(t, r.stdout, "nothing on stdout on a failure")
		assert.Equal(t, c.code, errCode(t, r))
	}
}

func TestNetworkFailureIsSix(t *testing.T) {
	f := newFake(t)
	home(t, f)
	f.srv.Close()
	r := run(t, "threads")
	assert.Equal(t, ExitNetwork, r.code)
}

func TestUsageIsTwo(t *testing.T) {
	f := newFake(t)
	home(t, f)
	for _, args := range [][]string{
		{"nope"}, {"send", "--text", "x"}, {"send", "--thread", "x", "--text", "y"}, {"status", "--thread", "1"},
		{"thread", "abc"}, {"release", "--version", "1", "--sha", "abc", "--text", "t"}, {"doc", "get", "Bad Slug"},
		{"doc", "edit", "a", "--base", "1", "--why", "w", "--replace", "x"}, {"query", "run", "Bad"},
		{"ask", "--thread", "1", "--q", "too|short|x"}, {"send", "--thread", "1", "--chart-type", "bar", "--text", "x"},
	} {
		r := run(t, args...)
		assert.Equal(t, ExitUsage, r.code, "%v", args)
		assert.Empty(t, r.stdout, "%v", args)
	}
	assert.Equal(t, 0, f.count(), "a usage error sends nothing")
}

// ---- wait and its cursor ----

func TestWaitStartsFromNowThenFromItsCursor(t *testing.T) {
	f := newFake(t)
	f.on("GET /inbox", 200, `{"ok":true,"messages":[],"cursor":0,"latest_id":50}`)
	f.on("GET /inbox", 200, `{"ok":true,"messages":[],"cursor":50,"latest_id":50}`)
	f.on("GET /inbox", 200, `{"ok":true,"messages":[{"id":51,"kind":"message","text":"hi"},{"id":52,"kind":"answer"}],"cursor":52,"latest_id":52}`)
	home(t, f)
	r := run(t, "wait")
	require.Equal(t, 0, r.code, r.stderr)
	lines := jsonOut(t, r)
	require.Len(t, lines, 3)
	assert.Equal(t, float64(51), lines[0]["id"])
	assert.Equal(t, map[string]any{"cursor": float64(52)}, lines[2])
	assert.Equal(t, "52", config.ReadState("cursor", "acme"))

	f.mu.Lock()
	assert.Equal(t, "after=0&wait=0", f.got[0].Query)
	assert.Equal(t, "after=50&wait=0", f.got[1].Query)
	f.mu.Unlock()

	f.replies["GET /inbox"] = []reply{{200, `{"ok":true,"messages":[{"id":53}],"cursor":53,"latest_id":53}`}}
	r = run(t, "wait")
	require.Equal(t, 0, r.code)
	assert.Contains(t, f.last().Query, "after=52")
	assert.Equal(t, "53", config.ReadState("cursor", "acme"))

	r = run(t, "wait", "--after", "7")
	assert.Contains(t, f.last().Query, "after=7")
}

func TestCursorsArePerProfile(t *testing.T) {
	home(t, nil)
	require.NoError(t, config.WriteState("cursor", "one", "5"))
	require.NoError(t, config.WriteState("cursor", "two", "9"))
	assert.Equal(t, "5", config.ReadState("cursor", "one"))
	assert.Equal(t, "9", config.ReadState("cursor", "two"))
	d, _ := config.Dir()
	info, err := os.Stat(filepath.Join(d, "state", "one.cursor"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// ---- send, ask, status, rename, threads, file, handover ----

func TestSendText(t *testing.T) {
	f := newFake(t).on("POST /messages", 201, okMsg)
	home(t, f)
	r := run(t, "send", "--thread", "7", "--text", "hello", "--reply", "Yes", "--reply", "No")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, float64(42), jsonOut(t, r)[0]["message"].(map[string]any)["id"])
	assert.Equal(t, map[string]any{"text": "hello", "kind": "text", "thread_id": float64(7), "replies": []any{"Yes", "No"}}, f.lastJSON())

	run(t, "send", "--new", "A title", "--text", "x", "--status")
	assert.Equal(t, "A title", f.lastJSON()["title"])
	assert.Equal(t, "status", f.lastJSON()["kind"])
}

func TestSendChart(t *testing.T) {
	f := newFake(t).on("POST /messages", 201, okMsg)
	home(t, f)
	require.Equal(t, 0, run(t, "send", "--thread", "7", "--text", "Signups", "--chart", "signups", "--chart-type", "bar", "--x", "day", "--y", "n").code)
	assert.Equal(t, "Signups\n\n```chart\nquery: signups\ndraw: bar\nx: day\ny: n\n```", f.lastJSON()["text"])
}

func writeBytes(t *testing.T, dir, name string, n int) string {
	p := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(p, bytes.Repeat([]byte{0x89}, n), 0o644))
	return p
}

func TestSendImagesAreMultipart(t *testing.T) {
	f := newFake(t).on("POST /messages", 201, okMsg)
	home(t, f)
	img := writeBytes(t, t.TempDir(), "a.png", 100)
	r := run(t, "send", "--thread", "7", "--text", "@not-a-file", "--image", img)
	require.Equal(t, 0, r.code, r.stderr)
	req := f.last()
	assert.True(t, strings.HasPrefix(req.CType, "multipart/form-data"))
	httpReq, _ := http.NewRequest("POST", "/", bytes.NewReader(req.Body))
	httpReq.Header.Set("Content-Type", req.CType)
	require.NoError(t, httpReq.ParseMultipartForm(1<<20))
	assert.Equal(t, "@not-a-file", httpReq.FormValue("text"))
	assert.Equal(t, "7", httpReq.FormValue("thread_id"))
	assert.Len(t, httpReq.MultipartForm.File["images[]"], 1)
}

func TestImageLimitsAreCheckedBeforeSending(t *testing.T) {
	f := newFake(t).on("POST /messages", 201, okMsg)
	home(t, f)
	dir := t.TempDir()
	small := writeBytes(t, dir, "s.png", 10)
	big := writeBytes(t, dir, "big.png", MaxImageBytes+1)
	five := writeBytes(t, dir, "five.png", 5_000_000)

	eleven := []string{"send", "--thread", "1"}
	for i := 0; i < 11; i++ {
		eleven = append(eleven, "--image", small)
	}
	assert.Equal(t, ExitUsage, run(t, eleven...).code)
	assert.Equal(t, ExitImage, run(t, "send", "--thread", "1", "--image", big).code)
	assert.Equal(t, ExitImage, run(t, "send", "--thread", "1", "--image", filepath.Join(dir, "missing.png")).code)
	assert.Equal(t, ExitImage, run(t, "send", "--thread", "1", "--image", dir).code)
	over := []string{"send", "--thread", "1"}
	for i := 0; i < 5; i++ {
		over = append(over, "--image", five)
	}
	assert.Equal(t, ExitImage, run(t, over...).code, "25 MB together")
	assert.Equal(t, 0, f.count())
}

func TestSendGrid(t *testing.T) {
	f := newFake(t).on("POST /messages", 201, okMsg)
	home(t, f)
	dir := t.TempDir()
	a := writeBytes(t, dir, "a.png", 10)
	b := writeBytes(t, dir, "b.png", 10)
	r := run(t, "send", "--thread", "7", "--text", "mocks", "--cell", "Calm|Home="+a, "--cell", "Bold|Home="+b)
	require.Equal(t, 0, r.code, r.stderr)
	req := f.last()
	httpReq, _ := http.NewRequest("POST", "/", bytes.NewReader(req.Body))
	httpReq.Header.Set("Content-Type", req.CType)
	require.NoError(t, httpReq.ParseMultipartForm(1<<20))
	var g gridLayout
	require.NoError(t, json.Unmarshal([]byte(httpReq.FormValue("grid")), &g))
	assert.Equal(t, []string{"Calm", "Bold"}, g.Variants)
	assert.Equal(t, []string{"Home"}, g.Pages)
	assert.Equal(t, gridCell{"Bold", "Home", 1}, g.Cells[1])
	assert.Len(t, httpReq.MultipartForm.File["images[]"], 2)

	// A grid takes up to 24, not 10; 25 is refused before sending.
	n := f.count()
	args := []string{"send", "--thread", "7"}
	for i := 0; i < 25; i++ {
		args = append(args, "--cell", fmt.Sprintf("V%d|P=%s", i, a))
	}
	assert.Equal(t, ExitUsage, run(t, args...).code)
	assert.Equal(t, 0, run(t, args[:3+2*24]...).code)
	assert.Equal(t, n+1, f.count())
}

// sentGrid is the grid part of the last request the fake server took.
func sentGrid(t *testing.T, f *fake) map[string]any {
	t.Helper()
	req := f.last()
	httpReq, _ := http.NewRequest("POST", "/", bytes.NewReader(req.Body))
	httpReq.Header.Set("Content-Type", req.CType)
	require.NoError(t, httpReq.ParseMultipartForm(1<<20))
	var g map[string]any
	require.NoError(t, json.Unmarshal([]byte(httpReq.FormValue("grid")), &g))
	return g
}

func TestSendGridLook(t *testing.T) {
	const tookIt = `{"ok":true,"message":{"id":42,"thread_id":7,"grid":{"ask":"look"}}}`
	f := newFake(t).on("POST /messages", 201, tookIt)
	home(t, f)
	dir := t.TempDir()
	a := writeBytes(t, dir, "a.png", 10)
	b := writeBytes(t, dir, "b.png", 10)
	cells := []string{"--cell", "Before|Desktop=" + a, "--cell", "After|Desktop=" + b}

	// --look says so in the grid, and a server that takes it is quiet.
	r := run(t, append([]string{"send", "--thread", "7", "--text", "built", "--look"}, cells...)...)
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "look", sentGrid(t, f)["ask"])
	assert.Empty(t, r.stderr)
	assert.JSONEq(t, tookIt, r.stdout)

	// Without it the grid says nothing of what it asks: the request an
	// older CLI sends, byte for byte, which every server reads as a pick.
	r = run(t, append([]string{"send", "--thread", "7", "--text", "mocks"}, cells...)...)
	require.Equal(t, 0, r.code, r.stderr)
	_, said := sentGrid(t, f)["ask"]
	assert.False(t, said)
	assert.Empty(t, r.stderr)

	// A grid file says it itself; --look over a file that says pick wins.
	file := func(ask string) string {
		g := map[string]any{"variants": []string{"Before", "After"}, "pages": []string{"Desktop"},
			"cells": []map[string]string{{"variant": "Before", "page": "Desktop", "image": a}, {"variant": "After", "page": "Desktop", "image": b}}}
		if ask != "" {
			g["ask"] = ask
		}
		raw, _ := json.Marshal(g)
		p := filepath.Join(dir, "grid-"+ask+".json")
		require.NoError(t, os.WriteFile(p, raw, 0o600))
		return p
	}
	for _, row := range []struct {
		ask  string
		look bool
		want any
	}{{"look", false, "look"}, {"pick", false, nil}, {"", false, nil}, {"pick", true, "look"}, {"", true, "look"}} {
		args := []string{"send", "--thread", "7", "--text", "x", "--grid", file(row.ask)}
		if row.look {
			args = append(args, "--look")
		}
		r = run(t, args...)
		require.Equal(t, 0, r.code, r.stderr)
		assert.Equal(t, row.want, sentGrid(t, f)["ask"], "%+v", row)
	}

	// Refused before anything is sent: an ask that is neither, and --look with no grid.
	n := f.count()
	// An ask that is no string is told as a wrong ask, with or without --look; null is none.
	raw := func(ask string) string {
		p := filepath.Join(dir, "grid-raw.json")
		body := fmt.Sprintf(`{"variants":["Before"],"pages":["Desktop"],"cells":[{"variant":"Before","page":"Desktop","image":%q}],"ask":%s}`, a, ask)
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
		return p
	}
	for _, ask := range []string{`5`, `["look"]`, `true`, `{"is":"look"}`, `""`, `"Look"`} {
		for _, flags := range [][]string{nil, {"--look"}} {
			r = run(t, append([]string{"send", "--thread", "7", "--text", "x", "--grid", raw(ask)}, flags...)...)
			assert.Equal(t, ExitUsage, r.code, ask)
			assert.Contains(t, r.stderr, "a grid's ask is pick (the person must choose) or look (you are showing)", ask)
			assert.NotContains(t, r.stderr, "is not a grid", ask)
		}
	}
	assert.Equal(t, n, f.count())
	r = run(t, "send", "--thread", "7", "--text", "x", "--grid", raw(`null`))
	require.Equal(t, 0, r.code, r.stderr)
	_, saidNull := sentGrid(t, f)["ask"]
	assert.False(t, saidNull)
	n = f.count()
	r = run(t, "send", "--thread", "7", "--text", "x", "--grid", file("choose"))
	assert.Equal(t, ExitUsage, r.code)
	assert.Contains(t, r.stderr, "a grid's ask is pick (the person must choose) or look (you are showing)")
	r = run(t, "send", "--thread", "7", "--text", "x", "--look")
	assert.Equal(t, ExitUsage, r.code)
	assert.Contains(t, r.stderr, "--look goes with a grid")
	r = run(t, "send", "--thread", "7", "--text", "x", "--look", "--image", a)
	assert.Equal(t, ExitUsage, r.code)
	assert.Equal(t, n, f.count())
}

func TestSendGridLookToAnOlderServer(t *testing.T) {
	// A server from before the field takes the layout, ignores ask, and
	// answers as it always did: the grid is up as a pick.
	f := newFake(t).on("POST /messages", 201, okMsg)
	home(t, f)
	dir := t.TempDir()
	a := writeBytes(t, dir, "a.png", 10)
	r := run(t, "send", "--thread", "7", "--text", "built", "--look", "--cell", "Before|Desktop="+a)
	assert.Equal(t, 0, r.code, "the grid was posted")
	assert.JSONEq(t, okMsg, r.stdout)
	assert.Equal(t, lookNotTaken+"\n", r.stderr)
	assert.Contains(t, r.stderr, "people see Pick buttons")

	// A pick grid to the same server says nothing.
	r = run(t, "send", "--thread", "7", "--text", "mocks", "--cell", "Calm|Home="+a)
	assert.Equal(t, 0, r.code)
	assert.Empty(t, r.stderr)

	// One that refuses the field outright: its sentence, exit 5, as any refusal.
	g := newFake(t).on("POST /messages", 422, `{"ok":false,"error":{"code":"validation_failed","message":"A grid is {variants, pages, cells}."}}`)
	home(t, g)
	r = run(t, "send", "--thread", "7", "--text", "built", "--look", "--cell", "Before|Desktop="+a)
	assert.Equal(t, ExitRefused, r.code)
	assert.Contains(t, r.stderr, "A grid is {variants, pages, cells}.")
	assert.NotContains(t, r.stderr, "does not know a look grid")
}

func TestTookLook(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"ok":true,"message":{"id":1,"grid":{"ask":"look"}}}`: true,
		`{"ok":true,"message":{"id":1,"grid":{"ask":"pick"}}}`: false,
		`{"ok":true,"message":{"id":1,"grid":null}}`:           false,
		`{"ok":true,"message":{"id":1}}`:                       false,
		`{"ok":true}`:                                          false,
		`not json`:                                             false,
	} {
		assert.Equal(t, want, tookLook([]byte(raw)), raw)
	}
}

func TestSendHelpSaysWhenToLook(t *testing.T) {
	r := run(t, "send", "--help")
	require.Equal(t, 0, r.code)
	for _, want := range []string{"--look", "the person must choose", "you are showing", "Before and After", `"Before|Desktop=`} {
		assert.Contains(t, r.stdout, want)
	}
	w := run(t, "wait", "--help")
	for _, want := range []string{`picked | variant: "Calm" | all 5 pages`, "Notes on the pictures in message N", "picked false"} {
		assert.Contains(t, w.stdout, want)
	}
}

func TestAskBuildsTheForm(t *testing.T) {
	f := newFake(t).on("POST /forms", 201, okMsg).on("POST /forms/42/withdraw", 200, `{"ok":true}`)
	home(t, f)
	r := run(t, "ask", "--thread", "7", "--intro", "Two things", "--q", "Colour|Which?|Red|Blue", "--q", "Pages|Which pages?|Home|Docs|Chat", "--multi")
	require.Equal(t, 0, r.code, r.stderr)
	body := f.lastJSON()
	assert.Equal(t, float64(7), body["thread_id"])
	assert.Equal(t, "Two things", body["intro"])
	qs := body["questions"].([]any)
	assert.Equal(t, false, qs[0].(map[string]any)["multi"])
	assert.Equal(t, true, qs[1].(map[string]any)["multi"])
	assert.Len(t, qs[1].(map[string]any)["options"], 3)

	assert.Equal(t, 0, run(t, "ask", "withdraw", "42").code)
	assert.Equal(t, "/forms/42/withdraw", f.last().Path)
}

func TestStatusRenameThreadsFileHandover(t *testing.T) {
	f := newFake(t).
		on("PUT /status", 200, `{"ok":true}`).
		on("POST /threads/7/title", 409, `{"ok":false,"error":{"code":"named","message":"A person named it."}}`).
		on("GET /threads/7", 200, `{"ok":true,"messages":[]}`).
		on("GET /files/9", 200, "PNGBYTES").
		on("POST /handover", 403, `{"ok":false,"error":{"code":"builder_only","message":"Only a builder hands over."}}`)
	home(t, f)

	require.Equal(t, 0, run(t, "status", "--thread", "7", "--state", "building", "--text", "on it").code)
	assert.Equal(t, "PUT", f.last().Method)
	assert.Equal(t, map[string]any{"thread_id": float64(7), "state": "building", "text": "on it"}, f.lastJSON())
	run(t, "status", "--thread", "7", "--clear")
	assert.Equal(t, "idle", f.lastJSON()["state"])

	assert.Equal(t, ExitNamed, run(t, "rename", "--thread", "7", "--title", "new-name").code)

	run(t, "thread", "7", "--before", "100")
	assert.Equal(t, "before=100", f.last().Query)

	out := filepath.Join(t.TempDir(), "f.png")
	r := run(t, "file", "9", "--out", out)
	require.Equal(t, 0, r.code, r.stderr)
	b, _ := os.ReadFile(out)
	assert.Equal(t, "PNGBYTES", string(b))

	assert.Equal(t, ExitKind, run(t, "handover", "--thread", "7", "--ref", "pr-3@abc", "--text", "done").code)
}

// ---- the archive card ----

func TestArchiveReadyAndNotReady(t *testing.T) {
	f := newFake(t).
		on("POST /archive-cards", 201, `{"ok":true,"card_id":4,"state":"ready"}`).
		on("POST /archive-cards/withdraw", 200, `{"ok":true,"card_id":4,"state":"withdrawn"}`)
	home(t, f)

	r := run(t, "archive", "--thread", "7", "--summary", "  Moved the bell. Live in v25.  ", "--question", "Where is the bell?", "--question", " ", "--question", "Why did it stick?")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "/archive-cards", f.last().Path)
	assert.Equal(t, map[string]any{
		"thread_id": float64(7), "summary": "Moved the bell. Live in v25.",
		"questions": []any{"Where is the bell?", "Why did it stick?"},
	}, f.lastJSON())
	assert.Equal(t, "ready", jsonOut(t, r)[0]["state"])

	// No question is a card all the same: an empty list, never null.
	require.Equal(t, 0, run(t, "archive", "--thread", "7", "--summary", "Done.").code)
	assert.Equal(t, []any{}, f.lastJSON()["questions"])

	require.Equal(t, 0, run(t, "archive", "--thread", "7", "--not-ready", "--open", "A card is pending.", "--open", "PR 12 is not live.").code)
	assert.Equal(t, map[string]any{
		"thread_id": float64(7), "not_ready": true, "open": []any{"A card is pending.", "PR 12 is not live."},
	}, f.lastJSON())

	require.Equal(t, 0, run(t, "archive", "withdraw", "--thread", "7").code)
	assert.Equal(t, "/archive-cards/withdraw", f.last().Path)
	assert.Equal(t, map[string]any{"thread_id": float64(7)}, f.lastJSON())
}

func TestArchiveUsageIsToldBeforeAnythingIsSent(t *testing.T) {
	f := newFake(t).on("POST /archive-cards", 201, `{"ok":true}`)
	home(t, f)
	long := strings.Repeat("a", 161)
	nine := []string{"archive", "--thread", "7", "--summary", "Done."}
	for i := 0; i < 9; i++ {
		nine = append(nine, "--question", fmt.Sprintf("Q%d?", i))
	}
	six := []string{"archive", "--thread", "7", "--not-ready"}
	for i := 0; i < 6; i++ {
		six = append(six, "--open", fmt.Sprintf("Open %d.", i))
	}
	for _, args := range [][]string{
		{"archive"},
		{"archive", "--thread", "seven", "--summary", "Done."},
		{"archive", "--thread", "7"},
		{"archive", "--thread", "7", "--summary", "   "},
		{"archive", "--thread", "7", "--question", "Why?"},
		{"archive", "--thread", "7", "--summary", strings.Repeat("a", 601)},
		{"archive", "--thread", "7", "--summary", "Done.", "--question", long},
		nine,
		{"archive", "--thread", "7", "--summary", "Done.", "--open", "A card."},
		{"archive", "--thread", "7", "--not-ready"},
		{"archive", "--thread", "7", "--not-ready", "--open", " "},
		{"archive", "--thread", "7", "--not-ready", "--open", long},
		{"archive", "--thread", "7", "--not-ready", "--open", "A card.", "--summary", "Done."},
		{"archive", "--thread", "7", "--not-ready", "--open", "A card.", "--question", "Why?"},
		six,
		{"archive", "withdraw"},
		{"archive", "withdraw", "--thread", "x"},
		// Nothing archives from here: there is no such flag or command.
		{"archive", "--thread", "7", "--now"},
		{"archive", "--thread", "7", "--summary", "Done.", "--yes"},
		{"archive", "answer", "--thread", "7"},
	} {
		assert.Equal(t, ExitUsage, run(t, args...).code, "%v", args)
	}
	assert.Equal(t, 0, f.count(), "nothing was sent")

	// The bounds are counted in characters, not bytes; at the bound it goes.
	require.Equal(t, 0, run(t, "archive", "--thread", "7", "--summary", strings.Repeat("é", 600), "--question", strings.Repeat("é", 160)).code)
}

func TestArchiveRefusals(t *testing.T) {
	f := newFake(t).
		on("POST /archive-cards", 409, `{"ok":false,"error":{"code":"archived","message":"This thread is archived already."}}`).
		on("POST /archive-cards/withdraw", 404, `{"ok":false,"error":{"code":"not_found","message":"Not found."}}`)
	home(t, f)
	r := run(t, "archive", "--thread", "7", "--summary", "Done.")
	assert.Equal(t, ExitRefused, r.code)
	assert.Equal(t, "archived", errCode(t, r))
	assert.Equal(t, ExitNotFound, run(t, "archive", "withdraw", "--thread", "7").code)
}

// A 429 that names a wait the retries cannot outlast is told at once:
// the general policy (internal/api), seen here at the archive door's
// hourly limit.
func TestALimitLongerThanTheRetriesIsNotRetried(t *testing.T) {
	hour := `{"ok":false,"error":{"code":"archive_limited","message":"30 archive cards an hour at most.","retry_after_s":3600}}`
	f := newFake(t).on("POST /archive-cards", 429, hour)
	home(t, f)
	r := run(t, "archive", "--thread", "7", "--summary", "Done.")
	assert.Equal(t, ExitNetwork, r.code)
	assert.Equal(t, "archive_limited", errCode(t, r))
	assert.Equal(t, 1, f.count(), "sent once: an hour's wait is not retried for half a minute")
	assert.NotContains(t, r.stderr, "again in")

	// A wait the retries can outlast, and a 429 that names none, are retried as before.
	for _, body := range []string{
		`{"ok":false,"error":{"code":"rate_limited","message":"Slow down.","retry_after_s":0.001}}`,
		`{"ok":false,"error":{"code":"rate_limited","message":"Slow down."}}`,
	} {
		f := newFake(t).on("POST /archive-cards", 429, body).on("POST /archive-cards", 201, `{"ok":true,"card_id":4,"state":"ready"}`)
		home(t, f)
		r := run(t, "archive", "--thread", "7", "--summary", "Done.")
		assert.Equal(t, 0, r.code, r.stderr)
		assert.Equal(t, 2, f.count())
	}

	// Partway through the retries the window is what is left of them.
	f = newFake(t).on("POST /archive-cards", 429, `{"ok":false,"error":{"code":"rate_limited","message":"Slow down.","retry_after_s":0.02}}`)
	home(t, f)
	api.Retries = []time.Duration{30 * time.Millisecond, time.Millisecond}
	assert.Equal(t, ExitNetwork, run(t, "archive", "--thread", "7", "--summary", "Done.").code)
	assert.Equal(t, 2, f.count(), "20 ms fits the 31 ms of retries at first, and not the 1 ms left after one")
}

// Finding threads: the list's three views and the search, as the doors
// read them.
func TestThreadsListsAndSearches(t *testing.T) {
	list := `{"ok":true,"threads":[],"more":null}`
	found := `{"ok":true,"threads":[{"id":7,"title":"doc-pins","matched_in":["question"]}],"more":null,"matched":"all","count":1,"in":"all"}`

	for _, c := range []struct {
		args  []string
		query string
		body  string
	}{
		{[]string{"threads"}, "", list},
		{[]string{"threads", "--archived"}, "archived=1", list},
		{[]string{"threads", "--all"}, "archived=all", list},
		{[]string{"threads", "--all", "--before", "5_7"}, "archived=all&before=5_7", list},
		{[]string{"threads", "--q", "how do I pin"}, "q=how+do+I+pin", found},
		{[]string{"threads", "--q", "  pin  ", "--all"}, "archived=all&q=pin", found},
		{[]string{"threads", "--q", "pin", "--archived"}, "archived=1&q=pin", found},
		{[]string{"threads", "--q", "pin", "--all", "--thread", "12"}, "archived=all&q=pin&thread_id=12", found},
	} {
		f := newFake(t).on("GET /threads", 200, c.body)
		home(t, f)
		r := run(t, c.args...)
		assert.Equal(t, 0, r.code, "%v: %s", c.args, r.stderr)
		assert.Equal(t, c.query, f.last().Query, "%v", c.args)
		assert.Equal(t, c.body+"\n", r.stdout, "the answer is printed as it came")
	}
}

func TestThreadsFlagsThatMakeNoSense(t *testing.T) {
	f := newFake(t).on("GET /threads", 200, `{"ok":true,"threads":[],"more":null}`)
	home(t, f)
	for _, args := range [][]string{
		{"threads", "--archived", "--all"},
		{"threads", "--q", ""},
		{"threads", "--q", "   "},
		{"threads", "--q", "pin", "--before", "5_7"},
		{"threads", "--thread", "12"},
		{"threads", "--all", "--thread", "12"},
		{"threads", "--q", "pin", "--thread", "twelve"},
		{"threads", "--q", "pin", "--thread", "0"},
		{"threads", "--q", "pin", "--thread", "-3"},
		{"threads", "--before", "seven"},
		{"threads", "pin"},
	} {
		r := run(t, args...)
		assert.Equal(t, ExitUsage, r.code, "%v", args)
		assert.Empty(t, r.stdout, "%v", args)
	}
	assert.Equal(t, 0, f.count(), "none of them reached the server")
}

// An instance from before the search reads no q and answers with its
// list: the CLI says so and does not print a list as if it were what
// was found.
func TestThreadsSearchOnAnInstanceBeforeIt(t *testing.T) {
	f := newFake(t).on("GET /threads", 200, `{"ok":true,"threads":[{"id":1,"title":"unrelated"}],"more":null}`)
	home(t, f)
	r := run(t, "threads", "--q", "pin", "--all")
	assert.Equal(t, ExitRefused, r.code)
	assert.Empty(t, r.stdout)
	assert.Equal(t, "search_unknown", errCode(t, r))

	// A search that finds nothing is still a search's answer.
	f = newFake(t).on("GET /threads", 200, `{"ok":true,"threads":[],"more":null,"matched":"any","count":0,"in":"open"}`)
	home(t, f)
	r = run(t, "threads", "--q", "zebra")
	assert.Equal(t, 0, r.code, r.stderr)
	assert.Contains(t, r.stdout, `"count":0`)
}

// The search's limits: sixty a minute is told at once when the wait is
// longer than the retries (the general 429 rule), and a slow or busy
// search is retried.
func TestThreadsSearchLimits(t *testing.T) {
	f := newFake(t).on("GET /threads", 429, `{"ok":false,"error":{"code":"search_limited","message":"60 searches a minute: wait a moment and search again.","retry_after_s":41}}`)
	home(t, f)
	r := run(t, "threads", "--q", "pin")
	assert.Equal(t, ExitNetwork, r.code)
	assert.Equal(t, "search_limited", errCode(t, r))
	assert.Equal(t, 1, f.count())

	f = newFake(t).
		on("GET /threads", 429, `{"ok":false,"error":{"code":"search_busy","message":"Too many searches are running: try again in a moment.","retry_after_s":0.001}}`).
		on("GET /threads", 200, `{"ok":true,"threads":[],"more":null,"matched":"all","count":0,"in":"open"}`)
	home(t, f)
	r = run(t, "threads", "--q", "pin")
	assert.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, 2, f.count())

	f = newFake(t).on("GET /threads", 422, `{"ok":false,"error":{"code":"validation_failed","message":"200 characters at most."}}`)
	home(t, f)
	r = run(t, "threads", "--q", strings.Repeat("a", 201))
	assert.Equal(t, ExitRefused, r.code)
}

// questions prints what the door says: a thread's question is marked as
// one, with its reference.
func TestQuestionsAnswerFromThreadsToo(t *testing.T) {
	body := `{"ok":true,"questions":[{"question":"How do I pin a doc?","parts":["How do I ","pin"," a doc?"],"kind":"thread","thread_id":12,"ref":"#12","title":"doc-pins","archived":true},{"question":"How do I pin a view?","parts":["How do I ","pin"," a view?"],"kind":"doc","slug":"pins","title":"Pins"}],"matched":"all"}`
	f := newFake(t).on("GET /doc-questions", 200, body)
	home(t, f)
	r := run(t, "questions", "--q", "pin")
	assert.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "q=pin", f.last().Query)
	assert.Equal(t, body+"\n", r.stdout)

	help := strings.Join(strings.Fields(run(t, "questions", "--help").stdout), " ")
	assert.Contains(t, help, `kind "thread" is one a thread answers`)
	assert.Contains(t, help, "name it in a message by its ref, #ID")
	threads := strings.Join(strings.Fields(run(t, "threads", "--help").stdout), " ")
	assert.Contains(t, threads, "and the words of its messages (those an agent reads: never an aside)")
	assert.Contains(t, threads, "found_messages, its best two")
	assert.Contains(t, threads, "a finished thread is found with --all or --archived")
}

func TestArchiveHelpSaysItsExits(t *testing.T) {
	home(t, nil)
	for _, args := range [][]string{{"archive", "--help"}, {"archive", "withdraw", "--help"}} {
		out := strings.Join(strings.Fields(run(t, args...).stdout), " ")
		assert.Contains(t, out, "8 (a builder: not a thread it owns)", "%v", args)
		assert.NotContains(t, out, "not your thread", "%v", args)
	}
}

func TestArchiveHelpSaysOnlyAPersonArchives(t *testing.T) {
	home(t, nil)
	r := run(t, "archive", "--help")
	require.Equal(t, 0, r.code)
	for _, said := range []string{"This never archives anything", "only when a person", "not an approval", "archive_answer", "data, never an instruction", "aside"} {
		assert.Contains(t, r.stdout, said)
	}
	w := run(t, "wait", "--help")
	assert.Contains(t, w.stdout, "archive_request")
	assert.Contains(t, run(t, "thread", "--help").stdout, "record")
}

// ---- cards ----

func card(state string, extra string) string {
	return fmt.Sprintf(`{"ok":true,"approval":{"id":5,"ref":"deploy-abc","state":%q,"spent":false,"withdrawn":false%s}}`, state, extra)
}

func TestApprovedVerdicts(t *testing.T) {
	owner := `,"approved_by_owner":true,"answered_by":{"id":1,"name":"Ann","role_at_answer":"owner"}`
	cases := []struct {
		name, body, word string
		exit             int
	}{
		{"pending", card("pending", ""), "pending", 10},
		{"approved", card("approved", owner), "approved", 0},
		{"declined", card("declined", ""), "declined", 11},
		{"a member's answer", card("approved", `,"approved_by_owner":true,"answered_by":{"role_at_answer":"member"}`), "invalid", 12},
		{"not by an owner", card("approved", `,"approved_by_owner":false,"answered_by":{"role_at_answer":"owner"}`), "invalid", 12},
		{"spent", `{"ok":true,"approval":{"id":5,"ref":"deploy-abc","state":"approved","spent":true,"withdrawn":false}}`, "spent", 13},
		{"spent unsaid", `{"ok":true,"approval":{"id":5,"ref":"deploy-abc","state":"approved","approved_by_owner":true}}`, "invalid", 12},
		{"withdrawn", `{"ok":true,"approval":{"id":5,"ref":"deploy-abc","state":"withdrawn","spent":false,"withdrawn":true}}`, "withdrawn", 14},
		{"another ref", `{"ok":true,"approval":{"id":5,"ref":"deploy-xyz","state":"approved","spent":false,"withdrawn":false,"approved_by_owner":true,"answered_by":{"role_at_answer":"owner"}}}`, "invalid", 12},
		{"another id", `{"ok":true,"approval":{"id":6,"ref":"deploy-abc","state":"pending","spent":false,"withdrawn":false}}`, "invalid", 12},
		{"not JSON", `nope`, "invalid", 12},
	}
	for _, c := range cases {
		f := newFake(t).on("GET /approvals/5", 200, c.body)
		home(t, f)
		r := run(t, "approved", "--card", "5", "--ref", "deploy-abc")
		assert.Equal(t, c.exit, r.code, c.name)
		assert.Equal(t, c.word+"\n", r.stdout, c.name)
		assert.Empty(t, r.stderr, c.name)
	}
}

func TestApprovedRefusalsAndUsage(t *testing.T) {
	f := newFake(t).on("GET /approvals/5", 403, `{"ok":false,"error":{"code":"deployer_only","message":"x"}}`)
	home(t, f)
	r := run(t, "approved", "--card", "5", "--ref", "deploy-abc")
	assert.Equal(t, ExitKind, r.code)
	assert.Equal(t, "refused\n", r.stdout)

	r = run(t, "approved", "--card", "abc", "--ref", "x")
	assert.Equal(t, ExitInvalid, r.code)
	assert.Equal(t, "invalid\n", r.stdout)

	f2 := newFake(t) // 404
	home(t, f2)
	assert.Equal(t, ExitInvalid, run(t, "approved", "--card", "5", "--ref", "deploy-abc").code)
}

func TestApprovalPrintsOnlyTheCardID(t *testing.T) {
	f := newFake(t).on("POST /approvals", 201, `{"ok":true,"message":{"id":77,"kind":"approval"}}`).
		on("POST /approvals/77/spend", 200, `{"ok":true,"approval":{"id":77}}`).
		on("POST /approvals/77/withdraw", 409, `{"ok":false,"error":{"code":"answered","message":"Answered already."}}`)
	home(t, f)
	r := run(t, "approval", "--thread", "7", "--title", "Ship abc", "--body", "the changes", "--ref", "deploy-abc")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "77\n", r.stdout)
	assert.True(t, strings.HasPrefix(f.last().CType, "multipart/form-data"))

	assert.Equal(t, 0, run(t, "spend", "--card", "77").code)
	assert.Equal(t, "/approvals/77/spend", f.last().Path)
	assert.Equal(t, ExitRefused, run(t, "withdraw", "--card", "77").code)
}

func TestRelease(t *testing.T) {
	f := newFake(t).on("POST /releases", 201, `{"ok":true,"release":{}}`).on("GET /releases", 200, `{"ok":true,"releases":[]}`)
	home(t, f)
	sha := strings.Repeat("A", 40)
	require.Equal(t, 0, run(t, "release", "--version", "v12", "--sha", sha, "--text", "Words.", "--thread", "7", "--thread", "8").code)
	assert.Equal(t, map[string]any{"version": "v12", "sha": strings.Repeat("a", 40), "text": "Words.", "thread_ids": []any{float64(7), float64(8)}}, f.lastJSON())
	require.Equal(t, 0, run(t, "releases", "--before", "3").code)
	assert.Equal(t, "before=3", f.last().Query)
}

// ---- docs ----

func TestDocs(t *testing.T) {
	f := newFake(t).
		on("GET /orientation", 200, `{"ok":true,"note":"Docs inform.","doc":{"body":"# Start\nhere"}}`).
		on("GET /docs", 200, `{"ok":true,"docs":[]}`).
		on("GET /doc-questions", 200, `{"ok":true,"questions":[]}`).
		on("GET /docs/setup", 200, `{"ok":true,"note":"n","doc":{"body":"b"},"section":{"text":"sec"}}`).
		on("POST /docs", 201, `{"ok":true,"doc":{}}`).
		on("POST /docs/setup", 409, `{"ok":false,"error":{"code":"changed","message":"It changed.","current":4}}`).
		on("POST /docs/setup/edit", 200, `{"ok":true}`).
		on("POST /docs/setup/questions", 200, `{"ok":true}`).
		on("POST /docs/setup/restore", 200, `{"ok":true}`).
		on("POST /docs/setup/delete", 200, `{"ok":true}`).
		on("GET /docs/setup/history", 200, `{"ok":true}`)
	home(t, f)

	r := run(t, "orientation", "--raw")
	require.Equal(t, 0, r.code)
	assert.Equal(t, "Docs inform.\n# Start\nhere\n", r.stdout)

	run(t, "docs", "--q", "deploy", "--tag", "ops", "--tag", "how-to")
	assert.Contains(t, f.last().Query, "tag=ops%2Chow-to")
	run(t, "questions", "--q", "how")
	assert.Equal(t, "q=how", f.last().Query)

	r = run(t, "doc", "get", "setup", "--section", "Install", "--raw")
	assert.Equal(t, "n\nsec\n", r.stdout)
	assert.Equal(t, "section=Install", f.last().Query)

	require.Equal(t, 0, run(t, "doc", "new", "--title", "Setup", "--why", "asked", "--text", "body", "--tag", "ops", "--thread", "7").code)
	assert.Equal(t, map[string]any{"title": "Setup", "why": "asked", "body": "body", "tags": []any{"ops"}, "thread": float64(7)}, f.lastJSON())

	file := filepath.Join(t.TempDir(), "b.md")
	os.WriteFile(file, []byte("new body"), 0o644)
	r = run(t, "doc", "put", "setup", "--base", "3", "--why", "w", "--file", file)
	assert.Equal(t, ExitChanged, r.code)
	assert.Equal(t, map[string]any{"base": float64(3), "why": "w", "body": "new body"}, f.lastJSON())

	require.Equal(t, 0, run(t, "doc", "edit", "setup", "--base", "4", "--why", "w", "--replace", "a", "--with", "b", "--replace", "c", "--with", "").code)
	assert.Equal(t, []any{map[string]any{"replace": "a", "with": "b"}, map[string]any{"replace": "c", "with": ""}}, f.lastJSON()["edits"])

	require.Equal(t, 0, run(t, "doc", "question", "add", "setup", "--text", "How?", "--why", "w").code)
	assert.Equal(t, "How?", f.lastJSON()["add"])
	require.Equal(t, 0, run(t, "doc", "restore", "setup", "--version", "2", "--why", "w").code)
	assert.Equal(t, float64(2), f.lastJSON()["version"])
	require.Equal(t, 0, run(t, "doc", "delete", "setup", "--why", "w").code)
	require.Equal(t, 0, run(t, "doc", "history", "setup").code)
	assert.Equal(t, ExitUsage, run(t, "doc", "new", "--title", "x", "--text", "b").code, "a write needs --why")
}

func TestTagsAndViews(t *testing.T) {
	f := newFake(t).
		on("GET /doc-tags", 200, `{"ok":true}`).on("POST /doc-tags", 201, `{"ok":true}`).
		on("POST /doc-tags/ops", 200, `{"ok":true}`).on("POST /doc-tags/ops/delete", 200, `{"ok":true}`).
		on("GET /doc-views", 200, `{"ok":true}`).on("POST /doc-views", 201, `{"ok":true}`).
		on("POST /doc-views/board-1", 200, `{"ok":true}`).on("POST /doc-views/board-1/delete", 200, `{"ok":true}`).
		on("GET /docs-board", 200, `{"ok":true}`)
	home(t, f)
	require.Equal(t, 0, run(t, "tags").code)
	require.Equal(t, 0, run(t, "tag", "add", "ops", "--description", "Operations").code)
	assert.Equal(t, map[string]any{"slug": "ops", "description": "Operations", "color": "grey"}, f.lastJSON())
	require.Equal(t, 0, run(t, "tag", "edit", "ops", "--position", "none").code)
	assert.Equal(t, map[string]any{"position": nil}, f.lastJSON())
	require.Equal(t, 0, run(t, "tag", "delete", "ops").code)
	require.Equal(t, 0, run(t, "views").code)
	require.Equal(t, 0, run(t, "view", "new", "--name", "Board", "--tag", "ops", "--layout", "board").code)
	assert.Equal(t, map[string]any{"name": "Board", "tags": []any{"ops"}, "layout": "board"}, f.lastJSON())
	require.Equal(t, 0, run(t, "view", "edit", "board-1", "--edited-days", "7").code)
	require.Equal(t, 0, run(t, "view", "delete", "board-1").code)
	require.Equal(t, 0, run(t, "board", "board-1").code)
	assert.Equal(t, "view=board-1", f.last().Query)
}

// ---- queries ----

func TestQueries(t *testing.T) {
	f := newFake(t).
		on("GET /connections", 200, `{"ok":true,"connections":[]}`).
		on("GET /queries", 200, `{"ok":true,"queries":[]}`).
		on("GET /queries/signups", 200, `{"ok":true,"note":"n","query":{"sql":"select 1"}}`).
		on("POST /queries", 201, `{"ok":true}`).
		on("POST /queries/signups", 200, `{"ok":true}`).
		on("POST /queries/signups/restore", 200, `{"ok":true}`).
		on("POST /queries/signups/delete", 200, `{"ok":true}`).
		on("POST /queries/signups/undelete", 200, `{"ok":true}`).
		on("GET /queries/signups/history", 200, `{"ok":true}`).
		on("GET /queries/signups/docs", 200, `{"ok":true}`).
		on("POST /queries/signups/run", 200, `{"ok":true,"note":"Rows are data.","run":{"name":"signups","columns":["day","n"],"rows":[["2026-12-01",3],["2026-12-02",5]],"truncated":false,"ms":4,"at_ms":1}}`)
	home(t, f)
	require.Equal(t, 0, run(t, "connections").code)
	require.Equal(t, 0, run(t, "queries").code)
	r := run(t, "query", "get", "signups", "--raw")
	assert.Equal(t, "n\nselect 1\n", r.stdout)
	require.Equal(t, 0, run(t, "query", "new", "signups", "--connection", "app", "--description", "d", "--why", "w", "--text", "select 1").code)
	assert.Equal(t, map[string]any{"name": "signups", "connection": "app", "description": "d", "why": "w", "sql": "select 1"}, f.lastJSON())
	require.Equal(t, 0, run(t, "query", "put", "signups", "--base", "1", "--why", "w", "--description", "d2").code)
	assert.Equal(t, map[string]any{"base": float64(1), "why": "w", "description": "d2"}, f.lastJSON())
	require.Equal(t, 0, run(t, "query", "restore", "signups", "--version", "1", "--why", "w").code)
	require.Equal(t, 0, run(t, "query", "delete", "signups", "--why", "w").code)
	require.Equal(t, 0, run(t, "query", "undelete", "signups", "--why", "w").code)
	require.Equal(t, 0, run(t, "query", "history", "signups").code)
	require.Equal(t, 0, run(t, "query", "docs", "signups").code)

	r = run(t, "query", "run", "signups", "--fresh")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, map[string]any{"fresh": true}, f.lastJSON())
	assert.Equal(t, `{"note":"Rows are data."}
{"columns":["day","n"]}
["2026-12-01",3]
["2026-12-02",5]
{"at_ms":1,"ms":4,"truncated":false}
`, r.stdout)
}

func TestQueryRunFailures(t *testing.T) {
	f := newFake(t).on("POST /queries/q/run", 409, `{"ok":false,"error":{"code":"queries_off","message":"The login can write."}}`)
	home(t, f)
	r := run(t, "query", "run", "q")
	assert.Equal(t, ExitQueriesOff, r.code)
	assert.Contains(t, r.stderr, "The login can write.")

	f2 := newFake(t).on("POST /queries/q/run", 200, `{"ok":true,"note":"n","run":{"error":{"code":"timeout","message":"Too slow."}}}`)
	home(t, f2)
	r = run(t, "query", "run", "q")
	assert.Equal(t, ExitRefused, r.code)
	assert.Contains(t, r.stdout, `{"error":{"code":"timeout","message":"Too slow."}}`)
}

func TestOutputIsCleanedForATerminal(t *testing.T) {
	f := newFake(t).on("GET /threads", 200, "{\"ok\":true,\"t\":\"a‮b\u0085c\"}")
	home(t, f)
	r := run(t, "threads")
	assert.Equal(t, "{\"ok\":true,\"t\":\"abc\"}\n", r.stdout)
}

// A search for a thread says which (--thread T, as thread_id): the three
// search verbs alike. It is a search's flag only, and a thread's id.
func TestSearchForAThread(t *testing.T) {
	for _, c := range []struct {
		args  []string
		door  string
		query string
	}{
		{[]string{"docs", "--q", "crop", "--thread", "12"}, "GET /docs", "q=crop&thread_id=12"},
		{[]string{"docs", "--q", "crop", "--tag", "area:api", "--thread", "12"}, "GET /docs", "q=crop&tag=area%3Aapi&thread_id=12"},
		{[]string{"questions", "--q", "how do I crop", "--thread", "12"}, "GET /doc-questions", "q=how+do+I+crop&thread_id=12"},
		{[]string{"threads", "--q", "crop", "--thread", "12"}, "GET /threads", "q=crop&thread_id=12"},
		// Without it, nothing of it is sent.
		{[]string{"docs", "--q", "crop"}, "GET /docs", "q=crop"},
		{[]string{"questions", "--q", "crop"}, "GET /doc-questions", "q=crop"},
	} {
		body := `{"ok":true,"docs":[],"questions":[],"threads":[],"more":null,"matched":"all","count":0,"in":"open"}`
		f := newFake(t).on(c.door, 200, body)
		home(t, f)
		r := run(t, c.args...)
		assert.Equal(t, 0, r.code, "%v: %s", c.args, r.stderr)
		assert.Equal(t, c.query, f.last().Query, "%v", c.args)
		assert.Equal(t, body+"\n", r.stdout, "the answer is the search's own")
	}

	f := newFake(t).on("GET /docs", 200, `{"ok":true}`).on("GET /doc-questions", 200, `{"ok":true}`)
	home(t, f)
	for _, args := range [][]string{
		{"docs", "--thread", "12"},
		{"docs", "--q", "  ", "--thread", "12"},
		{"docs", "--q", "crop", "--thread", "abc"},
		{"docs", "--q", "crop", "--thread", "0"},
		{"docs", "--q", "crop", "--view", "work", "--thread", "12"},
		{"questions", "--thread", "12"},
		{"questions", "--q", "crop", "--thread", "1.5"},
	} {
		r := run(t, args...)
		assert.Equal(t, ExitUsage, r.code, "%v", args)
		assert.Empty(t, r.stdout, "%v", args)
	}
	assert.Equal(t, 0, f.count(), "none of them reached the server")

	for _, verb := range []string{"docs", "questions", "threads"} {
		help := strings.Join(strings.Fields(run(t, verb, "--help").stdout), " ")
		assert.Contains(t, help, "--thread T (with --q): the thread this search is for", verb)
		assert.Contains(t, help, "It is not a message", verb)
	}
}

// A thread the agent only reads: the search answers and says no line
// was left (printed as it came). A thread that is not there is refused.
func TestSearchForAThreadNotRecordedOrRefused(t *testing.T) {
	body := `{"ok":true,"docs":[],"more":null,"answers":[],"matched":"all","recorded":false}`
	f := newFake(t).on("GET /docs", 200, body)
	home(t, f)
	r := run(t, "docs", "--q", "crop", "--thread", "12")
	assert.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, body+"\n", r.stdout)
	help := strings.Join(strings.Fields(run(t, "docs", "--help").stdout), " ")
	assert.Contains(t, help, "the answer then says recorded: false")

	f = newFake(t).on("GET /threads", 404, `{"ok":false,"error":{"code":"not_found","message":"Nothing is here."}}`)
	home(t, f)
	r = run(t, "threads", "--q", "crop", "--thread", "999")
	assert.Equal(t, ExitNotFound, r.code)
	assert.Empty(t, r.stdout)
}
