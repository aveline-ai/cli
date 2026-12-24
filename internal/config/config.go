// Package config holds the CLI's profiles, the per-repo pointer and
// the small state files (cursors, handshake notes).
//
// The config file is config.toml in the CLI's folder: $AVELINE_CONFIG_DIR
// when set (to keep two CLIs, or two setups, apart on purpose), else
// $XDG_CONFIG_HOME/aveline, else ~/.config/aveline. It is written with
// mode 0600 (it holds agent keys):
//
//	default = "acme"
//
//	[profiles.acme]
//	api_url   = "https://aveline.example.com"
//	workspace = "acme"
//	token     = "wsa_..."
//
// A project's repository may carry a checked-in pointer, `.aveline`
// (TOML, never a key), naming the profile or the instance and workspace:
//
//	profile = "acme"
//	# or
//	api_url   = "https://aveline.example.com"
//	workspace = "acme"
//
// Which profile a run uses, first match wins:
//
//  1. --profile NAME
//  2. $AVELINE_PROFILE
//  3. the nearest `.aveline` from the working directory up (a profile
//     name, or the saved profile with that api_url and workspace)
//  4. the config's `default`
//
// Then --api-url / $AVELINE_API_URL, --workspace / $AVELINE_WORKSPACE and
// $AVELINE_TOKEN override that profile's fields one by one (so CI can run
// with the environment alone, no file at all).
//
// The old CLI (0.x, for Aveline v1) uses the same path in another format
// (top-level api_url, token and workspace; no [profiles]). Save never
// overwrites such a file: it moves it aside first, to config.v0.toml in
// the same folder (mode 0600), so the old CLI's address and key are kept.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// Profile is one agent's login: an instance, a workspace and its key.
type Profile struct {
	APIURL    string `toml:"api_url,omitempty"`
	Workspace string `toml:"workspace,omitempty"`
	Token     string `toml:"token,omitempty"`
}

// Config is the config file.
type Config struct {
	Default  string             `toml:"default,omitempty"`
	Profiles map[string]Profile `toml:"profiles,omitempty"`
}

// Pointer is a repository's `.aveline` file.
type Pointer struct {
	Profile   string `toml:"profile,omitempty"`
	APIURL    string `toml:"api_url,omitempty"`
	Workspace string `toml:"workspace,omitempty"`
	Path      string `toml:"-"`
}

// PointerFile is the name of the per-repo pointer.
const PointerFile = ".aveline"

var profileName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// ValidProfileName says whether a name may name a profile.
func ValidProfileName(name string) bool { return profileName.MatchString(name) }

// Dir is the CLI's config directory: $AVELINE_CONFIG_DIR, else
// $XDG_CONFIG_HOME/aveline, else ~/.config/aveline.
func Dir() (string, error) {
	if d := os.Getenv("AVELINE_CONFIG_DIR"); d != "" {
		return d, nil
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "aveline"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}
	return filepath.Join(home, ".config", "aveline"), nil
}

// Path is the config file's path (it need not exist).
func Path() (string, error) {
	d, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "config.toml"), nil
}

// Load reads the config file; a missing file is an empty config.
func Load() (Config, error) {
	p, err := Path()
	if err != nil {
		return Config{}, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return Config{Profiles: map[string]Profile{}}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("reading %s: %w", p, err)
	}
	var c Config
	if err := toml.Unmarshal(data, &c); err != nil {
		return Config{}, fmt.Errorf("parsing %s: %w", p, err)
	}
	if c.Profiles == nil {
		c.Profiles = map[string]Profile{}
	}
	return c, nil
}

// OldName is the file a 0.x CLI's config is moved to, beside config.toml.
const OldName = "config.v0.toml"

// Save writes the config file, mode 0600, its directory 0700. When the
// file there is the old CLI's (IsOldFormat), it is first moved aside,
// unread beyond its keys' names, and its new path is returned (else "");
// the caller says so in one line.
func Save(c Config) (keptOld string, err error) {
	p, err := Path()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", fmt.Errorf("creating config dir: %w", err)
	}
	keptOld, err = keepOld(p)
	if err != nil {
		return "", err
	}
	tmp := p + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return keptOld, fmt.Errorf("opening %s: %w", tmp, err)
	}
	if err := toml.NewEncoder(f).Encode(c); err != nil {
		f.Close()
		return keptOld, fmt.Errorf("encoding config: %w", err)
	}
	if err := f.Close(); err != nil {
		return keptOld, err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return keptOld, err
	}
	return keptOld, os.Rename(tmp, p)
}

