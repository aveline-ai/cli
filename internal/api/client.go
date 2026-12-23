// Package api speaks Aveline v2's agent API
// (`/api/workspaces/<slug>/agent/...`) and its heartbeat. Every answer
// is the envelope
//
//	{"ok": true, ...payload}
//	{"ok": false, "error": {"code", "message", ...}}
//
// Do returns the raw success bytes (printed as they came) or an *Error
// carrying the HTTP status, which the cmd package turns into the exit
// codes of docs/agents.md.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Client talks to one workspace's agent API.
type Client struct {
	BaseURL   string // the instance, e.g. https://aveline.example.com
	Workspace string // the workspace's slug
	Token     string // the agent key (wsa_...)
	HTTP      *http.Client
	UserAgent string
}

// Retries are the waits before each retry of a request that met the
// network, a 5xx or a 429 (the Workshop's 1, 2, 4, 8, 16 s). Tests
// shorten them.
var Retries = []time.Duration{1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}

// New makes a client. The HTTP timeout outlasts a 25 s long poll.
func New(baseURL, workspace, token, userAgent string) *Client {
	return &Client{
		BaseURL:   strings.TrimRight(baseURL, "/"),
		Workspace: workspace,
		Token:     token,
		HTTP:      &http.Client{Timeout: 60 * time.Second},
		UserAgent: userAgent,
	}
}

// AgentPath is a path under the workspace's agent API.
func (c *Client) AgentPath(p string) string {
	return "/api/workspaces/" + url.PathEscape(c.Workspace) + "/agent" + p
}

// Error is a failure: the server's error object, or one of the
// client's own (code network_error after the retries).
type Error struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
	// RetryAfterS is how long the server says to wait (a 429's
	// `retry_after_s`), when it says.
	RetryAfterS *float64 `json:"retry_after_s,omitempty"`
	HTTPStatus  int      `json:"-"`
	Raw         []byte   `json:"-"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Part is one field of a multipart form: a value, or a file's bytes.
type Part struct {
	Name     string
	Value    string
	File     []byte
	FileName string
}

// GetJSON is a GET; the answer's bytes.
func (c *Client) Get(ctx context.Context, path string, query url.Values) ([]byte, *Error) {
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return c.send(ctx, http.MethodGet, path, nil, "")
}

// Raw is a GET whose success is not JSON (a file's bytes).
func (c *Client) Raw(ctx context.Context, path string) ([]byte, *Error) {
	return c.do(ctx, http.MethodGet, path, nil, "", false)
}

// Post sends a JSON body.
func (c *Client) Post(ctx context.Context, path string, body any) ([]byte, *Error) {
	return c.JSON(ctx, http.MethodPost, path, body)
}

// JSON sends a JSON body with any method.
func (c *Client) JSON(ctx context.Context, method, path string, body any) ([]byte, *Error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, &Error{Code: "client_encode_error", Message: err.Error()}
	}
	return c.send(ctx, method, path, b, "application/json")
}

// Body sends JSON the caller encoded itself, byte for byte (a skills
// sync counts its body against the server's cap, so nothing may
// re-encode it).
func (c *Client) Body(ctx context.Context, method, path string, body []byte) ([]byte, *Error) {
	return c.send(ctx, method, path, body, "application/json")
}

// Multipart sends a multipart form (images under `images[]`).
func (c *Client) Multipart(ctx context.Context, path string, parts []Part) ([]byte, *Error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, p := range parts {
		if p.File != nil {
			fw, err := w.CreateFormFile(p.Name, p.FileName)
			if err != nil {
				return nil, &Error{Code: "client_encode_error", Message: err.Error()}
			}
			// The server sniffs the bytes; the declared type means nothing to it.
			if _, err := fw.Write(p.File); err != nil {
				return nil, &Error{Code: "client_encode_error", Message: err.Error()}
			}
		} else if err := w.WriteField(p.Name, p.Value); err != nil {
			return nil, &Error{Code: "client_encode_error", Message: err.Error()}
		}
	}
	if err := w.Close(); err != nil {
		return nil, &Error{Code: "client_encode_error", Message: err.Error()}
	}
	return c.send(ctx, http.MethodPost, path, buf.Bytes(), w.FormDataContentType())
}

func (c *Client) send(ctx context.Context, method, path string, body []byte, ctype string) ([]byte, *Error) {
	return c.do(ctx, method, path, body, ctype, true)
}

// window is how long the retries that are left would wait in all.
func window(attempt int) time.Duration {
	var d time.Duration
	for i := attempt; i < len(Retries); i++ {
		d += Retries[i]
	}
	return d
}

// hopeless says a 429 will not pass within the retries that are left:
// the server named a wait (`retry_after_s`) longer than all of them
// together. Retrying then only makes the caller wait for the same
// answer (an hourly limit, a day's budget).
func hopeless(e *Error, attempt int) bool {
	return e.HTTPStatus == 429 && e.RetryAfterS != nil &&
		time.Duration(*e.RetryAfterS*float64(time.Second)) > window(attempt)
}

// do retries the network, 5xx and 429 (the waits in Retries), and
// answers the last try. A 429 that names a wait longer than the retries
// left is answered at once.
func (c *Client) do(ctx context.Context, method, path string, body []byte, ctype string, envelope bool) ([]byte, *Error) {
	var last *Error
	for attempt := 0; ; attempt++ {
		raw, status, err := c.once(ctx, method, path, body, ctype)
		switch {
		case err != nil:
			last = &Error{Code: "network_error", Message: err.Error()}
		case status == 429 || status >= 500:
			last = parse(status, raw)
		case !envelope && status >= 200 && status < 300:
			return raw, nil
		default:
			b, e := parseOK(status, raw)
			return b, e
		}
		if attempt >= len(Retries) || ctx.Err() != nil || hopeless(last, attempt) {
			if last.HTTPStatus == 0 {
				last.Message = fmt.Sprintf("%s %s failed after %d tries: %s", method, path, attempt+1, last.Message)
			}
			return nil, last
		}
		fmt.Fprintf(os.Stderr, "aveline: %s %s: %s; again in %s\n", method, path, describe(last), Retries[attempt])
		select {
		case <-time.After(Retries[attempt]):
		case <-ctx.Done():
			return nil, last
		}
	}
}

func describe(e *Error) string {
	if e.HTTPStatus == 0 {
		return "no answer"
	}
	return fmt.Sprint("answered ", e.HTTPStatus)
}

func (c *Client) once(ctx context.Context, method, path string, body []byte, ctype string) ([]byte, int, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rd)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return raw, resp.StatusCode, nil
}

func parseOK(status int, raw []byte) ([]byte, *Error) {
	if status >= 200 && status < 300 {
		var env struct {
			OK bool `json:"ok"`
		}
		if json.Unmarshal(raw, &env) == nil && env.OK {
			return raw, nil
		}
		return nil, &Error{Code: "client_decode_error", Message: "the server answered something that is not Aveline's envelope", HTTPStatus: status}
	}
	return nil, parse(status, raw)
}

func parse(status int, raw []byte) *Error {
	var env struct {
		Error *Error `json:"error"`
	}
	if json.Unmarshal(raw, &env) == nil && env.Error != nil && env.Error.Code != "" {
		env.Error.HTTPStatus = status
		env.Error.Raw = raw
		return env.Error
	}
	text := strings.TrimSpace(string(raw))
	if len(text) > 200 {
		text = text[:200] + "..."
	}
	return &Error{Code: "http_" + fmt.Sprint(status), Message: text, HTTPStatus: status}
}
