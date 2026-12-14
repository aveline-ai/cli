package cmd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---- a checkout: a git repository with skills ----

func gitDo(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "init.defaultBranch=trunk"}, args...)...)
	out, err := c.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

func put(t *testing.T, dir, rel, text string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(text), 0o644))
}

func commitAll(t *testing.T, dir string) string {
	t.Helper()
	gitDo(t, dir, "add", "-A")
	gitDo(t, dir, "commit", "-q", "--allow-empty", "-m", "skills")
	return gitDo(t, dir, "rev-parse", "HEAD")
}

// checkoutOf makes a git repository holding these files, committed, and
// answers its directory and commit. Git reads no configuration but the
// repository's own.
func checkoutOf(t *testing.T, files map[string]string) (string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	gitDo(t, dir, "init", "-q")
	for rel, text := range files {
		put(t, dir, rel, text)
	}
	return dir, commitAll(t, dir)
}

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// ---- the instance: the two deployer doors, with the server's rules ----

type simFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type simSkill struct {
	sha   string
	body  string
	files []simFile
}

type simPost struct {
	bytes                   int
	full, held              []string
	added, changed, removed []string
}

type sim struct {
	t        *testing.T
	skills   map[string]simSkill
	capBytes int
	caps     string // the other caps, as JSON fields
	pending  string
	lastSync string
	posts    []simPost
	gets     int
	before   func(s *sim) // runs before each POST is judged (another deployer's sync)
}

func newSim(t *testing.T) *sim {
	return &sim{t: t, skills: map[string]simSkill{}, capBytes: 8_000_000,
		caps: `"skills":200,"skill_bytes":262144,"files":200,"path_bytes":255`, pending: "null", lastSync: "null"}
}

func (s *sim) hold(name, body string, files ...simFile) *sim {
	s.skills[name] = simSkill{sha: sha(body), body: body, files: files}
	return s
}

