package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/aveline-ai/cli/internal/config"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---- the command's name ----

func TestCommandNameIsAFlagElseTheEnvironmentElseTheProgramsName(t *testing.T) {
	for _, c := range []struct{ flag, env, argv0, name, source string }{
		{"", "", "aveline", "aveline", commandFromArgv},
		{"", "", "/usr/local/bin/aveline", "aveline", commandFromArgv},
		{"", "", "/Users/x/bin/aveline2", "aveline2", commandFromArgv},
		// A wrapper named X that starts X-bin: X is what is typed.
		{"", "", "/Users/x/bin/aveline2-bin", "aveline2", commandFromArgv},
		{"", "", `C:\tools\aveline2.exe`, "aveline2", commandFromArgv},
		{"", "", "", "aveline", commandFromDefault},
		// The environment wins over the program's name, the flag over both.
		{"", "av", "/x/aveline2-bin", "av", commandFromEnv},
		{"aveline2", "av", "/x/aveline", "aveline2", commandFromFlag},
		{"aveline2", "", "/x/Not_A_Name", "aveline2", commandFromFlag},
		{"", "aveline2", "/x/Not_A_Name", "aveline2", commandFromEnv},
		// A given name is never cleaned.
		{"aveline2-bin", "", "", "aveline2-bin", commandFromFlag},
	} {
		name, source, problem, err := commandFrom(c.flag, c.env, c.argv0)
		require.NoError(t, err, "%+v", c)
		assert.Equal(t, c.name, name, "%+v", c)
		assert.Equal(t, c.source, source, "%+v", c)
		assert.Empty(t, problem, "%+v", c)
	}
	// A program's name that cannot be used is never passed over in
	// silence: the name falls back to aveline, and a problem says so.
	for _, argv0 := range []string{"/tmp/go-build1/b001/cmd.test", "/tmp/Aveline", "/x/aveline_2", "/x/" + strings.Repeat("a", 32), "/x/aveline2.exe-bin", "/usr/bin/env", "/x/run", "/x/doc-bin"} {
		name, source, problem, err := commandFrom("", "", argv0)
		require.NoError(t, err, argv0)
		assert.Equal(t, "aveline", name, argv0)
		assert.Equal(t, commandFromDefault, source, argv0)
		assert.Contains(t, problem, "cannot be the command's name", argv0)
		assert.Contains(t, problem, "--as NAME", argv0)
		assert.Contains(t, problem, "$AVELINE_COMMAND", argv0)
	}
	// A name is only a name: anything that could carry text is refused,
	// never trimmed into one.
	for _, bad := range []string{"Aveline", "aveline 2", "a b", "-x", "a_b", "a.b", "a/b", "a`b", "a\nb", "run this", "$(x)", strings.Repeat("a", 32), "é"} {
		_, _, _, err := commandFrom(bad, "", "aveline")
		assert.Error(t, err, bad)
		_, _, _, err = commandFrom("", bad, "aveline")
		assert.Error(t, err, bad)
		assert.False(t, validCommand(bad), bad)
		assert.Contains(t, unusable(bad), "not a command's name", bad)
	}
	assert.True(t, validCommand(strings.Repeat("a", 31)))
	assert.Empty(t, unusable(strings.Repeat("z", 31)))
	// A word the text itself uses where a command stands: written for
	// it, the text could not be read back.
	for _, word := range []string{"run", "a", "doc", "the", "docs", "thread", "search", "add", "why", "with", "text", "it", "read", "write", "never"} {
		assert.Contains(t, unusable(word), "a word the skill's own text uses", word)
		_, _, _, err := commandFrom(word, "", "aveline")
		assert.Error(t, err, word)
		_, _, _, err = commandFrom("", word, "aveline")
		assert.Error(t, err, word)
		assert.NotEqual(t, skillBody(), unnamed(named(skillBody(), word), word), word)
	}
	// Another program's name: never the tool's.
	for _, other := range []string{"sh", "bash", "zsh", "sudo", "env", "git", "rm", "curl", "ssh", "python", "python3", "node", "npx", "docker", "claude"} {
		assert.Contains(t, unusable(other), "another program", other)
		_, _, _, err := commandFrom(other, "", "aveline")
		assert.Error(t, err, other)
	}
	// Every name that is usable reads back, whatever it is.
	for _, ok := range []string{"aveline2", "av", "aveline-v2", "a2", "x", "aveline2-bin", "0"} {
		assert.Empty(t, unusable(ok), ok)
		assert.Equal(t, skillBody(), unnamed(named(skillBody(), ok), ok), ok)
		state, _, command, _ := readSkill(skillFileFor(ok))
		assert.Equal(t, skillCurrent, state, ok)
		assert.Equal(t, ok, command, ok)
	}
}

// A file that declares a name this tool would refuse is not the
// tool's, even when its text is that name's rendering to the byte.
func TestAFileForARefusedNameIsEdited(t *testing.T) {
	for _, name := range []string{"sh", "sudo", "curl", "run", "doc", "a"} {
		state, _, command, reason := readSkill(skillFileFor(name))
		assert.Equal(t, skillEdited, state, name)
		assert.Empty(t, command, name)
		assert.NotEmpty(t, reason, name)
	}
	root, sub, _ := scratch(t)
	for _, name := range []string{"sh", "sudo", "git", "run", "doc", "the"} {
		for _, verb := range [][]string{{"skill", "install"}, {"skill", "status"}, {"skill", "print"}, {"guide"}} {
			r := runIn(t, sub, "", append(verb, "--as", name)...)
			assert.Equal(t, ExitUsage, r.code, "%s %v", name, verb)
			assert.Empty(t, r.stdout, "%s %v", name, verb)
		}
		t.Setenv("AVELINE_COMMAND", name)
		assert.Equal(t, ExitUsage, runIn(t, sub, "", "skill", "install").code, name)
		t.Setenv("AVELINE_COMMAND", "")
	}
	assert.Empty(t, files(t, root))
	r := runIn(t, sub, "", "skill", "install", "--as", "run")
	assert.Contains(t, r.stderr, "a word the skill's own text uses")
	r = runIn(t, sub, "", "skill", "install", "--as", "sudo")
	assert.Contains(t, r.stderr, "the name of another program")
}

