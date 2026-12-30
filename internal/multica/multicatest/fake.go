// Package multicatest is a fake Multica API server for tests.
//
// It follows the behavior of Multica v0.14.3: login by code, PATs, /api/me
// and /api/workspaces, and the issue endpoints with their run triggers.
// Sign-up is closed: send-code for an unknown email returns 403.
// Only tests use it.
package multicatest

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Workspace is a workspace of a fake user.
type Workspace struct {
	ID, Name, Slug, IssuePrefix string
}

type user struct {
	id, name, email string
	meEmail         string // email that /api/me returns; default email
	timezone        string // "": /api/me returns null
	workspaces      []Workspace
}

type code struct {
	value string
	at    time.Time
	used  bool
}

type token struct {
	id, userID string
	expiresAt  time.Time // zero: no expiration
	revoked    bool
}

type failure struct {
	status int
	body   string
}

// Server is a fake Multica API.
type Server struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	now      time.Time
	users    map[string]*user // by email
	codes    map[string]*code // by email
	jwts     map[string]string
	tokens   map[string]*token // by secret
	byID     map[string]string // token id -> secret
	fail     map[string][]failure
	calls    map[string]int
	sentTo   []string
	headers  http.Header
	lastPATs []string

	// Issues (issues.go).
	dirs     map[string]*directory // by workspace ID
	blind    bool
	started  []Run
	idemKeys []string

	// Issue table (table.go).
	tableQueries []json.RawMessage
}

// New starts a fake server. It stops at the end of the test.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{
		t: t, now: time.Now(),
		users: map[string]*user{}, codes: map[string]*code{}, jwts: map[string]string{},
		tokens: map[string]*token{}, byID: map[string]string{}, fail: map[string][]failure{},
		calls: map[string]int{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/send-code", s.sendCode)
	mux.HandleFunc("POST /auth/verify-code", s.verifyCode)
	mux.HandleFunc("POST /api/tokens", s.auth(s.createToken))
	mux.HandleFunc("DELETE /api/tokens/{id}", s.auth(s.revokeToken))
	mux.HandleFunc("POST /api/tokens/current/renew", s.auth(s.renew))
	mux.HandleFunc("GET /api/me", s.auth(s.me))
	mux.HandleFunc("GET /api/workspaces", s.auth(s.listWorkspaces))
	s.registerIssues(mux)
	s.registerAgents(mux)
	s.registerUsage(mux)
	s.registerOverview(mux)
	s.registerDocs(mux)
	s.srv = httptest.NewServer(s.middleware(mux))
	t.Cleanup(s.srv.Close)
	return s
}

// URL returns the base URL of the API.
func (s *Server) URL() string { return s.srv.URL }

// Advance moves the clock of the server.
func (s *Server) Advance(d time.Duration) { s.mu.Lock(); s.now = s.now.Add(d); s.mu.Unlock() }

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// AddUser adds a user with workspaces. The user ID is returned.
func (s *Server) AddUser(email string, workspaces ...Workspace) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := &user{id: "user-" + randHex(4), name: "Usuario", email: strings.ToLower(email), workspaces: workspaces}
	s.users[u.email] = u
	return u.id
}

// SetUserName changes the name of a user in /api/me.
func (s *Server) SetUserName(email, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[strings.ToLower(email)].name = name
}

// SetWorkspaces replaces the workspaces of a user.
func (s *Server) SetWorkspaces(email string, workspaces ...Workspace) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[strings.ToLower(email)].workspaces = workspaces
}

// SetMeEmail makes /api/me return another email for the user.
func (s *Server) SetMeEmail(email, other string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[strings.ToLower(email)].meEmail = other
}

// Code returns the last code sent to email.
func (s *Server) Code(email string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.codes[strings.ToLower(email)]; c != nil {
		return c.value
	}
	return ""
}

// SentTo returns the emails of every send-code call.
func (s *Server) SentTo() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sentTo...)
}

// JWTs returns every JWT that verify-code issued.
func (s *Server) JWTs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for j := range s.jwts {
		out = append(out, j)
	}
	return out
}

// PATs returns every PAT secret that POST /api/tokens issued, in order.
func (s *Server) PATs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lastPATs...)
}

// TokenID returns the ID of a PAT secret.
func (s *Server) TokenID(secret string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.tokens[secret]; t != nil {
		return t.id
	}
	return ""
}

// TokenValid reports whether a PAT secret is valid now.
func (s *Server) TokenValid(secret string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.patUserLocked(secret) != ""
}

// Revoke revokes a PAT secret, as the user does in the Multica UI.
func (s *Server) Revoke(secret string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.tokens[secret]; t != nil {
		t.revoked = true
	}
}

// SetTokenExpiry changes the expiration of a PAT secret.
func (s *Server) SetTokenExpiry(secret string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[secret].expiresAt = at
}

// TokenExpiry returns the expiration of a PAT secret.
func (s *Server) TokenExpiry(secret string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokens[secret].expiresAt
}

// FailNext makes the next request to pattern (for example
// "DELETE /api/tokens/{id}") return status and body.
func (s *Server) FailNext(pattern string, status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail[pattern] = append(s.fail[pattern], failure{status, body})
}

// ReadAttempts is the number of attempts of a read of the client.
const ReadAttempts = 3

// FailRead makes every attempt of the next read of pattern return status
// and body: the client tries a read again after a 5xx.
func (s *Server) FailRead(pattern string, status int, body string) {
	for range ReadAttempts {
		s.FailNext(pattern, status, body)
	}
}

// Calls returns the number of requests to pattern.
func (s *Server) Calls(pattern string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[pattern]
}