func (s *sim) names() []string {
	out := []string{}
	for n := range s.skills {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func sameFiles(a, b []simFile) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *sim) hook(r seen) *reply {
	switch r.Method + " " + r.Path {
	case "GET /skills":
		s.gets++
		list := []map[string]any{}
		for _, n := range s.names() {
			files := s.skills[n].files
			if files == nil {
				files = []simFile{}
			}
			list = append(list, map[string]any{"name": n, "sha256": s.skills[n].sha, "files": files})
		}
		b, _ := json.Marshal(list)
		return &reply{200, fmt.Sprintf(`{"ok":true,"skills":%s,"last_sync":%s,"pending":%s,"caps":{%s,"sync_bytes":%d}}`, b, s.lastSync, s.pending, s.caps, s.capBytes)}
	case "POST /skills/sync":
		if s.before != nil {
			s.before(s)
		}
		if len(r.Body) > s.capBytes {
			return &reply{422, `{"ok":false,"error":{"code":"validation_failed","message":"A sync is 8 MB at most: send fewer changed skills at once."}}`}
		}
		var in struct {
			Commit string `json:"commit"`
			Skills []struct {
				Name   string     `json:"name"`
				SHA256 string     `json:"sha256"`
				Body   *string    `json:"body"`
				Files  *[]simFile `json:"files"`
			} `json:"skills"`
		}
		require.NoError(s.t, json.Unmarshal(r.Body, &in), string(r.Body))
		require.Regexp(s.t, `^[0-9a-f]{40}$`, in.Commit)
		post := simPost{bytes: len(r.Body), full: []string{}, held: []string{}, added: []string{}, changed: []string{}, removed: []string{}}
		next := map[string]simSkill{}
		stale := []string{}
		unchanged := 0
		for _, e := range in.Skills {
			_, twice := next[e.Name]
			require.False(s.t, twice, "%s named twice", e.Name)
			have, has := s.skills[e.Name]
			if e.Body == nil {
				require.Nil(s.t, e.Files, "files without body")
				post.held = append(post.held, e.Name)
				if !has || have.sha != e.SHA256 {
					stale = append(stale, e.Name)
					continue
				}
				next[e.Name] = have
				unchanged++
				continue
			}
			require.Equal(s.t, sha(*e.Body), e.SHA256, "%s: sha256 is not the body's", e.Name)
			files := []simFile{}
			if e.Files != nil {
				files = *e.Files
			}
			post.full = append(post.full, e.Name)
			next[e.Name] = simSkill{sha: e.SHA256, body: *e.Body, files: files}
			switch {
			case !has:
				post.added = append(post.added, e.Name)
			case have.sha == e.SHA256 && sameFiles(have.files, files):
				unchanged++
			default:
				post.changed = append(post.changed, e.Name)
			}
		}
		if len(stale) > 0 {
			s.posts = append(s.posts, post)
			b, _ := json.Marshal(stale)
			return &reply{409, fmt.Sprintf(`{"ok":false,"error":{"code":"skills_stale","message":"The instance does not hold these skills under the sha256 given: send them in full.","skills":%s}}`, b)}
		}
		for _, n := range s.names() {
			if _, ok := next[n]; !ok {
				post.removed = append(post.removed, n)
			}
		}
		s.skills = next
		s.posts = append(s.posts, post)
		requested := s.pending
		s.pending = "null"
		a, _ := json.Marshal(post.added)
		c, _ := json.Marshal(post.changed)
		d, _ := json.Marshal(post.removed)
		s.lastSync = fmt.Sprintf(`{"id":%d,"commit":%q,"at_ms":1,"added":%d,"changed":%d,"removed":%d,"unchanged":%d,"by":{"kind":"agent"},"requested":%s}`,
			len(s.posts), in.Commit, len(post.added), len(post.changed), len(post.removed), unchanged, requested)
		return &reply{200, fmt.Sprintf(`{"ok":true,"sync":%s,"added":%s,"changed":%s,"removed":%s}`, s.lastSync, a, c, d)}
	}
	return nil
}

func simFake(t *testing.T) (*fake, *sim) {
	f := newFake(t)
	s := newSim(t)
	f.hook = s.hook
	home(t, f)
	return f, s
}

// sends says which requests of a kind reached the server.
func (f *fake) sends(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, g := range f.got {
		if g.Method+" "+g.Path == key {
			n++
		}
	}
	return n
}

var threeSkills = map[string]string{
	".claude/skills/deploy/SKILL.md":       "---\nname: deploy\n---\nShip <it> & verify.\n",
	".claude/skills/deploy/scripts/run.sh": "echo hi\n",
	".claude/skills/review/SKILL.md":       "Read the diff.\n",
	".claude/skills/triage/SKILL.md":       "Sort the inbox.\n",
	"README.md":                            "a project\n",
}

// ---- status ----

func TestSkillsStatus(t *testing.T) {
	f, s := simFake(t)
	dir, commit := checkoutOf(t, threeSkills)
	s.hold("review", "Read the diff.\n").hold("triage", "old words").hold("stale-one", "x")
	s.pending = `{"by":{"id":"u1","name":"ada"},"role":"member","at_ms":5}`
	s.lastSync = `{"id":3,"commit":"abc"}`

	r := runIn(t, dir, "", "skills", "status")
	assert.Equal(t, ExitOutOfSync, r.code)
	assert.Equal(t, 17, r.code)
	assert.Empty(t, r.stderr, "the answer is the JSON on stdout; the exit code says the rest")
	out := jsonOut(t, r)[0]
	assert.Equal(t, true, out["ok"])
	assert.Equal(t, false, out["in_sync"])
	assert.Equal(t, commit, out["commit"])
	assert.Equal(t, false, out["dirty"])
	assert.Equal(t, []any{"deploy"}, out["added"])
	assert.Equal(t, []any{"triage"}, out["changed"])
	assert.Equal(t, []any{"stale-one"}, out["removed"])
	assert.Equal(t, float64(1), out["unchanged"])
	assert.Equal(t, []any{}, out["skipped"])
	assert.Equal(t, "member", out["pending"].(map[string]any)["role"])
	assert.Equal(t, float64(3), out["last_sync"].(map[string]any)["id"])
	assert.Equal(t, 0, f.sends("POST /skills/sync"), "status writes nothing")
	assert.True(t, strings.HasPrefix(r.stdout, `{"ok":true,"in_sync":false,"commit":`), "the keys in the order the help gives them")

	// In sync: exit 0, from a folder below the repository's root.
	s.skills = map[string]simSkill{}
	s.hold("deploy", threeSkills[".claude/skills/deploy/SKILL.md"], simFile{"scripts/run.sh", 8}).hold("review", "Read the diff.\n").hold("triage", "Sort the inbox.\n")
	s.pending, s.lastSync = "null", "null"
	sub := filepath.Join(dir, ".claude", "skills", "deploy", "scripts")
	r = runIn(t, sub, "", "skills", "status")
	require.Equal(t, 0, r.code, r.stderr)
	out = jsonOut(t, r)[0]
	assert.Equal(t, true, out["in_sync"])
	assert.Equal(t, float64(3), out["unchanged"])
	assert.Nil(t, out["pending"])
	assert.Nil(t, out["last_sync"])
	assert.Contains(t, r.stdout, `"pending":null`)

	// A manifest alone differing is a change; --dir names the checkout.
	s.hold("deploy", threeSkills[".claude/skills/deploy/SKILL.md"])
	r = runIn(t, t.TempDir(), "", "skills", "status", "--dir", dir)
	assert.Equal(t, ExitOutOfSync, r.code)
	assert.Equal(t, []any{"deploy"}, jsonOut(t, r)[0]["changed"])

	// A dirty folder is said, not refused: status only reads.
	put(t, dir, ".claude/skills/review/notes.txt", "wip")
	r = runIn(t, dir, "", "skills", "status")
	assert.Equal(t, ExitOutOfSync, r.code)
	assert.Equal(t, true, jsonOut(t, r)[0]["dirty"])
}

// ---- sync ----

func TestSkillsSync(t *testing.T) {
	f, s := simFake(t)
	dir, commit := checkoutOf(t, threeSkills)
	s.hold("review", "Read the diff.\n").hold("triage", "old words").hold("stale-one", "x")
	s.pending = `{"by":{"id":"u1","name":"ada"},"role":"member","at_ms":5}`

	r := runIn(t, dir, "", "skills", "sync")
	require.Equal(t, 0, r.code, r.stderr)
	out := jsonOut(t, r)[0]
	assert.Equal(t, []any{"deploy"}, out["added"])
	assert.Equal(t, []any{"triage"}, out["changed"])
	assert.Equal(t, []any{"stale-one"}, out["removed"])
	assert.Equal(t, float64(1), out["unchanged"])
	assert.Equal(t, float64(1), out["requests"])
	sync := out["sync"].(map[string]any)
	assert.Equal(t, commit, sync["commit"])
	assert.Equal(t, "member", sync["requested"].(map[string]any)["role"], "the server's sync, as it said it")
	assert.True(t, strings.HasPrefix(r.stdout, `{"ok":true,"sync":{`))

	body := f.lastJSON()
	assert.Equal(t, commit, body["commit"])
	assert.Equal(t, []any{
		map[string]any{"name": "deploy", "sha256": sha(threeSkills[".claude/skills/deploy/SKILL.md"]), "body": threeSkills[".claude/skills/deploy/SKILL.md"],
			"files": []any{map[string]any{"path": "scripts/run.sh", "size": float64(8)}}},
		map[string]any{"name": "review", "sha256": sha("Read the diff.\n")},
		map[string]any{"name": "triage", "sha256": sha("Sort the inbox.\n"), "body": "Sort the inbox.\n", "files": []any{}},
	}, body["skills"], "new and changed in full, the rest by hash; what is gone is not named")
	assert.Equal(t, "application/json", f.last().CType)
	assert.NotContains(t, string(f.last().Body), "echo hi", "no byte of any file but SKILL.md leaves the machine")
	assert.Contains(t, string(f.last().Body), "Ship <it> & verify.", "sent as it is, not HTML-escaped")
	assert.Equal(t, []string{"deploy", "review", "triage"}, s.names())

	// A sync that changes nothing is still sent.
	r = runIn(t, dir, "", "skills", "sync")
	require.Equal(t, 0, r.code, r.stderr)
	out = jsonOut(t, r)[0]
	assert.Equal(t, []any{}, out["added"])
	assert.Equal(t, float64(3), out["unchanged"])
	assert.Equal(t, 2, f.sends("POST /skills/sync"))
	assert.Empty(t, s.posts[1].full)
	assert.Equal(t, 0, runIn(t, dir, "", "skills", "status").code)

	// A manifest-only change goes in full.
	put(t, dir, ".claude/skills/review/checklist.md", "1. read\n")
	commitAll(t, dir)
	r = runIn(t, dir, "", "skills", "sync")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, []any{"review"}, jsonOut(t, r)[0]["changed"])
	assert.Equal(t, []string{"review"}, s.posts[2].full)
	assert.Equal(t, []simFile{{"checklist.md", 8}}, s.skills["review"].files)
}

