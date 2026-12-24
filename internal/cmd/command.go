package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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

// validCommand says whether a string may name the command.
func validCommand(name string) bool { return commandRe.MatchString(name) }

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

// commandFrom is the name this CLI is run by, first match wins: --as
// NAME, else $AVELINE_COMMAND (a wrapper script exports it), else the
// name of the program as it was started, else aveline.
//
// The program's own name is only a guess, so it is cleaned and then
// used only when it is a name: the folder goes, a Windows .exe goes,
// and a trailing -bin goes (a wrapper script named X commonly starts a
// binary named X-bin, and X is what the person types). Anything that is
// then not a name (a test binary, a temporary build) is not used. A
// name given with --as or $AVELINE_COMMAND is never cleaned or guessed
// at: one that is not a name is refused.
func commandFrom(flag, env, argv0 string) (name, source string, err error) {
	if flag != "" {
		if !validCommand(flag) {
			return "", "", fmt.Errorf("--as %q is not a command's name: lower-case letters, digits and hyphens, starting with a letter or a digit, 31 at most", flag)
		}
		return flag, commandFromFlag, nil
	}
	if env != "" {
		if !validCommand(env) {
			return "", "", fmt.Errorf("$AVELINE_COMMAND is %q, which is not a command's name: lower-case letters, digits and hyphens, starting with a letter or a digit, 31 at most. Unset it, or pass --as NAME", env)
		}
		return env, commandFromEnv, nil
	}
	if base := argvName(argv0); base != "" {
		return base, commandFromArgv, nil
	}
	return defaultCommand, commandFromDefault, nil
}

// argvName is the program's name as a person would type it, or "".
func argvName(argv0 string) string {
	if argv0 == "" {
		return ""
	}
	base := filepath.Base(strings.ReplaceAll(argv0, `\`, "/"))
	base = strings.TrimSuffix(base, ".exe")
	base = strings.TrimSuffix(base, "-bin")
	if !validCommand(base) {
		return ""
	}
	return base
}

// command is the name in use for this run. With strict, a bad --as or
// $AVELINE_COMMAND is an error; without, the run goes on with the
// program's own name (whoami and the help never fail for it).
func (a *app) command(flag string, strict bool) (name, source string, err error) {
	name, source, err = commandFrom(flag, os.Getenv("AVELINE_COMMAND"), a.argv0)
	if err != nil && !strict {
		name, source, _ = commandFrom("", "", a.argv0)
		return name, source, nil
	}
	return name, source, err
}
