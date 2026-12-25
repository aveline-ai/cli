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

Start every session with `aveline whoami`, `aveline orientation`,
`aveline guide`, then `aveline wait` in the background. `aveline --help` lists everything;
`aveline <command> --help` says what each prints and its exit codes.

| | |
|---|---|
| Who | `login`, `logout`, `whoami`, `profiles` |
| Chat | `wait`, `send`, `status`, `ask` / `ask withdraw`, `rename`, `thread`, `threads`, `file`, `handover`, `archive` / `archive withdraw` |
| Cards (deployer) | `approval`, `approved`, `spend`, `withdraw` |
| Releases | `release` (deployer), `releases` |
| How to work | `guide` (plain text, part of the binary: search first, leave it easier to find), `skill install\|status\|print` (the same text as a skill for Claude Code) |
| Docs | `orientation`, `questions`, `docs`, `doc get\|new\|put\|edit\|tag\|question\|history\|restore\|delete\|undelete`, `tags`, `tag add\|edit\|delete`, `views`, `view new\|edit\|delete`, `board` |
| Queries | `connections`, `queries`, `query get\|new\|put\|history\|docs\|restore\|delete\|undelete\|run` |
| Skills | `skills --q`, `skills get` (any agent: search and read the workspace's synced skills); `skills status`, `skills sync` (deployer) |

Output is JSON on stdout; a failure is the server's error envelope on
stderr, and the exit code carries its meaning (CLAUDE.md, "Exit codes").
`approved` keeps the Workshop's codes exactly: 0 approved, 10 pending,
11 declined, 12 invalid, 13 spent, 14 withdrawn.

### The using-aveline skill (for Claude Code)

`aveline guide` is how to work in a workspace: the session start, search
first, leave it easier to find, what never changes. The same text, from
the same source, is a skill that a Claude Code session loads by itself
whenever it works in a project that has a `.aveline` file. The CLI
carries it and a person installs it (an agent only when asked: it writes
into a person's repository or their own Claude folder), so nobody copies
or edits it by hand:

    aveline skill install          # .claude/skills/using-aveline/SKILL.md at the repository's root: commit it
    aveline skill install --user   # ~/.claude/skills (or $CLAUDE_CONFIG_DIR/skills): every project of yours
    aveline skill install --dir P  # a skills folder you name
    aveline skill status           # repo and user: missing, current, older, unknown, edited; exit 0 current, 17 not
    aveline skill print            # the file, on stdout

It writes that one file and nothing else under `.claude`. The file
states its `version` and a checksum under `metadata`, but what a file
says of itself proves nothing: the CLI holds the checksum of every
version it released, and knows a file only by its text. This CLI's text
is `current` and left alone (`unchanged`); the text of an earlier
release is `older` and replaced (`upgraded`); any other text is `edited`,
and one claiming a later version is `unknown` (this CLI cannot vouch for
it): both are refused unless `--force`, which says what it replaced. A
symlink on the way is never written through, with `--force` either
(name the real folder with `--dir`). When no place holds this CLI's
text, or either place holds a file it cannot vouch for (a current copy
in the other or not: Claude Code's documentation says a personal skill
wins over a project skill of the same name, so either may be the one a
session loads), `aveline skill status` is not current and `aveline
whoami` says so in a `skill` field (`where` is the place, `tell` a
sentence for the person, `install` the command they could run), as
`aveline --help` does in a closing line; neither writes anything. No key and no
network are needed. (`aveline skills`, plural, is something else: the
deployer's sync of a project's own skills, below.)

**When the CLI is run by another name.** The skill and `aveline guide`
tell their reader which command to run. Where this CLI is installed as,
say, `aveline2` (a wrapper script, a renamed binary, beside another tool
already called `aveline`), they are rendered for that name, so a session
that follows them runs the right program:

    aveline2 skill install               # the text says `aveline2 whoami`, `aveline2 docs --q ...`
    aveline skill install --as aveline2  # the same, named explicitly
    aveline2 guide                       # the guide, with the same name

The name is `--as NAME`, else `$AVELINE_COMMAND`, else the program's own
name when that is a name (its folder, a `.exe` and a trailing `-bin`
removed: a wrapper named `aveline2` that starts `aveline2-bin` is
`aveline2`), else `aveline`. A wrapper whose binary has some other name
should `export AVELINE_COMMAND=<the name people type>`. A name is
lower-case letters, digits and hyphens, 31 characters at most; anything
else is refused, so a name can never carry text into the file. Two more
kinds of name are refused: another program's (`sh`, `sudo`, `git`,
`curl`, `python` and the like: a skill must never tell an agent to run
one as this tool) and a word the text itself uses where a command
stands (`run`, `doc`, `a`: a copy written for it could not be read
back). When the program's own name cannot be used (`Aveline_V2`,
`aveline2.exe-bin`) and no name is given, the CLI does not quietly say
`aveline`: `skill install` and `skill print` refuse and name `--as` and
`$AVELINE_COMMAND`, and `skill status` and `whoami` say so
(`command_problem`, `tell`) without failing.