func TestSkillsSyncDryRun(t *testing.T) {
	f, s := simFake(t)
	dir, commit := checkoutOf(t, threeSkills)
	s.hold("review", "Read the diff.\n").hold("gone", "x")
	r := runIn(t, dir, "", "skills", "sync", "--dry-run")
	require.Equal(t, 0, r.code, r.stderr)
	out := jsonOut(t, r)[0]
	assert.Equal(t, true, out["dry_run"])
	assert.Equal(t, commit, out["commit"])
	assert.Equal(t, []any{"deploy", "triage"}, out["added"])
	assert.Equal(t, []any{"gone"}, out["removed"])
	assert.Equal(t, float64(1), out["unchanged"])
	assert.Equal(t, false, out["removes_everything"])
	reqs := out["requests"].([]any)
	require.Len(t, reqs, 1)
	assert.Equal(t, []any{"deploy", "triage"}, reqs[0].(map[string]any)["full"])
	assert.Equal(t, float64(1), reqs[0].(map[string]any)["held"])
	assert.Greater(t, reqs[0].(map[string]any)["bytes"], float64(100))
	assert.Equal(t, 0, f.sends("POST /skills/sync"), "a dry run sends nothing")
	assert.Equal(t, []string{"gone", "review"}, s.names())
}

func TestSkillsSyncRefusesADirtyFolder(t *testing.T) {
	cases := []struct {
		name  string
		dirty func(t *testing.T, dir string)
		says  string // "" : clean, the sync goes
	}{
		{"a tracked file changed", func(t *testing.T, dir string) { put(t, dir, ".claude/skills/review/SKILL.md", "edited") }, ".claude/skills/review/SKILL.md"},
		{"an untracked file", func(t *testing.T, dir string) { put(t, dir, ".claude/skills/review/new.txt", "x") }, ".claude/skills/review/new.txt"},
		{"a new skill not committed", func(t *testing.T, dir string) { put(t, dir, ".claude/skills/fresh/SKILL.md", "x") }, ".claude/skills/fresh/SKILL.md"},
		{"a staged change", func(t *testing.T, dir string) {
			put(t, dir, ".claude/skills/review/SKILL.md", "staged")
			gitDo(t, dir, "add", "-A")
		}, ".claude/skills/review/SKILL.md"},
		{"a deleted file", func(t *testing.T, dir string) {
			require.NoError(t, os.Remove(filepath.Join(dir, ".claude/skills/deploy/scripts/run.sh")))
		}, ".claude/skills/deploy/scripts/run.sh"},
		{"an ignored file: no part of the commit, yet it would be listed", func(t *testing.T, dir string) {
			put(t, dir, ".gitignore", "*.log\n")
			commitAll(t, dir)
			put(t, dir, ".claude/skills/review/debug.log", "x")
		}, ".claude/skills/review/debug.log"},
		{"a change elsewhere in the repository is not the skills' business", func(t *testing.T, dir string) {
			put(t, dir, "README.md", "edited")
			put(t, dir, "untracked.txt", "x")
		}, ""},
		{"a .DS_Store is never read, so never dirt", func(t *testing.T, dir string) { put(t, dir, ".claude/skills/review/.DS_Store", "x") }, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, s := simFake(t)
			dir, _ := checkoutOf(t, threeSkills)
			c.dirty(t, dir)
			r := runIn(t, dir, "", "skills", "sync")
			if c.says == "" {
				require.Equal(t, 0, r.code, r.stderr)
				return
			}
			assert.Equal(t, ExitUsage, r.code)
			assert.Empty(t, r.stdout)
			assert.Equal(t, "skills_dirty", errCode(t, r))
			assert.Contains(t, r.stderr, c.says)
			assert.Contains(t, r.stderr, "--allow-dirty")
			assert.Equal(t, 0, f.count(), "refused before anything is asked or sent")
			assert.Equal(t, ExitUsage, runIn(t, dir, "", "skills", "sync", "--dry-run").code, "a dry run says what the sync would do: refuse")

			r = runIn(t, dir, "", "skills", "sync", "--allow-dirty")
			require.Equal(t, 0, r.code, r.stderr)
			assert.Equal(t, 1, len(s.posts))
		})
	}
}

