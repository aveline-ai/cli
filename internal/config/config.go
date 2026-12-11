// Package config loads and persists the aveline CLI config file.
//
// Resolution order for the config path:
//
//  1. $XDG_CONFIG_HOME/aveline/config.toml
//  2. $HOME/.config/aveline/config.toml
//
// The file is written with 0600 permissions because it holds a bearer token.
//
// Effective settings combine the on-disk config with environment + flag
// overrides via Resolve.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// OldDefaultAPIURL is the address CLIs before v0.22 used when none was
// saved. It is never used now; it is only named in the message that tells
// an old login to save its instance's address.
const OldDefaultAPIURL = "https://app.aveline.ai"

// Source says where the effective API URL came from.
type Source string

const (
	SourceFlag   Source = "flag"
	SourceEnv    Source = "env"
	SourceConfig Source = "config"
	SourceNone   Source = "not set"
)

// Config is the on-disk shape of ~/.config/aveline/config.toml.
type Config struct {
	APIURL    string `toml:"api_url,omitempty"`
	Token     string `toml:"token,omitempty"`
	Workspace string `toml:"workspace,omitempty"`
}

// Path returns the resolved absolute path to the config file. It does not
// require the file to exist.
func Path() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "aveline", "config.toml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}
	return filepath.Join(home, ".config", "aveline", "config.toml"), nil
}

// Load reads the config file. A missing file is not an error — an empty
// Config is returned.
func Load() (Config, error) {
	p, err := Path()
	if err != nil {
		return Config{}, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, nil
		}
		return Config{}, fmt.Errorf("reading %s: %w", p, err)
	}
	var c Config
	if err := toml.Unmarshal(data, &c); err != nil {
		return Config{}, fmt.Errorf("parsing %s: %w", p, err)
	}
	return c, nil
}

// Save writes the config file with 0600 permissions, creating the parent
// directory if necessary.
func Save(c Config) error {
	p, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return fmt.Errorf("creating config dir: %w", err)
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("opening %s: %w", p, err)
	}
	defer f.Close()
	enc := toml.NewEncoder(f)
	if err := enc.Encode(c); err != nil {
		return fmt.Errorf("encoding config: %w", err)
	}
	return nil
}

// Resolve produces the effective API URL and where it came from, given
// precedence: flag > AVELINE_API_URL > config. There is no built-in
// default: without an address it returns "" and SourceNone.
func (c Config) Resolve(flagAPIURL string) (string, Source) {
	if flagAPIURL != "" {
		return NormalizeURL(flagAPIURL), SourceFlag
	}
	if env := os.Getenv("AVELINE_API_URL"); env != "" {
		return NormalizeURL(env), SourceEnv
	}
	if c.APIURL != "" {
		return NormalizeURL(c.APIURL), SourceConfig
	}
	return "", SourceNone
}

// ValidateURL checks an instance address's shape: https://host[:port],
// or http:// only for localhost, 127.0.0.1 or [::1]; no path, query or
// credentials. It returns a sentence for a person, or "" when it is fine.
func ValidateURL(u string) string {
	parsed, err := url.Parse(u)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" {
		return fmt.Sprintf("%q is not an address; expected https://your-instance.example.com", u)
	}
	if parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Sprintf("%q should be just the instance's address, e.g. https://%s", u, parsed.Host)
	}
	switch parsed.Scheme {
	case "https":
		return ""
	case "http":
		switch parsed.Hostname() {
		case "localhost", "127.0.0.1", "::1":
			return ""
		}
		return fmt.Sprintf("%q uses http; use https (http is only for localhost)", u)
	default:
		return fmt.Sprintf("%q must start with https://", u)
	}
}

// NormalizeURL trims spaces and trailing slashes and adds https:// to a
// bare host name ("wiki.example.com" -> "https://wiki.example.com").
func NormalizeURL(raw string) string {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u != "" && !strings.Contains(u, "://") {
		u = "https://" + u
	}
	return u
}
