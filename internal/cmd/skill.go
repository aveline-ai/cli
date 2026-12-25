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

	"github.com/aveline-ai/cli/internal/config"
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
//
// The text names the command it tells its reader to run. That is
// `aveline`, and a file for it is the text as it stands, with nothing
// more in its frontmatter. Where the CLI is run by another name
// (command.go), the file is the same text rendered for that name, and
// says so in one line of its metadata, `command: NAME`. The tool
// vouches for such a file the same way: its text must be, to the byte,
// this binary's text rendered for the name it declares.

const skillName = "using-aveline"

const skillVersion = 3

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
	2: "bd96ed6e711e7204da008856c226583b237982019867f914423082a486d171bb",
	3: "d4a7008a38ad6f2e05926098ced92127cd8078d5431555cc8eb3b62ac01c6b0f",
}

// skillBody is everything after the frontmatter, as the source has it
// (the command called aveline).
func skillBody() string {
	var b strings.Builder
	b.WriteString("# Using Aveline\n\n" + guideShort + "\n\n" + guideIntro + "\n\n" + skillNote + "\n")
	for _, p := range guideParts {
		b.WriteString("\n## " + p.title + "\n\n" + p.body + "\n")
	}
	return b.String()
}

// skillHead is the frontmatter without its checksum line. The version,
// the command's name (only when it is not aveline) and the checksum sit
// under metadata, so that the top level of the frontmatter is only
// what every skill reader accepts. The name and the description are
// the same for every command's name.
func skillHead(version int, command string) string {
	line := ""
	if command != defaultCommand {
		line = "  command: " + command + "\n"
	}
	return fmt.Sprintf("---\nname: %s\ndescription: %s\nmetadata:\n  version: \"%d\"\n%s---\n\n", skillName, skillDescription, version, line)
}

// skillUnsignedFor is the file without its checksum line, for a
// command's name: the body rendered for it. For aveline it is the
// source as it stands.
func skillUnsignedFor(command string) string {
	return skillHead(skillVersion, command) + named(skillBody(), command)
}

func skillUnsigned() string { return skillUnsignedFor(defaultCommand) }

func skillSum(unsigned string) string {
	sum := sha256.Sum256([]byte(unsigned))
	return hex.EncodeToString(sum[:])
}

// skillFileFor is the file as it is installed for a command's name:
// the checksum of the rest of it on the last line of its metadata.
func skillFileFor(command string) string {
	unsigned := skillUnsignedFor(command)
	return strings.Replace(unsigned, "---\n\n", "  checksum: sha256:"+skillSum(unsigned)+"\n---\n\n", 1)
}

func skillFile() string { return skillFileFor(defaultCommand) }

var (
	skillSumRe     = regexp.MustCompile(`(?m)^  checksum: sha256:([0-9a-f]{64})\n`)
	skillVersionRe = regexp.MustCompile(`(?m)^  version: "([0-9]{1,9})"\n`)
	// Any line that starts "  command:" is read: one whose value is
	// not a name makes the file not this tool's.
	skillCommandRe = regexp.MustCompile(`(?m)^  command:(.*)\n`)
)

