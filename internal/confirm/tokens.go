// Package confirm holds the confirmation before an action that starts an
// agent (design §7.2, decision D1).
//
// Tokens is the mode D1-c: a signed `confirmacion` value of one use, bound
// to the user, the tool and the resolved IDs. The server keeps the pending
// values in memory: a value of another process (or of a process before a
// restart) is not valid.
package confirm

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Mikroways/multica-mcp/internal/keyring"
)

// Errors of Redeem.
var (
	ErrInvalid = errors.New("confirm: confirmation not valid")
	ErrExpired = errors.New("confirm: confirmation expired")
)

// Binding is what a confirmation is bound to. Every field takes part in the signature.
type Binding struct {
	UserID      string   // Keycloak issuer and subject (oauth.UserID)
	Tool        string   // tool name
	WorkspaceID string   // resolved workspace ID
	IssueID     string   // resolved issue ID ("" for crear_issue)
	TargetID    string   // resolved assignee or agent ID ("" if none)
	Agents      []string // agent IDs that the preview showed; the order does not matter
	Args        string   // the other arguments, in a fixed text form (title, content, ...)
}

// encode returns the text that the HMAC signs. Each field has a length prefix.
func (b Binding) encode(nonce []byte, exp int64) string {
	agents := slices.Clone(b.Agents)
	slices.Sort(agents)
	var sb strings.Builder
	add := func(s string) {
		sb.WriteString(strconv.Itoa(len(s)))
		sb.WriteByte(':')
		sb.WriteString(s)
	}
	add("multica-mcp/confirmacion/v1")
	add(hex.EncodeToString(nonce))
	add(strconv.FormatInt(exp, 10))
	add(b.UserID)
	add(b.Tool)
	add(b.WorkspaceID)
	add(b.IssueID)
	add(b.TargetID)
	add(strconv.Itoa(len(agents)))
	for _, a := range agents {
		add(a)
	}
	add(b.Args)
	return sb.String()
}

const (
	nonceLen   = 16
	sigLen     = 32
	tokenLen   = nonceLen + 8 + sigLen
	defaultMax = 10000
	// maxPerUser limits the pending values of one user. A new value drops
	// the oldest value of the same user, never a value of another user.
	maxPerUser = 20
)

type pendingValue struct {
	exp  time.Time
	user string
}

// Tokens issues and redeems `confirmacion` values.
type Tokens struct {
	mac *keyring.MAC
	ttl time.Duration
	now func() time.Time

	mu      sync.Mutex
	pending map[string]pendingValue // hex nonce -> expiration and user
	max     int
}

// NewTokens returns a Tokens. ttl is the life of a value (design: 5 minutes).
func NewTokens(mac *keyring.MAC, ttl time.Duration, now func() time.Time) *Tokens {
	if now == nil {
		now = time.Now
	}
	return &Tokens{mac: mac, ttl: ttl, now: now, pending: map[string]pendingValue{}, max: defaultMax}
}

// Issue returns a new value for b.
func (t *Tokens) Issue(b Binding) (string, error) {
	nonce := make([]byte, nonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	now := t.now()
	exp := now.Add(t.ttl).Unix()
	raw := make([]byte, 0, tokenLen)
	raw = append(raw, nonce...)
	raw = binary.BigEndian.AppendUint64(raw, uint64(exp))
	raw = append(raw, t.mac.Sum(b.encode(nonce, exp))...)

	t.mu.Lock()
	defer t.mu.Unlock()
	t.purgeLocked(now)
	for t.countLocked(b.UserID) >= maxPerUser {
		t.dropOldestLocked(b.UserID)
	}
	for len(t.pending) >= t.max {
		t.dropOldestLocked("")
	}
	t.pending[hex.EncodeToString(nonce)] = pendingValue{exp: time.Unix(exp, 0), user: b.UserID}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// Redeem checks token against b and consumes it. It returns the nonce in hex:
// a stable value for an Idempotency-Key.
//
// A value with a pending nonce is consumed also when it does not match b:
// nobody can try other arguments with the same value. A value that is not
// pending (made up, used, or of another process) does not consume anything.
func (t *Tokens) Redeem(token string, b Binding) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(token))
	if err != nil || len(raw) != tokenLen {
		return "", ErrInvalid
	}
	nonce, sig := raw[:nonceLen], raw[nonceLen+8:]
	exp := int64(binary.BigEndian.Uint64(raw[nonceLen : nonceLen+8]))
	id := hex.EncodeToString(nonce)

	t.mu.Lock()
	pv, ok := t.pending[id]
	if !ok || pv.exp.Unix() != exp {
		t.mu.Unlock()
		return "", ErrInvalid
	}
	// Only this server knows a pending nonce: consume it, also on a mismatch.
	delete(t.pending, id)
	t.mu.Unlock()
	if !t.mac.Equal(b.encode(nonce, exp), sig) {
		return "", ErrInvalid
	}
	if !t.now().Before(time.Unix(exp, 0)) {
		return "", ErrExpired
	}
	return id, nil
}

func (t *Tokens) purgeLocked(now time.Time) {
	for id, v := range t.pending {
		if !now.Before(v.exp) {
			delete(t.pending, id)
		}
	}
}

func (t *Tokens) countLocked(user string) int {
	n := 0
	for _, v := range t.pending {
		if v.user == user {
			n++
		}
	}
	return n
}

// dropOldestLocked removes the oldest pending value of user ("" = any user).
func (t *Tokens) dropOldestLocked(user string) {
	var oldest string
	var at time.Time
	for id, v := range t.pending {
		if user != "" && v.user != user {
			continue
		}
		if oldest == "" || v.exp.Before(at) {
			oldest, at = id, v.exp
		}
	}
	delete(t.pending, oldest)
}