// keepOld moves an old CLI's file at p aside (config.v0.toml, or
// config.v0.N.toml when that is taken: never over another file), mode
// 0600. The path it went to, or "" when p is missing or not the old
// CLI's.
func keepOld(p string) (string, error) {
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", p, err)
	}
	if !IsOldFormat(data) {
		return "", nil
	}
	dir := filepath.Dir(p)
	dest := filepath.Join(dir, OldName)
	for n := 1; ; n++ {
		if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
			break
		}
		dest = filepath.Join(dir, fmt.Sprintf("config.v0.%d.toml", n))
	}
	if err := os.Rename(p, dest); err != nil {
		return "", fmt.Errorf("keeping the old CLI's config: %w", err)
	}
	if err := os.Chmod(dest, 0o600); err != nil {
		return dest, err
	}
	return dest, nil
}

// IsOldFormat says whether a config file is the 0.x CLI's: no
// [profiles] table, and at least one of its top-level keys (api_url,
// token, workspace).
func IsOldFormat(data []byte) bool {
	var raw map[string]any
	if err := toml.Unmarshal(data, &raw); err != nil {
		return false
	}
	if _, ok := raw["profiles"]; ok {
		return false
	}
	for _, k := range []string{"api_url", "token", "workspace"} {
		if _, ok := raw[k]; ok {
			return true
		}
	}
	return false
}

// Names lists the saved profiles, sorted.
func (c Config) Names() []string {
	names := make([]string, 0, len(c.Profiles))
	for n := range c.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// FindPointer is the nearest `.aveline` from dir up to the filesystem
// root, or nil.
func FindPointer(dir string) (*Pointer, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	for {
		p := filepath.Join(d, PointerFile)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			data, err := os.ReadFile(p)
			if err != nil {
				return nil, fmt.Errorf("reading %s: %w", p, err)
			}
			ptr, err := parsePointer(p, data)
			if err != nil {
				return nil, err
			}
			return ptr, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return nil, nil
		}
		d = parent
	}
}

// keyMark is how an agent key starts, and keyShape what one looks like
// in any text: the mark, not inside a longer name, then sixteen or
// more of a key's characters. A profile named aws_wsa_x, or a comment
// that says wsa_, is not a key. A .aveline that holds a key's shape
// anywhere is refused, and nothing of the file's text is repeated.
const keyMark = "wsa_"

var keyShape = regexp.MustCompile(`(^|[^A-Za-z0-9_-])wsa_[A-Za-z0-9_-]{16,}`)

// parsePointer reads a .aveline file's text. Its errors never repeat
// the file's text: a file that is not TOML is named with the line the
// reader stopped at only (the text there may be a key), and one that
// holds a key, or a name and password in its address, is refused
// without saying what they are.
func parsePointer(p string, data []byte) (*Pointer, error) {
	holdsKey := fmt.Errorf("%s holds a key: a .aveline file names a profile or an instance and workspace, never a key; remove it", p)
	var ptr Pointer
	if err := toml.Unmarshal(data, &ptr); err != nil {
		if keyShape.Match(data) {
			return nil, holdsKey
		}
		var pe toml.ParseError
		if errors.As(err, &pe) && pe.Position.Line > 0 {
			return nil, fmt.Errorf("%s is not a .aveline file this CLI can read (line %d): it holds one line, profile = \"NAME\", or api_url and workspace", p, pe.Position.Line)
		}
		return nil, fmt.Errorf("%s is not a .aveline file this CLI can read: it holds one line, profile = \"NAME\", or api_url and workspace", p)
	}
	var raw map[string]any
	_ = toml.Unmarshal(data, &raw)
	if _, ok := raw["token"]; ok || keyShape.Match(data) {
		return nil, holdsKey
	}
	// A value that starts as a key does is one, however short.
	for _, v := range raw {
		if s, ok := v.(string); ok && strings.HasPrefix(s, keyMark) {
			return nil, holdsKey
		}
	}
	if ptr.APIURL != "" {
		if u, err := url.Parse(strings.TrimSpace(ptr.APIURL)); err != nil || u.User != nil || strings.Contains(ptr.APIURL, "@") {
			return nil, fmt.Errorf("%s has an api_url that is not a plain address (a name or a password in it, or not an address at all): a .aveline file never holds a credential; remove it", p)
		}
	}
	ptr.Path = p
	return &ptr, nil
}

// Source says where the profile came from.
type Source string