// skillNamedSince is the first version that was written for a
// command's name other than aveline: no earlier version's file states
// one. (A variable only so that a test can stand in an older version.)
var skillNamedSince = 2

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
	// Command is the name this copy calls the command by, when the
	// copy is this tool's (current or older).
	Command string `json:"command,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// blocked: the way to the file cannot be written (a symlink, a file
	// where a folder should be), which --force does not change.
	blocked bool
}

// readSkill says what a file's text is. It is this tool's only when its
// text is, to the byte, a version this binary knows, rendered for the
// command's name the file declares: the version, the name and the
// checksum a file states are read to say which, never trusted. command
// is that name, for a file that is this tool's.
func readSkill(text string) (state string, installed *int, command string, reason string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	end := strings.Index(text, "\n---\n")
	if !strings.HasPrefix(text, "---\n") || end < 0 {
		return skillEdited, nil, "", "it has no frontmatter: aveline skill install did not write it"
	}
	head := text[:end+1]
	sum := skillSumRe.FindStringSubmatch(head)
	ver := skillVersionRe.FindStringSubmatch(head)
	if sum == nil || ver == nil {
		return skillEdited, nil, "", "it states no version and checksum: aveline skill install did not write it"
	}
	v, _ := strconv.Atoi(ver[1])
	name := defaultCommand
	stated := skillCommandRe.FindAllStringSubmatch(head, -1)
	switch {
	case len(stated) > 1:
		return skillEdited, &v, "", "it states a command twice: aveline skill install did not write it"
	case len(stated) == 1:
		name = strings.TrimPrefix(stated[0][1], " ")
		// The tool writes no command line for aveline, so a file that
		// states it is not the tool's either.
		if unusable(name) != "" || name == defaultCommand || " "+name != stated[0][1] {
			return skillEdited, &v, "", "the command it states is not a name this tool writes: aveline skill install did not write it"
		}
	}
	if text == skillFileFor(name) {
		v := skillVersion
		return skillCurrent, &v, name, ""
	}
	if v > skillVersion {
		return skillUnknown, &v, "", fmt.Sprintf("it claims version %d: this CLI (version %d) cannot vouch for it", v, skillVersion)
	}
	edited := fmt.Sprintf("its text is not version %d as aveline skill install wrote it: edited since, or not this tool's", v)
	known, ok := skillSums[v]
	if !ok || v >= skillVersion {
		return skillEdited, &v, "", edited
	}
	// An older version: this binary holds its checksum, not its text.
	// The file without its checksum line must be what it says it is.
	unsigned := strings.Replace(text, sum[0], "", 1)
	if sum[1] != skillSum(unsigned) {
		return skillEdited, &v, "", edited
	}
	if name == defaultCommand {
		if sum[1] == known {
			return skillOlder, &v, name, ""
		}
		return skillEdited, &v, "", edited
	}
	// Written for another name: called aveline again it must be the
	// released text, and that text rendered for the name must be this
	// file. Both, so that nothing but the name's places can differ.
	if v < skillNamedSince {
		return skillEdited, &v, "", edited
	}
	body := strings.TrimPrefix(unsigned, skillHead(v, name))
	if body == unsigned {
		return skillEdited, &v, "", edited
	}
	plain := unnamed(body, name)
	if skillSum(skillHead(v, defaultCommand)+plain) == known && named(plain, name) == body {
		return skillOlder, &v, name, ""
	}
	return skillEdited, &v, "", edited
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
func (p skillPlace) find(name string) (f skillFound) {
	// What it says of a file names the command as it is run here.
	defer func() { f.Reason = spoken(f.Reason, name) }()
	f = skillFound{State: skillMissing, Version: skillVersion, Path: p.path()}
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
	f.State, f.Installed, f.Command, f.Reason = readSkill(string(raw))
	return f
}

// write puts this binary's text, rendered for a command's name, at a
// place: the folders made, then the
// file written beside itself and moved into place, so that a reader
// never sees half of it and nothing is written through a link.
func (p skillPlace) write(command string) error {
	if _, err := p.walk(true); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(p.folder(), ".SKILL.md.*")
	if err != nil {
		return fmt.Errorf("cannot write in %s: %s", p.folder(), reason(err))
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(skillFileFor(command)); err != nil {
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
//
// name is the command's name in use: the commands it suggests are
// spelled with it, and a current copy that calls the command by another
// name is spoken for too, when it is the copy this person's sessions
// load (their own; else the project's).
func skillWanted(cwd, name string) (advice skillAdvice, wanted bool) {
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
		places = append(places, at{p.find(name), name + " skill install", "repo"})
	}
	if p, err := userSkills(); err == nil {
		places = append(places, at{p.find(name), name + " skill install --user", "user"})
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
			return skillAdvice{p.found, p.where, name + " skill install --dir PATH", fmt.Sprintf(
				"The using-aveline skill cannot be read or written at %s: %s. This CLI cannot vouch for what a session loads from there.%s A person can name the real skills folder with `%s skill install --dir PATH`.%s",
				p.found.Path, p.found.Reason, beside(p.where), name, ask)}, true
		}
		return skillAdvice{p.found, p.where, p.install + " --force", fmt.Sprintf(
			"The using-aveline skill at %s is not the text this CLI wrote (%s): this CLI cannot vouch for it.%s If that is not meant, a person can replace it with `%s --force`.%s",
			p.found.Path, p.found.Reason, beside(p.where), p.install, ask)}, true
	}
	if pick(skillCurrent) != nil {
		// The copy this person's sessions load: their own when it is
		// current, else the project's. If it calls the command by
		// another name than the one in use, a session following it
		// would run another program.
		var loaded *at
		for i := range places {
			if places[i].found.State == skillCurrent && (loaded == nil || places[i].where == "user") {
				loaded = &places[i]
			}
		}
		if loaded.found.Command == name {
			return skillAdvice{}, false
		}
		says := fmt.Sprintf("The using-aveline skill at %s calls the command `%s`, and here this CLI is run as `%s`: a session that follows it would run another program.", loaded.found.Path, loaded.found.Command, name)
		own := name + " skill install --user"
		if loaded.where == "user" {
			return skillAdvice{loaded.found, loaded.where, own, says + fmt.Sprintf(" A person can have it rewritten for `%s` with `%s`.%s", name, own, ask)}, true
		}
		return skillAdvice{loaded.found, loaded.where, own, says + fmt.Sprintf(
			" A person can add their own copy for `%s` with `%s` (by Claude Code's documentation it wins over the project's in their sessions, and the project's stays as it is for everyone else), or rewrite the project's with `%s skill install`.%s",
			name, own, name, ask)}, true
	}
	if p := pick(skillOlder); p != nil {
		return skillAdvice{p.found, p.where, p.install, fmt.Sprintf(
			"The using-aveline skill at %s is version %d and this CLI has version %d. A person can bring it up with `%s`.%s",
			p.found.Path, *p.found.Installed, skillVersion, p.install, ask)}, true
	}
	p := places[0]
	where := "This project has"
	if p.where != "repo" {
		where = "This is not a git repository, and your own Claude folder has"
	}
	return skillAdvice{p.found, p.where, p.install, fmt.Sprintf(
		"%s no using-aveline skill for Claude Code. A person can add it with `%s`.%s", where, p.install, ask)}, true
}

// skillLine is the one line the root help says of the skill, after
// START HERE and apart from it, when a person should hear of it.
func skillLine(cwd, name string) string {
	advice, wanted := skillWanted(cwd, name)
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

// pointerSeen is a project's .aveline file as status and install report
// it: where it is and what it names. Never a key (a .aveline that holds
// one is refused by the reader, and reported as a problem).
type pointerSeen struct {
	Path      string `json:"path"`
	Profile   string `json:"profile,omitempty"`
	APIURL    string `json:"api_url,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