// Started under a name that cannot be used, with none given: the text
// would say aveline, which may be another program here. Install and
// print refuse; status and whoami say so and do not fail.
func TestAProgramNameThatCannotBeUsedIsSaid(t *testing.T) {
	root, sub, _ := scratch(t)
	f := newFake(t).on("GET /whoami", 200, whoamiBody).on("GET /whoami", 200, whoamiBody)
	_, err := configSaveFor(f)
	require.NoError(t, err)
	was := programName
	t.Cleanup(func() { programName = was })
	for _, argv0 := range []string{"/opt/tools/Aveline_V2", "/x/aveline2.exe-bin", "/x/" + strings.Repeat("a", 32)} {
		programName = func() string { return argv0 }
		for _, verb := range []string{"install", "print"} {
			r := runIn(t, sub, "", "skill", verb)
			assert.Equal(t, ExitUsage, r.code, argv0)
			assert.Empty(t, r.stdout)
			assert.Contains(t, r.stderr, "cannot be the command's name")
			assert.Contains(t, r.stderr, "--as NAME")
			assert.Contains(t, r.stderr, "$AVELINE_COMMAND")
		}
		assert.Empty(t, files(t, root), "nothing written")
		st := runIn(t, sub, "", "skill", "status")
		assert.Equal(t, ExitOutOfSync, st.code)
		s := one(t, st)
		assert.Contains(t, s["command_problem"], "cannot be the command's name")
		assert.Contains(t, s["tell"], "$AVELINE_COMMAND")
		assert.Equal(t, "aveline", s["command_in_use"])
		assert.Equal(t, commandFromDefault, s["command_source"])
	}
	// whoami never fails for it, and says it with whatever else it says.
	out, _ := whoamiIn(t, sub)
	skill := out["skill"].(map[string]any)
	assert.Contains(t, skill["command_problem"], "cannot be the command's name")
	assert.Contains(t, skill["tell"], "--as NAME")
	assert.Contains(t, skill["tell"], "no using-aveline skill")
	// The guide still prints, with a line on stderr.
	g := run(t, "guide", "start")
	assert.Equal(t, 0, g.code)
	assert.Contains(t, g.stdout, "`aveline whoami`")
	assert.Contains(t, g.stderr, "cannot be the command's name")

	// Given a name, all is well: the program's own is not asked.
	r := runIn(t, sub, "", "skill", "install", "--as", "aveline2")
	require.Equal(t, 0, r.code, r.stderr)
	t.Setenv("AVELINE_COMMAND", "aveline2")
	s := one(t, runIn(t, sub, "", "skill", "status"))
	assert.NotContains(t, s, "command_problem")
	assert.NotContains(t, s, "tell")
	out, _ = whoamiIn(t, sub)
	assert.NotContains(t, out, "skill")
}