const (
	FromFlag    Source = "--profile"
	FromEnv     Source = "$AVELINE_PROFILE"
	FromPointer Source = ".aveline"
	FromDefault Source = "the default profile"
	FromNone    Source = "the environment alone"
)

// Resolved is the profile a run uses and where it came from.
type Resolved struct {
	Name    string
	Profile Profile
	Source  Source
	Pointer string
}

// Overrides are the per-field overrides (flags first, then environment).
type Overrides struct {
	APIURL    string
	Workspace string
	Token     string
}

// Resolve picks the profile (see the package doc) and applies the
// overrides. An error names what is wrong in a sentence.
func Resolve(c Config, flagProfile string, cwd string, o Overrides) (Resolved, error) {
	var r Resolved
	switch {
	case flagProfile != "":
		r.Name, r.Source = flagProfile, FromFlag
	case os.Getenv("AVELINE_PROFILE") != "":
		r.Name, r.Source = os.Getenv("AVELINE_PROFILE"), FromEnv
	default:
		ptr, err := FindPointer(cwd)
		if err != nil {
			return r, err
		}
		if ptr != nil {
			r.Source, r.Pointer = FromPointer, ptr.Path
			if ptr.Profile != "" {
				r.Name = ptr.Profile
			} else {
				name, ok := c.Match(NormalizeURL(ptr.APIURL), ptr.Workspace)
				if !ok {
					if ptr.APIURL == "" || ptr.Workspace == "" {
						return r, fmt.Errorf("%s names neither a profile nor an api_url and a workspace", ptr.Path)
					}
					return r, fmt.Errorf("%s points at %s workspace %s, and no saved profile is for it. Run: aveline login --api-url %s --workspace %s",
						ptr.Path, NormalizeURL(ptr.APIURL), ptr.Workspace, NormalizeURL(ptr.APIURL), ptr.Workspace)
				}
				r.Name = name
			}
		} else if c.Default != "" {
			r.Name, r.Source = c.Default, FromDefault
		} else {
			r.Source = FromNone
		}
	}
	if r.Name != "" {
		p, ok := c.Profiles[r.Name]
		if !ok {
			return r, fmt.Errorf("no saved profile %q (from %s). Run: aveline login --profile %s --api-url https://<instance> --workspace <slug>", r.Name, r.Source, r.Name)
		}
		r.Profile = p
	}
	if v := firstOf(o.APIURL, os.Getenv("AVELINE_API_URL")); v != "" {
		r.Profile.APIURL = v
	}
	if v := firstOf(o.Workspace, os.Getenv("AVELINE_WORKSPACE")); v != "" {
		r.Profile.Workspace = v
	}
	if v := firstOf(o.Token, os.Getenv("AVELINE_TOKEN")); v != "" {
		r.Profile.Token = v
	}
	r.Profile.APIURL = NormalizeURL(r.Profile.APIURL)
	return r, nil
}

// Match is the saved profile for an instance and workspace.
func (c Config) Match(apiURL, workspace string) (string, bool) {
	for _, n := range c.Names() {
		p := c.Profiles[n]
		if NormalizeURL(p.APIURL) == apiURL && p.Workspace == workspace {
			return n, true
		}
	}
	return "", false
}

func firstOf(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// StateKey is the file name a profile's state files use: its name, or
// for an environment-only run a name from its instance and workspace.
func (r Resolved) StateKey() string {
	if r.Name != "" {
		return r.Name
	}
	clean := regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(r.Profile.APIURL+"-"+r.Profile.Workspace), "-")
	return "env-" + strings.Trim(clean, "-")
}

// ReadState reads a state file (kind: "cursor", "handshake"), or "".
func ReadState(kind, key string) string {
	d, err := Dir()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(d, "state", key+"."+kind))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// WriteState writes a state file, mode 0600.
func WriteState(kind, key, value string) error {
	d, err := Dir()
	if err != nil {
		return err
	}
	dir := filepath.Join(d, "state")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, key+"."+kind), []byte(value+"\n"), 0o600)
}

// ValidateURL checks an instance address: https://host[:port], or
// http:// only for localhost, 127.0.0.1 or [::1]; no path, query or
// credentials. A sentence, or "" when it is fine.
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
// bare host name.
func NormalizeURL(raw string) string {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u != "" && !strings.Contains(u, "://") {
		u = "https://" + u
	}
	return u
}

var workspaceSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,59}$`)

// ValidWorkspace says whether a slug may name a workspace.
func ValidWorkspace(slug string) bool { return workspaceSlug.MatchString(slug) }