func (p pointerSeen) names() string {
	switch {
	case p.Profile != "":
		return fmt.Sprintf("the profile %q", p.Profile)
	case p.APIURL != "" || p.Workspace != "":
		return fmt.Sprintf("%s workspace %s", p.APIURL, p.Workspace)
	}
	return "nothing"
}

// pointerHere is the .aveline a run in cwd would use: the nearest one
// up from it. nil when there is none; a problem in words when the
// nearest one cannot be read or holds a key.
func pointerHere(cwd string) (*pointerSeen, string) {
	ptr, err := config.FindPointer(cwd)
	switch {
	case err != nil:
		return nil, err.Error()
	case ptr == nil:
		return nil, ""
	}
	return &pointerSeen{Path: ptr.Path, Profile: ptr.Profile, APIURL: ptr.APIURL, Workspace: ptr.Workspace}, ""
}

// pointerAnswer is what install says of the project's .aveline.
type pointerAnswer struct {
	state   string // written, kept, none
	seen    *pointerSeen
	problem string
	tell    string
}

func (p pointerAnswer) into(m map[string]any) {
	m["pointer"] = p.state
	if p.seen != nil {
		m["pointer_path"], m["pointer_names"] = p.seen.Path, p.seen
	}
	if p.problem != "" {
		m["pointer_problem"] = p.problem
	}
}

