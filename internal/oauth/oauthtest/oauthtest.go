// Package oauthtest signs test access tokens that look like Keycloak tokens.
// Only tests use it.
package oauthtest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	jose "github.com/go-jose/go-jose/v4"
)

const (
	Issuer   = "https://idp.example/auth/realms/mikroways"
	Audience = "multica-mcp"
	ClientID = "multica-mcp-claude"
	Group    = "multica-mcp-users"
	Email    = "ana.perez@example.com"
	Name     = "Ana Pérez"
)

// Signer signs tokens with one RSA key.
type Signer struct {
	Key *rsa.PrivateKey
}

// NewSigner generates a new RSA key.
func NewSigner() *Signer {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return &Signer{Key: k}
}

// KeySet returns a key set that trusts the public key of s.
func (s *Signer) KeySet() *oidc.StaticKeySet {
	return &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&s.Key.PublicKey}}
}

// Claims returns the claims of a valid access token for subject sub.
func Claims(sub string) map[string]any {
	return map[string]any{
		"iss":                Issuer,
		"sub":                sub,
		"aud":                []string{Audience, "account"},
		"azp":                ClientID,
		"typ":                "Bearer",
		"exp":                time.Now().Add(5 * time.Minute).Unix(),
		"iat":                time.Now().Unix(),
		"email":              Email,
		"email_verified":     true,
		"groups":             []string{Group},
		"name":               Name,
		"preferred_username": "aperez",
		"scope":              "openid email multica-mcp",
	}
}

// Sign signs claims with alg (for example RS256).
func (s *Signer) Sign(alg jose.SignatureAlgorithm, claims map[string]any) string {
	var key any = s.Key
	if alg == jose.HS256 {
		key = []byte("0123456789abcdef0123456789abcdef")
	}
	sig, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "test"))
	if err != nil {
		panic(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		panic(err)
	}
	obj, err := sig.Sign(payload)
	if err != nil {
		panic(err)
	}
	out, err := obj.CompactSerialize()
	if err != nil {
		panic(err)
	}
	return out
}

// Token signs a valid RS256 access token for sub, after mutate changes the claims.
func (s *Signer) Token(sub string, mutate func(map[string]any)) string {
	c := Claims(sub)
	if mutate != nil {
		mutate(c)
	}
	return s.Sign(jose.RS256, c)
}
