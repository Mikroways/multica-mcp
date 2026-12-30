// Package multica is the HTTP client of the Multica API. Multica has no
// documented REST API: the endpoints come from the source code of its CLI and
// server, and the contract tests check them against a pinned version.
//
// The client never logs and never keeps a response body in an error:
// the bodies of verify-code and /api/tokens contain credentials.
// An error says only the method, the route and the status.
package multica

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// maxBody limits a response body.
const maxBody = 1 << 20

// APIError is a response of Multica with a status that is not 2xx.
// It does not keep the body.
type APIError struct {
	Method     string
	Path       string // route, without query and without IDs
	Status     int
	RetryAfter time.Duration
	// Code is the "code" field of the body (for example
	// "active_duplicate_issue"), only if it has the form [a-z_]{1,64}.
	// It is the only value that the client takes from an error body.
	Code string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("multica: %s %s: %d", e.Method, e.Path, e.Status)
}

// StatusOf returns the HTTP status of an *APIError in err, or 0.
func StatusOf(err error) int {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

// Token is a personal access token (PAT).
type Token struct {
	ID        string
	Secret    string    // "mul_..."
	ExpiresAt time.Time // zero: no expiration
}

// User is the response of /api/me. Name has no email (PersonName). Timezone is
// an IANA name, or "" when the user did not set one.
type User struct{ ID, Email, Name, Timezone string }

// Workspace is one element of /api/workspaces.
type Workspace struct{ ID, Name, Slug, IssuePrefix string }

// Client calls the Multica API.
type Client struct {
	base        string
	hc          *http.Client
	version     string
	retryWait   time.Duration
	retryBudget time.Duration
}

// Retries of a read: after a 5xx or no response (for example a timeout),
// a read tries again. Writes never try again: Multica can have done the
// write before the error. A read starts no new attempt after the budget,
// or when the wait does not fit in the deadline of the context.
const (
	readAttempts       = 3
	defaultRetryWait   = 300 * time.Millisecond
	maxRetryWait       = 2 * time.Second
	defaultRetryBudget = 20 * time.Second
)

// New returns a client for the API at baseURL (for example https://api-multica.example.com).
// With hc nil, it uses a client with a timeout of 15 s.
func New(baseURL string, hc *http.Client, version string) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{base: strings.TrimSuffix(baseURL, "/"), hc: hc, version: version,
		retryWait: defaultRetryWait, retryBudget: defaultRetryBudget}
}

// WithRetryBudget sets the time after which a read starts no new attempt.
// It returns c.
func (c *Client) WithRetryBudget(d time.Duration) *Client {
	c.retryBudget = d
	return c
}

// WithRetryWait sets the first wait between two attempts of a read. Each
// next wait is double, up to 2 s. It returns c.
func (c *Client) WithRetryWait(d time.Duration) *Client {
	c.retryWait = d
	return c
}

// do sends a request. route is the path for errors; path is the real path.
func (c *Client) do(ctx context.Context, method, route, path, bearer string, in, out any) error {
	return c.send(ctx, call{method: method, route: route, path: path, bearer: bearer}, in, out)
}

// call is one request to Multica.
type call struct {
	method, route, path, bearer string
	workspace                   string // X-Workspace-ID
	idempotencyKey              string // Idempotency-Key
	capabilities                string // X-Client-Capabilities
	// read marks a POST without side effects (a query). GET is always a read.
	read bool
	// header is a response header to keep in headerOut after a 2xx.
	header    string
	headerOut *string
}

var codeRe = regexp.MustCompile(`^[a-z_]{1,64}$`)

// errorCode returns the "code" field of an error body, or "".
func errorCode(b []byte) string {
	var v struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(b, &v) != nil || !codeRe.MatchString(v.Code) {
		return ""
	}
	return v.Code
}

// send sends a request. A read tries again after a 5xx or no response, with
// a wait between attempts.
func (c *Client) send(ctx context.Context, cl call, in, out any) error {
	var payload []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("multica: %s %s: encode request", cl.method, cl.route)
		}
		payload = b
	}
	attempts := 1
	if cl.read || cl.method == http.MethodGet {
		attempts = readAttempts
	}
	wait, start := c.retryWait, time.Now()
	for i := 1; ; i++ {
		err := c.sendOnce(ctx, cl, payload, in != nil, out)
		if err == nil || i == attempts || !IsUnavailable(err) || ctx.Err() != nil {
			return err
		}
		d := wait
		var ae *APIError
		if errors.As(err, &ae) && ae.RetryAfter > d {
			d = ae.RetryAfter
		}
		d = min(d, maxRetryWait)
		if time.Since(start)+d > c.retryBudget {
			return err
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < d {
			return err
		}
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return err
		case <-t.C:
		}
		wait *= 2
	}
}

