package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func write(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(text), 0o644))
}

func link(t *testing.T, target, root, rel string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.Symlink(target, p))
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func skillNames(t Tree) []string {
	out := []string{}
	for _, s := range t.Skills {
		out = append(out, s.Name)
	}
	return out
}

func skippedNames(t Tree) []string {
	out := []string{}
	for _, s := range t.Skipped {
		out = append(out, s.Name)
	}
	return out
}

func TestReadATree(t *testing.T) {
	long := strings.Repeat("a", 65)
	cases := []struct {
		name    string
		build   func(t *testing.T, dir string)
		skills  []string
		skipped []string
		check   func(t *testing.T, tree Tree)
	}{
		{
			name: "a skill with its text, hash and nested files",
			build: func(t *testing.T, dir string) {
				write(t, dir, ".claude/skills/deploy/SKILL.md", "---\nname: deploy\n---\nShip it.\n")
				write(t, dir, ".claude/skills/deploy/scripts/run.sh", "echo hi\n")
				write(t, dir, ".claude/skills/deploy/a/b/c.txt", "abc")
				write(t, dir, ".claude/skills/deploy/README.md", "")
			},
			skills: []string{"deploy"},
			check: func(t *testing.T, tree Tree) {
				s := tree.Skills[0]
				assert.Equal(t, "---\nname: deploy\n---\nShip it.\n", string(s.Body))
				assert.Equal(t, sum("---\nname: deploy\n---\nShip it.\n"), s.SHA256)
				assert.Equal(t, int64(len(s.Body)), s.Bytes)
				assert.Equal(t, []File{{"README.md", 0}, {"a/b/c.txt", 3}, {"scripts/run.sh", 8}}, s.Files, "the other files, by path, sorted; never SKILL.md")
			},
		},
		{
			name: "several, by name; a loose file and .git and .DS_Store are nothing",
			build: func(t *testing.T, dir string) {
				write(t, dir, ".claude/skills/zeta/SKILL.md", "z")
				write(t, dir, ".claude/skills/alpha/SKILL.md", "a")
				write(t, dir, ".claude/skills/0-nine/SKILL.md", "9")
				write(t, dir, ".claude/skills/README.md", "about these")
				write(t, dir, ".claude/skills/.DS_Store", "x")
				write(t, dir, ".claude/skills/alpha/.DS_Store", "x")
				write(t, dir, ".claude/skills/alpha/.git/config", "x")
				write(t, dir, ".claude/skills/alpha/sub/.DS_Store", "x")
			},
			skills: []string{"0-nine", "alpha", "zeta"},
			check: func(t *testing.T, tree Tree) {
				assert.Empty(t, tree.Skills[1].Files)
				assert.NotNil(t, tree.Skills[1].Files)
			},
		},
		{
			name: "folders that fail the name rule",
			build: func(t *testing.T, dir string) {
				write(t, dir, ".claude/skills/ok/SKILL.md", "x")
				write(t, dir, ".claude/skills/Bad_Name/SKILL.md", "x")
				write(t, dir, ".claude/skills/-dash/SKILL.md", "x")
				write(t, dir, ".claude/skills/"+long+"/SKILL.md", "x")
				write(t, dir, ".claude/skills/has space/SKILL.md", "x")
			},
			skills:  []string{"ok"},
			skipped: []string{"-dash", "Bad_Name", long, "has space"},
		},
		{
			name: "a folder with no SKILL.md, and one whose SKILL.md is a folder",
			build: func(t *testing.T, dir string) {
				write(t, dir, ".claude/skills/ok/SKILL.md", "x")
				write(t, dir, ".claude/skills/notes/readme.txt", "x")
				write(t, dir, ".claude/skills/nested/inner/SKILL.md", "only a nested one")
				write(t, dir, ".claude/skills/dir-md/SKILL.md/x", "x")
				require.NoError(t, os.MkdirAll(filepath.Join(dir, ".claude/skills/hollow"), 0o755))
			},
			skills:  []string{"ok"},
			skipped: []string{"dir-md", "hollow", "nested", "notes"},
		},
		{
			name: "an empty folder is a valid, empty set",
			build: func(t *testing.T, dir string) {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, ".claude/skills"), 0o755))
			},
			skills: []string{},
		},
		{
			name: "a file whose name the server refuses is left out and said",
			build: func(t *testing.T, dir string) {
				if runtime.GOOS == "windows" {
					t.Skip("these are not file names on Windows")
				}
				write(t, dir, ".claude/skills/ok/SKILL.md", "x")
				write(t, dir, ".claude/skills/ok/fine.txt", "x")
				write(t, dir, ".claude/skills/ok/back\\slash.txt", "x")
				write(t, dir, ".claude/skills/ok/tab\there.txt", "x")
				write(t, dir, ".claude/skills/ok/rtl‮txt.exe", "x")
			},
			skills:  []string{"ok"},
			skipped: []string{"ok/back\\slash.txt", "ok/rtl‮txt.exe", "ok/tab\there.txt"},
			check: func(t *testing.T, tree Tree) {
				assert.Equal(t, []File{{"fine.txt", 1}}, tree.Skills[0].Files)
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			c.build(t, dir)
			tree, err := Read(dir)
			require.NoError(t, err)
			assert.Equal(t, c.skills, skillNames(tree))
			if c.skipped == nil {
				c.skipped = []string{}
			}
			assert.Equal(t, c.skipped, skippedNames(tree))
			for _, s := range tree.Skipped {
				assert.NotEmpty(t, s.Why)
			}
			if c.check != nil {
				c.check(t, tree)
			}
		})
	}
}

