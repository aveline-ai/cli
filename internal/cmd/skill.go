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
// skillVersion is bumped whenever the file's text changes (a test holds
// the text of each version to its checksum), so that an installed copy
// can be told from a newer one.

const skillName = "using-aveline"

const skillVersion = 1

const skillDescription = "Use whenever you work in a project that has an Aveline workspace (a .aveline file in the repository, or an aveline CLI profile) and you are about to answer a question, ask a person something or start a piece of work, or you have just learned or decided something worth keeping. Covers the session start, searching the workspace's docs and threads first, and leaving what you found easier to find."

const skillNote = "This file is the text of `aveline guide`, written by `aveline skill install`.\n" +
	"Do not edit it: `aveline skill status` says when the CLI holds a newer one,\n" +
	"and `aveline skill install` brings it."

// skillUnsigned is the file without its checksum line.
func skillUnsigned() string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\nname: %s\ndescription: %s\nversion: %d\n---\n\n", skillName, skillDescription, skillVersion)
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
// it on a line of its frontmatter, after the version, so that a copy
// edited since is told from one this tool wrote.
func skillFile() string {
	unsigned := skillUnsigned()
	mark := fmt.Sprintf("version: %d\n", skillVersion)
	return strings.Replace(unsigned, mark, mark+"checksum: sha256:"+skillSum(unsigned)+"\n", 1)
}

var (
	skillSumRe     = regexp.MustCompile(`(?m)^checksum: sha256:([0-9a-f]{64})\n`)
	skillVersionRe = regexp.MustCompile(`(?m)^version: ([0-9]{1,9})\n`)
)

// The states of a place where the skill may be.
const (
	skillMissing = "missing" // no file there
	skillCurrent = "current" // this binary's text
	skillOlder   = "older"   // an earlier version this tool wrote, untouched
	skillNewer   = "newer"   // a later version a newer CLI wrote, untouched
	skillEdited  = "edited"  // not this tool's, or changed since it was written
)

type skillFound struct {
	State     string `json:"state"`
	Installed *int   `json:"installed_version"`
	Version   int    `json:"version"`
	Path      string `json:"path"`
	Reason    string `json:"reason,omitempty"`
}

// readSkill says what a file's text is: this tool's (with its version)
// or not, and why not.
func readSkill(text string) (state string, installed *int, reason string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	end := strings.Index(text, "\n---\n")
	if !strings.HasPrefix(text, "---\n") || end < 0 {
		return skillEdited, nil, "it has no frontmatter: aveline skill install did not write it"
	}
	head := text[:end+1]
	sum := skillSumRe.FindStringSubmatch(head)
	ver := skillVersionRe.FindStringSubmatch(head)
	if sum == nil || ver == nil {
		return skillEdited, nil, "it has no version and checksum: aveline skill install did not write it"
	}
	v, _ := strconv.Atoi(ver[1])
	if skillSum(strings.Replace(text, sum[0], "", 1)) != sum[1] {
		return skillEdited, &v, "it was edited since aveline skill install wrote it (its checksum does not match)"
	}
	switch {
	case text == skillFile():
		return skillCurrent, &v, ""
	case v > skillVersion:
		return skillNewer, &v, "a newer aveline wrote it: upgrade this CLI"
	default:
		return skillOlder, &v, ""
	}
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
			return false, fmt.Errorf("%s is a symlink: this tool does not write through one (name the real folder with --dir)", at)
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
		f.State, f.Reason = skillEdited, err.Error()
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
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir, true
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", false
		}
		dir = up
	}
}

// repoSkills is the project's skills folder, .claude/skills under the
// repository's root.
func repoSkills(cwd string) (skillPlace, bool) {
	root, ok := repoRoot(cwd)
	return skillPlace{anchor: root, under: []string{".claude", "skills"}}, ok
}

// userSkills is the user's own skills folder: ~/.claude/skills, or
// $CLAUDE_CONFIG_DIR/skills where Claude Code is told to keep its folder
// elsewhere.
func userSkills() (skillPlace, bool) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" && filepath.IsAbs(dir) {
		return skillPlace{anchor: filepath.Dir(dir), under: []string{filepath.Base(dir), "skills"}}, true
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" || !filepath.IsAbs(home) {
		return skillPlace{}, false
	}
	return skillPlace{anchor: home, under: []string{".claude", "skills"}}, true
}

// skillWanted says whether the skill is missing or older in every place
// Claude Code would load it from here, and where to say so: the
// project's folder when this is a repository, else the user's. A copy
// that is current, newer or edited anywhere is somebody's choice: quiet.
// It reads only, and never fails.
func skillWanted(cwd string) (found skillFound, wanted bool) {
	defer func() {
		if recover() != nil {
			wanted = false
		}
	}()
	var places []skillFound
	if p, ok := repoSkills(cwd); ok {
		places = append(places, p.find())
	}
	if p, ok := userSkills(); ok {
		places = append(places, p.find())
	}
	if len(places) == 0 {
		return skillFound{}, false
	}
	for _, f := range places {
		if f.State != skillMissing && f.State != skillOlder {
			return skillFound{}, false
		}
	}
	for _, f := range places {
		if f.State == skillOlder {
			return f, true
		}
	}
	return places[0], true
}

// skillLine is the line START HERE gains when the skill is wanted.
func skillLine(cwd string) string {
	f, wanted := skillWanted(cwd)
	if !wanted {
		return ""
	}
	if f.State == skillOlder {
		return fmt.Sprintf("  aveline skill install   the using-aveline skill here is version %d and this CLI has %d: bring it up\n", *f.Installed, f.Version)
	}
	return "  aveline skill install   Claude Code has no using-aveline skill here: write it (aveline skill --help)\n"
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
		p, ok := userSkills()
		if !ok {
			return skillPlace{}, "", usage("no home folder is known: name the skills folder with --dir")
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
"installed" (nothing was there), "upgraded" (an older version this tool
wrote), "unchanged" (already this version: nothing written) or
"replaced" (--force). A file there that this tool did not write, or
that was edited since, or that a newer CLI wrote, is left alone and
refused (exit 5, saying why) unless --force. The text is this CLI's
own; the folders are made when missing; a symlink on the way is never
written through.

Exits 0, 2 (not in a repository, a bad flag), 5 (refused: the file is
not this tool's to replace; a folder that cannot be written).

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
			out, _ := json.Marshal(map[string]any{
				"ok": true, "action": action, "path": was.Path, "version": skillVersion,
				"installed_version": was.Installed, "where": where,
			})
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
"current", "older" (an earlier version this tool wrote: aveline skill
install brings it up), "newer" (a newer CLI wrote it: upgrade this one)
or "edited" (not this tool's, or changed since: reason says which).
With --dir PATH: {ok, version, current, dir} for that skills folder
alone.

current is true when the skill is this version (or newer) in one place
and older in none. Exits 0 when current, 17 when not (as aveline skills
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
				if p, ok := userSkills(); ok {
					f := p.find()
					out["user"], places = f, append(places, f)
				}
			}
			have, older := false, false
			for _, f := range places {
				have = have || f.State == skillCurrent || f.State == skillNewer
				older = older || f.State == skillOlder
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
text, not JSON): its frontmatter (name, description, version and the
checksum of the rest) and the guide's text. Exits 0, 2.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Fprint(a.stdout, skillFile())
			return nil
		},
	}
}
