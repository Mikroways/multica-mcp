package confirm

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/keyring"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTokens(t *testing.T) (*Tokens, *clock) {
	t.Helper()
	mac, err := keyring.NewMAC(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
	return NewTokens(mac, 5*time.Minute, c.now), c
}

func binding() Binding {
	return Binding{
		UserID: "iss|user-a", Tool: "asignar_agente", WorkspaceID: "ws-1", IssueID: "issue-1",
		TargetID: "agent-1", Agents: []string{"agent-1"}, Args: "",
	}
}

func TestRedeemOnce(t *testing.T) {
	tk, _ := newTokens(t)
	tok, err := tk.Issue(binding())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tk.Redeem(tok, binding()); err != nil {
		t.Fatalf("first redeem: %v", err)
	}
	if _, err := tk.Redeem(tok, binding()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("second redeem: got %v, want ErrInvalid", err)
	}
}

func TestRedeemBoundToResolvedIDs(t *testing.T) {
	cases := map[string]func(*Binding){
		"user":      func(b *Binding) { b.UserID = "iss|user-b" },
		"tool":      func(b *Binding) { b.Tool = "crear_issue" },
		"workspace": func(b *Binding) { b.WorkspaceID = "ws-2" },
		"issue":     func(b *Binding) { b.IssueID = "issue-2" },
		"target":    func(b *Binding) { b.TargetID = "agent-2" },
		"agents":    func(b *Binding) { b.Agents = []string{"agent-1", "agent-2"} },
		"args":      func(b *Binding) { b.Args = "otro texto" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			tk, _ := newTokens(t)
			tok, _ := tk.Issue(binding())
			other := binding()
			change(&other)
			if _, err := tk.Redeem(tok, other); !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v, want ErrInvalid", err)
			}
			// A failed redeem consumes the token: no probing with other values.
			if _, err := tk.Redeem(tok, binding()); !errors.Is(err, ErrInvalid) {
				t.Fatalf("after a mismatch: got %v, want ErrInvalid", err)
			}
		})
	}
}

func TestAgentOrderDoesNotMatter(t *testing.T) {
	tk, _ := newTokens(t)
	b := binding()
	b.Agents = []string{"a", "b"}
	tok, _ := tk.Issue(b)
	b.Agents = []string{"b", "a"}
	if _, err := tk.Redeem(tok, b); err != nil {
		t.Fatal(err)
	}
}

func TestRedeemExpired(t *testing.T) {
	tk, c := newTokens(t)
	tok, _ := tk.Issue(binding())
	c.t = c.t.Add(5*time.Minute + time.Second)
	if _, err := tk.Redeem(tok, binding()); !errors.Is(err, ErrExpired) {
		t.Fatalf("got %v, want ErrExpired", err)
	}
}

func TestRedeemMadeUpValues(t *testing.T) {
	tk, _ := newTokens(t)
	tok, _ := tk.Issue(binding())
	for name, v := range map[string]string{
		"garbage": "no-es-un-token",
		"empty":   "",
		"other":   base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, tokenLen)),
	} {
		if _, err := tk.Redeem(v, binding()); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
	// The real token still works: a made-up value does not consume it.
	if _, err := tk.Redeem(tok, binding()); err != nil {
		t.Fatalf("real token: %v", err)
	}
}

func TestRedeemTamperedSignatureConsumes(t *testing.T) {
	tk, _ := newTokens(t)
	tok, _ := tk.Issue(binding())
	raw, _ := base64.RawURLEncoding.DecodeString(tok)
	raw[len(raw)-1] ^= 1
	if _, err := tk.Redeem(base64.RawURLEncoding.EncodeToString(raw), binding()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("tampered: got %v, want ErrInvalid", err)
	}
	if _, err := tk.Redeem(tok, binding()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("after tampering: got %v, want ErrInvalid", err)
	}
}

func TestTokenFromOtherProcessIsInvalid(t *testing.T) {
	// Same key, other process (for example after a restart): the token is not pending.
	a, _ := newTokens(t)
	b, _ := newTokens(t)
	tok, _ := a.Issue(binding())
	if _, err := b.Redeem(tok, binding()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v, want ErrInvalid", err)
	}
}

func TestRedeemReturnsStableNonce(t *testing.T) {
	tk, _ := newTokens(t)
	tok, _ := tk.Issue(binding())
	nonce, err := tk.Redeem(tok, binding())
	if err != nil || len(nonce) != 32 || strings.Contains(tok, nonce) {
		t.Fatalf("nonce %q, err %v: want 32 hex chars, not a part of the token text", nonce, err)
	}
}

func TestPendingIsBounded(t *testing.T) {
	tk, c := newTokens(t)
	tk.max = 3
	var first string
	for i := range 4 {
		tok, err := tk.Issue(binding())
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = tok
		}
		c.t = c.t.Add(time.Second)
	}
	if len(tk.pending) > 3 {
		t.Fatalf("pending has %d entries, want at most 3", len(tk.pending))
	}
	if _, err := tk.Redeem(first, binding()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oldest token: got %v, want ErrInvalid", err)
	}
}

// Security review M4: one user cannot push out the values of other users.
func TestPendingPerUserIsBounded(t *testing.T) {
	tk, c := newTokens(t)
	other := binding()
	other.UserID = "iss|user-b"
	kept, _ := tk.Issue(other)
	var first string
	for i := range maxPerUser + 1 {
		tok, err := tk.Issue(binding())
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = tok
		}
		c.t = c.t.Add(time.Second)
	}
	if _, err := tk.Redeem(first, binding()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oldest value of the user: got %v, want ErrInvalid", err)
	}
	if _, err := tk.Redeem(kept, other); err != nil {
		t.Fatalf("value of the other user: %v", err)
	}
}
