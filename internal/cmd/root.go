// Package cmd hosts all CLI commands. Verbs are FLAT (`edit-comment`
// rather than `comment edit`) because the primary caller is an LLM
// agent and a flat namespace means one `--help` call reveals the
// entire surface area. See README.md and CLAUDE.md for the philosophy.
package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/aveline-ai/cli/internal/api"
	"github.com/aveline-ai/cli/internal/config"
	"github.com/aveline-ai/cli/internal/output"
	"github.com/spf13/cobra"
)

// Globals set from cobra flags / config — re-resolved per command.
var (
	flagAPIURL    string
	flagWorkspace string
	flagHuman     bool
)

// Root returns the root cobra.Command with every verb registered.
func Root(version string) *cobra.Command {
	root := &cobra.Command{
		Use:   "aveline",
		Short: "Aveline CLI",
		Long: `Aveline CLI — a flat-verb command-line client for the Aveline wiki.

Aveline is a structured wiki designed to be written and read by AI
agents. This CLI is the primary surface agents use to interact with
it.

Verbs are FLAT (not nested). One ` + "`aveline --help`" + ` call surfaces
every operation. Each verb has a ` + "`--help`" + ` with examples that match
how an agent would call it.

Output is JSON by default — pass --human for pretty-print. Errors are
written to stderr as the API's machine-readable error envelope; the
process exit code groups them (2 = validation, 3 = auth, 4 = not
found, 1 = network / other).

FIRST, the address: every Aveline is its own instance and this CLI has
no built-in one. ` + "`aveline login --api-url https://<your instance>`" + ` saves it
(and keeps a saved key); --api-url / $AVELINE_API_URL override it per
call. ` + "`aveline whoami`" + ` shows which address answered.

START HERE (agents): run these before anything else —
  aveline guide             how Aveline itself works (read it on a first
                            session in a workspace, or when the person
                            asks how Aveline works)
  aveline get-orientation   how THIS workspace organizes its knowledge
                            (the team's doc wins over the guide)
  aveline contract          every doc block type and edit op, with a
                            valid example (required reading before your
                            first create-doc or edit-doc)

New docs are born PRIVATE and new views land in your personal bucket:
publish deliberately with --visibility workspace / --bucket team.`,
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	// --version also says which Aveline this CLI talks to, and why.
	cobra.AddTemplateFunc("apiURLLine", apiURLLine)
	root.SetVersionTemplate(`{{with .Name}}{{printf "%s " .}}{{end}}{{printf "version %s" .Version}}
{{apiURLLine}}
`)

	root.PersistentFlags().StringVar(&flagAPIURL, "api-url", "", "The Aveline instance to talk to, e.g. https://wiki.example.com (otherwise from $AVELINE_API_URL or the address saved by `aveline login`).")
	root.PersistentFlags().StringVarP(&flagWorkspace, "workspace", "w", "", "Workspace slug to target. Overrides the config's default.")
	root.PersistentFlags().BoolVar(&flagHuman, "human", false, "Pretty-print JSON for humans. Default is the raw API envelope (for agents).")

	// Auth / session
	root.AddCommand(loginCmd())
	root.AddCommand(logoutCmd())
	root.AddCommand(whoamiCmd())
	root.AddCommand(listKeysCmd())
	root.AddCommand(createKeyCmd())
	root.AddCommand(revokeKeyCmd())

	// Workspaces
	root.AddCommand(listWorkspacesCmd())
	root.AddCommand(getWorkspaceCmd())
	root.AddCommand(createWorkspaceCmd())
	root.AddCommand(useWorkspaceCmd())

	// Docs
	root.AddCommand(listDocsCmd())
	root.AddCommand(getDocCmd())
	root.AddCommand(getOrientationCmd())
	root.AddCommand(contractCmd())
	root.AddCommand(guideCmd())
	root.AddCommand(templatesCmd())
	root.AddCommand(createDocCmd())
	root.AddCommand(editDocCmd())
	root.AddCommand(pinDocCmd())
	root.AddCommand(unpinDocCmd())
	root.AddCommand(deleteDocCmd())
	root.AddCommand(restoreDocCmd())
	root.AddCommand(kudosDocCmd())
	root.AddCommand(runBlockCmd())
	root.AddCommand(setDocVisibilityCmd())
	root.AddCommand(shareDocCmd())
	root.AddCommand(unshareDocCmd())
	root.AddCommand(listSharesCmd())

	// Versions
	root.AddCommand(listVersionsCmd())
	root.AddCommand(getVersionCmd())

	// Comments
	root.AddCommand(listCommentsCmd())
	root.AddCommand(createCommentCmd())
	root.AddCommand(replyCommentCmd())
	root.AddCommand(editCommentCmd())
	root.AddCommand(deleteCommentCmd())
	root.AddCommand(undeleteCommentCmd())
	root.AddCommand(resolveCommentCmd())
	root.AddCommand(unresolveCommentCmd())

	// Tags
	root.AddCommand(listTagsCmd())
	root.AddCommand(getTagCmd())
	root.AddCommand(createTagCmd())
	root.AddCommand(editTagCmd())
	root.AddCommand(deleteTagCmd())
	root.AddCommand(restoreTagCmd())

	// Views
	root.AddCommand(createViewCmd())
	root.AddCommand(editViewCmd())
	root.AddCommand(listViewsCmd())
	root.AddCommand(deleteViewCmd())
	root.AddCommand(restoreViewCmd())
	root.AddCommand(pinViewCmd())
	root.AddCommand(unpinViewCmd())
	root.AddCommand(moveViewCmd())

	// View buckets
	root.AddCommand(listBucketsCmd())
	root.AddCommand(createBucketCmd())
	root.AddCommand(setBucketVisibilityCmd())
	root.AddCommand(deleteBucketCmd())
	root.AddCommand(addBucketMemberCmd())
	root.AddCommand(removeBucketMemberCmd())

	// Data sources
	root.AddCommand(createDataSourceCmd())
	root.AddCommand(editDataSourceCmd())
	root.AddCommand(queryDataSourceCmd())
	root.AddCommand(listDataSourcesCmd())
	root.AddCommand(deleteDataSourceCmd())

	// Timeline milestones
	root.AddCommand(createMilestoneCmd())
	root.AddCommand(listMilestonesCmd())
	root.AddCommand(deleteMilestoneCmd())

	// Query catalog
	root.AddCommand(createQueryCmd())
	root.AddCommand(editQueryCmd())
	root.AddCommand(listQueriesCmd())
	root.AddCommand(getQueryCmd())
	root.AddCommand(deleteQueryCmd())
	root.AddCommand(restoreQueryCmd())

	// Team
	root.AddCommand(listMembersCmd())
	root.AddCommand(addMemberCmd())
	root.AddCommand(removeMemberCmd())
	root.AddCommand(getInviteCmd())
	root.AddCommand(revokeInviteCmd())

	// Activity
	root.AddCommand(listEventsCmd())

	// Misc
	root.AddCommand(heartbeatCmd())

	return root
}

// Execute is the main entry point.
func Execute(version string) {
	root := Root(version)
	if err := root.Execute(); err != nil {
		// An API-style error (no address, a rejected key, a bad address)
		// is printed as the usual JSON envelope with its exit code.
		var apiErr *api.Error
		if errors.As(err, &apiErr) {
			os.Exit(output.PrintError(apiErr))
		}
		// Otherwise usually a cobra usage error. Still exit non-zero.
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// ----- Shared helpers used by every verb's RunE ---------------------

// loadCfg reads ~/.config/aveline/config.toml, returning an empty
// config if missing.
func loadCfg() config.Config {
	cfg, _ := config.Load()
	return cfg
}

// loginHint is the one command that points this CLI at an instance. It
// keeps a saved key, so an old login only needs the address.
const loginHint = "aveline login --api-url https://<your instance>"

// noAddress is the error every verb returns when no address is set. It
// is an API-style error (code no_api_url, exit 3 like other "log in
// again" errors) so agents get the usual JSON envelope on stderr.
func noAddress() *api.Error {
	msg := "No Aveline address is configured. Run: " + loginHint
	if loadCfg().Token != "" {
		msg = "Your saved login has no Aveline address (this CLI no longer assumes " + config.OldDefaultAPIURL +
			"). Run: " + loginHint + " (your saved API key is kept)"
	}
	return &api.Error{Code: "no_api_url", Message: msg, HTTPStatus: 401}
}

// resolveURL is the effective API URL for this run, or the no_api_url
// error.
func resolveURL() (string, error) {
	url, src := loadCfg().Resolve(flagAPIURL)
	if src == config.SourceNone {
		return "", noAddress()
	}
	return url, nil
}

// apiURLLine describes the address in use, for --version.
func apiURLLine() string {
	url, src := loadCfg().Resolve(flagAPIURL)
	if src == config.SourceNone {
		return "api_url: not set (run `" + loginHint + "`)"
	}
	return fmt.Sprintf("api_url: %s (from %s)", url, src)
}

// resolveAPI builds an api.Client from config + flags. Most verbs
// need this. unauthenticated=true skips the token check.
func resolveAPI(unauthenticated bool) (*api.Client, error) {
	url, err := resolveURL()
	if err != nil {
		return nil, err
	}
	token := loadCfg().Token
	if !unauthenticated && token == "" {
		return nil, &api.Error{Code: "unauthorized", Message: "Not logged in. Run: aveline login (it asks for your API key)", HTTPStatus: 401}
	}
	return api.New(url, token), nil
}

// resolveWorkspaceSlug returns the workspace slug to use, in order:
// --workspace flag > config > error.
func resolveWorkspaceSlug() (string, error) {
	if flagWorkspace != "" {
		return flagWorkspace, nil
	}
	cfg := loadCfg()
	if cfg.Workspace != "" {
		return cfg.Workspace, nil
	}
	return "", fmt.Errorf("no workspace configured — run `aveline use-workspace <slug>` or pass --workspace=<slug>")
}

// handle runs a request and prints the result. Use this in every RunE
// so success and failure go to the right streams with the right exit
// code. cobra returns nil from RunE and the process exits with the
// code we set via os.Exit on failure.
func handle(raw []byte, err *api.Error) error {
	if err != nil {
		code := output.PrintError(err)
		os.Exit(code)
	}
	if flagHuman {
		return output.PrintHuman(os.Stdout, raw)
	}
	return output.PrintSuccess(raw)
}

// withTimeout gives every call a sane upper bound so a hung server
// can't lock the agent.
func withTimeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 60*time.Second)
}

// fileExists is a tiny helper used by the doc commands when reading
// `--blocks` from a path.
func fileExists(p string) bool {
	if p == "" {
		return false
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return false
	}
	if info, err := os.Stat(abs); err == nil && !info.IsDir() {
		return true
	}
	return false
}
