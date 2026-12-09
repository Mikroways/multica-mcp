package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/Mikroways/multica-mcp/internal/oauth/oauthtest"
)

// jwksServer serves a JWKS and counts the requests.
type jwksServer struct {
	mu      sync.Mutex
	keys    []jose.JSONWebKey
	fail    bool
	fetches atomic.Int32
	srv     *httptest.Server
}

func newJWKSServer(t *testing.T, keys ...jose.JSONWebKey) *jwksServer {
	t.Helper()
	j := &jwksServer{keys: keys}
	j.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		j.fetches.Add(1)
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.fail {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: j.keys})
	}))
	t.Cleanup(j.srv.Close)
	return j
}

func (j *jwksServer) set(keys ...jose.JSONWebKey) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.keys = keys
}

// fakeClock is a manual clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newTestKeySet(j *jwksServer, clock *fakeClock) *RemoteKeySet {
	ks := NewRemoteKeySet(j.srv.URL, j.srv.Client(), 30*time.Second, 10*time.Minute)
	ks.now = clock.now
	return ks
}

func signer(kid string) *oauthtest.Signer {
	s := oauthtest.NewSigner()
	s.KID = kid
	return s
}

func TestRemoteKeySetVerifiesAndCaches(t *testing.T) {
	s := signer("k1")
	j := newJWKSServer(t, s.JWK())
	ks := newTestKeySet(j, &fakeClock{t: time.Unix(1_000_000, 0)})
	for i := 0; i < 3; i++ {
		if _, err := ks.VerifySignature(context.Background(), s.Token("u", nil)); err != nil {
			t.Fatalf("VerifySignature: %v", err)
		}
	}
	if n := j.fetches.Load(); n != 1 {
		t.Fatalf("fetches = %d, want 1", n)
	}
}

func TestRemoteKeySetRotation(t *testing.T) {
	old, rotated := signer("k1"), signer("k2")
	j := newJWKSServer(t, old.JWK())
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	ks := newTestKeySet(j, clock)
	if _, err := ks.VerifySignature(context.Background(), old.Token("u", nil)); err != nil {
		t.Fatal(err)
	}
	j.set(old.JWK(), rotated.JWK())

	// Inside the minimum interval: no new fetch, the unknown key is rejected.
	clock.add(5 * time.Second)
	_, err := ks.VerifySignature(context.Background(), rotated.Token("u", nil))
	if err == nil || errors.Is(err, ErrKeySetUnavailable) {
		t.Fatalf("err = %v, want unknown key", err)
	}
	if n := j.fetches.Load(); n != 1 {
		t.Fatalf("fetches = %d, want 1", n)
	}

	// After the interval: one fetch, the new key is accepted.
	clock.add(30 * time.Second)
	if _, err := ks.VerifySignature(context.Background(), rotated.Token("u", nil)); err != nil {
		t.Fatalf("rotated key: %v", err)
	}
	if n := j.fetches.Load(); n != 2 {
		t.Fatalf("fetches = %d, want 2", n)
	}
}

func TestRemoteKeySetLimitsFetches(t *testing.T) {
	good := signer("k1")
	j := newJWKSServer(t, good.JWK())
	ks := newTestKeySet(j, &fakeClock{t: time.Unix(1_000_000, 0)})
	if _, err := ks.VerifySignature(context.Background(), good.Token("u", nil)); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func() { // unknown kid
			defer wg.Done()
			_, _ = ks.VerifySignature(context.Background(), signer("forged").Token("u", nil))
		}()
		go func() { // known kid, wrong key
			defer wg.Done()
			_, _ = ks.VerifySignature(context.Background(), signer("k1").Token("u", nil))
		}()
	}
	wg.Wait()
	if n := j.fetches.Load(); n != 1 {
		t.Fatalf("fetches = %d, want 1", n)
	}
}

func TestRemoteKeySetIgnoresEncryptionKeys(t *testing.T) {
	s := signer("k-enc")
	k := s.JWK()
	k.Use = "enc"
	j := newJWKSServer(t, k)
	ks := newTestKeySet(j, &fakeClock{t: time.Unix(1_000_000, 0)})
	if _, err := ks.VerifySignature(context.Background(), s.Token("u", nil)); err == nil {
		t.Fatal("token signed with an encryption key was accepted")
	}
}

func TestRemoteKeySetUnavailable(t *testing.T) {
	s := signer("k1")
	j := newJWKSServer(t, s.JWK())
	j.fail = true
	ks := newTestKeySet(j, &fakeClock{t: time.Unix(1_000_000, 0)})

	_, err := ks.VerifySignature(context.Background(), s.Token("u", nil))
	if !errors.Is(err, ErrKeySetUnavailable) {
		t.Fatalf("err = %v, want ErrKeySetUnavailable", err)
	}

	// The Verifier does not report an IdP outage as a bad token (no 401 loop).
	v, err := NewVerifier(Config{
		Issuer: oauthtest.Issuer, Audience: oauthtest.Audience,
		AllowedAZP: []string{oauthtest.ClientID}, AllowedAlgs: []string{"RS256"},
	}, ks)
	if err != nil {
		t.Fatal(err)
	}
	_, err = v.Verify(context.Background(), s.Token("u", nil), nil)
	if err == nil || errors.Is(err, auth.ErrInvalidToken) || !errors.Is(err, ErrKeySetUnavailable) {
		t.Fatalf("Verify err = %v, want ErrKeySetUnavailable without ErrInvalidToken", err)
	}
}