func TestReadNeverFollowsASymlink(t *testing.T) {
	outside := t.TempDir()
	write(t, outside, "id_rsa", "THE-SECRET")
	write(t, outside, "elsewhere/SKILL.md", "THE-SECRET skill")
	write(t, outside, "elsewhere/notes.txt", "THE-SECRET notes")

	dir := t.TempDir()
	write(t, dir, ".claude/skills/real/SKILL.md", "real")
	write(t, dir, ".claude/skills/real/kept.txt", "kept")
	link(t, filepath.Join(outside, "id_rsa"), dir, ".claude/skills/real/key")                   // a file outside
	link(t, outside, dir, ".claude/skills/real/out")                                            // a folder outside
	link(t, "kept.txt", dir, ".claude/skills/real/alias.txt")                                   // a file inside
	link(t, filepath.Join(outside, "elsewhere"), dir, ".claude/skills/linked")                  // a whole skill outside
	link(t, filepath.Join(outside, "elsewhere", "SKILL.md"), dir, ".claude/skills/md/SKILL.md") // SKILL.md itself
	write(t, dir, ".claude/skills/md/other.txt", "x")
	link(t, "/nowhere/at/all", dir, ".claude/skills/real/dangling")

	tree, err := Read(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"real"}, skillNames(tree))
	assert.Equal(t, []File{{"kept.txt", 4}}, tree.Skills[0].Files, "a symlink is in no manifest, whatever it points at")
	assert.Equal(t, []string{"linked", "md", "real/alias.txt", "real/dangling", "real/key", "real/out"}, skippedNames(tree))
	for _, s := range tree.Skills {
		assert.NotContains(t, string(s.Body), "THE-SECRET")
	}
	steps, err := Plan(strings.Repeat("a", 40), tree.Skills, nil, 8_000_000)
	require.NoError(t, err)
	for _, st := range steps {
		assert.NotContains(t, string(st.Body), "THE-SECRET")
	}
}

func TestReadRefusesAFolderThatIsNotThere(t *testing.T) {
	dir := t.TempDir()
	_, err := Read(dir)
	assert.ErrorIs(t, err, ErrNoFolder)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".claude"), 0o755))
	_, err = Read(dir)
	assert.ErrorIs(t, err, ErrNoFolder)

	write(t, dir, ".claude/skills", "a file")
	_, err = Read(dir)
	assert.ErrorContains(t, err, "not a folder")
}

