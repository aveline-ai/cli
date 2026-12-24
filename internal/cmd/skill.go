package cmd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// The using-aveline skill: the guide (guide.go), as a SKILL.md that
// Claude Code loads by itself at the moments its description names. The
// text is this binary's only: it is assembled from the guide's own
// parts, never read from a server, a profile or a file, and it is
// written to exactly one file, <skills folder>/using-aveline/SKILL.md.
//
// skillVersion is bumped whenever the file's text changes, and the new
// version's checksum added to skillSums (a test fails otherwise), so
// that an installed copy is known by its text.

const skillName = "using-aveline"

const skillVersion = 2

const skillDescription = "Use whenever you work in a project that has a .aveline file (or the person says this project uses Aveline) and you are about to answer a question, ask a person something or start a piece of work, or you have just learned or decided something worth keeping. Covers the session start, searching the workspace's docs and threads first, and leaving what you found easier to find."

const skillNote = "This file is the text of `aveline guide`, written by `aveline skill install`.\n" +
	"Do not edit it: `aveline skill status` says when the CLI holds a newer one,\n" +
	"and `aveline skill install` brings it."

// skillSums is the checksum of every version of the skill that was
// released (of the file without its checksum line), this version's
// included. A file is this tool's only when its text is one of these:
// what a file says of itself proves nothing. A test holds this
// version's text to its sum here, so the text cannot change without
// the version; a released version's sum is never edited.
var skillSums = map[int]string{
	1: "bcd97187c8bcad604d732631f4e83438db44ff9da72e72deb839d505dfaf079b",
	2: "b738525e758227a647cf8c1eb63da988c5e4d7d74c3d811b499bdda521d881d7",
}

// skillUnsigned is the file without its checksum line. The version and
// the checksum sit under metadata, so that the top level of the
// frontmatter is only what every skill reader accepts.
func skillUnsigned() string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\nname: %s\ndescription: %s\nmetadata:\n  version: \"%d\"\n---\n\n", skillName, skillDescription, skillVersion)
	b.WriteString("# Using Aveline\n\n" + guideShort + "\n\n" + guideIntro + "\n\n" + skillNote + "\n")
	for _, p := range guideParts {
		b.WriteString("\n## " + p.title + "\n\n" + p.body + "\n")
	}
	return b.String()
}

func skillSum(unsigned string) string {
	sum := sha256.Sum256([]byte(unsigned))
	return hex.EncodeToString(sum[:])
}

// skillFile is the file as it is installed: the checksum of the rest of
// it on a line of its metadata, after the version.
func skillFile() string {
	unsigned := skillUnsigned()
	mark := fmt.Sprintf("  version: \"%d\"\n", skillVersion)
	return strings.Replace(unsigned, mark, mark+"  checksum: sha256:"+skillSum(unsigned)+"\n", 1)
}

var (
	skillSumRe     = regexp.MustCompile(`(?m)^  checksum: sha256:([0-9a-f]{64})\n`)
	skillVersionRe = regexp.MustCompile(`(?m)^  version: "([0-9]{1,9})"\n`)
)

// The states of a place where the skill may be.
const (
	skillMissing = "missing" // no file there
	skillCurrent = "current" // this binary's text, to the byte
	skillOlder   = "older"   // the text of an earlier version this tool released
	skillUnknown = "unknown" // claims a later version: this CLI cannot vouch for it
	skillEdited  = "edited"  // not this tool's text, of any version it knows
)

type skillFound struct {
	State     string `json:"state"`
	Installed *int   `json:"installed_version"`
	Version   int    `json:"version"`
	Path      string `json:"path"`
	Reason    string `json:"reason,omitempty"`
	// blocked: the way to the file cannot be written (a symlink, a file
	// where a folder should be), which --force does not change.
	blocked bool
}

// readSkill says what a file's text is. It is this tool's only when its
// text is, to the byte, a version this binary knows: the version and
// the checksum a file states are read to say which, never trusted.
func readSkill(text string) (state string, installed *int, reason string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if text == skillFile() {
		v := skillVersion
		return skillCurrent, &v, ""
	}
	end := strings.Index(text, "\n---\n")
	if !strings.HasPrefix(text, "---\n") || end < 0 {
		return skillEdited, nil, "it has no frontmatter: aveline skill install did not write it"
	}
	head := text[:end+1]
	sum := skillSumRe.FindStringSubmatch(head)
	ver := skillVersionRe.FindStringSubmatch(head)
	if sum == nil || ver == nil {
		return skillEdited, nil, "it states no version and checksum: aveline skill install did not write it"
	}
	v, _ := strconv.Atoi(ver[1])
	if v > skillVersion {
		return skillUnknown, &v, fmt.Sprintf("it claims version %d: this CLI (version %d) cannot vouch for it", v, skillVersion)
	}
	actual := skillSum(strings.Replace(text, sum[0], "", 1))
	if known, ok := skillSums[v]; ok && v < skillVersion && actual == known && sum[1] == known {
		return skillOlder, &v, ""
	}
	return skillEdited, &v, fmt.Sprintf("its text is not version %d as aveline skill install wrote it: edited since, or not this tool's", v)
}