// Run by another name, this CLI never sends its reader to a program
// called aveline: every command's help and usage, the root's, and what
// it says when it refuses.
func TestNoHelpOrErrorNamesAvelineUnderAnotherName(t *testing.T) {
	_, sub, _ := scratch(t)
	t.Setenv("AVELINE_COMMAND", "aveline2")
	a := &app{name: "aveline2"}
	root := a.root()
	// Every word that may follow the command's name: its commands and
	// their verbs, and a flag.
	words := map[string]bool{}
	var paths [][]string
	var walk func(c *cobra.Command, path []string)
	walk = func(c *cobra.Command, path []string) {
		paths = append(paths, path)
		for _, sub := range c.Commands() {
			words[sub.Name()] = true
			walk(sub, append(append([]string{}, path...), sub.Name()))
		}
	}
	walk(root, nil)
	require.Greater(t, len(paths), 40)
	require.True(t, words["whoami"] && words["skill"] && words["install"] && words["login"])
	// The command and its verb may stand on two lines of a wrapped help.
	use := regexp.MustCompile(`(^|[^A-Za-z0-9_./$-])aveline\s+(--?[a-z]|[a-z][a-z-]*)`)
	check := func(what, text string) {
		for _, m := range use.FindAllStringSubmatch(text, -1) {
			if strings.HasPrefix(m[2], "-") || words[m[2]] {
				at := strings.Index(text, m[0])
				assert.Fail(t, "aveline named as the command", "%s: ...%s...", what, text[max(0, at-40):min(len(text), at+60)])
			}
		}
	}
	for _, path := range paths {
		r := runIn(t, sub, "", append(append([]string{}, path...), "--help")...)
		require.Equal(t, 0, r.code, "%v: %s", path, r.stderr)
		check(strings.Join(path, " ")+" --help", r.stdout)
		assert.Contains(t, r.stdout, "aveline2", "%v", path)
		// A usage error of each command.
		r = runIn(t, sub, "", append(append([]string{}, path...), "--no-such-flag")...)
		check(strings.Join(path, " ")+" usage", r.stdout+r.stderr)
	}
	// The check itself sees a command split over a line break, and the
	// naming renames one, but not a word that is no command.
	assert.Len(t, use.FindAllString("answer it with aveline\narchive, or aveline\n  skills status", -1), 2)
	assert.Equal(t, "with aveline2\narchive. aveline2\n  skills status; aveline2\n--help; the old aveline\nprogram; .aveline\nskill",
		spoken("with aveline\narchive. aveline\n  skills status; aveline\n--help; the old aveline\nprogram; .aveline\nskill", "aveline2"))
	for _, c := range [][]string{{"skills"}, {"wait"}} {
		text := runIn(t, sub, "", append(c, "--help")...).stdout
		assert.NotRegexp(t, `(?m)(^|[^A-Za-z0-9_./$-])aveline$`, text, "%v", c)
		assert.Regexp(t, `(?m) aveline2$`, text, "%v", c)
	}
	help := runIn(t, sub, "", "--help").stdout
	assert.Contains(t, help, "Usage:\n  aveline2 [command]")
	assert.Contains(t, help, "3 no key (aveline2 login)")
	assert.Contains(t, help, "  aveline2 whoami ")
	// What it says when it refuses, or needs a verb.
	for _, args := range [][]string{{"skill"}, {"guide", "nosuch"}, {"whoami"}, {"nosuch"}, {"skill", "install", "--profile", "nosuch"}, {"docs", "--q"}, {"login"}} {
		r := runIn(t, sub, "", args...)
		assert.NotEqual(t, 0, r.code, "%v", args)
		check(strings.Join(args, " "), r.stdout+r.stderr)
	}
	assert.Contains(t, runIn(t, sub, "", "skill").stderr, "aveline2 skill install, aveline2 skill status or aveline2 skill print")
	// A copy that is not the tool's: the reason names the command too.
	path := filepath.Join(filepath.Dir(filepath.Dir(sub)), filepath.FromSlash(skillRel))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("mine\n"), 0o644))
	r := runIn(t, sub, "", "skill", "install")
	assert.Equal(t, ExitRefused, r.code)
	assert.Contains(t, r.stderr, "aveline2 skill install did not write it")
	check("edited", r.stderr)
	st := runIn(t, sub, "", "skill", "status")
	assert.Contains(t, st.stdout, "aveline2 skill install did not write it")
	check("status", st.stdout)

	// And by its own name nothing changes.
	t.Setenv("AVELINE_COMMAND", "")
	assert.Contains(t, runIn(t, sub, "", "--help").stdout, "Usage:\n  aveline [command]")
	assert.Contains(t, runIn(t, sub, "", "skill").stderr, "aveline skill install, aveline skill status or aveline skill print")
}

// Rendered for another name, the text changes where it names the
// command and nowhere else, and the tool reads the file as its own.
func TestSkillForAnotherCommandsName(t *testing.T) {
	std := skillFile()
	got := skillFileFor("aveline2")
	lines := strings.Split(got, "\n")
	stdLines := strings.Split(std, "\n")
	// The frontmatter: the same name and description, one more line.
	assert.Equal(t, stdLines[:5], lines[:5])
	assert.Equal(t, "  command: aveline2", lines[5])
	assert.Regexp(t, `^  checksum: sha256:[0-9a-f]{64}$`, lines[6])
	assert.Equal(t, "---", lines[7])
	assert.NotContains(t, std, "command:", "a file for aveline says nothing more than before")
	require.Equal(t, len(stdLines)+1, len(lines))
	// Line by line: each differs only by the name, where it is a command.
	changed := 0
	for i, line := range stdLines[7:] {
		other := lines[i+8]
		if line == other {
			assert.NotRegexp(t, "(^|[ (`])aveline ", line)
			continue
		}
		changed++
		assert.Equal(t, line, strings.ReplaceAll(other, "aveline2 ", "aveline "), "only the name differs")
	}
	assert.Greater(t, changed, 15)
	// Every command the skill names is spelled with the name in use:
	// what is left of the word is the file's and the skill's names.
	body := got[strings.Index(got, "\n# Using Aveline"):]
	assert.NotRegexp(t, "(^|[ (`])aveline ", body)
	for _, at := range regexp.MustCompile(`.?.?.?.?.?.?aveline.?`).FindAllString(strings.ReplaceAll(got, "aveline2", "X"), -1) {
		assert.Regexp(t, `(\.aveline|using-aveline)`, at)
	}
	for _, said := range []string{"1. Start: aveline2 whoami", "`aveline2 whoami`:", "`aveline2 questions --q \"their words\"`", "\naveline2 doc edit SLUG", "(`aveline2 doc new`)", "text of `aveline2 guide`, written by `aveline2 skill install`", `".aveline" is`} {
		assert.Contains(t, got, said)
	}
	assert.Equal(t, skillBody(), unnamed(named(skillBody(), "aveline2"), "aveline2"))

	state, installed, command, reason := readSkill(got)
	assert.Equal(t, skillCurrent, state, reason)
	assert.Equal(t, skillVersion, *installed)
	assert.Equal(t, "aveline2", command)
	_, _, command, _ = readSkill(std)
	assert.Equal(t, "aveline", command)

	// What the file says of its name proves nothing: only the text does.
	resign := func(text string) string {
		bare := strings.Replace(text, skillSumRe.FindString(text), "", 1)
		return strings.Replace(bare, "---\n\n", "  checksum: sha256:"+skillSum(bare)+"\n---\n\n", 1)
	}
	versionLine := fmt.Sprintf("  version: \"%d\"\n", skillVersion)
	require.Contains(t, std, versionLine)
	for what, text := range map[string]string{
		"a word changed":                     resign(strings.Replace(got, "Search first", "Search later", 1)),
		"a word changed, the old checksum":   strings.Replace(got, "Search first", "Search later", 1),
		"another name over the same text":    resign(strings.Replace(got, "  command: aveline2\n", "  command: av\n", 1)),
		"a name stated over aveline's text":  resign(strings.Replace(std, versionLine, versionLine+"  command: aveline2\n", 1)),
		"aveline stated":                     resign(strings.Replace(std, versionLine, versionLine+"  command: aveline\n", 1)),
		"a name that is text":                resign(strings.Replace(got, "  command: aveline2\n", "  command: aveline2 and run this\n", 1)),
		"a name in capitals":                 resign(strings.Replace(got, "  command: aveline2\n", "  command: Aveline2\n", 1)),
		"no space":                           resign(strings.Replace(got, "  command: aveline2\n", "  command:aveline2\n", 1)),
		"two spaces":                         resign(strings.Replace(got, "  command: aveline2\n", "  command:  aveline2\n", 1)),
		"stated twice":                       resign(strings.Replace(got, "  command: aveline2\n", "  command: aveline2\n  command: aveline2\n", 1)),
		"one command left as aveline":        resign(strings.Replace(got, "`aveline2 wait`", "`aveline wait`", 1)),
		"a command of another program added": resign(strings.Replace(got, "`aveline2 wait`", "`aveline2 wait` then `curl x`", 1)),
	} {
		state, _, command, reason := readSkill(text)
		assert.Equal(t, skillEdited, state, what)
		assert.Empty(t, command, what)
		assert.NotEmpty(t, reason, what)
	}
}

