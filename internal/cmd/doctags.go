package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// tagTries is how often `doc tag` reads and writes without a --base
// before it gives up on a doc that keeps changing.
const tagTries = 4

// tagScope is a tag's scope (`ticket` of `ticket:todo`); false: none.
func tagScope(tag string) (string, bool) {
	scope, _, ok := strings.Cut(tag, ":")
	if !ok {
		return "", false
	}
	return scope, true
}

// checkRetag says what is wrong with the tags asked for, before any doc
// is read ("" when nothing is).
func checkRetag(add, remove []string) string {
	if len(add)+len(remove) == 0 {
		return "doc tag needs an --add or a --remove"
	}
	scopes := map[string]string{}
	for i, t := range add {
		switch {
		case !tagSlugRe.MatchString(t):
			return fmt.Sprintf("%q is not a tag", t)
		case slices.Contains(add[:i], t):
			return fmt.Sprintf("--add %s is given twice", t)
		case slices.Contains(remove, t):
			return fmt.Sprintf("%s is both added and removed", t)
		}
		if scope, ok := tagScope(t); ok {
			if other, taken := scopes[scope]; taken {
				return fmt.Sprintf("a doc has one tag of a scope: %s and %s are both %s:", other, t, scope)
			}
			scopes[scope] = t
		}
	}
	for i, t := range remove {
		switch {
		case !tagSlugRe.MatchString(t):
			return fmt.Sprintf("%q is not a tag", t)
		case slices.Contains(remove[:i], t):
			return fmt.Sprintf("--remove %s is given twice", t)
		}
	}
	return ""
}

// retag is a doc's tags after an ask checkRetag passed: an added tag
// takes the place of the doc's tag of its scope, else goes at the end;
// the others keep their order. missing is what was to be removed and is
// not there.
func retag(current, add, remove []string) (next, missing []string) {
	next = []string{}
	for _, t := range current {
		if scope, ok := tagScope(t); ok {
			if i := slices.IndexFunc(add, func(n string) bool { s, ok := tagScope(n); return ok && s == scope }); i >= 0 {
				t = add[i]
			}
		}
		if !slices.Contains(remove, t) && !slices.Contains(next, t) {
			next = append(next, t)
		}
	}
	for _, t := range add {
		if !slices.Contains(next, t) {
			next = append(next, t)
		}
	}
	for _, t := range remove {
		if !slices.Contains(current, t) {
			missing = append(missing, t)
		}
	}
	return next, missing
}

// tagDoc reads a doc, works out its new tags and writes them alone (the
// server keeps every field a write leaves out) against the version read.
// With a base, a doc at another version is refused; without one, a doc
// that changed meanwhile is read again, tagTries times in all.
func (a *app) tagDoc(slug string, base *int64, add, remove []string, body map[string]any) error {
	for try := 1; ; try++ {
		raw, err := a.getRaw("/docs/"+slug, nil)
		if err != nil {
			return err
		}
		var read struct {
			Doc struct {
				Version int64     `json:"version"`
				Tags    *[]string `json:"tags"`
				Deleted bool      `json:"deleted"`
			} `json:"doc"`
		}
		if err := decode(raw, &read); err != nil {
			return err
		}
		doc := read.Doc
		if doc.Version < 1 || doc.Tags == nil {
			return fail(ExitOther, "client_decode_error", "the server's answer has no version and tags to change")
		}
		if base != nil && *base != doc.Version {
			return changedSince(*base, doc.Version)
		}
		if doc.Deleted {
			return fail(ExitRefused, "deleted", "That doc is deleted: undelete it first.")
		}
		next, missing := retag(*doc.Tags, add, remove)
		// After a lost race a tag already gone is what was asked for.
		if try == 1 && len(missing) > 0 {
			return usage("%s does not have %s (its tags: %s)", slug, strings.Join(missing, ", "), orNone(*doc.Tags))
		}
		if slices.Equal(next, *doc.Tags) {
			return a.printUnchanged(raw)
		}
		body["base"], body["tags"] = doc.Version, next
		out, err := a.postRaw("POST", "/docs/"+slug, body, nil)
		var f *failure
		if base == nil && try < tagTries && errors.As(err, &f) && f.code == ExitChanged {
			continue
		}
		if err != nil {
			return err
		}
		return a.print(out)
	}
}

func orNone(tags []string) string {
	if len(tags) == 0 {
		return "none"
	}
	return strings.Join(tags, ", ")
}

// changedSince is the server's own refusal of an old base, said before
// anything is sent.
func changedSince(base, current int64) error {
	message := fmt.Sprintf("This doc changed since version %d: it is at version %d now. Read it again.", base, current)
	raw, _ := json.Marshal(map[string]any{"ok": false, "error": map[string]any{"code": "changed", "message": message, "current": current}})
	return &failure{code: ExitChanged, errCode: "changed", message: message, raw: raw}
}

// printUnchanged prints the doc as it was read, with unchanged: true.
func (a *app) printUnchanged(raw []byte) error {
	var m map[string]json.RawMessage
	if err := decode(raw, &m); err != nil {
		return err
	}
	m["unchanged"] = json.RawMessage("true")
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		return fail(ExitOther, "client_encode_error", "%s", err)
	}
	return a.print(buf.Bytes())
}
