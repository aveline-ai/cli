package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

// The command's name. On most computers this CLI is run as `aveline`,
// and the guide and the skill say so. Where a person runs it by another
// name (a wrapper script, a renamed binary, beside another tool that is
// already called aveline), a text that says `aveline` sends its reader
// to the wrong tool: so the guide and the skill are rendered for the
// name in use.
//
// A name is a parameter, never text: it must match commandRe, so it can
// carry no word, no space and no mark, and it is put only where the
// source says `aveline ` as a command (commandUse).

const defaultCommand = "aveline"

var commandRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

// validCommand says whether a string has the shape of a name.
func validCommand(name string) bool { return commandRe.MatchString(name) }

// otherPrograms are names a skill must never tell an agent to run as
// this tool: shells, ways to run something as someone else or with
// other settings, and programs that fetch, delete or run code. A name
// here is refused however it is given, and a file that declares one is
// not this tool's.
var otherPrograms = map[string]bool{}

func init() {
	for _, n := range strings.Fields(`sh bash zsh fish dash ksh csh tcsh pwsh powershell cmd
		sudo su doas env exec eval xargs nohup time command source alias watch
		git gh rm mv cp dd ln chmod chown kill pkill cat echo test true false cd ls open
		curl wget ssh scp sftp rsync nc ncat telnet ftp
		python python2 python3 node deno bun npm npx pnpm yarn ruby perl php lua go java
		make docker podman kubectl brew apt apt-get yum dnf pip pip3 pipx cargo mix elixir
		osascript claude fly flyctl aws gcloud az psql mysql sqlite3 sed awk find tee vi vim nano`) {
		otherPrograms[n] = true
	}
}

// unusable says why a string cannot be the command's name, or "". A
// name must have a name's shape; must not be another program's; and
// must not be a word the text itself uses where a command stands
// (`run`, `a`, `doc`): written for such a name, the text could not be
// read back, so a later version could not tell the copy from an edited
// one.
func unusable(name string) string {
	switch {
	case !validCommand(name):
		return "it is not a command's name: lower-case letters, digits and hyphens, starting with a letter or a digit, 31 at most"
	case name == defaultCommand:
		return ""
	case otherPrograms[name]:
		return "it is the name of another program, which the skill must never tell an agent to run as this CLI"
	case unnamed(named(skillBody(), name), name) != skillBody():
		return "it is a word the skill's own text uses, so a copy written for it could not be told from an edited one"
	}
	return ""
}

// anyUse is `aveline ` as a command in this CLI's own words (its help,
// its usage, its errors, what it suggests): wider than commandUse,
// which is held to the skill's text. Never after a letter, a digit or
// one of . / $ _ - (the .aveline file, a path, using-aveline).
var anyUse = regexp.MustCompile(`(?m)(^|[^A-Za-z0-9_./$-])` + defaultCommand + ` `)

// brokenUse is the same where a help's line ends between the command
// and its verb ("answer it with aveline\narchive"). There the next
// word decides: it is the command only before one of its own verbs
// (commandWords) or a flag.
var brokenUse = regexp.MustCompile(`(^|[^A-Za-z0-9_./$-])` + defaultCommand + `(\n[ \t]*)(--|[a-z][a-z-]*)`)

// commandWords are the words that may follow the command's name: every
// command and verb of this CLI. Filled when the commands are made.
var commandWords = map[string]bool{}

// spoken is one of this CLI's own sentences with the command called
// `name`: so that, run by another name, it never sends its reader to a
// program called aveline.
func spoken(text, name string) string {
	if name == defaultCommand || name == "" {
		return text
	}
	text = anyUse.ReplaceAllString(text, "${1}"+name+" ")
	return brokenUse.ReplaceAllStringFunc(text, func(m string) string {
		parts := brokenUse.FindStringSubmatch(m)
		if parts[3] != "--" && !commandWords[parts[3]] {
			return m
		}
		return parts[1] + name + parts[2] + parts[3]
	})
}

// commandUse is `aveline ` where the text names the command: at the
// start of a line, or after a space, a bracket or a backtick. Never the
// `.aveline` file, the using-aveline skill or the word Aveline.
var commandUse = regexp.MustCompile("(?m)(^|[ (`])" + defaultCommand + " ")

// named is a text with the command called `name`.
func named(text, name string) string {
	if name == defaultCommand {
		return text
	}
	return commandUse.ReplaceAllString(text, "${1}"+name+" ")
}

