package cmd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/aveline-ai/cli/internal/api"
	"github.com/aveline-ai/cli/internal/config"
	"github.com/spf13/cobra"
)

var agentKey = regexp.MustCompile(`^wsa_[A-Za-z0-9_-]{43}$`)

func (a *app) loginCmd() *cobra.Command {
	var token string
	var makeDefault bool
	c := &cobra.Command{
		Use:   "login --api-url https://<instance> --workspace <slug> [--token wsa_...] [--profile NAME]",
		Short: "Save an agent key for one workspace of an instance, as a profile.",
		Long: `Save an agent key (wsa_...) for one workspace of one Aveline instance, as
a named profile (default name: the workspace's slug).

The key comes from --token, $AVELINE_TOKEN, or the first line of stdin;
it is never an argument you should leave in a shell history: prefer
stdin or the environment. Before saving, login checks that the address is
an Aveline (GET /api/heartbeat, which also says the oldest CLI it accepts)
and that the key is this workspace's (whoami). Nothing is saved if either
fails. The first profile saved becomes the default (--default makes this
one the default). The config file is ~/.config/aveline/config.toml
($XDG_CONFIG_HOME/aveline; $AVELINE_CONFIG_DIR overrides the folder),
mode 0600. A file there in the old CLI's (0.x) format is never
overwritten: it is moved to config.v0.toml beside it, and one line on
stderr says so. A new key starts its profile's wait cursor afresh.

Prints whoami's answer and {profile}. Exits 2 (usage), 4 (the key is not
this workspace's, or the workspace is not there), 6 (network), 9 (this
CLI is too old for the server).`,
		Example: `  printf '%s\n' "$KEY" | aveline login --api-url https://aveline.example.com --workspace acme
  AVELINE_TOKEN=wsa_... aveline login --api-url http://localhost:4782 --workspace acme --profile acme-local`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			addr := config.NormalizeURL(firstNonEmpty(a.apiURL, os.Getenv("AVELINE_API_URL")))
			work := firstNonEmpty(a.work, os.Getenv("AVELINE_WORKSPACE"))
			if addr == "" || work == "" {
				return usage("login needs --api-url https://<instance> and --workspace <slug>")
			}
			if problem := config.ValidateURL(addr); problem != "" {
				return usage("%s", problem)
			}
			if !config.ValidWorkspace(work) {
				return usage("%q is not a workspace's slug", work)
			}
			name := firstNonEmpty(a.profile, work)
			if !config.ValidProfileName(name) {
				return usage("%q is not a profile name (lowercase letters, digits, - and _, 40 at most)", name)
			}
			key := firstNonEmpty(token, os.Getenv("AVELINE_TOKEN"))
			if key == "" {
				if f, ok := a.stdin.(*os.File); ok {
					if info, err := f.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
						fmt.Fprint(a.stderr, "Agent key (wsa_...): ")
					}
				}
				line, _ := bufio.NewReader(a.stdin).ReadString('\n')
				key = strings.TrimSpace(line)
			}
			if !agentKey.MatchString(key) {
				return usage("an agent key is wsa_ and 43 more characters (the key shown once when it was minted)")
			}

			a.resolved = config.Resolved{Name: name, Profile: config.Profile{APIURL: addr, Workspace: work, Token: key}}
			a.client = api.New(addr, work, key, "aveline-cli/"+a.version)
			if err := a.handshake(true); err != nil {
				return err
			}
			raw, err := a.getRaw("/whoami", nil)
			if err != nil {
				return err
			}

			cfg, lerr := config.Load()
			if lerr != nil {
				return fail(ExitUsage, "config", "%s", lerr)
			}
			cfg.Profiles[name] = a.resolved.Profile
			if cfg.Default == "" || makeDefault {
				cfg.Default = name
			}
			if err := a.save(cfg); err != nil {
				return fail(ExitOther, "config", "%s", err)
			}
			_ = config.WriteState("cursor", name, "")
			return a.printWhoami(raw, string(config.FromFlag))
		},
	}
	c.Flags().StringVar(&token, "token", "", "The agent key (else $AVELINE_TOKEN, else the first line of stdin).")
	c.Flags().BoolVar(&makeDefault, "default", false, "Make this profile the default.")
	return c
}

func (a *app) logoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout [--profile NAME]",
		Short: "Forget a profile (its key, its cursor). The key itself stays valid until an owner rotates it.",
		Long: `Forget a saved profile: its key and its state files. The key is still
valid on the server until an owner rotates it in the workspace's page.
Prints {ok, profile}. Exits 2 when there is no such profile.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return fail(ExitUsage, "config", "%s", err)
			}
			r, err := config.Resolve(cfg, a.profile, a.cwd, config.Overrides{})
			if err != nil || r.Name == "" {
				return usage("no profile to forget (name one with --profile)")
			}
			delete(cfg.Profiles, r.Name)
			if cfg.Default == r.Name {
				cfg.Default = ""
			}
			if err := a.save(cfg); err != nil {
				return fail(ExitOther, "config", "%s", err)
			}
			_ = config.WriteState("cursor", r.Name, "")
			out, _ := json.Marshal(map[string]any{"ok": true, "profile": r.Name})
			return a.print(out)
		},
	}
}

func (a *app) whoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Which instance, workspace and agent this is (run it first).",
		Long: `The server's whoami, with what this CLI adds:

  {ok, agent: {id, name, kind}, works_for, workspace: {id, slug},
   key: {id, kind, minted_by}, server: {version, min_cli},
   instance, profile, profile_source, cli: {version}}

