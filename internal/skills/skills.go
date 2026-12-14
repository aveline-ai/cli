// Package skills reads the skills a checkout holds under
// `.claude/skills/<name>/` and works out what a sync must send to make an
// Aveline workspace hold exactly those (the server's docs/api.md,
// "Skills").
//
// Reading is deliberately narrow: only a regular file named SKILL.md is
// ever opened; every other file is listed by path and size from the
// directory entry alone; a symlink is never followed, read or listed in a
// manifest (it is reported), so a skills folder cannot make the CLI read
// anything outside itself.
package skills

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// NameRe is the server's rule for a skill's name (its folder's).
var NameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// unseen is the server's set of characters a manifest path may not hold
// (docs/api.md, "Skills"): C0/C1 controls, the soft hyphen, the Arabic
// letter mark, the zero-width space and joiners, the bidirectional marks
// and overrides, the line and paragraph separators, the word joiner, the
// byte-order mark and the tag characters.
var unseen = regexp.MustCompile(`[\x{0000}-\x{001F}\x{007F}-\x{009F}\x{00AD}\x{061C}\x{200B}-\x{200F}\x{2028}-\x{202E}\x{2060}\x{2066}-\x{2069}\x{FEFF}\x{E0000}-\x{E007F}]`)

// readCeiling is the most bytes of a SKILL.md ever read into memory: one
// sync's body cannot carry more, so a larger file is judged by its size
// alone (Check refuses it).
const readCeiling = 8_000_000

// File is one line of a skill's manifest: another file of its folder.
type File struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// Skill is one skill of the checkout.
type Skill struct {
	Name   string
	SHA256 string // of SKILL.md's bytes, lowercase hex
	Body   []byte // SKILL.md's bytes; nil when it is larger than readCeiling
	Bytes  int64  // SKILL.md's length
	Files  []File // the other regular files, by path
}

// Skipped is something under the skills folder that is no skill or no
// part of one, and why.
type Skipped struct {
	Name string `json:"name"`
	Why  string `json:"why"`
}

// Tree is what a skills folder holds.
type Tree struct {
	Skills  []Skill
	Skipped []Skipped
}

// Caps are the server's limits (`caps` on GET agent/skills).
type Caps struct {
	Skills     int `json:"skills"`
	SkillBytes int `json:"skill_bytes"`
	Files      int `json:"files"`
	TotalFiles int `json:"total_files"` // 0: the server did not say (an older one): not checked
	PathBytes  int `json:"path_bytes"`
	SyncBytes  int `json:"sync_bytes"`
}

// DefaultCaps are the documented caps, used for any the server left out
// (but TotalFiles: a server that does not say it does not hold it).
var DefaultCaps = Caps{Skills: 200, SkillBytes: 262_144, Files: 200, PathBytes: 255, SyncBytes: 8_000_000}

// OrDefault fills the caps the server did not say with the documented ones.
func (c Caps) OrDefault() Caps {
	d := DefaultCaps
	if c.Skills > 0 {
		d.Skills = c.Skills
	}
	if c.SkillBytes > 0 {
		d.SkillBytes = c.SkillBytes
	}
	if c.Files > 0 {
		d.Files = c.Files
	}
	d.TotalFiles = c.TotalFiles
	if c.PathBytes > 0 {
		d.PathBytes = c.PathBytes
	}
	if c.SyncBytes > 0 {
		d.SyncBytes = c.SyncBytes
	}
	return d
}

// Held is a skill as the instance holds it (GET agent/skills).
type Held struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Files  []File `json:"files"`
}

// ErrNoFolder says the directory has no `.claude/skills` folder.
var ErrNoFolder = errors.New("no .claude/skills folder")

// Folder is the skills folder of a checkout's directory.
func Folder(dir string) string { return filepath.Join(dir, ".claude", "skills") }

// Read reads the skills under `<dir>/.claude/skills`. A missing folder
// is ErrNoFolder; `.claude` or `.claude/skills` being a symlink is
// refused (it could point anywhere). An existing, empty folder is a
// valid, empty tree.
func Read(dir string) (Tree, error) {
	var t Tree
	for _, p := range []string{filepath.Join(dir, ".claude"), Folder(dir)} {
		info, err := os.Lstat(p)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return t, ErrNoFolder
		case err != nil:
			return t, err
		case info.Mode()&os.ModeSymlink != 0:
			return t, fmt.Errorf("%s is a symlink: skills are read only from a real folder of the checkout", p)
		case !info.IsDir():
			return t, fmt.Errorf("%s is not a folder", p)
		}
	}
	root := Folder(dir)
	entries, err := os.ReadDir(root)
	if err != nil {
		return t, err
	}
	for _, e := range entries {
		name := e.Name()
		if ignored(name) {
			continue
		}
		mode := e.Type()
		switch {
		case mode&os.ModeSymlink != 0:
			t.skip(name, "a symlink: never followed")
			continue
		case mode.IsRegular():
			continue // a loose file beside the skills' folders is no skill
		case !mode.IsDir():
			t.skip(name, "not a folder")
			continue
		case !NameRe.MatchString(name):
			t.skip(name, "not a skill's name: lowercase letters, digits and hyphens, a letter or a digit first, 64 at most")
			continue
		}
		s, ok, err := t.readSkill(root, name)
		if err != nil {
			return t, err
		}
		if ok {
			t.Skills = append(t.Skills, s)
		}
	}
	sort.Slice(t.Skills, func(i, j int) bool { return t.Skills[i].Name < t.Skills[j].Name })
	sort.SliceStable(t.Skipped, func(i, j int) bool { return t.Skipped[i].Name < t.Skipped[j].Name })
	return t, nil
}