// M1: a canceled request must not leave an error in the cache.
func TestCanceledRequestDoesNotPoisonCache(t *testing.T) {
	legit := signer("k1")
	j := newJWKSServer(t, legit.JWK())
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	ks := newTestKeySet(j, clock)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = ks.VerifySignature(ctx, signer("random-kid").Token("x", nil))
	clock.add(time.Second)
	if _, err := ks.VerifySignature(context.Background(), legit.Token("u", nil)); err != nil {
		t.Fatalf("valid token after a canceled request: %v", err)
	}
}

// M2: a key removed from the realm stops working after the maximum age.
func TestRemovedKeyExpiresAfterMaxAge(t *testing.T) {
	old := signer("old")
	j := newJWKSServer(t, old.JWK())
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	ks := newTestKeySet(j, clock)
	if _, err := ks.VerifySignature(context.Background(), old.Token("u", nil)); err != nil {
		t.Fatal(err)
	}
	j.set(signer("new").JWK())
	clock.add(9 * time.Minute)
	if _, err := ks.VerifySignature(context.Background(), old.Token("u", nil)); err != nil {
		t.Fatalf("before max age: %v", err)
	}
	clock.add(2 * time.Minute)
	if _, err := ks.VerifySignature(context.Background(), old.Token("u", nil)); err == nil {
		t.Fatal("removed key still accepted after max age")
	}
}

// After the maximum age, if the JWKS cannot be read, the key set fails closed.
func TestStaleCacheFailsClosed(t *testing.T) {
	s := signer("k1")
	j := newJWKSServer(t, s.JWK())
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	ks := newTestKeySet(j, clock)
	if _, err := ks.VerifySignature(context.Background(), s.Token("u", nil)); err != nil {
		t.Fatal(err)
	}
	j.mu.Lock()
	j.fail = true
	j.mu.Unlock()
	clock.add(11 * time.Minute)
	_, err := ks.VerifySignature(context.Background(), s.Token("u", nil))
	if !errors.Is(err, ErrKeySetUnavailable) {
		t.Fatalf("err = %v, want ErrKeySetUnavailable", err)
	}
}

// M1: Start loads the JWKS; Ready is false until the first good read.
func TestReadyAfterStart(t *testing.T) {
	s := signer("k1")
	j := newJWKSServer(t, s.JWK())
	j.mu.Lock()
	j.fail = true
	j.mu.Unlock()
	ks := NewRemoteKeySet(j.srv.URL, j.srv.Client(), 10*time.Millisecond, 10*time.Minute)
	if ks.Ready() {
		t.Fatal("ready before start")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ks.Start(ctx)
	time.Sleep(50 * time.Millisecond)
	if ks.Ready() {
		t.Fatal("ready with the JWKS down")
	}
	j.mu.Lock()
	j.fail = false
	j.mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for !ks.Ready() {
		if time.Now().After(deadline) {
			t.Fatal("not ready after the JWKS came back")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// N1: a JWS in JSON serialization is rejected.
func TestJSONSerializationRejected(t *testing.T) {
	s := signer("k1")
	j := newJWKSServer(t, s.JWK())
	ks := newTestKeySet(j, &fakeClock{t: time.Unix(1_000_000, 0)})
	compact := s.Token("u", nil)
	jws, err := jose.ParseSignedCompact(compact, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		t.Fatal(err)
	}
	full := jws.FullSerialize()
	if _, err := ks.VerifySignature(context.Background(), full); err == nil {
		t.Fatal("JSON serialization accepted by the key set")
	}
	v, err := NewVerifier(Config{Issuer: oauthtest.Issuer, Audience: oauthtest.Audience,
		AllowedAZP: []string{oauthtest.ClientID}, AllowedAlgs: []string{"RS256"}}, s.KeySet())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(context.Background(), full, nil); err == nil {
		t.Fatal("JSON serialization accepted by the verifier")
	}
}

// Final review C1: without requests, the background reload keeps the key set ready.
func TestStartKeepsReadyWithoutRequests(t *testing.T) {
	s := signer("k1")
	j := newJWKSServer(t, s.JWK())
	ks := NewRemoteKeySet(j.srv.URL, j.srv.Client(), 10*time.Millisecond, 200*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ks.Start(ctx)
	time.Sleep(600 * time.Millisecond)
	if !ks.Ready() {
		t.Fatalf("not ready after max age without requests (fetches: %d)", j.fetches.Load())
	}
	// After an IdP outage longer than max age, the key set comes back.
	j.mu.Lock()
	j.fail = true
	j.mu.Unlock()
	time.Sleep(400 * time.Millisecond)
	if ks.Ready() {
		t.Fatal("ready with a stale cache and the IdP down")
	}
	j.mu.Lock()
	j.fail = false
	j.mu.Unlock()
	time.Sleep(200 * time.Millisecond)
	if !ks.Ready() {
		t.Fatal("not ready after the IdP came back")
	}
}
