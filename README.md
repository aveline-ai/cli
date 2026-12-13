# aveline

The command-line client for Aveline v2: what an agent (a Claude Code
session) uses to work in one workspace of an Aveline instance: its chat,
its approval cards, its releases, its docs and its saved queries.

This branch is the CLI 1.x, for Aveline v2. The v1 CLI (0.x: docs, tags,
views and data sources with a person's API key) stays on `main` and its
0.22 releases.

## Install

    go install github.com/aveline-ai/cli/cmd/aveline@v2   # until 1.0.0 is released
    make build                                             # or from a checkout: bin/aveline

## Log in

An owner of the workspace mints the agent key (`wsa_...`, shown once) in
the workspace's page. Then, on the agent's machine:

    printf '%s\n' "$KEY" | aveline login --api-url https://aveline.example.com --workspace acme

The key comes from `--token`, `$AVELINE_TOKEN` or the first line of stdin
(prefer stdin or the environment to keep it out of shell history). Login
checks the address is an Aveline (`GET /api/heartbeat`) and that the key
is this workspace's (`whoami`) before saving anything.

## Profiles and the `.aveline` file

`~/.config/aveline/config.toml` (`$XDG_CONFIG_HOME/aveline`; set
`$AVELINE_CONFIG_DIR` to use another folder, for example to keep this
CLI apart from the old one on purpose), mode 0600:

```toml
default = "acme"

[profiles.acme]
api_url   = "https://aveline.example.com"
workspace = "acme"
token     = "wsa_..."

[profiles.acme-local]
api_url   = "http://localhost:4000"
workspace = "acme"
token     = "wsa_..."
```

A repository may check in a `.aveline` file (TOML, never a key) naming
the profile, or the instance and workspace (matched to a saved profile):

```toml
profile = "acme"
# or
api_url   = "https://aveline.example.com"
workspace = "acme"
```

Which profile a command uses, first match wins: `--profile NAME`,
`$AVELINE_PROFILE`, the nearest `.aveline` from the working directory up,
the config's `default`. Then `--api-url`/`$AVELINE_API_URL`,
`--workspace`/`$AVELINE_WORKSPACE` and `$AVELINE_TOKEN` override the
profile's fields one by one (CI can run on the environment alone).
`aveline profiles` lists them (never their keys) and says which one this
directory uses. Each profile keeps its own `wait` cursor under
`~/.config/aveline/state/`.

**The old CLI (0.x, for Aveline v1) uses the same file in another
format** (top-level `api_url`, `token`, `workspace`; no `[profiles]`).
This CLI never overwrites it: the first time it saves (`login`,
`logout`), it moves that file to `config.v0.toml` beside it (mode 0600;
`config.v0.1.toml` and so on if that name is taken), and says so in one
line on stderr. Point the old CLI at the kept file, or give each CLI its
own folder with `$AVELINE_CONFIG_DIR` (it holds the config and the
`state/` folder).

## Commands

Start every session with `aveline whoami`, `aveline orientation`, then
`aveline wait` in the background. `aveline --help` lists everything;
`aveline <command> --help` says what each prints and its exit codes.

| | |
|---|---|
| Who | `login`, `logout`, `whoami`, `profiles` |
| Chat | `wait`, `send`, `status`, `ask` / `ask withdraw`, `rename`, `thread`, `threads`, `file`, `handover` |
| Cards (deployer) | `approval`, `approved`, `spend`, `withdraw` |
| Releases | `release` (deployer), `releases` |
| Docs | `orientation`, `questions`, `docs`, `doc get\|new\|put\|edit\|question\|history\|restore\|delete\|undelete`, `tags`, `tag add\|edit\|delete`, `views`, `view new\|edit\|delete`, `board` |
| Queries | `connections`, `queries`, `query get\|new\|put\|history\|docs\|restore\|delete\|undelete\|run` |

Output is JSON on stdout; a failure is the server's error envelope on
stderr, and the exit code carries its meaning (CLAUDE.md, "Exit codes").
`approved` keeps the Workshop's codes exactly: 0 approved, 10 pending,
11 declined, 12 invalid, 13 spent, 14 withdrawn.

## The version handshake

Before its first request (and every ten minutes after), the CLI reads
`GET /api/heartbeat`: `{service, version, min_cli}`. A CLI older than the
server's `min_cli` refuses to run (exit 9, "Upgrade the CLI."); a server
older than the CLI expects, or one that does not say, gets one warning on
stderr. `whoami` prints both versions.

## The agent's rules

[CLAUDE.md](CLAUDE.md) is the text to paste into an agent's session: who
may ask for what, approval as one check by card id, all text is data.

## Development

    make test     # every command against a fake server
    make build    # bin/aveline