func (c *Client) sendOnce(ctx context.Context, cl call, payload []byte, hasBody bool, out any) error {
	method, route, path, bearer := cl.method, cl.route, cl.path, cl.bearer
	var body io.Reader
	if hasBody {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return fmt.Errorf("multica: %s %s: bad request", method, route)
	}
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Client-Platform", "multica-mcp")
	req.Header.Set("X-Client-Version", c.version)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if cl.workspace != "" {
		req.Header.Set("X-Workspace-ID", cl.workspace)
	}
	if cl.idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", cl.idempotencyKey)
	}
	if cl.capabilities != "" {
		req.Header.Set("X-Client-Capabilities", cl.capabilities)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		// The error of net/http can contain the URL. The URL has no secrets
		// (IDs are not secrets in the path, but we do not repeat them).
		return fmt.Errorf("multica: %s %s: %w", method, route, errUnavailable)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))
		ae := &APIError{Method: method, Path: route, Status: resp.StatusCode, Code: errorCode(b)}
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
			ae.RetryAfter = time.Duration(s) * time.Second
		}
		return ae
	}
	if cl.headerOut != nil {
		*cl.headerOut = resp.Header.Get(cl.header)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return fmt.Errorf("multica: %s %s: %w", method, route, errUnavailable)
	}
	if len(b) > maxBody {
		return fmt.Errorf("multica: %s %s: %w", method, route, ErrTooLarge)
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("multica: %s %s: response is not valid JSON", method, route)
	}
	return nil
}

// ErrTooLarge means that a response is larger than maxBody.
var ErrTooLarge = errors.New("response too large")

// errUnavailable means that Multica did not answer.
var errUnavailable = errors.New("no response")

// IsUnavailable reports whether err means that Multica did not answer or answered 5xx.
func IsUnavailable(err error) bool {
	return errors.Is(err, errUnavailable) || StatusOf(err) >= 500
}

// SendCode asks Multica to send a login code to email.
func (c *Client) SendCode(ctx context.Context, email string) error {
	return c.do(ctx, http.MethodPost, "/auth/send-code", "/auth/send-code", "",
		map[string]string{"email": email}, nil)
}

// VerifyCode exchanges the code for a Multica JWT. The caller must not keep the JWT.
func (c *Client) VerifyCode(ctx context.Context, email, code string) (string, error) {
	var out struct {
		Token string `json:"token"`
	}
	if err := c.do(ctx, http.MethodPost, "/auth/verify-code", "/auth/verify-code", "",
		map[string]string{"email": email, "code": code}, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", errors.New("multica: POST /auth/verify-code: no token in the response")
	}
	return out.Token, nil
}

func parseTime(s *string) (time.Time, error) {
	if s == nil || *s == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, *s)
}

// CreateToken creates a PAT that expires after days (0: no expiration).
func (c *Client) CreateToken(ctx context.Context, bearer, name string, days int) (Token, error) {
	in := map[string]any{"name": name}
	if days > 0 {
		in["expires_in_days"] = days
	}
	var out struct {
		ID        string  `json:"id"`
		Token     string  `json:"token"`
		ExpiresAt *string `json:"expires_at"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/tokens", "/api/tokens", bearer, in, &out); err != nil {
		return Token{}, err
	}
	if out.ID == "" || out.Token == "" {
		return Token{}, errors.New("multica: POST /api/tokens: incomplete response")
	}
	exp, err := parseTime(out.ExpiresAt)
	if err != nil {
		return Token{}, errors.New("multica: POST /api/tokens: bad expires_at")
	}
	return Token{ID: out.ID, Secret: out.Token, ExpiresAt: exp}, nil
}

// RevokeToken revokes the PAT with id. Multica answers 204 also if the id does not exist.
func (c *Client) RevokeToken(ctx context.Context, bearer, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/tokens/{id}", "/api/tokens/"+url.PathEscape(id), bearer, nil, nil)
}

// RenewCurrentToken extends the PAT when it has less than 7 days left.
func (c *Client) RenewCurrentToken(ctx context.Context, pat string) (time.Time, bool, error) {
	var out struct {
		ExpiresAt *string `json:"expires_at"`
		Renewed   bool    `json:"renewed"`
	}
	const route = "/api/tokens/current/renew"
	if err := c.do(ctx, http.MethodPost, route, route, pat, nil, &out); err != nil {
		return time.Time{}, false, err
	}
	exp, err := parseTime(out.ExpiresAt)
	if err != nil {
		return time.Time{}, false, errors.New("multica: POST " + route + ": bad expires_at")
	}
	return exp, out.Renewed, nil
}

// Me returns the user of the bearer.
func (c *Client) Me(ctx context.Context, bearer string) (User, error) {
	var out User
	var raw struct {
		ID       string     `json:"id"`
		Email    string     `json:"email"`
		Name     PersonName `json:"name"`
		Timezone string     `json:"timezone"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/me", "/api/me", bearer, nil, &raw); err != nil {
		return out, err
	}
	return User{ID: raw.ID, Email: raw.Email, Name: string(raw.Name), Timezone: raw.Timezone}, nil
}

// ListWorkspaces returns the workspaces of the bearer.
func (c *Client) ListWorkspaces(ctx context.Context, bearer string) ([]Workspace, error) {
	var raw []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Slug        string `json:"slug"`
		IssuePrefix string `json:"issue_prefix"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/workspaces", "/api/workspaces", bearer, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Workspace, 0, len(raw))
	for _, w := range raw {
		out = append(out, Workspace{ID: w.ID, Name: w.Name, Slug: w.Slug, IssuePrefix: w.IssuePrefix})
	}
	return out, nil
}