func TestSkillsSyncNeedsAGitCheckoutWithASkillsFolder(t *testing.T) {
	f, _ := simFake(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(t.TempDir()))

	plain := t.TempDir() // skills, but no git repository
	put(t, plain, ".claude/skills/a/SKILL.md", "a")
	noFolder, _ := checkoutOf(t, map[string]string{"README.md": "x"})
	noCommit := t.TempDir()
	gitDo(t, noCommit, "init", "-q")
	put(t, noCommit, ".claude/skills/a/SKILL.md", "a")

	for _, c := range []struct {
		name string
		cwd  string
		args []string
		says string
	}{
		{"no repository here", plain, nil, "not inside a git repository"},
		{"--dir with no repository", noFolder, []string{"--dir", plain}, "not in a git repository with a commit"},
		{"no .claude/skills", noFolder, nil, "has no .claude/skills folder"},
		{"--dir with no .claude/skills", plain, []string{"--dir", noFolder}, "has no .claude/skills folder"},
		{"a repository with no commit", noCommit, nil, "not in a git repository with a commit"},
		{"--dir that is no directory", noFolder, []string{"--dir", filepath.Join(noFolder, "README.md")}, "is not a directory"},
	} {
		for _, verb := range []string{"status", "sync"} {
			r := runIn(t, c.cwd, "", append([]string{"skills", verb}, c.args...)...)
			assert.Equal(t, ExitUsage, r.code, "%s %s", verb, c.name)
			assert.Empty(t, r.stdout)
			assert.Contains(t, r.stderr, c.says, "%s %s", verb, c.name)
		}
	}
	assert.Equal(t, 0, f.count(), "a usage error sends nothing")
	assert.Equal(t, ExitUsage, run(t, "skills", "sync", "extra").code)
	assert.Equal(t, ExitUsage, run(t, "skills", "nope").code)
}