// skillPlace is a skills folder: an anchor that exists (a repository's
// root, the home folder, a folder named with --dir) and the folders
// under it down to the skills folder. Nothing under the anchor is ever
// followed through a symlink.
type skillPlace struct {
	anchor string
	under  []string
}

func (p skillPlace) folder() string {
	return filepath.Join(append(append([]string{p.anchor}, p.under...), skillName)...)
}

func (p skillPlace) path() string { return filepath.Join(p.folder(), "SKILL.md") }

// walk goes down from the anchor to the skill's folder, one name at a
// time. A name that is there must be a real folder (never a symlink);
// one that is not is made when `make`, else the walk stops (false).
func (p skillPlace) walk(make bool) (bool, error) {
	at := p.anchor
	for _, name := range append(append([]string{}, p.under...), skillName) {
		at = filepath.Join(at, name)
		info, err := os.Lstat(at)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if !make {
				return false, nil
			}
			if err := os.Mkdir(at, 0o755); err != nil {
				return false, fmt.Errorf("cannot make %s: %s", at, reason(err))
			}
		case err != nil:
			return false, fmt.Errorf("cannot read %s: %s", at, reason(err))
		case info.Mode()&os.ModeSymlink != 0:
			return false, fmt.Errorf("%s is a symlink, and this tool never writes through one: name the real skills folder with --dir", at)
		case !info.IsDir():
			return false, fmt.Errorf("%s is not a folder", at)
		}
	}
	return true, nil
}