func ignored(name string) bool { return name == ".git" || name == ".DS_Store" }

func (t *Tree) skip(name, why string) {
	t.Skipped = append(t.Skipped, Skipped{Name: name, Why: why})
}

// readSkill reads one skill's folder: SKILL.md's bytes and the manifest
// of the rest. ok is false when the folder holds no regular SKILL.md
// (said in Skipped).
func (t *Tree) readSkill(root, name string) (Skill, bool, error) {
	s := Skill{Name: name, Files: []File{}}
	dir := filepath.Join(root, name)
	hasBody := false
	var walk func(rel string) error
	walk = func(rel string) error {
		entries, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		for _, e := range entries {
			if ignored(e.Name()) {
				continue
			}
			p := e.Name()
			if rel != "" {
				p = rel + "/" + e.Name()
			}
			mode := e.Type()
			switch {
			case mode&os.ModeSymlink != 0:
				t.skip(name+"/"+p, "a symlink: never followed, never read")
			case mode.IsDir():
				if err := walk(p); err != nil {
					return err
				}
			case !mode.IsRegular():
				t.skip(name+"/"+p, "not a regular file")
			case p == "SKILL.md":
				hasBody = true
			default:
				if why := pathProblem(p); why != "" {
					t.skip(name+"/"+p, why)
					continue
				}
				info, err := e.Info()
				if err != nil {
					return err
				}
				s.Files = append(s.Files, File{Path: p, Size: info.Size()})
			}
		}
		return nil
	}
	if err := walk(""); err != nil {
		return s, false, err
	}
	if !hasBody {
		// Everything said about its files is moot: it is no skill.
		kept := t.Skipped[:0]
		for _, k := range t.Skipped {
			if !strings.HasPrefix(k.Name, name+"/") {
				kept = append(kept, k)
			}
		}
		t.Skipped = kept
		t.skip(name, "no SKILL.md (a regular file of exactly that name; a symlink does not count)")
		return s, false, nil
	}
	sort.Slice(s.Files, func(i, j int) bool { return s.Files[i].Path < s.Files[j].Path })
	body, size, err := readRegular(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return s, false, err
	}
	s.Bytes = size
	if body != nil {
		s.Body = body
		sum := sha256.Sum256(body)
		s.SHA256 = hex.EncodeToString(sum[:])
	}
	return s, true, nil
}

// readRegular reads a regular file without ever following a symlink: the
// file opened must be the very file Lstat saw, and regular. A file over
// readCeiling is not read (nil bytes, its size).
func readRegular(p string) ([]byte, int64, error) {
	before, err := os.Lstat(p)
	if err != nil {
		return nil, 0, err
	}
	if !before.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a regular file", p)
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !after.Mode().IsRegular() || !os.SameFile(before, after) {
		return nil, 0, fmt.Errorf("%s changed while it was read", p)
	}
	if after.Size() > readCeiling {
		return nil, after.Size(), nil
	}
	b, err := io.ReadAll(io.LimitReader(f, readCeiling+1))
	if err != nil {
		return nil, 0, err
	}
	if len(b) > readCeiling {
		return nil, int64(len(b)), nil
	}
	if b == nil {
		b = []byte{}
	}
	return b, int64(len(b)), nil
}