func TestSkillsSyncEmpty(t *testing.T) {
	f, s := simFake(t)
	dir, commit := checkoutOf(t, map[string]string{"README.md": "x"})
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".claude", "skills"), 0o755))
	s.hold("a", "A").hold("b", "B")

	// An empty folder is a valid, empty set, but never sent by accident.
	r := runIn(t, dir, "", "skills", "sync")
	assert.Equal(t, ExitUsage, r.code)
	assert.Equal(t, "skills_empty", errCode(t, r))
	assert.Contains(t, r.stderr, "--empty")
	assert.Equal(t, 0, f.count())

	r = runIn(t, dir, "", "skills", "status")
	assert.Equal(t, ExitOutOfSync, r.code)
	assert.Equal(t, []any{"a", "b"}, jsonOut(t, r)[0]["removed"])

	r = runIn(t, dir, "", "skills", "sync", "--dry-run")
	require.Equal(t, 0, r.code, r.stderr)
	out := jsonOut(t, r)[0]
	assert.Equal(t, true, out["removes_everything"])
	assert.Equal(t, []any{"a", "b"}, out["removed"])
	assert.Contains(t, r.stderr, "--empty")
	assert.Equal(t, 0, f.sends("POST /skills/sync"))
	assert.Len(t, s.skills, 2)

	r = runIn(t, dir, "", "skills", "sync", "--empty")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, map[string]any{"commit": commit, "skills": []any{}}, f.lastJSON())
	assert.Equal(t, []any{"a", "b"}, jsonOut(t, r)[0]["removed"])
	assert.Empty(t, s.skills)

	// --empty on a checkout that holds skills is a mistake, not a wipe.
	full, _ := checkoutOf(t, threeSkills)
	before := f.count()
	r = runIn(t, full, "", "skills", "sync", "--empty")
	assert.Equal(t, ExitUsage, r.code)
	assert.Equal(t, "skills_not_empty", errCode(t, r))
	assert.Equal(t, before, f.count())

	// Every folder invalid and skipped is an empty set too.
	bad, _ := checkoutOf(t, map[string]string{".claude/skills/Not_A_Name/SKILL.md": "x"})
	r = runIn(t, bad, "", "skills", "sync", "--skip-invalid")
	assert.Equal(t, "skills_empty", errCode(t, r))
}

func TestSkillsSyncInvalidAndSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	f, s := simFake(t)
	outside := t.TempDir()
	put(t, outside, "id_rsa", "THE-SECRET-KEY")
	put(t, outside, "skill/SKILL.md", "THE-SECRET-KEY as a skill")
	dir, _ := checkoutOf(t, threeSkills)
	put(t, dir, ".claude/skills/Bad_Name/SKILL.md", "x")
	put(t, dir, ".claude/skills/no-body/notes.txt", "x")
	require.NoError(t, os.Symlink(filepath.Join(outside, "id_rsa"), filepath.Join(dir, ".claude/skills/deploy/key")))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, ".claude/skills/deploy/out")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "skill"), filepath.Join(dir, ".claude/skills/linked")))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".claude/skills/md"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(outside, "skill", "SKILL.md"), filepath.Join(dir, ".claude/skills/md/SKILL.md")))
	commitAll(t, dir)

	r := runIn(t, dir, "", "skills", "sync")
	assert.Equal(t, ExitUsage, r.code)
	assert.Equal(t, "skills_invalid", errCode(t, r))
	assert.Contains(t, r.stderr, "Bad_Name")
	assert.Contains(t, r.stderr, "--skip-invalid")
	assert.Equal(t, 0, f.count())

	// status says them and goes on.
	r = runIn(t, dir, "", "skills", "status")
	assert.Equal(t, ExitOutOfSync, r.code)
	skipped := jsonOut(t, r)[0]["skipped"].([]any)
	got := []string{}
	for _, k := range skipped {
		got = append(got, k.(map[string]any)["name"].(string))
		assert.NotEmpty(t, k.(map[string]any)["why"])
	}
	assert.Equal(t, []string{"Bad_Name", "deploy/key", "deploy/out", "linked", "md", "no-body"}, got)

	r = runIn(t, dir, "", "skills", "sync", "--skip-invalid")
	require.Equal(t, 0, r.code, r.stderr)
	out := jsonOut(t, r)[0]
	assert.Equal(t, []any{"deploy", "review", "triage"}, out["added"])
	assert.Len(t, out["skipped"], 6)
	assert.Equal(t, []string{"deploy", "review", "triage"}, s.names())
	assert.Equal(t, []simFile{{"scripts/run.sh", 8}}, s.skills["deploy"].files, "a symlink is in no manifest")
	f.mu.Lock()
	for _, g := range f.got {
		assert.NotContains(t, string(g.Body), "THE-SECRET-KEY", "what a symlink points at is never read or sent")
	}
	f.mu.Unlock()
}