func TestReadRefusesASkillsFolderThatIsASymlink(t *testing.T) {
	outside := t.TempDir()
	write(t, outside, "skills/x/SKILL.md", "x")
	for _, at := range []string{".claude/skills", ".claude"} {
		dir := t.TempDir()
		target := filepath.Join(outside, "skills")
		if at == ".claude" {
			write(t, outside, ".claude/skills/x/SKILL.md", "x")
			target = filepath.Join(outside, ".claude")
		}
		link(t, target, dir, at)
		_, err := Read(dir)
		assert.ErrorContains(t, err, "symlink", at)
	}
}

func TestCheck(t *testing.T) {
	caps := Caps{Skills: 2, SkillBytes: 10, Files: 2, PathBytes: 12, SyncBytes: 1000}
	cases := []struct {
		name  string
		build func(t *testing.T, dir string)
		want  []string // a part of each problem, in order
	}{
		{"within the caps", func(t *testing.T, dir string) {
			write(t, dir, ".claude/skills/a/SKILL.md", "0123456789")
			write(t, dir, ".claude/skills/a/x", "")
			write(t, dir, ".claude/skills/a/twelve/b.txt", "")
		}, nil},
		{"not UTF-8, naming the file", func(t *testing.T, dir string) {
			write(t, dir, ".claude/skills/a/SKILL.md", "caf\xe9")
		}, []string{".claude/skills/a/SKILL.md is not UTF-8"}},
		{"a NUL", func(t *testing.T, dir string) {
			write(t, dir, ".claude/skills/a/SKILL.md", "a\x00b")
		}, []string{".claude/skills/a/SKILL.md holds a NUL"}},
		{"a SKILL.md over the cap", func(t *testing.T, dir string) {
			write(t, dir, ".claude/skills/a/SKILL.md", "0123456789A")
		}, []string{".claude/skills/a/SKILL.md is 11 bytes: 10 at most"}},
		{"too many files, a path too long, too many skills", func(t *testing.T, dir string) {
			write(t, dir, ".claude/skills/a/SKILL.md", "a")
			write(t, dir, ".claude/skills/a/1", "")
			write(t, dir, ".claude/skills/a/2", "")
			write(t, dir, ".claude/skills/a/thirteen/b.txt", "")
			write(t, dir, ".claude/skills/b/SKILL.md", "b")
			write(t, dir, ".claude/skills/c/SKILL.md", "c")
		}, []string{"3 skills: a workspace holds 2", "a holds 3 other files: 2 at most", "thirteen/b.txt: a file's path is 12 bytes at most"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			c.build(t, dir)
			tree, err := Read(dir)
			require.NoError(t, err)
			got := tree.Check(caps)
			require.Len(t, got, len(c.want), "%v", got)
			for i, w := range c.want {
				assert.Contains(t, got[i], w)
			}
		})
	}
	assert.Equal(t, DefaultCaps, Caps{}.OrDefault())
	assert.Equal(t, Caps{Skills: 1, SkillBytes: 262_144, Files: 200, PathBytes: 255, SyncBytes: 9}, Caps{Skills: 1, SyncBytes: 9}.OrDefault())
}

func TestAHugeSkillIsJudgedByItsSizeAndNotRead(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".claude/skills/big/SKILL.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	f, err := os.Create(p)
	require.NoError(t, err)
	require.NoError(t, f.Truncate(readCeiling+1)) // sparse: nothing is written
	require.NoError(t, f.Close())
	tree, err := Read(dir)
	require.NoError(t, err)
	require.Len(t, tree.Skills, 1)
	assert.Nil(t, tree.Skills[0].Body)
	got := tree.Check(DefaultCaps)
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "SKILL.md is 8000001 bytes")
}