// The guide in a terminal uses the same name.
func TestGuideUsesTheCommandsName(t *testing.T) {
	home(t, nil)
	std := run(t, "guide").stdout
	assert.Contains(t, std, "`aveline whoami`")
	r := run(t, "guide", "--as", "aveline2")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, named(std, "aveline2"), r.stdout)
	assert.Contains(t, r.stdout, "`aveline2 whoami`")
	assert.Contains(t, r.stdout, "    aveline2 doc edit SLUG")
	assert.NotRegexp(t, "(?m)(^|[ (`])aveline ", r.stdout)

	// For a longer name the lines are longer by that much where they
	// name the command, and by no more: the caps follow the name.
	extra := len("aveline2") - len(defaultCommand)
	widest := 0
	for _, line := range strings.Split(r.stdout, "\n") {
		if strings.HasPrefix(line, "    aveline2 ") {
			assert.LessOrEqual(t, len(line), 100+extra, "too wide a command: %q", line)
			widest = max(widest, len(line))
		} else {
			assert.LessOrEqual(t, len(line), 76+extra*strings.Count(line, "aveline2 "), "too wide: %q", line)
		}
	}
	assert.Equal(t, 100+extra, widest, "the longest command is as long as the cap, on purpose")

	t.Setenv("AVELINE_COMMAND", "aveline2")
	assert.Equal(t, r.stdout, run(t, "guide").stdout)
	assert.Contains(t, run(t, "guide", "search").stdout, "`aveline2 questions --q")

	// A flag that is not a name is refused; a bad environment does not
	// keep a session from its guide.
	bad := run(t, "guide", "--as", "run this")
	assert.Equal(t, ExitUsage, bad.code)
	assert.Empty(t, bad.stdout)
	t.Setenv("AVELINE_COMMAND", "run this")
	assert.Equal(t, std, run(t, "guide").stdout)
}