func TestSkillsSyncRefusesWhatTheServerWould(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		caps  string
		says  string
	}{
		{"a SKILL.md that is not UTF-8, by name", map[string]string{".claude/skills/a/SKILL.md": "caf\xe9\n"}, "", ".claude/skills/a/SKILL.md is not UTF-8"},
		{"a NUL", map[string]string{".claude/skills/a/SKILL.md": "a\x00"}, "", ".claude/skills/a/SKILL.md holds a NUL"},
		{"over the server's cap for a SKILL.md", map[string]string{".claude/skills/a/SKILL.md": "0123456789A"},
			`"skills":200,"skill_bytes":10,"files":200,"path_bytes":255`, "SKILL.md is 11 bytes: 10 at most"},
		{"over its cap for skills", map[string]string{".claude/skills/a/SKILL.md": "a", ".claude/skills/b/SKILL.md": "b"},
			`"skills":1,"skill_bytes":10,"files":200,"path_bytes":255`, "2 skills: a workspace holds 1 at most"},
		{"over its cap for files", map[string]string{".claude/skills/a/SKILL.md": "a", ".claude/skills/a/1": "", ".claude/skills/a/2": ""},
			`"skills":1,"skill_bytes":10,"files":1,"path_bytes":255`, "holds 2 other files: 1 at most"},
		{"over its cap for a path", map[string]string{".claude/skills/a/SKILL.md": "a", ".claude/skills/a/long-name.txt": ""},
			`"skills":1,"skill_bytes":10,"files":1,"path_bytes":5`, "a file's path is 5 bytes at most"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, s := simFake(t)
			if c.caps != "" {
				s.caps = c.caps
			}
			dir, _ := checkoutOf(t, c.files)
			for _, args := range [][]string{{"skills", "sync"}, {"skills", "sync", "--skip-invalid"}, {"skills", "sync", "--dry-run"}, {"skills", "status"}} {
				r := runIn(t, dir, "", args...)
				assert.Equal(t, ExitUsage, r.code, "%v", args)
				assert.Empty(t, r.stdout)
				assert.Equal(t, "skills_invalid", errCode(t, r))
				assert.Contains(t, r.stderr, c.says)
			}
			assert.Equal(t, 0, f.sends("POST /skills/sync"))
		})
	}
}

// ---- a sync larger than one body ----

func TestSkillsSyncInSteps(t *testing.T) {
	f, s := simFake(t)
	s.capBytes = 2500
	files := map[string]string{}
	want := map[string]string{}
	for i, n := range []int{900, 800, 700, 600, 500, 400, 300, 200, 100, 50} {
		name := fmt.Sprintf("new-%d", i)
		want[name] = strings.Repeat(fmt.Sprint(i), n)
		files[".claude/skills/"+name+"/SKILL.md"] = want[name]
	}
	// The instance holds one the checkout keeps, two it changes and one it drops.
	want["keep"], want["edit-a"], want["edit-b"] = "kept as it is", strings.Repeat("A", 750), strings.Repeat("B", 650)
	for _, n := range []string{"keep", "edit-a", "edit-b"} {
		files[".claude/skills/"+n+"/SKILL.md"] = want[n]
	}
	s.hold("keep", "kept as it is").hold("edit-a", "old a").hold("edit-b", "old b").hold("dropped", "x")
	dir, _ := checkoutOf(t, files)

	r := runIn(t, dir, "", "skills", "sync", "--dry-run")
	require.Equal(t, 0, r.code, r.stderr)
	planned := jsonOut(t, r)[0]["requests"].([]any)
	require.Greater(t, len(planned), 2)
	assert.Empty(t, s.posts)

	// No request may remove a skill the checkout holds: nothing it keeps
	// or changes ever leaves the page on the way.
	s.before = func(s *sim) {
		if n := len(s.posts); n > 0 {
			for _, gone := range s.posts[n-1].removed {
				assert.Equal(t, "dropped", gone, "request %d removed a skill a later one would re-add", n)
			}
		}
		for _, n := range []string{"keep", "edit-a", "edit-b"} {
			assert.Contains(t, s.skills, n, "held throughout")
		}
	}
	r = runIn(t, dir, "", "skills", "sync")
	require.Equal(t, 0, r.code, r.stderr)
	out := jsonOut(t, r)[0]
	require.Len(t, s.posts, len(planned), "as many requests as the dry run said")
	assert.Equal(t, float64(len(planned)), out["requests"])
	sentFull := map[string]int{}
	for i, p := range s.posts {
		assert.LessOrEqual(t, p.bytes, 2500, "request %d within the cap", i+1)
		assert.Equal(t, float64(p.bytes), planned[i].(map[string]any)["bytes"])
		for _, n := range p.full {
			sentFull[n]++
		}
		if i > 0 {
			assert.Empty(t, p.removed, "only the first request removes")
		}
	}
	for n, times := range sentFull {
		assert.Equal(t, 1, times, "%s travels in full once", n)
	}
	assert.Len(t, sentFull, 12)
	assert.Equal(t, []string{"dropped"}, s.posts[0].removed)

	// The final state is exactly the checkout's.
	require.Len(t, s.skills, len(want))
	for n, body := range want {
		assert.Equal(t, body, s.skills[n].body, n)
	}
	assert.Len(t, out["added"], 10)
	assert.Equal(t, []any{"edit-a", "edit-b"}, out["changed"])
	assert.Equal(t, []any{"dropped"}, out["removed"])
	assert.Equal(t, float64(1), out["unchanged"])
	assert.Equal(t, float64(len(s.posts)), out["sync"].(map[string]any)["id"], "the last request's sync")
	assert.Equal(t, 0, runIn(t, dir, "", "skills", "status").code)
	_ = f

	// A skill that alone is over the cap cannot be sent at all.
	s.capBytes = 400
	r = runIn(t, dir, "", "skills", "sync")
	assert.Equal(t, ExitUsage, r.code)
	assert.Equal(t, "skills_too_big", errCode(t, r))
}