// Header returns a header of the last request.
func (s *Server) Header(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.headers.Get(name)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	// Like the Multica auth middleware: JSON body with text/plain.
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":"` + msg + `"}`))
}

func (s *Server) middleware(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := mux.Handler(r)
		s.mu.Lock()
		s.calls[pattern]++
		s.headers = r.Header.Clone()
		var f *failure
		if q := s.fail[pattern]; len(q) > 0 {
			f = &q[0]
			s.fail[pattern] = q[1:]
		}
		s.mu.Unlock()
		if f != nil {
			w.WriteHeader(f.status)
			_, _ = w.Write([]byte(f.body))
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) patUserLocked(secret string) string {
	t := s.tokens[secret]
	if t == nil || t.revoked || (!t.expiresAt.IsZero() && !t.expiresAt.After(s.now)) {
		return ""
	}
	return t.userID
}

func (s *Server) userByID(id string) *user {
	for _, u := range s.users {
		if u.id == id {
			return u
		}
	}
	return nil
}

// auth checks the bearer: a JWT from verify-code or a valid PAT.
func (s *Server) auth(next func(http.ResponseWriter, *http.Request, *user, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		if !strings.HasPrefix(h, "Bearer ") {
			writeError(w, http.StatusUnauthorized, "missing authorization")
			return
		}
		bearer := strings.TrimPrefix(h, "Bearer ")
		s.mu.Lock()
		uid, ok := s.jwts[bearer]
		if !ok {
			uid = s.patUserLocked(bearer)
		}
		u := s.userByID(uid)
		s.mu.Unlock()
		if u == nil {
			writeError(w, http.StatusUnauthorized, "invalid token")
			return
		}
		next(w, r, u, bearer)
	}
}

func (s *Server) sendCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	email := strings.ToLower(strings.TrimSpace(req.Email))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sentTo = append(s.sentTo, email)
	if s.users[email] == nil {
		writeError(w, http.StatusForbidden, "signup is disabled")
		return
	}
	if c := s.codes[email]; c != nil && s.now.Sub(c.at) < 60*time.Second {
		writeError(w, http.StatusTooManyRequests, "please wait before requesting another code")
		return
	}
	n := make([]byte, 3)
	_, _ = rand.Read(n)
	v := (int(n[0])<<16 | int(n[1])<<8 | int(n[2])) % 1000000
	s.codes[email] = &code{value: fmt.Sprintf("%06d", v), at: s.now}
	writeJSON(w, http.StatusOK, map[string]string{"message": "Verification code sent"})
}

func (s *Server) verifyCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
		Code  string `json:"code"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	email := strings.ToLower(strings.TrimSpace(req.Email))
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.codes[email]
	if c == nil || c.used || c.value != req.Code || s.now.Sub(c.at) > 10*time.Minute {
		writeError(w, http.StatusBadRequest, "invalid or expired code")
		return
	}
	c.used = true
	u := s.users[email]
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJ" + randHex(16) + "." + randHex(16)
	s.jwts[jwt] = u.id
	writeJSON(w, http.StatusOK, map[string]any{"token": jwt, "user": map[string]string{"id": u.id, "email": u.email}})
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request, u *user, _ string) {
	var req struct {
		Name string `json:"name"`
		Days int    `json:"expires_in_days"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	s.mu.Lock()
	defer s.mu.Unlock()
	secret := "mul_" + randHex(20)
	t := &token{id: "tok-" + randHex(8), userID: u.id}
	var exp *string
	if req.Days > 0 {
		t.expiresAt = s.now.Add(time.Duration(req.Days) * 24 * time.Hour).UTC()
		e := t.expiresAt.Format(time.RFC3339)
		exp = &e
	}
	s.tokens[secret], s.byID[t.id] = t, secret
	s.lastPATs = append(s.lastPATs, secret)
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": t.id, "name": req.Name, "token_prefix": secret[:12], "expires_at": exp,
		"last_used_at": nil, "created_at": s.now.UTC().Format(time.RFC3339), "token": secret,
	})
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request, u *user, _ string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if secret, ok := s.byID[r.PathValue("id")]; ok && s.tokens[secret].userID == u.id {
		s.tokens[secret].revoked = true
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) renew(w http.ResponseWriter, _ *http.Request, _ *user, bearer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tokens[bearer]
	if t == nil {
		writeError(w, http.StatusBadRequest, "only personal access tokens can be renewed")
		return
	}
	renewed := false
	if !t.expiresAt.IsZero() && t.expiresAt.Sub(s.now) <= 7*24*time.Hour {
		t.expiresAt = s.now.Add(90 * 24 * time.Hour).UTC()
		renewed = true
	}
	exp := ""
	if !t.expiresAt.IsZero() {
		exp = t.expiresAt.Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, map[string]any{"expires_at": exp, "renewed": renewed})
}

func (s *Server) me(w http.ResponseWriter, _ *http.Request, u *user, _ string) {
	s.mu.Lock()
	email := u.email
	if u.meEmail != "" {
		email = u.meEmail
	}
	var tz *string
	if u.timezone != "" {
		tz = &u.timezone
	}
	out := map[string]any{"id": u.id, "name": u.name, "email": email, "timezone": tz}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listWorkspaces(w http.ResponseWriter, _ *http.Request, u *user, _ string) {
	s.mu.Lock()
	out := make([]map[string]string, 0, len(u.workspaces))
	for _, ws := range u.workspaces {
		out = append(out, map[string]string{"id": ws.ID, "name": ws.Name, "slug": ws.Slug, "issue_prefix": ws.IssuePrefix})
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}