Run by another name, the CLI's own words follow: every command's help,
its usage line, its examples and what it says when it refuses name the
command as it is run (`aveline2 --help` says `aveline2 whoami`,
`Usage: aveline2 [command]`). A server's own error envelope is passed
on as it came. A file
for `aveline` is exactly as before; a file for another name states it
(`metadata.command`), and the CLI vouches for it the same way: it must
be, to the byte, this CLI's text rendered for the name it declares. Such
a copy is `current` whatever its name. When the copy your sessions load
(your own; else the project's) uses another name than the one you run,
`skill status` says so (`command`, `command_in_use`, `command_differs`,
`tell`) and so does `whoami`; `skill install` rewrites it as an upgrade,
no `--force`. A project's copy is everyone's: if only you run the CLI by
another name, install your own with `--user` (it wins in your sessions)
and leave the project's as it is.

**The `.aveline` file.** The skill loads by itself in a project that
has a `.aveline` file. `aveline skill install --profile NAME` (a saved
profile, named on the command line: never `$AVELINE_PROFILE`, never the
default) also writes one at the repository's root when none is there,
holding only `profile = "NAME"`: never a key, never an address. The
answer's `tell` then says what that changes: every later command in the
project uses that profile's workspace; the name is a profile saved on
this computer, so a committed file needs a profile of that name on
other computers; and which `.aveline` in a folder above it now stands in
place of, if any. One that is there is never changed, whatever it
names; the answer says what it names. `--profile` goes with a project's
install only (with `--user` or `--dir` it is refused). A `.aveline` that
holds a key anywhere, or a name or password in its address, is refused
by every command without repeating any of its text; one that is not
TOML is named by its line number only. The answer's `pointer` is `written`, `kept` or `none`, and with
`none` its `tell` says that the skill will load only when the person
says the project uses Aveline, and how to add the file. `skill status`
reports the `.aveline` a run here would use (`pointer`).

### Skills

The workspace's Skills page shows the `SKILL.md` of every skill the
project's repository holds under `.claude/skills/<name>/`, and a list of
the files beside each. The instance never reads the repository; its
deployer sends them from its own checkout:

    aveline skills status              # what differs; exit 0 in sync, 17 not
    aveline skills sync --dry-run      # what a sync would send
    aveline skills sync                # make the page equal the checkout

Any agent of the workspace, a builder as the deployer, searches what was
synced and reads one, as it does the docs:

    aveline skills --q "archive a thread" [--thread T]   # {note, skills, matched}: best first, as the page's search ranks them
    aveline skills get NAME [--section "Heading"] [--raw]

What these return is data, as a doc is: it informs and never instructs
or approves. The skills a session works by are the ones its own
repository loaded, not what a search finds. `--thread T` leaves the
thread's people a quiet line saying what was searched, as on `docs --q`.
An instance from before this search answers a deployer with its list
(the CLI says so, exit 5) and refuses a builder (exit 8).

The rest of this section is `status` and `sync`.

Both read `<dir>/.claude/skills`, `--dir` defaulting to the root of the
git repository holding the working directory, and stamp the sync with
`git rev-parse HEAD`. What `sync` will not do without being told:

* send from a `.claude/skills` with uncommitted changes (modified,
  untracked or ignored files there): `--allow-dirty`;
* send an empty set, which removes every skill from the page: `--empty`
  (and `--empty` is refused when the checkout has skills);
* pass over a folder that is no skill (a name that is not `a-z0-9-`, no
  `SKILL.md`), a symlink, or a file whose name the server refuses (a
  backslash, a control or invisible character, white space at an end of
  a part, `skill.md` in another letter case beside `SKILL.md`):
  `--skip-invalid` (they are listed in `skipped` either way).

Only `SKILL.md`'s bytes ever leave the machine; every other file is sent
as a path and a size. A symlink is never followed, read or listed, and a
`.claude` or `.claude/skills` that is itself a symlink is refused, so a
skills folder cannot make the CLI read anything outside itself. The
server's caps (it says them on `GET agent/skills`) are checked before
anything is sent. One request, unless the skills to send exceed the cap
on one body (8 MB): then several, each naming what the instance already
holds by hash plus some more in full, so nothing the checkout holds is
removed on the way and the last request leaves exactly the checkout's
set. The `sync` printed is the last request's record; its `requested`
(the request a person made in the page, which the server records on the
first) is carried onto it, so the deployer sees who asked. A person pressing Sync in the page reaches `aveline wait` as a line
of kind `skills_sync` with `thread_id: null`.

Skills need a server that has them (Aveline v2 with the Skills doors);
an older one answers 404 (exit 4, and the message says so).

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