func sk(name, body string, files ...File) Skill {
	if files == nil {
		files = []File{}
	}
	return Skill{Name: name, SHA256: sum(body), Body: []byte(body), Bytes: int64(len(body)), Files: files}
}

func held(s Skill) Held { return Held{Name: s.Name, SHA256: s.SHA256, Files: s.Files} }

func TestCompare(t *testing.T) {
	a, b, c := sk("a", "A"), sk("b", "B", File{"x", 1}), sk("c", "C")
	cases := []struct {
		name      string
		skills    []Skill
		held      []Held
		added     []string
		changed   []string
		removed   []string
		unchanged int
	}{
		{"nothing either side", nil, nil, []string{}, []string{}, []string{}, 0},
		{"all new", []Skill{a, b}, nil, []string{"a", "b"}, []string{}, []string{}, 0},
		{"all the same", []Skill{a, b}, []Held{held(b), held(a)}, []string{}, []string{}, []string{}, 2},
		{"the text changed", []Skill{sk("a", "A2"), b}, []Held{held(a), held(b)}, []string{}, []string{"a"}, []string{}, 1},
		{"a file added: the manifest alone is a change", []Skill{a, sk("b", "B", File{"x", 1}, File{"y", 0})}, []Held{held(a), held(b)}, []string{}, []string{"b"}, []string{}, 1},
		{"a file's size alone", []Skill{sk("b", "B", File{"x", 2})}, []Held{held(b)}, []string{}, []string{"b"}, []string{}, 0},
		{"a file removed", []Skill{sk("b", "B")}, []Held{held(b)}, []string{}, []string{"b"}, []string{}, 0},
		{"the instance's manifest in another order is the same", []Skill{sk("b", "B", File{"x", 1}, File{"y", 2})}, []Held{{Name: "b", SHA256: sum("B"), Files: []File{{"y", 2}, {"x", 1}}}}, []string{}, []string{}, []string{}, 1},
		{"a nil and an empty manifest are the same", []Skill{a}, []Held{{Name: "a", SHA256: sum("A")}}, []string{}, []string{}, []string{}, 1},
		{"gone from the checkout", []Skill{a}, []Held{held(a), held(c), held(b)}, []string{}, []string{}, []string{"b", "c"}, 1},
		{"an empty checkout removes all", nil, []Held{held(a)}, []string{}, []string{}, []string{"a"}, 0},
		{"each at once", []Skill{a, sk("b", "B2"), sk("d", "D")}, []Held{held(a), held(b), held(c)}, []string{"d"}, []string{"b"}, []string{"c"}, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Compare(c.skills, c.held)
			assert.Equal(t, c.added, d.Added)
			assert.Equal(t, c.changed, d.Changed)
			assert.Equal(t, c.removed, d.Removed)
			assert.Equal(t, c.unchanged, d.Unchanged)
			assert.Equal(t, len(c.added)+len(c.changed)+len(c.removed) == 0, d.InSync())
		})
	}
}

type sent struct {
	Commit string `json:"commit"`
	Skills []struct {
		Name   string  `json:"name"`
		SHA256 string  `json:"sha256"`
		Body   *string `json:"body"`
		Files  *[]File `json:"files"`
	} `json:"skills"`
}

func parse(t *testing.T, body []byte) sent {
	var s sent
	require.NoError(t, json.Unmarshal(body, &s), string(body))
	return s
}