and, only when Claude Code has no using-aveline skill of this CLI's
here (in this repository's .claude/skills or in your own), or has one
this CLI cannot vouch for in either place (a current copy in the other
or not), or the copy your sessions load calls the command by another
name than the one this CLI is run by here, skill: {state,
installed_version, version, path, where, reason, command,
command_in_use, command_problem, install, tell}. where is "repo" or "user": the place
spoken of; command is the name that copy uses for this CLI and
command_in_use the one it is run by (aveline skill --help);
command_problem, when present, says the program's own name could not
be used as the command's name, so the text may name another program. It is plain data: tell is a sentence for the person, and install
the command a person could run. Installing
writes into their repository or their own Claude folder, so do not run
it unless they ask. Nothing is written, and whoami never fails for it.

agent.kind is "deployer" (the one agent that ships: cards, approved,
spend, withdraw, release) or "builder" (builds and hands over; refused
every deployer door, exit 8). works_for is a builder's person;
key.minted_by who minted the key. Exits 3 (no key), 4 (the key is not
this workspace's: revoked, rotated, another workspace's), 6, 9.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.ready(); err != nil {
				return err
			}
			raw, err := a.getRaw("/whoami", nil)
			if err != nil {
				return err
			}
			return a.printWhoami(raw, string(a.resolved.Source))
		},
	}
}

func (a *app) printWhoami(raw []byte, source string) error {
	var m map[string]any
	if err := decode(raw, &m); err != nil {
		return err
	}
	m["instance"] = a.resolved.Profile.APIURL
	m["profile"] = a.resolved.Name
	m["profile_source"] = source
	if a.resolved.Pointer != "" {
		m["pointer"] = a.resolved.Pointer
	}
	m["cli"] = map[string]any{"version": a.version}
	name, _, problem, _ := a.command("", false)
	if advice, wanted := skillWanted(a.cwd, name); wanted {
		f := advice.found
		skill := map[string]any{
			"state": f.State, "installed_version": f.Installed, "version": f.Version, "path": f.Path,
			"where": advice.where, "install": advice.install, "tell": advice.tell,
		}
		if f.Reason != "" {
			skill["reason"] = f.Reason
		}
		if f.Command != "" {
			skill["command"], skill["command_in_use"] = f.Command, name
		}
		m["skill"] = skill
	}
	if problem != "" {
		// The name could not be known: said for the person, whatever
		// else is said of the skill, and never a failure.
		skill, _ := m["skill"].(map[string]any)
		if skill == nil {
			skill = map[string]any{"version": skillVersion}
		}
		skill["command_problem"] = problem
		if tell, _ := skill["tell"].(string); tell != "" {
			skill["tell"] = problem + " " + tell
		} else {
			skill["tell"] = problem + " Tell the person."
		}
		m["skill"] = skill
	}
	out, _ := json.Marshal(m)
	return a.print(out)
}

func (a *app) profilesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "profiles",
		Short: "The saved profiles (never their keys), and which one this directory uses.",
		Long: `{ok, default, current, current_source, profiles: [{name, api_url, workspace}]}.
current is the profile a command run here would use (see aveline --help:
--profile, $AVELINE_PROFILE, .aveline, the default). Keys are never printed.
Exits 0, or 2 when the config file cannot be read.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return fail(ExitUsage, "config", "%s", err)
			}
			list := []map[string]string{}
			for _, n := range cfg.Names() {
				p := cfg.Profiles[n]
				list = append(list, map[string]string{"name": n, "api_url": p.APIURL, "workspace": p.Workspace})
			}
			out := map[string]any{"ok": true, "default": cfg.Default, "profiles": list}
			if r, err := config.Resolve(cfg, a.profile, a.cwd, config.Overrides{}); err == nil {
				out["current"], out["current_source"] = r.Name, string(r.Source)
			} else {
				out["current"], out["current_error"] = nil, err.Error()
			}
			b, _ := json.Marshal(out)
			return a.print(b)
		},
	}
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// save writes the config, and says in one line on stderr where an old
// CLI's file went if it had to be moved aside (never its contents).
func (a *app) save(cfg config.Config) error {
	kept, err := config.Save(cfg)
	if kept != "" {
		fmt.Fprintf(a.stderr, "aveline: the old aveline CLI's (0.x) settings were kept in %s; this CLI writes its own config.toml.\n", kept)
	}
	return err
}
