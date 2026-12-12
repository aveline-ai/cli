package cmd

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aveline-ai/cli/internal/config"
)

// MinServer is the oldest server this CLI expects: older ones get one
// warning (a door it uses may be missing there).
const MinServer = "2.0.0-dev"

// handshakeEvery is how long a profile's handshake answer is kept.
const handshakeEvery = 10 * time.Minute

// handshake asks the server (GET /api/heartbeat) for its version and
// the oldest CLI it accepts, at most every ten minutes a profile (or
// always, `force`): a CLI too old for it ends the run (exit 9); a server
// older than this CLI expects, or one that does not say, is warned about
// once a profile on stderr.
func (a *app) handshake(force bool) error {
	key := a.resolved.StateKey()
	state := config.ReadState("handshake", key)
	parts := strings.Split(state, "|")
	fresh := false
	if len(parts) == 5 {
		if at, err := strconv.ParseInt(parts[0], 10, 64); err == nil && time.Since(time.Unix(at, 0)) < handshakeEvery && parts[4] == a.version {
			fresh = true
		}
	}
	server, minCLI, warned := "", "", "0"
	if len(parts) == 5 {
		server, minCLI, warned = parts[1], parts[2], parts[3]
	}
	if force || !fresh {
		c, cancel := ctx()
		defer cancel()
		raw, e := a.client.Get(c, "/api/heartbeat", nil)
		server, minCLI = "", ""
		if e == nil {
			var hb struct {
				Service string `json:"service"`
				Version string `json:"version"`
				MinCLI  string `json:"min_cli"`
			}
			if json.Unmarshal(raw, &hb) == nil && hb.Service == "aveline" {
				server, minCLI = hb.Version, hb.MinCLI
			}
		}
		_ = config.WriteState("handshake", key, strings.Join([]string{fmt.Sprint(time.Now().Unix()), server, minCLI, warned, a.version}, "|"))
	}
	if minCLI != "" && compareVersions(a.version, minCLI) < 0 {
		return fail(ExitTooOld, "cli_too_old", "This aveline CLI is %s; %s accepts %s or later. Upgrade the CLI.", a.version, a.resolved.Profile.APIURL, minCLI)
	}
	if warned == "0" && (server == "" || compareVersions(server, MinServer) < 0) {
		if server == "" {
			fmt.Fprintf(a.stderr, "aveline: warning: %s does not say its version (no /api/heartbeat handshake): it may be older than this CLI expects (%s).\n", a.resolved.Profile.APIURL, MinServer)
		} else {
			fmt.Fprintf(a.stderr, "aveline: warning: %s runs Aveline %s; this CLI expects %s or later: some commands may be missing there.\n", a.resolved.Profile.APIURL, server, MinServer)
		}
		_ = config.WriteState("handshake", key, strings.Join([]string{fmt.Sprint(time.Now().Unix()), server, minCLI, "1", a.version}, "|"))
	}
	return nil
}

var semver = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?`)

// compareVersions compares two semvers (a pre-release is older than
// its release: 1.0.0-dev < 1.0.0). Anything unparseable counts as
// 0.0.0 ("dev" builds compare as the oldest).
func compareVersions(a, b string) int {
	pa, pb := parseVersion(a), parseVersion(b)
	for i := 0; i < 3; i++ {
		if pa.n[i] != pb.n[i] {
			if pa.n[i] < pb.n[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case pa.pre == pb.pre:
		return 0
	case pa.pre == "":
		return 1
	case pb.pre == "":
		return -1
	case pa.pre < pb.pre:
		return -1
	default:
		return 1
	}
}

type version struct {
	n   [3]int
	pre string
}

func parseVersion(s string) version {
	m := semver.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return version{pre: "0"}
	}
	var v version
	for i := 0; i < 3; i++ {
		v.n[i], _ = strconv.Atoi(m[i+1])
	}
	v.pre = m[4]
	return v
}

func urlValues(m map[string]string) url.Values {
	if len(m) == 0 {
		return nil
	}
	q := url.Values{}
	for k, v := range m {
		if v != "" {
			q.Set(k, v)
		}
	}
	return q
}
