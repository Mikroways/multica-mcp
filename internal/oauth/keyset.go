package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// ErrKeySetUnavailable means that the server cannot read the JWKS of the realm.
// It is not a bad token: the Verifier does not wrap it in auth.ErrInvalidToken.
var ErrKeySetUnavailable = errors.New("key set unavailable")

// maxJWKSSize limits the JWKS response body.
const maxJWKSSize = 1 << 20

// RemoteKeySet verifies JWT signatures with the JWKS of the realm.
//
// It reads the JWKS again only when a token has an unknown "kid", and at most
// once per minInterval. A token with a known "kid" and a bad signature never
// starts a read. This stops a client with forged tokens from sending a stream
// of requests to the central IdP.
type RemoteKeySet struct {
	url         string
	client      *http.Client
	minInterval time.Duration
	now         func() time.Time

	mu      sync.RWMutex
	keys    map[string]jose.JSONWebKey
	lastErr error

	fetchMu   sync.Mutex
	lastFetch time.Time
}

// NewRemoteKeySet returns a key set that reads the JWKS at jwksURL with client.
func NewRemoteKeySet(jwksURL string, client *http.Client, minInterval time.Duration) *RemoteKeySet {
	return &RemoteKeySet{url: jwksURL, client: client, minInterval: minInterval, now: time.Now}
}

// VerifySignature implements KeySet.
func (k *RemoteKeySet) VerifySignature(ctx context.Context, jwt string) ([]byte, error) {
	jws, err := jose.ParseSigned(jwt, asymmetricAlgs)
	if err != nil || len(jws.Signatures) != 1 {
		return nil, errors.New("malformed token")
	}
	kid := jws.Signatures[0].Header.KeyID
	if kid == "" {
		return nil, errors.New("token has no key ID")
	}

	key, ok := k.lookup(kid)
	if !ok {
		if err := k.refresh(ctx); err != nil {
			return nil, err
		}
		if key, ok = k.lookup(kid); !ok {
			return nil, errors.New("unknown key ID")
		}
	}
	payload, err := jws.Verify(key.Key)
	if err != nil {
		return nil, errors.New("bad signature")
	}
	return payload, nil
}

func (k *RemoteKeySet) lookup(kid string) (jose.JSONWebKey, bool) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	key, ok := k.keys[kid]
	return key, ok
}

// refresh reads the JWKS if the last read is older than minInterval.
// It returns ErrKeySetUnavailable if the last read failed.
func (k *RemoteKeySet) refresh(ctx context.Context) error {
	k.fetchMu.Lock()
	defer k.fetchMu.Unlock()
	if !k.lastFetch.IsZero() && k.now().Sub(k.lastFetch) < k.minInterval {
		k.mu.RLock()
		defer k.mu.RUnlock()
		return k.lastErr
	}
	k.lastFetch = k.now()

	keys, err := k.fetch(ctx)
	k.mu.Lock()
	defer k.mu.Unlock()
	if err != nil {
		k.lastErr = fmt.Errorf("%w: %s", ErrKeySetUnavailable, err)
		return k.lastErr
	}
	k.keys, k.lastErr = keys, nil
	return nil
}

func (k *RemoteKeySet) fetch(ctx context.Context) (map[string]jose.JSONWebKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.url, nil)
	if err != nil {
		return nil, errors.New("bad JWKS URL")
	}
	resp, err := k.client.Do(req)
	if err != nil {
		return nil, errors.New("JWKS request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("JWKS status %d", resp.StatusCode)
	}
	var set jose.JSONWebKeySet
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJWKSSize)).Decode(&set); err != nil {
		return nil, errors.New("JWKS is not valid JSON")
	}
	keys := make(map[string]jose.JSONWebKey)
	for _, key := range set.Keys {
		if key.KeyID == "" || key.Use == "enc" || !key.IsPublic() {
			continue
		}
		keys[key.KeyID] = key
	}
	return keys, nil
}
