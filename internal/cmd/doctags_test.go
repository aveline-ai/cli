package cmd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRetag(t *testing.T) {
	list := func(s string) []string { return strings.Fields(s) }
	for _, c := range []struct{ name, current, add, remove, want, missing string }{
		{"a tag of a scope takes its place", "ops ticket:todo area:api", "ticket:doing", "", "ops ticket:doing area:api", ""},
		{"a scope the doc lacks goes at the end", "ops", "ticket:todo", "", "ops ticket:todo", ""},
		{"no scope goes at the end", "ops ticket:todo", "urgent", "", "ops ticket:todo urgent", ""},
		{"a plain tag is no scope's", "ticket ticket:todo", "ticket:done", "", "ticket ticket:done", ""},
		{"adding a plain tag leaves the scope of its name", "ticket:todo", "ticket", "", "ticket:todo ticket", ""},
		{"to a doc with none", "", "b a:x", "", "b a:x", ""},
		{"several added, in their order", "a:1 b:1 c", "d b:2 a:2", "", "a:2 b:2 c d", ""},
		{"there already", "ops ticket:todo", "ticket:todo ops", "", "ops ticket:todo", ""},
		{"removed", "ops ticket:todo area:api", "", "ticket:todo", "ops area:api", ""},
		{"the last removed", "ops", "", "ops", "", ""},
		{"the old one named as well keeps the place", "ticket:todo ops", "ticket:doing", "ticket:todo", "ticket:doing ops", ""},
		{"added and another removed", "ops ticket:todo", "ticket:doing", "ops", "ticket:doing", ""},
		{"not there to remove", "ops", "", "urgent ops gone", "", "urgent gone"},
		{"another of the scope is not it", "ticket:todo", "", "ticket:done", "ticket:todo", "ticket:done"},
	} {
		current := list(c.current)
		next, missing := retag(current, list(c.add), list(c.remove))
		assert.Equal(t, list(c.want), next, c.name)
		assert.Equal(t, list(c.missing), append([]string{}, missing...), c.name)
		assert.Equal(t, list(c.current), current, "%s: the doc's own list is untouched", c.name)
	}
}

// docServer is a fake with one doc that has a version and tags: it
// refuses an old base as the server does. race runs before each write.
type docServer struct {
	*fake
	version int
	tags    []string
	deleted bool
	race    func(*docServer)
	writes  int
}

func newDocServer(t *testing.T, version int, tags ...string) *docServer {
	d := &docServer{fake: newFake(t), version: version, tags: tags}
	answer := func() *reply {
		b, _ := json.Marshal(d.tags)
		return &reply{200, fmt.Sprintf(`{"ok":true,"note":"n","doc":{"slug":"fix","body":"a < b","tags":%s,"version":%d,"deleted":%t}}`, b, d.version, d.deleted)}
	}
	d.hook = func(s seen) *reply {
		switch s.Method + " " + s.Path {
		case "GET /docs/fix":
			return answer()
		case "POST /docs/fix":
			d.writes++
			if d.race != nil {
				d.race(d)
			}
			var b struct {
				Base int      `json:"base"`
				Tags []string `json:"tags"`
			}
			if err := json.Unmarshal(s.Body, &b); err != nil {
				return &reply{400, `{"ok":false,"error":{"code":"bad_request","message":"no"}}`}
			}
			if b.Base != d.version {
				return &reply{409, fmt.Sprintf(`{"ok":false,"error":{"code":"changed","message":"It changed.","current":%d}}`, d.version)}
			}
			d.version, d.tags = d.version+1, b.Tags
			return answer()
		}
		return nil
	}
	home(t, d.fake)
	return d
}

func TestDocTagMovesATicket(t *testing.T) {
	d := newDocServer(t, 3, "ops", "ticket:todo", "area:api")
	r := run(t, "doc", "tag", "fix", "--add", "ticket:doing", "--remove", "ops", "--why", "started", "--thread", "7")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, map[string]any{"base": float64(3), "why": "started", "thread": float64(7),
		"tags": []any{"ticket:doing", "area:api"}}, d.lastJSON(), "the tags alone: no body, no title")
	assert.Equal(t, 2, d.count())
	out := jsonOut(t, r)[0]
	assert.Equal(t, float64(4), out["doc"].(map[string]any)["version"])
	assert.NotContains(t, out, "unchanged")

	d.tags = []string{"ops"}
	require.Equal(t, 0, run(t, "doc", "tag", "fix", "--remove", "ops", "--why", "w").code)
	assert.Equal(t, []any{}, d.lastJSON()["tags"], "no tags is a list, never null")
}

func TestDocTagNothingToChange(t *testing.T) {
	d := newDocServer(t, 3, "ticket:doing")
	r := run(t, "doc", "tag", "fix", "--add", "ticket:doing", "--why", "w", "--base", "3")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, 0, d.writes)
	out := jsonOut(t, r)[0]
	assert.Equal(t, true, out["unchanged"])
	assert.Equal(t, true, out["ok"])
	assert.Equal(t, "a < b", out["doc"].(map[string]any)["body"])
	assert.Contains(t, r.stdout, "a < b", "printed as it came")
}