// ---- refusals ----

func TestSkillsSyncStale(t *testing.T) {
	// Another sync lands between this one's read and its write: read
	// again, once.
	f, s := simFake(t)
	dir, _ := checkoutOf(t, threeSkills)
	s.hold("review", "Read the diff.\n")
	raced := false
	s.before = func(s *sim) {
		if !raced {
			raced = true
			s.hold("review", "someone else's words")
		}
	}
	r := runIn(t, dir, "", "skills", "sync")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Contains(t, r.stderr, "changed underneath")
	assert.Equal(t, 2, s.gets, "read again after the 409")
	require.Len(t, s.posts, 2)
	assert.Equal(t, []string{"review"}, s.posts[0].held)
	assert.Equal(t, []string{"deploy", "review", "triage"}, s.posts[1].full, "the stale one goes in full the second time")
	out := jsonOut(t, r)[0]
	assert.Equal(t, []any{"review"}, out["changed"])
	assert.Equal(t, float64(1), out["requests"], "the requests that landed")
	assert.Equal(t, "Read the diff.\n", s.skills["review"].body)

	// Stale again: fail, with the server's envelope.
	posts := len(s.posts)
	s.before = func(s *sim) {
		// Each write finds another skill it named by hash moved.
		s.hold([]string{"review", "triage"}[len(s.posts)-posts], fmt.Sprint("moving ", len(s.posts)))
	}
	r = runIn(t, dir, "", "skills", "sync")
	assert.Equal(t, ExitRefused, r.code)
	assert.Empty(t, r.stdout)
	assert.Equal(t, "skills_stale", errCode(t, r))
	assert.Contains(t, r.stderr, `"skills":["triage"]`)
	assert.Equal(t, posts+2, len(s.posts), "tried once more, no more")
	_ = f
}

func TestSkillsAreTheDeployersAlone(t *testing.T) {
	no := `{"ok":false,"error":{"code":"deployer_only","message":"Only the deploying agent may do that. A builder hands its work over (POST handover)."}}`
	f := newFake(t).on("GET /skills", 403, no).on("POST /skills/sync", 403, no)
	home(t, f)
	dir, _ := checkoutOf(t, threeSkills)
	for _, verb := range []string{"status", "sync"} {
		r := runIn(t, dir, "", "skills", verb)
		assert.Equal(t, ExitKind, r.code, verb)
		assert.Equal(t, 8, r.code)
		assert.Empty(t, r.stdout)
		assert.Equal(t, "deployer_only", errCode(t, r))
	}
	assert.Equal(t, 0, f.sends("POST /skills/sync"), "refused at the read: nothing was sent")

	// The read let through, the write refused (the key changed kind between).
	f.replies["GET /skills"] = []reply{{200, `{"ok":true,"skills":[],"last_sync":null,"pending":null,"caps":{}}`}}
	r := runIn(t, dir, "", "skills", "sync")
	assert.Equal(t, ExitKind, r.code)
	assert.Equal(t, "deployer_only", errCode(t, r))
}