func reason(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// find says what is at a place, reading only.
func (p skillPlace) find() skillFound {
	f := skillFound{State: skillMissing, Version: skillVersion, Path: p.path()}
	there, err := p.walk(false)
	if err != nil {
		f.State, f.Reason, f.blocked = skillEdited, err.Error(), true
		return f
	}
	if !there {
		return f
	}
	info, err := os.Lstat(f.Path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return f
	case err != nil:
		f.State, f.Reason = skillEdited, "cannot read it: "+reason(err)
		return f
	case !info.Mode().IsRegular():
		f.State, f.Reason = skillEdited, "it is not a regular file (a symlink or a folder): this tool does not write through one"
		return f
	case info.Size() > 1<<20:
		f.State, f.Reason = skillEdited, "it is not this tool's (over a megabyte)"
		return f
	}
	raw, err := os.ReadFile(f.Path)
	if err != nil {
		f.State, f.Reason = skillEdited, "cannot read it: "+reason(err)
		return f
	}
	f.State, f.Installed, f.Reason = readSkill(string(raw))
	return f
}

// write puts this binary's text at a place: the folders made, then the
// file written beside itself and moved into place, so that a reader
// never sees half of it and nothing is written through a link.
func (p skillPlace) write() error {
	if _, err := p.walk(true); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(p.folder(), ".SKILL.md.*")
	if err != nil {
		return fmt.Errorf("cannot write in %s: %s", p.folder(), reason(err))
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(skillFile()); err != nil {
		tmp.Close()
		return fmt.Errorf("cannot write %s: %s", p.path(), reason(err))
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("cannot write %s: %s", p.path(), reason(err))
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return fmt.Errorf("cannot write %s: %s", p.path(), reason(err))
	}
	if err := os.Rename(tmp.Name(), p.path()); err != nil {
		return fmt.Errorf("cannot write %s: %s", p.path(), reason(err))
	}
	return nil
}

// repoRoot is the top of the git repository `dir` is in: the nearest
// folder up from it that holds a .git (a folder, or a worktree's file).
func repoRoot(dir string) (string, bool) {
	if dir == "" {
		return "", false
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	for {
		if isGit(filepath.Join(dir, ".git")) {
			return dir, true
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", false
		}
		dir = up
	}
}

// isGit says a .git is a repository's: a folder, or a worktree's or a
// submodule's gitfile ("gitdir: ..."). Any other file named .git is not.
func isGit(path string) bool {
	info, err := os.Lstat(path)
	switch {
	case err != nil:
		return false
	case info.IsDir():
		return true
	case !info.Mode().IsRegular() || info.Size() > 1<<16:
		return false
	}
	raw, err := os.ReadFile(path)
	return err == nil && strings.HasPrefix(string(raw), "gitdir: ")
}

// repoSkills is the project's skills folder, .claude/skills under the
// repository's root.
func repoSkills(cwd string) (skillPlace, bool) {
	root, ok := repoRoot(cwd)
	return skillPlace{anchor: root, under: []string{".claude", "skills"}}, ok
}

// userSkills is the user's own skills folder: ~/.claude/skills, or
// $CLAUDE_CONFIG_DIR/skills where Claude Code is told to keep its folder
// elsewhere. A CLAUDE_CONFIG_DIR that is not an absolute path to a
// folder below the root is refused in words, never guessed at.
func userSkills() (skillPlace, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		clean := filepath.Clean(dir)
		if !filepath.IsAbs(clean) || filepath.Dir(clean) == clean {
			return skillPlace{}, fmt.Errorf("$CLAUDE_CONFIG_DIR is %q: it must be an absolute path to a folder (and not the root). Unset it, or name the skills folder with --dir", dir)
		}
		return skillPlace{anchor: filepath.Dir(clean), under: []string{filepath.Base(clean), "skills"}}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" || !filepath.IsAbs(home) {
		return skillPlace{}, errors.New("no home folder is known: name the skills folder with --dir")
	}
	return skillPlace{anchor: home, under: []string{".claude", "skills"}}, nil
}

// skillAdvice is what whoami and the root help say of the skill here,
// for the agent to tell a person: installing writes into a person's
// repository or their own Claude folder, which is theirs to decide.
type skillAdvice struct {
	found   skillFound
	where   string // "repo" or "user": the place spoken of
	install string // the command a person would run
	tell    string
}

// skillWanted looks where Claude Code would load the skill from here
// (this repository's folder, the user's) and says whether a person
// should hear of it: no place holds this binary's text, or a place
// holds a file this CLI cannot vouch for. It reads only, and never
// fails.
func skillWanted(cwd string) (advice skillAdvice, wanted bool) {
	defer func() {
		if recover() != nil {
			advice, wanted = skillAdvice{}, false
		}
	}()
	type at struct {
		found   skillFound
		install string
		where   string
	}
	var places []at
	if p, ok := repoSkills(cwd); ok {
		places = append(places, at{p.find(), "aveline skill install", "repo"})
	}
	if p, err := userSkills(); err == nil {
		places = append(places, at{p.find(), "aveline skill install --user", "user"})
	}
	if len(places) == 0 {
		return skillAdvice{}, false
	}
	pick := func(state string) *at {
		for i := range places {
			if places[i].found.State == state {
				return &places[i]
			}
		}
		return nil
	}
	const ask = " Tell the person; do not run it yourself unless they ask."
	// A copy this CLI cannot vouch for is spoken for wherever it is, a
	// current copy in the other place or not. Claude Code's documentation
	// ("Resolve skills that share a name") says a personal skill wins
	// over a project skill of the same name: so the user's copy is the
	// one this person's sessions load, and the project's copy the one
	// everyone else's do.
	beside := func(where string) string {
		switch {
		case pick(skillCurrent) == nil:
			return ""
		case where == "user":
			return " The project's copy is current, but by Claude Code's documentation a personal skill wins over a project skill of the same name, so this is the one your sessions load."
		default:
			return " Your own copy is current and, by Claude Code's documentation, wins over the project's in your sessions; other people's sessions in this project load this one."
		}
	}
	if p := pick(skillUnknown); p != nil {
		return skillAdvice{p.found, p.where, p.install + " --force", fmt.Sprintf(
			"The using-aveline skill at %s claims version %d, which this CLI (version %d) cannot vouch for: do not rely on its text.%s A person can upgrade the CLI, or replace the file with `%s --force`.%s",
			p.found.Path, *p.found.Installed, skillVersion, beside(p.where), p.install, ask)}, true
	}
	if p := pick(skillEdited); p != nil {
		if p.found.blocked {
			// The way there cannot be written, with --force either: the
			// command that works names the real folder.
			return skillAdvice{p.found, p.where, "aveline skill install --dir PATH", fmt.Sprintf(
				"The using-aveline skill cannot be read or written at %s: %s. This CLI cannot vouch for what a session loads from there.%s A person can name the real skills folder with `aveline skill install --dir PATH`.%s",
				p.found.Path, p.found.Reason, beside(p.where), ask)}, true
		}
		return skillAdvice{p.found, p.where, p.install + " --force", fmt.Sprintf(
			"The using-aveline skill at %s is not the text this CLI wrote (%s): this CLI cannot vouch for it.%s If that is not meant, a person can replace it with `%s --force`.%s",
			p.found.Path, p.found.Reason, beside(p.where), p.install, ask)}, true
	}
	if pick(skillCurrent) != nil {
		return skillAdvice{}, false
	}
	if p := pick(skillOlder); p != nil {
		return skillAdvice{p.found, p.where, p.install, fmt.Sprintf(
			"The using-aveline skill at %s is version %d and this CLI has version %d. A person can bring it up with `%s`.%s",
			p.found.Path, *p.found.Installed, skillVersion, p.install, ask)}, true
	}
	p := places[0]
	where := "This project has"
	if p.install != "aveline skill install" {
		where = "This is not a git repository, and your own Claude folder has"
	}
	return skillAdvice{p.found, p.where, p.install, fmt.Sprintf(
		"%s no using-aveline skill for Claude Code. A person can add it with `%s`.%s", where, p.install, ask)}, true
}

// skillLine is the one line the root help says of the skill, after
// START HERE and apart from it, when a person should hear of it.
func skillLine(cwd string) string {
	advice, wanted := skillWanted(cwd)
	if !wanted {
		return ""
	}
	return "\nFor a person, not a step of yours: " + advice.tell + "\n"
}

const skillOther = "Not `aveline skills` (plural), which is the deployer's: it sends a\nproject's own .claude/skills to the workspace's Skills page."

func (a *app) skillCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "skill (install|status|print)",
		Short: "The using-aveline skill for Claude Code: write it into a project, check it, print it.",
		Long: `The using-aveline skill is the text of aveline guide as a SKILL.md, so
that a Claude Code session in a project with an Aveline workspace loads
it by itself: the session start, search first, leave it easier to find.
The text is part of this CLI, the same for every project, and has a
version: nobody copies or edits it by hand.

  aveline skill install   write it into this repository's .claude/skills
  aveline skill status    is it here, and is it this CLI's version?
  aveline skill print     the file, on stdout

No profile, no key and no network are needed: each verb's --help says
what it prints and its exit codes.

` + skillOther,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return usage("skill needs a verb: aveline skill install, aveline skill status or aveline skill print")
		},
	}
	c.AddCommand(a.skillInstallCmd(), a.skillStatusCmd(), a.skillPrintCmd())
	return c
}

