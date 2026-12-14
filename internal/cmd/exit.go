package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/aveline-ai/cli/internal/api"
)

// The exit codes (docs/agents.md, and `aveline --help`). The approval
// check's are the Workshop's exactly; the agent rules branch on them.
const (
	ExitOK         = 0
	ExitOther      = 1  // an unexpected failure of the CLI itself
	ExitUsage      = 2  // a bad or missing flag or argument, a bad address
	ExitNoKey      = 3  // no key for this profile: aveline login
	ExitNotFound   = 4  // 404: a wrong, revoked or rotated key, another workspace, or nothing there
	ExitRefused    = 5  // the request was refused (4xx; its message on stderr)
	ExitNetwork    = 6  // the network or the server failed after the retries
	ExitImage      = 7  // an image that is missing, not a file, unreadable, over 6 MB, or 24 MB together
	ExitKind       = 8  // 403: refused for this agent's kind (a builder at a deployer's door)
	ExitTooOld     = 9  // this CLI is older than the server accepts: upgrade it
	ExitApproved   = 0  // approved: an owner's tap, not spent, not withdrawn
	ExitPending    = 10 // approved: pending
	ExitDeclined   = 11 // approved: declined
	ExitInvalid    = 12 // approved: not this card or ref, or an answer of any other shape
	ExitSpent      = 13 // approved: used once already
	ExitWithdrawn  = 14 // approved: withdrawn
	ExitNamed      = 15 // rename: a person named the thread; theirs stands
	ExitQueriesOff = 16 // query run: the guard refused the connection's login
	ExitOutOfSync  = 17 // skills status: the checkout's skills differ from the instance's
	ExitChanged    = 19 // a doc or query changed since the version you read (--base)
)

// failure is what a command returns to end the run with a code.
type failure struct {
	code    int
	errCode string
	message string
	raw     []byte
	silent  bool // the answer is on stdout already (approved's word)
}

func (f *failure) Error() string { return f.message }

func usage(format string, args ...any) error {
	return &failure{code: ExitUsage, errCode: "usage", message: fmt.Sprintf(format, args...)}
}

func fail(code int, errCode, format string, args ...any) error {
	return &failure{code: code, errCode: errCode, message: fmt.Sprintf(format, args...)}
}

// refused maps an API error to its exit code. `conflicts` names the 409
// codes a command gives its own exit (rename: "named" -> 15).
func refused(e *api.Error, conflicts map[string]int) error {
	code := ExitRefused
	switch {
	case e.HTTPStatus == 0 || e.HTTPStatus == 429 || e.HTTPStatus >= 500:
		code = ExitNetwork
	case e.HTTPStatus == 404:
		code = ExitNotFound
		e.Message = "Nothing there: a wrong, revoked or rotated key, another workspace's id, or nothing by that name. (" + e.Message + ")"
	case e.HTTPStatus == 403:
		code = ExitKind
	case e.HTTPStatus == 409 && e.Code == "changed":
		code = ExitChanged
	case e.HTTPStatus == 409 && conflicts != nil:
		if c, ok := conflicts[e.Code]; ok {
			code = c
		}
	}
	return &failure{code: code, errCode: e.Code, message: e.Message, raw: e.Raw}
}

// writeFailure prints a failure as the API's envelope on stderr.
func writeFailure(w io.Writer, f *failure) {
	if len(f.raw) > 0 && f.code != ExitNotFound {
		w.Write(bytes.TrimRight(f.raw, "\n"))
		fmt.Fprintln(w)
		return
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"ok": false, "error": map[string]any{"code": f.errCode, "message": f.message}})
	w.Write(buf.Bytes())
}