func TestDocTagReadsAgainWhenTheDocChanged(t *testing.T) {
	d := newDocServer(t, 3, "ticket:todo")
	d.race = func(d *docServer) {
		if d.writes == 1 {
			d.version, d.tags = 4, []string{"urgent", "ticket:todo"}
		}
	}
	r := run(t, "doc", "tag", "fix", "--add", "ticket:doing", "--why", "w")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, 2, d.writes)
	assert.Equal(t, []string{"urgent", "ticket:doing"}, d.tags, "the other writer's tag is kept")
	assert.Equal(t, float64(4), d.lastJSON()["base"])

	// The tag to remove went meanwhile: done, not a usage error.
	d = newDocServer(t, 3, "ops", "urgent")
	d.race = func(d *docServer) { d.version, d.tags = 4, []string{"ops"} }
	r = run(t, "doc", "tag", "fix", "--remove", "urgent", "--why", "w")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, 1, d.writes)
	assert.Equal(t, true, jsonOut(t, r)[0]["unchanged"])
}

func TestDocTagGivesUpOnADocThatKeepsChanging(t *testing.T) {
	d := newDocServer(t, 3, "ticket:todo")
	d.race = func(d *docServer) { d.version++ }
	r := run(t, "doc", "tag", "fix", "--add", "ticket:doing", "--why", "w")
	assert.Equal(t, ExitChanged, r.code)
	assert.Equal(t, "changed", errCode(t, r))
	assert.Equal(t, tagTries, d.writes)
	assert.Empty(t, r.stdout)
}

func TestDocTagWithABase(t *testing.T) {
	d := newDocServer(t, 5, "ticket:todo")
	for _, base := range []string{"4", "6"} {
		r := run(t, "doc", "tag", "fix", "--add", "ticket:doing", "--why", "w", "--base", base)
		assert.Equal(t, ExitChanged, r.code, base)
		assert.Equal(t, "changed", errCode(t, r))
		assert.Contains(t, r.stderr, `"current":5`)
		assert.Equal(t, 0, d.writes)
	}
	// A change between the read and the write is refused too, never retried.
	d.race = func(d *docServer) { d.version++ }
	r := run(t, "doc", "tag", "fix", "--add", "ticket:doing", "--why", "w", "--base", "5")
	assert.Equal(t, ExitChanged, r.code)
	assert.Equal(t, 1, d.writes)

	d.race = nil
	require.Equal(t, 0, run(t, "doc", "tag", "fix", "--add", "ticket:doing", "--why", "w", "--base", "6").code)
}

func TestDocTagRefusals(t *testing.T) {
	d := newDocServer(t, 3, "ops")
	for _, args := range [][]string{
		{"fix", "--why", "w"},
		{"fix", "--add", "a"},
		{"--add", "a", "--why", "w"},
		{"Bad Slug", "--add", "a", "--why", "w"},
		{"fix", "--add", "Bad Tag", "--why", "w"},
		{"fix", "--remove", "Bad Tag", "--why", "w"},
		{"fix", "--add", "a", "--remove", "a", "--why", "w"},
		{"fix", "--add", "a", "--add", "a", "--why", "w"},
		{"fix", "--remove", "a", "--remove", "a", "--why", "w"},
		{"fix", "--add", "ticket:todo", "--add", "ticket:doing", "--why", "w"},
		{"fix", "--add", "a", "--why", "w", "--base", ""},
		{"fix", "--add", "a", "--why", "w", "--base", "x"},
		{"fix", "--add", "a", "--why", "w", "--thread", "x"},
	} {
		r := run(t, append([]string{"doc", "tag"}, args...)...)
		assert.Equal(t, ExitUsage, r.code, "%v", args)
		assert.Equal(t, "usage", errCode(t, r), "%v", args)
	}
	assert.Equal(t, 0, d.count(), "all said before any request")

	r := run(t, "doc", "tag", "fix", "--remove", "urgent", "--add", "a", "--why", "w")
	assert.Equal(t, ExitUsage, r.code)
	assert.Contains(t, r.stderr, "fix does not have urgent (its tags: ops)")
	assert.Equal(t, 0, d.writes)

	d.deleted = true
	r = run(t, "doc", "tag", "fix", "--add", "a", "--why", "w")
	assert.Equal(t, ExitRefused, r.code)
	assert.Equal(t, "deleted", errCode(t, r))
	assert.Equal(t, 0, d.writes)

	assert.Equal(t, ExitNotFound, run(t, "doc", "tag", "nothing", "--add", "a", "--why", "w").code)

	// The server's own refusal, as it says it; not retried.
	f := newFake(t).
		on("GET /docs/fix", 200, `{"ok":true,"doc":{"version":3,"tags":[]}}`).
		on("POST /docs/fix", 422, `{"ok":false,"error":{"code":"validation_failed","message":"No tag named a: make it under Tags first."}}`)
	home(t, f)
	r = run(t, "doc", "tag", "fix", "--add", "a", "--why", "w")
	assert.Equal(t, ExitRefused, r.code)
	assert.Contains(t, r.stderr, "No tag named a")
	assert.Equal(t, 2, f.count())

	// An answer without a version or tags is never written from.
	f = newFake(t).on("GET /docs/fix", 200, `{"ok":true,"doc":{"version":3}}`)
	home(t, f)
	assert.Equal(t, ExitOther, run(t, "doc", "tag", "fix", "--add", "a", "--why", "w").code)
	assert.Equal(t, 1, f.count())
}