// writePointer makes <root>/.aveline naming a profile, only when
// nothing of that name is there: the file is created, never opened
// over one (or through a link). Its whole text is one line.
func writePointer(root, profile string) error {
	f, err := os.OpenFile(filepath.Join(root, config.PointerFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(f, "profile = %q\n", profile); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// pointerFor settles the project's .aveline for an install. With a
// profile named on the command line it is written at the repository's
// root when no .aveline is there, and one that is there is kept
// whatever it names. With none named, nothing is written: the answer
// says what a run here would use, or that there is none and how to add
// one.
func pointerFor(cwd, profile, name string) pointerAnswer {
	root, inRepo := repoRoot(cwd)
	add := fmt.Sprintf("To add one, a person can run `%s skill install --profile PROFILE` in the project (a saved profile's name: `%s profiles` lists them), or write a file named .aveline at the repository's root with one line: profile = \"PROFILE\".", name, name)
	if profile == "" {
		seen, problem := pointerHere(cwd)
		switch {
		case problem != "":
			return pointerAnswer{state: "kept", problem: problem, tell: "The .aveline here cannot be used: " + problem + "."}
		case seen != nil:
			return pointerAnswer{state: "kept", seen: seen}
		case !inRepo:
			return pointerAnswer{state: "none", tell: "This is not inside a project. The skill loads by itself only in a project that has a .aveline file; elsewhere it loads only when the person says the project uses Aveline. " + add}
		}
		return pointerAnswer{state: "none", tell: "This project has no .aveline file, so the skill will load only when the person says the project uses Aveline. " + add}
	}
	if !inRepo {
		return pointerAnswer{state: "none", problem: "this is not inside a git repository: a .aveline goes at a repository's root", tell: "No .aveline was written: this is not inside a git repository. " + add}
	}
	path := filepath.Join(root, config.PointerFile)
	if _, err := os.Lstat(path); err == nil {
		// Something is there: it is kept, whatever it is.
		seen, problem := pointerHere(root)
		switch {
		case problem != "":
			return pointerAnswer{state: "kept", problem: problem, tell: fmt.Sprintf("%s was left as it is, and cannot be used: %s.", path, problem)}
		case seen == nil || seen.Path != path:
			return pointerAnswer{state: "kept", problem: path + " is not a file", tell: path + " is not a file, and was left as it is."}
		case seen.Profile == profile:
			return pointerAnswer{state: "kept", seen: seen}
		}
		return pointerAnswer{state: "kept", seen: seen, tell: fmt.Sprintf("%s was left as it is: it names %s, not the profile %q. Change it by hand if that is not meant.", path, seen.names(), profile)}
	} else if !errors.Is(err, os.ErrNotExist) {
		return pointerAnswer{state: "none", problem: "cannot read " + path + ": " + reason(err), tell: "No .aveline was written: " + path + " cannot be read."}
	}
	// One in a folder above, which this one will stand in place of
	// for the project: looked for before writing, and said.
	shadows := ""
	if above := filepath.Dir(root); above != root {
		switch up, problem := pointerHere(above); {
		case problem != "":
			shadows = " It stands in place of a .aveline in a folder above, which cannot be used: " + problem + "."
		case up != nil:
			shadows = fmt.Sprintf(" It stands in place of %s (which names %s) for everything in this project.", up.Path, up.names())
		}
	}
	seen := &pointerSeen{Path: path, Profile: profile}
	if err := writePointer(root, profile); err != nil {
		return pointerAnswer{state: "none", problem: "cannot write " + path + ": " + reason(err), tell: "No .aveline was written: " + path + " cannot be written."}
	}
	return pointerAnswer{state: "written", seen: seen, tell: fmt.Sprintf(
		"Wrote %s, which names the profile %q: every later `%s` command run in this project's folders now uses that profile's workspace.%s %q is a profile saved on this computer: if the file is committed, each other computer needs a profile of that name (`%s login --profile %s ...`). The file holds no key and no address.",
		path, profile, name, shadows, profile, name, profile)}
}

const skillNaming = `The text names the command it tells its reader to run. That is the
name this CLI is run by: --as NAME, else $AVELINE_COMMAND (a wrapper
script exports it), else the program's own name when that is a name
(without a folder, a .exe or a trailing -bin), else aveline. A name is
lower-case letters, digits and hyphens, 31 at most; it is not another
program's (sh, sudo, git, curl and the like) and not a word the text
itself uses (run, doc): anything else is refused. When the program's
own name cannot be used and none is given, install and print refuse
and status says so, since the text would name a command that may be
another program here. A file for another name than aveline says so in
its metadata (command: NAME), and is this CLI's text rendered for that
name, to the byte.`

func (a *app) skillInstallCmd() *cobra.Command {
	var user, force bool
	var dir, as string
	c := &cobra.Command{
		Use:   "install [--user | --dir PATH] [--as NAME] [--profile NAME] [--force]",
		Short: "Write the using-aveline skill: this repository's .claude/skills, or --user, or --dir.",
		Long: `Writes one file, using-aveline/SKILL.md, in one skills folder, and
nothing else under .claude: no settings, no CLAUDE.md, no other skill.

  (no flag)    .claude/skills under the root of the git repository this
               directory is in (refused outside one). Commit it: every
               session in the project then has it.
  --user       your own skills folder, ~/.claude/skills (or
               $CLAUDE_CONFIG_DIR/skills): every project of yours.
  --dir PATH   a skills folder you name (it must exist).

` + skillNaming + `

The skill loads by itself in a project that has a .aveline file. With
--profile NAME (a saved profile; given on the command line, never taken
from the environment) and no .aveline at the repository's root, install
also writes one there, holding only: profile = "NAME", and tell says
what that changes (every later command in the project uses that
profile's workspace; other computers need a profile of that name; a
.aveline in a folder above that it now stands in place of). A .aveline
that is there is never changed, whatever it names. No key and no
address is ever written. --profile goes with a project's install only:
with --user or --dir it is refused.

Prints {ok, action, path, version, installed_version, where, command,
command_source, pointer}. action is "installed" (nothing was there),
"upgraded" (the text of an older version this tool released, or this
version written for another command's name: command_was says which),
"unchanged" (already this version, for this name: nothing written) or
"replaced" (--force; replaced: {state, reason} says what was there).
pointer is "written", "kept" (one is there: pointer_path and
pointer_names say where and what it names) or "none"; tell, when
present, is for the person (what a written .aveline changes; no
.aveline and how to add one; one that names something else). A file whose text is not one this CLI
released (edited, or never this tool's), or that claims a later version
than this CLI has, is left alone and refused (exit 5, saying why)
unless --force. What a file says of its own version proves nothing:
only its text does. The text written is this CLI's own; the folders
are made when missing; a symlink on the way is never written through,
with --force either.

Installing writes into a person's repository or their own Claude
folder: an agent runs it when a person asks, not by itself.

Exits 0, 2 (not in a repository, a bad flag, name or $CLAUDE_CONFIG_DIR,
a profile that is not saved), 5 (refused: the file is not this tool's
to replace; a folder that cannot be written).

` + skillOther,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			place, where, err := a.skillTarget(user, dir)
			if err != nil {
				return err
			}
			name, source, problem, err := a.command(as, true)
			if err != nil {
				return usage("%s", err)
			}
			if problem != "" {
				return usage("%s Nothing was written.", problem)
			}
			if a.profile != "" && where != "repo" {
				return usage("--profile writes the project's .aveline, which belongs to a project's install: leave out --user and --dir (or leave out --profile, and add the .aveline to the project separately)")
			}
			// Only a profile named on this command line: never the
			// environment's, never a default.
			profile := a.profile
			if profile != "" {
				if !config.ValidProfileName(profile) {
					return usage("--profile %q is not a profile's name", profile)
				}
				cfg, err := config.Load()
				if err != nil {
					return fail(ExitUsage, "config", "%s", err)
				}
				if _, ok := cfg.Profiles[profile]; !ok {
					return usage("no saved profile %q, so no .aveline naming it is written: run %s login --profile %s --api-url https://<instance> --workspace <slug> first, or leave --profile out", profile, name, profile)
				}
			}
			was := place.find(name)
			action := ""
			switch {
			case was.State == skillMissing:
				action = "installed"
			case was.State == skillCurrent && was.Command == name:
				action = "unchanged"
			case was.State == skillCurrent, was.State == skillOlder:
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
				if err := place.write(name); err != nil {
					return fail(ExitRefused, "skill_unwritable", "%s", err)
				}
			}
			m := map[string]any{
				"ok": true, "action": action, "path": was.Path, "version": skillVersion,
				"installed_version": was.Installed, "where": where,
				"command": name, "command_source": source,
			}
			if was.Command != "" && was.Command != name {
				m["command_was"] = was.Command
			}
			if action == "replaced" {
				m["replaced"] = map[string]any{"state": was.State, "reason": was.Reason}
			}
			pointer := pointerFor(a.cwd, profile, name)
			pointer.into(m)
			if pointer.tell != "" {
				m["tell"] = pointer.tell
			}
			out, _ := json.Marshal(m)
			return a.print(out)
		},
	}
	c.Flags().BoolVar(&user, "user", false, "Your own skills folder (~/.claude/skills), for every project.")
	c.Flags().StringVar(&dir, "dir", "", "A skills folder to write under, instead of the repository's.")
	c.Flags().StringVar(&as, "as", "", "The name this CLI is run by, for the text to use (else $AVELINE_COMMAND, the program's name, aveline).")
	c.Flags().BoolVar(&force, "force", false, "Replace a file this tool did not write, or one edited since.")
	return c
}

func (a *app) skillStatusCmd() *cobra.Command {
	var dir, as string
	c := &cobra.Command{
		Use:   "status [--dir PATH] [--as NAME]",
		Short: "Is the using-aveline skill here, and is it this CLI's version?",
		Long: `Prints {ok, version, current, command_in_use, command_source, repo,
user, pointer}: version is this CLI's; repo is the skill in this
repository's .claude/skills (null outside a repository) and user the
one in your own skills folder, each {state, installed_version, version,
path, command, reason}. state is "missing", "current" (this CLI's
text, to the byte, for the command's name the file declares), "older"
(the text of an earlier version this tool released: aveline skill
install brings it up), "unknown" (it claims a later version: this CLI
cannot vouch for it) or "edited" (not a text this CLI released: reason
says more). user is null, with user_problem, when $CLAUDE_CONFIG_DIR is
no usable path. With --dir PATH: {..., dir} for that skills folder
alone.

command is the name a copy calls this CLI by, and command_in_use the
one it is run by here (command_source says how that is known;
command_problem and tell say when the program's own name could not be
used, so that aveline is only a fallback). A copy
is current for any name. When the copy your sessions load (your own,
else the project's) uses another name than the one in use,
command_differs is true and tell says so in a sentence for the person:
aveline skill install rewrites it, as an upgrade.

` + skillNaming + `

pointer is the .aveline file a run here would use ({path, profile} or
{path, api_url, workspace}), or null: the skill loads by itself only in
a project that has one (aveline skill install --profile NAME writes
it). pointer_problem says when the nearest one cannot be used.

current is true when the skill is this CLI's in one place, and older,
unknown or edited in none: a copy this CLI cannot vouch for counts
wherever it is, since a session may load that one. Exits 0 when current, 17 when not (as aveline skills
status does when a checkout differs), 2. It reads only.

` + skillOther,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, source, problem, err := a.command(as, true)
			if err != nil {
				return usage("%s", err)
			}
			out := map[string]any{"ok": true, "version": skillVersion, "command_in_use": name, "command_source": source}
			if problem != "" {
				out["command_problem"], out["tell"] = problem, problem
			}
			var places []skillFound
			var loaded *skillFound
			if dir != "" {
				place, _, err := a.skillTarget(false, dir)
				if err != nil {
					return err
				}
				f := place.find(name)
				out["dir"], places = f, []skillFound{f}
				if f.State == skillCurrent {
					loaded = &f
				}
			} else {
				out["repo"], out["user"] = nil, nil
				if p, ok := repoSkills(a.cwd); ok {
					f := p.find(name)
					out["repo"], places = f, append(places, f)
					if f.State == skillCurrent {
						loaded = &f
					}
				}
				if p, err := userSkills(); err == nil {
					f := p.find(name)
					out["user"], places = f, append(places, f)
					if f.State == skillCurrent {
						loaded = &f
					}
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
			if loaded != nil && loaded.Command != name {
				out["command_differs"] = true
				before, _ := out["tell"].(string)
				out["tell"] = strings.TrimSpace(before + " " + fmt.Sprintf("The using-aveline skill at %s calls the command `%s`, and here this CLI is run as `%s`: a session that follows it would run another program. `%s skill install` (with --user for your own copy) rewrites it for `%s`.", loaded.Path, loaded.Command, name, name, name))
			}
			seen, problem := pointerHere(a.cwd)
			out["pointer"] = seen
			if problem != "" {
				out["pointer_problem"] = problem
			}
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
	c.Flags().StringVar(&as, "as", "", "The name this CLI is run by (else $AVELINE_COMMAND, the program's name, aveline).")
	return c
}

func (a *app) skillPrintCmd() *cobra.Command {
	var as string
	c := &cobra.Command{
		Use:   "print [--as NAME]",
		Short: "The using-aveline skill's file, on stdout.",
		Long: `Prints the SKILL.md exactly as aveline skill install writes it (plain
text, not JSON): its frontmatter (name, description, and under
metadata its version, the command's name when that is not aveline, and
the checksum of the rest) and the guide's text.

` + skillNaming + `

Exits 0, 2.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, _, problem, err := a.command(as, true)
			if err != nil {
				return usage("%s", err)
			}
			if problem != "" {
				return usage("%s", problem)
			}
			fmt.Fprint(a.stdout, skillFileFor(name))
			return nil
		},
	}
	c.Flags().StringVar(&as, "as", "", "The name this CLI is run by, for the text to use (else $AVELINE_COMMAND, the program's name, aveline).")
	return c
}