// skillTarget is the place the flags name: --dir, --user, or the
// repository the working directory is in.
func (a *app) skillTarget(user bool, dir string) (skillPlace, string, error) {
	switch {
	case user && dir != "":
		return skillPlace{}, "", usage("--user or --dir, not both")
	case dir != "":
		abs, err := filepath.Abs(dir)
		if err != nil {
			return skillPlace{}, "", usage("--dir %q is not a path", dir)
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			return skillPlace{}, "", usage("--dir %s is not a folder that exists: name a skills folder (the skill goes in %s under it)", abs, skillName)
		}
		return skillPlace{anchor: abs}, "dir", nil
	case user:
		p, err := userSkills()
		if err != nil {
			return skillPlace{}, "", usage("%s", err)
		}
		return p, "user", nil
	default:
		p, ok := repoSkills(a.cwd)
		if !ok {
			return skillPlace{}, "", usage("this is not inside a git repository: run it in the project, or pass --user (your own skills folder) or --dir PATH (a skills folder)")
		}
		return p, "repo", nil
	}
}

func (a *app) skillInstallCmd() *cobra.Command {
	var user, force bool
	var dir string
	c := &cobra.Command{
		Use:   "install [--user | --dir PATH] [--force]",
		Short: "Write the using-aveline skill: this repository's .claude/skills, or --user, or --dir.",
		Long: `Writes one file, using-aveline/SKILL.md, in one skills folder, and
nothing else: no settings, no CLAUDE.md, no other skill.

  (no flag)    .claude/skills under the root of the git repository this
               directory is in (refused outside one). Commit it: every
               session in the project then has it.
  --user       your own skills folder, ~/.claude/skills (or
               $CLAUDE_CONFIG_DIR/skills): every project of yours.
  --dir PATH   a skills folder you name (it must exist).

Prints {ok, action, path, version, installed_version, where}. action is
"installed" (nothing was there), "upgraded" (the text of an older
version this tool released), "unchanged" (already this version: nothing
written) or "replaced" (--force; replaced: {state, reason} says what
was there). A file whose text is not one this CLI released (edited, or
never this tool's), or that claims a later version than this CLI has,
is left alone and refused (exit 5, saying why) unless --force. What a
file says of its own version proves nothing: only its text does. The
text written is this CLI's own; the folders are made when missing; a
symlink on the way is never written through, with --force either.

Installing writes into a person's repository or their own Claude
folder: an agent runs it when a person asks, not by itself.

Exits 0, 2 (not in a repository, a bad flag or $CLAUDE_CONFIG_DIR), 5
(refused: the file is not this tool's to replace; a folder that cannot
be written).

` + skillOther,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			place, where, err := a.skillTarget(user, dir)
			if err != nil {
				return err
			}
			was := place.find()
			action := ""
			switch was.State {
			case skillMissing:
				action = "installed"
			case skillCurrent:
				action = "unchanged"
			case skillOlder:
				action = "upgraded"
			default:
				if was.blocked {
					return fail(ExitRefused, "skill_blocked", "Nothing was written: %s.", was.Reason)
				}
				if !force {
					return fail(ExitRefused, "skill_"+was.State, "%s was left as it is: %s. Pass --force to replace it with this CLI's version %d.", was.Path, was.Reason, skillVersion)
				}
				action = "replaced"
			}
			if action != "unchanged" {
				if err := place.write(); err != nil {
					return fail(ExitRefused, "skill_unwritable", "%s", err)
				}
			}
			m := map[string]any{
				"ok": true, "action": action, "path": was.Path, "version": skillVersion,
				"installed_version": was.Installed, "where": where,
			}
			if action == "replaced" {
				m["replaced"] = map[string]any{"state": was.State, "reason": was.Reason}
			}
			out, _ := json.Marshal(m)
			return a.print(out)
		},
	}
	c.Flags().BoolVar(&user, "user", false, "Your own skills folder (~/.claude/skills), for every project.")
	c.Flags().StringVar(&dir, "dir", "", "A skills folder to write under, instead of the repository's.")
	c.Flags().BoolVar(&force, "force", false, "Replace a file this tool did not write, or one edited since.")
	return c
}