func TestPlanOneRequest(t *testing.T) {
	commit := strings.Repeat("c", 40)
	a, b, c := sk("a", "A"), sk("b", "<B> &   \"q\"", File{"x", 1}), sk("c", "C")
	steps, err := Plan(commit, []Skill{a, sk("b", "<B> &   \"q\"", File{"x", 1}, File{"y", 2}), sk("d", "D")}, []Held{held(a), held(b), held(c)}, 8_000_000)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	assert.Equal(t, []string{"b", "d"}, steps[0].Full)
	assert.Equal(t, 1, steps[0].Held)
	got := parse(t, steps[0].Body)
	assert.Equal(t, commit, got.Commit)
	require.Len(t, got.Skills, 3, "c is not named: it is removed")
	assert.Equal(t, "a", got.Skills[0].Name)
	assert.Nil(t, got.Skills[0].Body, "unchanged: as held")
	assert.Nil(t, got.Skills[0].Files, "files never travel without the body")
	assert.Equal(t, sum("A"), got.Skills[0].SHA256)
	assert.Equal(t, "<B> &   \"q\"", *got.Skills[1].Body)
	assert.Equal(t, []File{{"x", 1}, {"y", 2}}, *got.Skills[1].Files)
	assert.Equal(t, []File{}, *got.Skills[2].Files)
	assert.Contains(t, string(steps[0].Body), "<B> &", "no HTML escapes: the cap counts bytes on the wire")

	// Nothing to send in full, even nothing at all: still one request.
	steps, err = Plan(commit, []Skill{a}, []Held{held(a)}, 8_000_000)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	assert.Equal(t, `{"commit":"`+commit+`","skills":[{"name":"a","sha256":"`+sum("A")+`"}]}`, string(steps[0].Body))
	steps, err = Plan(commit, nil, []Held{held(a)}, 8_000_000)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	assert.Equal(t, `{"commit":"`+commit+`","skills":[]}`, string(steps[0].Body))
}

func TestPlanInSteps(t *testing.T) {
	commit := strings.Repeat("c", 40)
	body := func(ch string, n int) string { return strings.Repeat(ch, n) }
	// The instance holds: keep (unchanged), edit (old text), gone.
	keep, editOld, gone := sk("keep", "K"), sk("edit", body("o", 700)), sk("gone", "G")
	checkout := []Skill{
		sk("edit", body("e", 700)),
		sk("keep", "K"),
		sk("new-1", body("1", 900)),
		sk("new-2", body("2", 500)),
		sk("new-3", body("3", 300)),
		sk("new-4", body("4", 100)),
	}
	const cap = 2000
	steps, err := Plan(commit, checkout, []Held{held(keep), held(editOld), held(gone)}, cap)
	require.NoError(t, err)
	require.Greater(t, len(steps), 1)

	full := map[string]int{}
	for k, st := range steps {
		assert.LessOrEqual(t, len(st.Body), cap, "step %d", k)
		got := parse(t, st.Body)
		named := map[string]bool{}
		for _, e := range got.Skills {
			named[e.Name] = true
			assert.NotEqual(t, "gone", e.Name, "what the checkout dropped is never named")
			if e.Body != nil {
				full[e.Name]++
				continue
			}
			// As held: under the checkout's hash once sent, else the instance's.
			want := map[string]string{"keep": sum("K"), "edit": sum(body("o", 700))}[e.Name]
			if _, done := full[e.Name]; done {
				for _, s := range checkout {
					if s.Name == e.Name {
						want = s.SHA256
					}
				}
			}
			assert.Equal(t, want, e.SHA256, "step %d, %s", k, e.Name)
		}
		assert.True(t, named["keep"] && named["edit"], "step %d: what the instance holds and the checkout keeps is always named", k)
	}
	assert.Equal(t, map[string]int{"edit": 1, "new-1": 1, "new-2": 1, "new-3": 1, "new-4": 1}, full, "each in full exactly once")
	last := parse(t, steps[len(steps)-1].Body)
	require.Len(t, last.Skills, len(checkout))
	for i, e := range last.Skills {
		assert.Equal(t, checkout[i].Name, e.Name)
		assert.Equal(t, checkout[i].SHA256, e.SHA256)
	}
	// First-fit decreasing: 900 | 700+500 | 300+100 would be 3; 900+... fits fewer.
	assert.LessOrEqual(t, len(steps), 3)

	_, err = Plan(commit, []Skill{sk("huge", body("h", 3000))}, nil, cap)
	assert.ErrorContains(t, err, "huge does not fit one sync")
}
