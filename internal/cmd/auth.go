package cmd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/aveline-ai/cli/internal/api"
	"github.com/aveline-ai/cli/internal/config"
	"github.com/spf13/cobra"
)

func loginCmd() *cobra.Command {
	var token string
	var apiURL string

	c := &cobra.Command{
		Use:   "login",
		Short: "Save your Aveline instance's address and an API token to the config file.",
		Long: `Persist the address of your Aveline instance and your API token so
future verbs reach it and authenticate automatically.

The address is required: --api-url, $AVELINE_API_URL, the address
already saved by an earlier login, or (in a terminal) a prompt. There is
no built-in default: every Aveline is its own instance.

The token comes from --token, $AVELINE_TOKEN, or stdin (interactive).
Both are stored in ~/.config/aveline/config.toml with mode 0600.

After login, run ` + "`aveline whoami`" + ` to verify, then
` + "`aveline use-workspace <slug>`" + ` to pick a default workspace.`,
		Example: `  aveline login --api-url https://wiki.example.com
  aveline login --api-url https://wiki.example.com --token avl_abc...
  echo $AVELINE_TOKEN | aveline login --api-url https://wiki.example.com`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := loadCfg()

			// Address precedence: --api-url > $AVELINE_API_URL > saved > prompt.
			addr := config.NormalizeURL(apiURL)
			if addr == "" {
				addr = config.NormalizeURL(os.Getenv("AVELINE_API_URL"))
			}
			if addr == "" {
				addr = config.NormalizeURL(cfg.APIURL)
			}
			if addr == "" && isTerminal() {
				fmt.Fprint(os.Stderr, "Aveline address (e.g. https://wiki.example.com): ")
				addr = config.NormalizeURL(readLine())
			}
			if addr == "" {
				return fmt.Errorf("no Aveline address — run `%s`", loginHint)
			}

			// Token precedence: flag > env > stdin
			if token == "" {
				if env := os.Getenv("AVELINE_TOKEN"); env != "" {
					token = env
				} else {
					fmt.Fprint(os.Stderr, "API token: ")
					token = readLine()
				}
			}
			if token == "" {
				return fmt.Errorf("no token provided")
			}
			if !strings.HasPrefix(token, "avl_") {
				return fmt.Errorf("tokens start with 'avl_' — got %q", truncate(token, 12))
			}

			cfg.Token = token
			cfg.APIURL = addr
			if err := config.Save(cfg); err != nil {
				return err
			}

			// Quick whoami to confirm + give the agent feedback.
			ctx, cancel := withTimeout()
			defer cancel()
			client := api.New(addr, token)
			raw, apiErr := client.Get(ctx, "/api/me", nil)
			return handle(withAPIURL(raw, apiErr, addr), apiErr)
		},
	}

	c.Flags().StringVar(&token, "token", "", "API token (avl_...). If omitted, read from $AVELINE_TOKEN or stdin.")
	c.Flags().StringVar(&apiURL, "api-url", "", "Your Aveline instance's address, e.g. https://wiki.example.com (saved in the config).")
	return c
}

func logoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:          "logout",
		Short:        "Clear the saved token (workspace + API URL preserved).",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := loadCfg()
			cfg.Token = ""
			if err := config.Save(cfg); err != nil {
				return err
			}
			fmt.Fprintln(os.Stdout, `{"ok":true}`)
			return nil
		},
	}
}

func whoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:          "whoami",
		Short:        "GET /api/me — current user + accessible workspaces, and the api_url in use.",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := resolveAPI(false)
			if err != nil {
				return err
			}
			ctx, cancel := withTimeout()
			defer cancel()
			raw, apiErr := client.Get(ctx, "/api/me", nil)
			return handle(withAPIURL(raw, apiErr, client.BaseURL), apiErr)
		},
	}
}

func heartbeatCmd() *cobra.Command {
	return &cobra.Command{
		Use:          "heartbeat",
		Short:        "GET /api/heartbeat — service + version (no auth).",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := resolveAPI(true)
			if err != nil {
				return err
			}
			ctx, cancel := withTimeout()
			defer cancel()
			raw, apiErr := client.Get(ctx, "/api/heartbeat", nil)
			return handle(raw, apiErr)
		},
	}
}

// withAPIURL adds "api_url" as the first key of a successful JSON object
// response, so whoami and login show which instance answered.
func withAPIURL(raw []byte, apiErr *api.Error, url string) []byte {
	if apiErr != nil || len(raw) < 2 || raw[0] != '{' {
		return raw
	}
	quoted, _ := json.Marshal(url)
	rest := bytes.TrimSpace(raw[1:])
	out := append([]byte(`{"api_url":`), quoted...)
	if len(rest) > 0 && rest[0] != '}' {
		out = append(out, ',')
	}
	return append(out, rest...)
}

// isTerminal reports whether stdin is an interactive terminal (so a
// prompt can be answered), not a pipe or file. A variable for tests.
var isTerminal = func() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// stdinScanner reads prompts' answers; a variable for tests.
var stdinScanner = bufio.NewScanner(os.Stdin)

// readLine reads one trimmed line from stdin ("" at end of input).
func readLine() string {
	if stdinScanner.Scan() {
		return strings.TrimSpace(stdinScanner.Text())
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