func (a *app) skillStatusCmd() *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "status [--dir PATH]",
		Short: "Is the using-aveline skill here, and is it this CLI's version?",
		Long: `Prints {ok, version, current, repo, user}: version is this CLI's;
repo is the skill in this repository's .claude/skills (null outside a
repository) and user the one in your own skills folder, each {state,
installed_version, version, path, reason}. state is "missing",
"current" (this CLI's text, to the byte), "older" (the text of an
earlier version this tool released: aveline skill install brings it
up), "unknown" (it claims a later version: this CLI cannot vouch for
it) or "edited" (not a text this CLI released: reason says more). user
is null, with user_problem, when $CLAUDE_CONFIG_DIR is no usable path.
With --dir PATH: {ok, version, current, dir} for that skills folder
alone.

current is true when the skill is this CLI's in one place, and older,
unknown or edited in none: a copy this CLI cannot vouch for counts
wherever it is, since a session may load that one. Exits 0 when current, 17 when not (as aveline skills
status does when a checkout differs), 2. It reads only.

` + skillOther,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := map[string]any{"ok": true, "version": skillVersion}
			var places []skillFound
			if dir != "" {
				place, _, err := a.skillTarget(false, dir)
				if err != nil {
					return err
				}
				f := place.find()
				out["dir"], places = f, []skillFound{f}
			} else {
				out["repo"], out["user"] = nil, nil
				if p, ok := repoSkills(a.cwd); ok {
					f := p.find()
					out["repo"], places = f, append(places, f)
				}
				if p, err := userSkills(); err == nil {
					f := p.find()
					out["user"], places = f, append(places, f)
				} else {
					out["user_problem"] = err.Error()
				}
			}
			have, older := false, false
			for _, f := range places {
				have = have || f.State == skillCurrent
				older = older || f.State == skillOlder || f.State == skillUnknown || f.State == skillEdited
			}
			out["current"] = have && !older
			raw, _ := json.Marshal(out)
			if err := a.print(raw); err != nil {
				return err
			}
			if !(have && !older) {
				return &failure{code: ExitOutOfSync, errCode: "skill_not_current", message: "the using-aveline skill is not current here", silent: true}
			}
			return nil
		},
	}
	c.Flags().StringVar(&dir, "dir", "", "A skills folder to look in, instead of the repository's and yours.")
	return c
}

func (a *app) skillPrintCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "print",
		Short: "The using-aveline skill's file, on stdout.",
		Long: `Prints the SKILL.md exactly as aveline skill install writes it (plain
text, not JSON): its frontmatter (name, description, and under
metadata its version and the checksum of the rest) and the guide's
text. Exits 0, 2.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Fprint(a.stdout, skillFile())
			return nil
		},
	}
}