// unnamed is the other way: a text written for `name`, with the command
// called aveline again. It is used only to know an older version's
// file, and only believed when naming its answer gives the file back.
func unnamed(text, name string) string {
	if name == defaultCommand {
		return text
	}
	use := regexp.MustCompile("(?m)(^|[ (`])" + regexp.QuoteMeta(name) + " ")
	return use.ReplaceAllString(text, "${1}"+defaultCommand+" ")
}

// Where a name came from.
const (
	commandFromFlag    = "--as"
	commandFromEnv     = "$AVELINE_COMMAND"
	commandFromArgv    = "the name it was run by"
	commandFromDefault = "the default"
)

// programName is the program as it was started (os.Args[0]). A
// variable so that the tests, whose binary has a name of its own, can
// stand in one.
var programName = func() string {
	if len(os.Args) > 0 {
		return os.Args[0]
	}
	return ""
}

// commandFrom is the name this CLI is run by, first match wins: --as
// NAME, else $AVELINE_COMMAND (a wrapper script exports it), else the
// name of the program as it was started, else aveline.
//
// The program's own name is only a guess, so it is cleaned and then
// used only when it is usable: the folder goes, a Windows .exe goes,
// and a trailing -bin goes (a wrapper script named X commonly starts a
// binary named X-bin, and X is what the person types). A name given
// with --as or $AVELINE_COMMAND is never cleaned or guessed at: one
// that is not usable is an error.
//
// When the program's name is not usable (and is not aveline), the name
// falls back to aveline and problem says so: the text would then name
// a command that may be another program here, which is for a person to
// settle with --as or $AVELINE_COMMAND, never to pass over in silence.
func commandFrom(flag, env, argv0 string) (name, source, problem string, err error) {
	if flag != "" {
		if why := unusable(flag); why != "" {
			return "", "", "", fmt.Errorf("--as %q cannot be the command's name: %s", flag, why)
		}
		return flag, commandFromFlag, "", nil
	}
	if env != "" {
		if why := unusable(env); why != "" {
			return "", "", "", fmt.Errorf("$AVELINE_COMMAND is %q, which cannot be the command's name: %s. Unset it, or pass --as NAME", env, why)
		}
		return env, commandFromEnv, "", nil
	}
	base := argvName(argv0)
	switch {
	case base == "":
		return defaultCommand, commandFromDefault, "", nil
	case unusable(base) == "":
		return base, commandFromArgv, "", nil
	}
	return defaultCommand, commandFromDefault, fmt.Sprintf(
		"This CLI was started as %q, which cannot be the command's name (%s), so its text says `%s`, which may be another program here. A person can say which name to use: --as NAME, or $AVELINE_COMMAND (the name people type).",
		base, unusable(base), defaultCommand), nil
}

// argvName is the program's name as a person would type it: without
// its folder, a .exe or a trailing -bin. "" when there is none.
func argvName(argv0 string) string {
	if argv0 == "" {
		return ""
	}
	base := filepath.Base(strings.ReplaceAll(argv0, `\`, "/"))
	base = strings.TrimSuffix(base, ".exe")
	base = strings.TrimSuffix(base, "-bin")
	if base == "." || base == "/" {
		return ""
	}
	return base
}

// command is the name in use for this run, and what is wrong with the
// program's own name when that had to be passed over (problem). With
// strict, a bad --as or $AVELINE_COMMAND is an error; without, the run
// goes on with the program's own name (whoami and the help never fail
// for it).
func (a *app) command(flag string, strict bool) (name, source, problem string, err error) {
	name, source, problem, err = commandFrom(flag, os.Getenv("AVELINE_COMMAND"), programName())
	if err != nil && !strict {
		name, source, problem, _ = commandFrom("", "", programName())
		return name, source, problem, nil
	}
	return name, source, problem, err
}

// nameHelp spells every command's help, usage and examples with the
// name in use. (No flag's own line names a command: a test walks every
// command's help under another name and would say so.)
func nameHelp(c *cobra.Command, name string) {
	if !c.HasParent() {
		var words func(c *cobra.Command)
		words = func(c *cobra.Command) {
			for _, sub := range c.Commands() {
				commandWords[sub.Name()] = true
				words(sub)
			}
		}
		words(c)
	}
	c.Short, c.Long, c.Example = spoken(c.Short, name), spoken(c.Long, name), spoken(c.Example, name)
	c.Deprecated = spoken(c.Deprecated, name)
	for _, sub := range c.Commands() {
		nameHelp(sub, name)
	}
}