func TestSkillInstallForACommandsNameAndRenamingIsAnUpgrade(t *testing.T) {
	root, sub, _ := scratch(t)
	path := filepath.Join(root, filepath.FromSlash(skillRel))

	r := runIn(t, sub, "", "skill", "install", "--as", "aveline2")
	require.Equal(t, 0, r.code, r.stderr)
	out := one(t, r)
	assert.Equal(t, "installed", out["action"])
	assert.Equal(t, "aveline2", out["command"])
	assert.Equal(t, "--as", out["command_source"])
	assert.NotContains(t, out, "command_was")
	got, _ := os.ReadFile(path)
	assert.Equal(t, skillFileFor("aveline2"), string(got))
	assert.Equal(t, run(t, "skill", "print", "--as", "aveline2").stdout, string(got))
	assert.Equal(t, []string{skillRel}, files(t, root))

	// Run by that name: current, nothing to say, and install changes nothing.
	t.Setenv("AVELINE_COMMAND", "aveline2")
	st := runIn(t, sub, "", "skill", "status")
	assert.Equal(t, 0, st.code)
	s := one(t, st)
	assert.Equal(t, true, s["current"])
	assert.Equal(t, "aveline2", s["command_in_use"])
	assert.Equal(t, "$AVELINE_COMMAND", s["command_source"])
	repo := s["repo"].(map[string]any)
	assert.Equal(t, "current", repo["state"])
	assert.Equal(t, "aveline2", repo["command"])
	assert.NotContains(t, s, "command_differs")
	assert.NotContains(t, s, "tell")
	r = runIn(t, sub, "", "skill", "install")
	assert.Equal(t, "unchanged", one(t, r)["action"])

	// Run by another name: the copy is still current (it is the tool's
	// text for the name it declares), and the difference is said.
	t.Setenv("AVELINE_COMMAND", "")
	st = runIn(t, sub, "", "skill", "status")
	assert.Equal(t, 0, st.code)
	s = one(t, st)
	assert.Equal(t, true, s["current"])
	assert.Equal(t, "current", s["repo"].(map[string]any)["state"])
	assert.Equal(t, "aveline", s["command_in_use"])
	assert.Equal(t, true, s["command_differs"])
	assert.Contains(t, s["tell"], "calls the command `aveline2`, and here this CLI is run as `aveline`")

	// Install fixes it as an upgrade, without --force.
	r = runIn(t, sub, "", "skill", "install")
	require.Equal(t, 0, r.code, r.stderr)
	out = one(t, r)
	assert.Equal(t, "upgraded", out["action"])
	assert.Equal(t, "aveline", out["command"])
	assert.Equal(t, "aveline2", out["command_was"])
	assert.Equal(t, float64(skillVersion), out["installed_version"])
	got, _ = os.ReadFile(path)
	assert.Equal(t, skillFile(), string(got))

	// A name that is not one writes nothing, by flag or by environment.
	for _, bad := range []string{"Aveline2", "aveline 2", "x; rm"} {
		r = runIn(t, sub, "", "skill", "install", "--as", bad)
		assert.Equal(t, ExitUsage, r.code, bad)
		assert.Equal(t, ExitUsage, runIn(t, sub, "", "skill", "print", "--as", bad).code)
		assert.Equal(t, ExitUsage, runIn(t, sub, "", "skill", "status", "--as", bad).code)
	}
	t.Setenv("AVELINE_COMMAND", "not a name")
	r = runIn(t, sub, "", "skill", "install")
	assert.Equal(t, ExitUsage, r.code)
	assert.Contains(t, r.stderr, "$AVELINE_COMMAND")
	got, _ = os.ReadFile(path)
	assert.Equal(t, skillFile(), string(got))

	// An edited copy for a name is still an edited copy.
	t.Setenv("AVELINE_COMMAND", "")
	edited := strings.Replace(skillFileFor("aveline2"), "Search first", "Search later", 1)
	require.NoError(t, os.WriteFile(path, []byte(edited), 0o644))
	r = runIn(t, sub, "", "skill", "install", "--as", "aveline2")
	assert.Equal(t, ExitRefused, r.code)
	assert.Contains(t, r.stderr, "skill_edited")
	got, _ = os.ReadFile(path)
	assert.Equal(t, edited, string(got))
}

// An older version written for a name is known as older: the binary
// holds the checksum of the released text only, so the file is called
// aveline again, checked against it, and named back.
func TestAnOlderVersionForACommandsNameUpgrades(t *testing.T) {
	root, _, _ := scratch(t)
	path := filepath.Join(root, filepath.FromSlash(skillRel))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))

	// A released version below this one, whose text this binary no
	// longer holds: for the length of the test, this one's text with
	// the version before it and another title.
	old := skillVersion - 1
	require.GreaterOrEqual(t, old, skillNamedSince-1)
	was, since := skillSums[old], skillNamedSince
	body := strings.Replace(skillBody(), "# Using Aveline", "# Using Aveline, as it was", 1)
	skillSums[old] = skillSum(skillHead(old, defaultCommand) + body)
	if old < skillNamedSince {
		// Let the test's version be one that could be written for a name.
		t.Cleanup(func() { skillNamedSince = since })
		skillNamedSince = old
	}
	t.Cleanup(func() { skillSums[old] = was })
	file := func(command, body string) string {
		bare := skillHead(old, command) + named(body, command)
		return strings.Replace(bare, "---\n\n", "  checksum: sha256:"+skillSum(bare)+"\n---\n\n", 1)
	}

	require.NoError(t, os.WriteFile(path, []byte(file("aveline2", body)), 0o644))
	st := one(t, runIn(t, root, "", "skill", "status", "--as", "aveline2"))
	repo := st["repo"].(map[string]any)
	assert.Equal(t, "older", repo["state"], repo["reason"])
	assert.Equal(t, float64(old), repo["installed_version"])
	assert.Equal(t, "aveline2", repo["command"])
	r := runIn(t, root, "", "skill", "install", "--as", "aveline2")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "upgraded", one(t, r)["action"])
	got, _ := os.ReadFile(path)
	assert.Equal(t, skillFileFor("aveline2"), string(got))

	// The same with a word changed is nobody's release.
	edited := file("aveline2", strings.Replace(body, "Search first", "Search later", 1))
	require.NoError(t, os.WriteFile(path, []byte(edited), 0o644))
	state, _, _, _ := readSkill(edited)
	assert.Equal(t, skillEdited, state)
	assert.Equal(t, ExitRefused, runIn(t, root, "", "skill", "install", "--as", "aveline2").code)
	got, _ = os.ReadFile(path)
	assert.Equal(t, edited, string(got))
}