func TestSkillsRefusalsKeepTheirExitCodes(t *testing.T) {
	held := `{"ok":true,"skills":[],"last_sync":null,"pending":null,"caps":{"skills":200,"skill_bytes":262144,"files":200,"path_bytes":255,"sync_bytes":8000000}}`
	for _, c := range []struct {
		status int
		code   string
		exit   int
	}{
		{422, "validation_failed", ExitRefused},
		{409, "skills_stale", ExitRefused},
		{404, "not_found", ExitNotFound},
		{429, "upload_busy", ExitNetwork},
		{500, "boom", ExitNetwork},
	} {
		f := newFake(t).on("GET /skills", 200, held).on("POST /skills/sync", c.status, fmt.Sprintf(`{"ok":false,"error":{"code":%q,"message":"m"}}`, c.code))
		home(t, f)
		dir, _ := checkoutOf(t, threeSkills)
		r := runIn(t, dir, "", "skills", "sync")
		assert.Equal(t, c.exit, r.code, "%d %s", c.status, c.code)
		assert.Empty(t, r.stdout)
		assert.Equal(t, c.code, errCode(t, r))
	}

	// The server's "too big" for a body within its cap: say what that is.
	f := newFake(t).on("GET /skills", 200, held).on("POST /skills/sync", 422, `{"ok":false,"error":{"code":"validation_failed","message":"A sync is 8 MB at most: send fewer changed skills at once."}}`)
	home(t, f)
	quoted, _ := checkoutOf(t, map[string]string{".claude/skills/quotes/SKILL.md": strings.Repeat("\"\n", 50), ".claude/skills/plain/SKILL.md": "plain"})
	r := runIn(t, quoted, "", "skills", "sync")
	assert.Equal(t, ExitRefused, r.code)
	assert.Equal(t, "validation_failed", errCode(t, r))
	assert.Contains(t, r.stderr, "within the server's 8000000")
	assert.Contains(t, r.stderr, "quotes has the most: 100")

	// An instance from before Skills has no such door.
	f = newFake(t)
	home(t, f)
	dir, _ := checkoutOf(t, threeSkills)
	r = runIn(t, dir, "", "skills", "status")
	assert.Equal(t, ExitNotFound, r.code)
	assert.Contains(t, r.stderr, "older than Skills")
}

// ---- the inbox line a request makes ----

func TestWaitPrintsASkillsSyncLineThatHasNoThread(t *testing.T) {
	line := `{"id":4123,"thread_id":null,"thread_title":"","kind":"skills_sync","author":"user","author_id":"u_1","name":"ada","role":"member","text":"","replies":[],"file_ids":[],"approval":null,"at_ms":1797277595790,"ref":null,"agent":null}`
	f := newFake(t)
	f.on("GET /inbox", 200, `{"ok":true,"messages":[],"cursor":0,"latest_id":4100}`)
	f.on("GET /inbox", 200, `{"ok":true,"messages":[`+line+`,{"id":4124,"thread_id":7,"kind":"message","text":"hi"}],"cursor":4124,"latest_id":4124}`)
	home(t, f)
	r := run(t, "wait")
	require.Equal(t, 0, r.code, r.stderr)
	lines := strings.Split(strings.TrimRight(r.stdout, "\n"), "\n")
	require.Len(t, lines, 3)
	assert.Equal(t, line, lines[0], "printed as the server sent it, like any line")
	docs := jsonOut(t, r)
	assert.Equal(t, "skills_sync", docs[0]["kind"])
	thread, has := docs[0]["thread_id"]
	assert.True(t, has)
	assert.Nil(t, thread)
	assert.Equal(t, float64(7), docs[1]["thread_id"])
	assert.Equal(t, map[string]any{"cursor": float64(4124)}, docs[2])

	// Alone in the inbox, too.
	f.replies["GET /inbox"] = []reply{{200, `{"ok":true,"messages":[` + line + `],"cursor":4125,"latest_id":4125}`}}
	r = run(t, "wait")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, line+"\n{\"cursor\": 4125}\n", r.stdout)
}

func TestSkillsHelpSaysTheRule(t *testing.T) {
	home(t, nil)
	for _, verb := range []string{"status", "sync"} {
		r := run(t, "skills", verb, "--help")
		assert.Equal(t, 0, r.code)
		for _, says := range []string{"data", "clean checkout of the trunk", "deployer only", ".claude/skills/<name>/SKILL.md", "symlink"} {
			assert.Contains(t, r.stdout, says, verb)
		}
	}
	assert.Contains(t, run(t, "skills", "status", "--help").stdout, "17")
	assert.Contains(t, run(t, "--help").stdout, "skills")
}