// pathProblem says why the server would refuse a manifest path ("" when
// it would not); its length is a cap, judged in Check.
func pathProblem(p string) string {
	switch {
	case !utf8.ValidString(p):
		return "its name is not UTF-8 text"
	case strings.Contains(p, `\`):
		return "its name holds a backslash"
	case unseen.MatchString(p):
		return "its name holds a control, bidirectional or invisible character"
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return "its path has an empty, . or .. part"
		}
		first, _ := utf8.DecodeRuneInString(part)
		last, _ := utf8.DecodeLastRuneInString(part)
		if unicode.IsSpace(first) || unicode.IsSpace(last) {
			return "a part of its path starts or ends with white space"
		}
	}
	if strings.EqualFold(p, "SKILL.md") || strings.ToLower(p) == "skill.md" {
		return "SKILL.md in another letter case beside the skill's own: the server takes it for the skill itself"
	}
	return ""
}

// Check judges the tree against the server's caps and its rules for a
// SKILL.md (UTF-8, no NUL). It answers every problem, each naming its
// file; none means the server's own checks should pass.
func (t Tree) Check(c Caps) []string {
	c = c.OrDefault()
	var out []string
	total := 0
	if len(t.Skills) > c.Skills {
		out = append(out, fmt.Sprintf("%d skills: a workspace holds %d at most", len(t.Skills), c.Skills))
	}
	for _, s := range t.Skills {
		md := ".claude/skills/" + s.Name + "/SKILL.md"
		switch {
		case s.Bytes > int64(c.SkillBytes):
			out = append(out, fmt.Sprintf("%s is %d bytes: %d at most", md, s.Bytes, c.SkillBytes))
		case !utf8.Valid(s.Body):
			out = append(out, fmt.Sprintf("%s is not UTF-8 text", md))
		case bytes.IndexByte(s.Body, 0) >= 0:
			out = append(out, fmt.Sprintf("%s holds a NUL character", md))
		}
		if len(s.Files) > c.Files {
			out = append(out, fmt.Sprintf(".claude/skills/%s holds %d other files: %d at most", s.Name, len(s.Files), c.Files))
		}
		total += len(s.Files)
		for _, f := range s.Files {
			if len(f.Path) > c.PathBytes {
				out = append(out, fmt.Sprintf(".claude/skills/%s/%s: a file's path is %d bytes at most (this one is %d)", s.Name, f.Path, c.PathBytes, len(f.Path)))
			}
		}
	}
	if c.TotalFiles > 0 && total > c.TotalFiles {
		out = append(out, fmt.Sprintf(".claude/skills lists %d other files in all its skills together: a workspace's skills list %d at most", total, c.TotalFiles))
	}
	return out
}

// Diff is how a checkout's skills differ from what the instance holds.
type Diff struct {
	Added     []string
	Changed   []string
	Removed   []string
	Unchanged int
}

// InSync says nothing differs.
func (d Diff) InSync() bool { return len(d.Added)+len(d.Changed)+len(d.Removed) == 0 }

// Compare compares the checkout with the instance: a skill is changed
// when its SKILL.md's sha256 or its manifest differs (a manifest alone
// changing is a change).
func Compare(skills []Skill, held []Held) Diff {
	d := Diff{Added: []string{}, Changed: []string{}, Removed: []string{}}
	have := heldByName(held)
	named := map[string]bool{}
	for _, s := range skills {
		named[s.Name] = true
		h, ok := have[s.Name]
		switch {
		case !ok:
			d.Added = append(d.Added, s.Name)
		case same(s, h):
			d.Unchanged++
		default:
			d.Changed = append(d.Changed, s.Name)
		}
	}
	for _, h := range held {
		if !named[h.Name] {
			d.Removed = append(d.Removed, h.Name)
		}
	}
	sort.Strings(d.Added)
	sort.Strings(d.Changed)
	sort.Strings(d.Removed)
	return d
}

func heldByName(held []Held) map[string]Held {
	m := make(map[string]Held, len(held))
	for _, h := range held {
		m[h.Name] = h
	}
	return m
}

func same(s Skill, h Held) bool {
	if s.SHA256 != h.SHA256 || len(s.Files) != len(h.Files) {
		return false
	}
	theirs := append([]File(nil), h.Files...)
	sort.Slice(theirs, func(i, j int) bool { return theirs[i].Path < theirs[j].Path })
	for i, f := range s.Files {
		if f != theirs[i] {
			return false
		}
	}
	return true
}

// Step is one request of a sync: its body, the skills it carries in
// full, and how many it names as held.
type Step struct {
	Body []byte
	Full []string
	Held int
}

// Plan works out the requests that make the instance hold exactly
// `skills`, each body `capBytes` at most.
//
// A skill travels in full when the instance does not hold it under the
// same sha256 and manifest; everything else is named as held. When the
// skills to send in full do not fit one body they are packed into as few
// as first-fit-decreasing finds, and every step names:
//
//   - the skills it carries in full;
//   - every checkout skill sent by an earlier step, as held under the
//     checkout's sha256;
//   - every other checkout skill the instance already holds, as held
//     under the sha256 THE INSTANCE holds (so a changed skill whose turn
//     has not come keeps its old text instead of being removed and added
//     again);
//
// and leaves out only the skills that are new and not yet sent, and the
// ones the checkout no longer has (removed by the first step). The set
// only moves toward the checkout's, the last step names every skill
// under the checkout's sha256, and one step is always sent (a sync that
// changes nothing still records itself).
//
// The server also bounds the files the set a sync leaves lists in all
// (totalFiles; 0: not checked), counting a held skill's manifest as the
// instance holds it. So the steps are ordered by what they do to that
// count, the ones that shorten manifests first: the count then never
// passes the larger of where the instance is and where the checkout
// takes it. A step that would still leave more (an instance already
// over a cap lowered since) is not sent: Plan says so.
func Plan(commit string, skills []Skill, held []Held, capBytes, totalFiles int) ([]Step, error) {
	have := heldByName(held)
	type item struct {
		skill Skill
		full  []byte
		extra int // what sending it in full costs beyond naming it as held
		step  int // the step that carries it in full; -1: never
	}
	head := append(append([]byte(`{"commit":`), encode(commit)...), []byte(`,"skills":[`)...)
	const tail = "]}"
	// The fixed part of any step is at most every skill named as held.
	fixed := len(head) + len(tail)
	items := make([]*item, len(skills))
	var need []*item
	for i, s := range skills {
		it := &item{skill: s, step: -1}
		items[i] = it
		asHeld := len(heldEntry(s.Name, s.SHA256))
		fixed += asHeld + 1
		if h, ok := have[s.Name]; !ok || !same(s, h) {
			it.full = fullEntry(s)
			it.extra = len(it.full) - asHeld
			need = append(need, it)
		}
	}
	room := capBytes - fixed
	sort.SliceStable(need, func(i, j int) bool {
		if need[i].extra != need[j].extra {
			return need[i].extra > need[j].extra
		}
		return need[i].skill.Name < need[j].skill.Name
	})
	var left []int // room left in each step
	for _, it := range need {
		if it.extra > room {
			return nil, fmt.Errorf("%s does not fit one sync (%d bytes of %d)", it.skill.Name, len(it.full), capBytes)
		}
		for k := range left {
			if it.extra <= left[k] {
				it.step = k
				break
			}
		}
		if it.step < 0 {
			left = append(left, room)
			it.step = len(left) - 1
		}
		left[it.step] -= it.extra
	}
	n := len(left)
	if n == 0 {
		n = 1
	}
	// Steps that shorten manifests go first.
	grows := make([]int, n)
	for _, it := range need {
		grows[it.step] += len(it.skill.Files) - len(have[it.skill.Name].Files)
	}
	order := make([]int, n)
	for k := range order {
		order[k] = k
	}
	sort.SliceStable(order, func(i, j int) bool { return grows[order[i]] < grows[order[j]] })
	place := make([]int, n)
	for at, k := range order {
		place[k] = at
	}
	for _, it := range need {
		it.step = place[it.step]
	}
	steps := make([]Step, n)
	for k := range steps {
		st := Step{Full: []string{}}
		var b bytes.Buffer
		b.Write(head)
		first := true
		add := func(entry []byte) {
			if !first {
				b.WriteByte(',')
			}
			first = false
			b.Write(entry)
		}
		files := 0
		for _, it := range items {
			h, isHeld := have[it.skill.Name]
			switch {
			case it.step == k:
				add(it.full)
				st.Full = append(st.Full, it.skill.Name)
				files += len(it.skill.Files)
			case it.step >= 0 && it.step < k, it.step < 0:
				add(heldEntry(it.skill.Name, it.skill.SHA256))
				st.Held++
				files += len(it.skill.Files)
			case isHeld:
				add(heldEntry(it.skill.Name, h.SHA256))
				st.Held++
				files += len(h.Files)
			}
		}
		if totalFiles > 0 && files > totalFiles {
			return nil, fmt.Errorf("request %d of %d would leave the instance listing %d files in all its skills (%d at most) before the later requests shorten them: the instance already lists more than the server now allows", k+1, n, files, totalFiles)
		}
		b.WriteString(tail)
		if b.Len() > capBytes {
			return nil, fmt.Errorf("a sync of %d bytes was planned over the cap of %d: this is a bug in the CLI", b.Len(), capBytes)
		}
		st.Body = b.Bytes()
		steps[k] = st
	}
	return steps, nil
}

func heldEntry(name, sha string) []byte {
	return encode(struct {
		Name   string `json:"name"`
		SHA256 string `json:"sha256"`
	}{name, sha})
}

func fullEntry(s Skill) []byte {
	files := s.Files
	if files == nil {
		files = []File{}
	}
	return encode(struct {
		Name   string `json:"name"`
		SHA256 string `json:"sha256"`
		Body   string `json:"body"`
		Files  []File `json:"files"`
	}{s.Name, s.SHA256, string(s.Body), files})
}

// encode is JSON without the HTML escapes (a body's `<` stays one byte:
// the cap counts bytes on the wire).
func encode(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v)
	return bytes.TrimRight(b.Bytes(), "\n")
}