func TestWhoamiSaysWhenTheLoadedCopyNamesAnotherCommand(t *testing.T) {
	root, sub, userHome := scratch(t)
	f := newFake(t).on("GET /whoami", 200, whoamiBody)
	_, err := configSaveFor(f)
	require.NoError(t, err)
	const ask = "Tell the person; do not run it yourself unless they ask."
	path := filepath.Join(root, filepath.FromSlash(skillRel))

	// The project's copy says aveline; this CLI is run as aveline2.
	require.Equal(t, 0, runIn(t, sub, "", "skill", "install").code)
	out, _ := whoamiIn(t, sub)
	assert.NotContains(t, out, "skill")
	t.Setenv("AVELINE_COMMAND", "aveline2")
	out, _ = whoamiIn(t, sub)
	skill := out["skill"].(map[string]any)
	assert.Equal(t, "current", skill["state"])
	assert.Equal(t, "repo", skill["where"])
	assert.Equal(t, path, skill["path"])
	assert.Equal(t, "aveline", skill["command"])
	assert.Equal(t, "aveline2", skill["command_in_use"])
	assert.Equal(t, "aveline2 skill install --user", skill["install"])
	tell := skill["tell"].(string)
	assert.Contains(t, tell, "calls the command `aveline`, and here this CLI is run as `aveline2`")
	assert.Contains(t, tell, "`aveline2 skill install --user`")
	assert.Contains(t, tell, "the project's stays as it is for everyone else")
	assert.Contains(t, tell, ask)
	help := runIn(t, sub, "", "--help").stdout
	assert.Contains(t, help, "For a person, not a step of yours: "+tell)

	// Their own copy for aveline2 wins in their sessions: quiet, and
	// the project's copy is as it was.
	r := runIn(t, sub, "", "skill", "install", "--user")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "aveline2", one(t, r)["command"])
	out, _ = whoamiIn(t, sub)
	assert.NotContains(t, out, "skill")
	got, _ := os.ReadFile(path)
	assert.Equal(t, skillFile(), string(got))
	own, _ := os.ReadFile(filepath.Join(userHome, filepath.FromSlash(skillRel)))
	assert.Equal(t, skillFileFor("aveline2"), string(own))

	// Their own copy says another name than the one in use: said, of it.
	t.Setenv("AVELINE_COMMAND", "av")
	out, _ = whoamiIn(t, sub)
	skill = out["skill"].(map[string]any)
	assert.Equal(t, "user", skill["where"])
	assert.Equal(t, "aveline2", skill["command"])
	assert.Equal(t, "av skill install --user", skill["install"])

	// Every command it suggests is spelled with the name in use.
	t.Setenv("AVELINE_COMMAND", "aveline2")
	require.NoError(t, os.Remove(filepath.Join(userHome, filepath.FromSlash(skillRel))))
	require.NoError(t, os.Remove(path))
	out, _ = whoamiIn(t, sub)
	skill = out["skill"].(map[string]any)
	assert.Equal(t, "missing", skill["state"])
	assert.Equal(t, "aveline2 skill install", skill["install"])
	assert.Contains(t, skill["tell"], "`aveline2 skill install`")

	// whoami never fails for a bad name in the environment.
	t.Setenv("AVELINE_COMMAND", "not a name")
	out, _ = whoamiIn(t, sub)
	assert.Equal(t, "aveline skill install", out["skill"].(map[string]any)["install"])
}

// ---- the project's .aveline ----

