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
		Short: "Point the CLI at your Aveline instance and save your API key.",
		Long: `Save the address of your Aveline instance and your API key so future
verbs reach it and authenticate automatically.

The address is required: --api-url, $AVELINE_API_URL, the address
already saved, or (in a terminal) a prompt. There is no built-in
default: every Aveline is its own instance. It must be https://, or
http:// for localhost only.

The key comes from --token, $AVELINE_TOKEN, the key already saved, or
(when none is saved) a prompt. So a login from an older CLI that has a
key but no address is fixed with just:

  aveline login --api-url https://<your instance>

Before saving, login checks the address is an Aveline (its heartbeat)
and that the key works there (whoami), then prints who you are and the
workspaces you see. Nothing is saved if either check fails. Both are
stored in ~/.config/aveline/config.toml with mode 0600.`,
		Example: `  aveline login --api-url https://wiki.example.com          # keeps a saved key, or asks for one
  aveline login --api-url https://wiki.example.com --token avl_abc...
  echo $AVELINE_TOKEN | aveline login --api-url https://wiki.example.com`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := loadCfg()

			// Address: --api-url > $AVELINE_API_URL > saved > prompt.
			addr := config.NormalizeURL(apiURL)
			if addr == "" {
				addr = config.NormalizeURL(flagAPIURL)
			}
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
				return noAddress()
			}
			if problem := config.ValidateURL(addr); problem != "" {
				return &api.Error{Code: "invalid_api_url", Message: problem + ". Run: " + loginHint, HTTPStatus: 422}
			}

			// Key: --token > $AVELINE_TOKEN > saved > prompt.
			if token == "" {
				token = os.Getenv("AVELINE_TOKEN")
			}
			if token == "" {
				token = cfg.Token
			}
			if token == "" {
				fmt.Fprint(os.Stderr, "API token: ")
				token = readLine()
			}
			if token == "" {
				return &api.Error{Code: "validation_failed", Message: "No API key: pass --token, set $AVELINE_TOKEN, or paste it at the prompt.", HTTPStatus: 422}
			}
			if !strings.HasPrefix(token, "avl_") {
				return &api.Error{Code: "validation_failed", Message: fmt.Sprintf("API keys start with 'avl_' — got %q", truncate(token, 12)), HTTPStatus: 422}
			}

			// Is it an Aveline, and does the key work there?
			ctx, cancel := withTimeout()
			defer cancel()
			client := api.New(addr, token)
			beat, apiErr := client.Get(ctx, "/api/heartbeat", nil)
			var hb struct {
				Service string `json:"service"`
			}
			if apiErr != nil || json.Unmarshal(beat, &hb) != nil || hb.Service != "aveline" {
				return &api.Error{Code: "not_aveline", Message: fmt.Sprintf("%s did not answer as an Aveline instance (GET /api/heartbeat). Check the address. Run: %s", addr, loginHint)}
			}
			me, apiErr := client.Get(ctx, "/api/me", nil)
			if apiErr != nil {
				if apiErr.HTTPStatus == 401 || apiErr.HTTPStatus == 403 {
					apiErr.Message = fmt.Sprintf("%s rejected this API key (%s). Mint one in that instance under Settings, API keys, then run: aveline login --api-url %s --token avl_...", addr, apiErr.Message, addr)
				}
				return apiErr
			}

			cfg.Token = token
			cfg.APIURL = addr
			if err := config.Save(cfg); err != nil {
				return err
			}
			return handle(withAPIURL(me, nil, addr), nil)
		},
	}

	c.Flags().StringVar(&token, "token", "", "API key (avl_...). If omitted: $AVELINE_TOKEN, the saved key, or a prompt.")
	c.Flags().StringVar(&apiURL, "api-url", "", "Your Aveline instance's address, e.g. https://wiki.example.com (checked, then saved).")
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