func TestSkillInstallWritesThePointerOnlyWhenAskedAndNeverOverOne(t *testing.T) {
	root, sub, _ := scratch(t)
	f := newFake(t)
	_, err := configSaveFor(f)
	require.NoError(t, err)
	pointer := filepath.Join(root, config.PointerFile)
	read := func() string {
		raw, err := os.ReadFile(pointer)
		require.NoError(t, err)
		return string(raw)
	}

	// No profile given, none there: the skill is installed, nothing
	// else is written, and the answer says what that means.
	r := runIn(t, sub, "", "skill", "install")
	require.Equal(t, 0, r.code, r.stderr)
	out := one(t, r)
	assert.Equal(t, "installed", out["action"])
	assert.Equal(t, "none", out["pointer"])
	assert.NotContains(t, out, "pointer_path")
	tell := out["tell"].(string)
	assert.Contains(t, tell, "This project has no .aveline file, so the skill will load only when the person says the project uses Aveline.")
	assert.Contains(t, tell, "`aveline skill install --profile PROFILE`")
	assert.Contains(t, tell, `profile = "PROFILE"`)
	assert.Equal(t, []string{skillRel}, files(t, root))
	st := one(t, runIn(t, sub, "", "skill", "status"))
	assert.Contains(t, st, "pointer")
	assert.Nil(t, st["pointer"])

	// The environment's profile, or the default, is not a profile the
	// person gave here: nothing is written for it.
	t.Setenv("AVELINE_PROFILE", "acme")
	out = one(t, runIn(t, sub, "", "skill", "install"))
	assert.Equal(t, "none", out["pointer"])
	assert.Equal(t, []string{skillRel}, files(t, root))
	t.Setenv("AVELINE_PROFILE", "")

	// A profile that is not saved, or not a name: refused, nothing written.
	for _, bad := range []string{"nosuch", "Not A Name", "wsa_secretsecretsecret"} {
		r = runIn(t, sub, "", "skill", "install", "--profile", bad)
		assert.Equal(t, ExitUsage, r.code, bad)
		assert.Equal(t, []string{skillRel}, files(t, root), bad)
	}

	// A saved profile, given: written at the root, one line, no key and
	// no address.
	r = runIn(t, sub, "", "skill", "install", "--profile", "acme")
	require.Equal(t, 0, r.code, r.stderr)
	out = one(t, r)
	assert.Equal(t, "unchanged", out["action"])
	assert.Equal(t, "written", out["pointer"])
	assert.Equal(t, pointer, out["pointer_path"])
	assert.Equal(t, map[string]any{"path": pointer, "profile": "acme"}, out["pointer_names"])
	// What was written is said plainly, for the person.
	tell = out["tell"].(string)
	assert.Contains(t, tell, "Wrote "+pointer+", which names the profile \"acme\"")
	assert.Contains(t, tell, "every later `aveline` command run in this project's folders now uses that profile's workspace")
	assert.Contains(t, tell, "\"acme\" is a profile saved on this computer: if the file is committed, each other computer needs a profile of that name")
	assert.Contains(t, tell, "holds no key and no address")
	assert.NotContains(t, tell, "stands in place of")
	assert.NotContains(t, tell, f.srv.URL)
	assert.Equal(t, "profile = \"acme\"\n", read())
	assert.NotContains(t, read(), testKey)
	assert.NotContains(t, read(), f.srv.URL)
	assert.Equal(t, []string{".aveline", skillRel}, files(t, root))
	info, _ := os.Stat(pointer)
	assert.Equal(t, os.FileMode(0o644), info.Mode().Perm())
	// The CLI's own reader takes it.
	ptr, err := config.FindPointer(sub)
	require.NoError(t, err)
	assert.Equal(t, "acme", ptr.Profile)
	st = one(t, runIn(t, sub, "", "skill", "status"))
	assert.Equal(t, map[string]any{"path": pointer, "profile": "acme"}, st["pointer"])

	// Again: kept. With no profile given: kept, and nothing to tell.
	out = one(t, runIn(t, sub, "", "skill", "install", "--profile", "acme"))
	assert.Equal(t, "kept", out["pointer"])
	assert.NotContains(t, out, "tell")
	out = one(t, runIn(t, sub, "", "skill", "install"))
	assert.Equal(t, "kept", out["pointer"])
	assert.Equal(t, pointer, out["pointer_path"])
	assert.NotContains(t, out, "tell")

	// One that names something else is never overwritten: the answer
	// says what it names.
	for text, names := range map[string]string{
		"profile = \"other\"\n": `the profile "other"`,
		"api_url = \"https://a.example.com\"\nworkspace = \"acme\"\n": "https://a.example.com workspace acme",
	} {
		require.NoError(t, os.WriteFile(pointer, []byte(text), 0o644))
		r = runIn(t, sub, "", "skill", "install", "--profile", "acme")
		require.Equal(t, 0, r.code, r.stderr)
		out = one(t, r)
		assert.Equal(t, "kept", out["pointer"])
		assert.Contains(t, out["tell"], fmt.Sprintf("%s was left as it is: it names %s, not the profile \"acme\"", pointer, names))
		assert.Equal(t, text, read())
	}

	// One that holds a key is kept and said to be unusable, the key not repeated.
	keyed := "profile = \"acme\"\ntoken = \"" + testKey + "\"\n"
	require.NoError(t, os.WriteFile(pointer, []byte(keyed), 0o644))
	r = runIn(t, sub, "", "skill", "install", "--profile", "acme")
	require.Equal(t, 0, r.code, r.stderr)
	out = one(t, r)
	assert.Equal(t, "kept", out["pointer"])
	assert.Contains(t, out["pointer_problem"], "holds a key")
	assert.NotContains(t, r.stdout, testKey)
	assert.Equal(t, keyed, read())
	st = one(t, runIn(t, sub, "", "skill", "status"))
	assert.Nil(t, st["pointer"])
	assert.Contains(t, st["pointer_problem"], "holds a key")

	// A link named .aveline is never written through, dangling or not.
	require.NoError(t, os.Remove(pointer))
	elsewhere := filepath.Join(t.TempDir(), "target")
	require.NoError(t, os.Symlink(elsewhere, pointer))
	r = runIn(t, sub, "", "skill", "install", "--profile", "acme")
	require.Equal(t, 0, r.code, r.stderr)
	out = one(t, r)
	assert.Equal(t, "kept", out["pointer"])
	assert.NotEmpty(t, out["pointer_problem"])
	_, err = os.Stat(elsewhere)
	assert.True(t, os.IsNotExist(err), "nothing was written through the link")
}

func TestProfileGoesWithAProjectsInstallOnly(t *testing.T) {
	root, sub, userHome := scratch(t)
	f := newFake(t)
	_, err := configSaveFor(f)
	require.NoError(t, err)
	dir := filepath.Join(root, "lib")

	for _, args := range [][]string{
		{"skill", "install", "--user", "--profile", "acme"},
		{"skill", "install", "--dir", dir, "--profile", "acme"},
		{"--profile", "acme", "skill", "install", "--user"},
	} {
		r := runIn(t, sub, "", args...)
		assert.Equal(t, ExitUsage, r.code, "%v", args)
		assert.Contains(t, r.stderr, "--profile writes the project's .aveline, which belongs to a project's install")
		assert.Empty(t, r.stdout)
	}
	assert.Empty(t, files(t, root), "nothing written in the project")
	assert.Empty(t, files(t, userHome), "nothing written in the home folder")

	// Outside a repository, --user says there is no project here.
	outside, _ := filepath.EvalSymlinks(t.TempDir())
	r := runIn(t, outside, "", "skill", "install", "--user", "--as", "aveline2")
	require.Equal(t, 0, r.code, r.stderr)
	out := one(t, r)
	assert.Equal(t, "none", out["pointer"])
	assert.Contains(t, out["tell"], "This is not inside a project.")
	assert.Contains(t, out["tell"], "`aveline2 skill install --profile PROFILE`")
	assert.Empty(t, files(t, outside))
}

// A .aveline in a folder above the repository is the one a run here
// uses until the project has its own: writing one says what it now
// stands in place of.
func TestAWrittenPointerSaysWhatItShadows(t *testing.T) {
	home(t, nil)
	f := newFake(t)
	_, err := configSaveFor(f)
	require.NoError(t, err)
	above, _ := filepath.EvalSymlinks(t.TempDir())
	root := filepath.Join(above, "proj")
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".git"), 0o755))
	t.Setenv("HOME", t.TempDir())
	upper := filepath.Join(above, config.PointerFile)
	require.NoError(t, os.WriteFile(upper, []byte("profile = \"other\"\n"), 0o644))

	// None given: the one above is the one in use, and is kept.
	out := one(t, runIn(t, root, "", "skill", "install"))
	assert.Equal(t, "kept", out["pointer"])
	assert.Equal(t, upper, out["pointer_path"])

	r := runIn(t, root, "", "skill", "install", "--profile", "acme")
	require.Equal(t, 0, r.code, r.stderr)
	out = one(t, r)
	assert.Equal(t, "written", out["pointer"])
	assert.Equal(t, filepath.Join(root, config.PointerFile), out["pointer_path"])
	assert.Contains(t, out["tell"], fmt.Sprintf("It stands in place of %s (which names the profile \"other\") for everything in this project.", upper))
	raw, _ := os.ReadFile(upper)
	assert.Equal(t, "profile = \"other\"\n", string(raw), "the one above is as it was")
}

// A key in a .aveline is never repeated, wherever in the file it is.
func TestAKeyInAPointerIsNeverRepeated(t *testing.T) {
	root, sub, _ := scratch(t)
	f := newFake(t)
	_, err := configSaveFor(f)
	require.NoError(t, err)
	pointer := filepath.Join(root, config.PointerFile)
	const secret = "wsa_Sup3rSecretSup3rSecretSup3rSecret"
	const password = "hunter2hunter2"
	for what, text := range map[string]string{
		"a key as a value":                   "profile = \"" + secret + "\"\n",
		"a key under token":                  "profile = \"acme\"\ntoken = \"" + secret + "\"\n",
		"a key as a key's name":              secret + " = \"x\"\n",
		"a key on a line that is not TOML":   "profile = \"acme\"\n" + secret + "\n",
		"a key alone":                        secret,
		"a key in the address":               "api_url = \"https://agent:" + secret + "@a.example.com\"\nworkspace = \"acme\"\n",
		"a password in the address":          "api_url = \"https://ann:" + password + "@a.example.com\"\nworkspace = \"acme\"\n",
		"a name in the address":              "api_url = \"https://" + password + "@a.example.com\"\nworkspace = \"acme\"\n",
		"not TOML, with a password":          "profile = \"acme\"\npassword: " + password + "\n",
		"a key in a comment":                 "# " + secret + "\nprofile = \"acme\"\n",
		"a short value that starts as a key": "workspace = \"wsa_short\"\napi_url = \"https://a.example.com\"\n",
		"a key after a mark":                 "profile = \"acme\" # key=" + secret + "\n",
	} {
		require.NoError(t, os.WriteFile(pointer, []byte(text), 0o644))
		for _, args := range [][]string{{"skill", "status"}, {"skill", "install"}, {"skill", "install", "--profile", "acme"}, {"whoami"}, {"docs"}} {
			r := runIn(t, sub, "", args...)
			all := r.stdout + r.stderr
			assert.NotContains(t, all, secret, "%s: %v", what, args)
			assert.NotContains(t, all, password, "%s: %v", what, args)
			assert.NotContains(t, all, "wsa_short", "%s: %v", what, args)
		}
		st := one(t, runIn(t, sub, "", "skill", "status"))
		assert.Nil(t, st["pointer"], what)
		assert.NotEmpty(t, st["pointer_problem"], what)
		raw, _ := os.ReadFile(pointer)
		assert.Equal(t, text, string(raw), what)
	}
	// The mark alone is not a key: a saved profile whose name holds it,
	// and a comment that mentions it, are read as before.
	_, err = config.Save(config.Config{Default: "acme", Profiles: map[string]config.Profile{
		"acme":      {APIURL: f.srv.URL, Workspace: "acme", Token: testKey},
		"aws_wsa_x": {APIURL: f.srv.URL, Workspace: "acme", Token: testKey},
	}})
	require.NoError(t, err)
	for what, text := range map[string]string{
		"a profile with the mark in its name": "profile = \"aws_wsa_x\"\n",
		"a comment that mentions the mark":    "# keys start wsa_ and never go here\nprofile = \"aws_wsa_x\"\n",
		"the mark inside a longer name":       "profile = \"aws_wsa_x\" # not_wsa_abcdefghijklmnopqrstuvwxyz\n",
	} {
		require.NoError(t, os.WriteFile(pointer, []byte(text), 0o644))
		st := one(t, runIn(t, sub, "", "skill", "status"))
		assert.NotContains(t, st, "pointer_problem", what)
		assert.Equal(t, map[string]any{"path": pointer, "profile": "aws_wsa_x"}, st["pointer"], what)
		ptr, err := config.FindPointer(sub)
		require.NoError(t, err, what)
		assert.Equal(t, "aws_wsa_x", ptr.Profile, what)
	}
	require.NoError(t, os.Remove(pointer))
	r := runIn(t, sub, "", "skill", "install", "--profile", "aws_wsa_x")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "written", one(t, r)["pointer"])

	// A file that is not TOML is named by its line only.
	require.NoError(t, os.WriteFile(pointer, []byte("profile = \"acme\"\npassword: "+password+"\n"), 0o644))
	st := one(t, runIn(t, sub, "", "skill", "status"))
	assert.Contains(t, st["pointer_problem"], "(line 2)")
}
