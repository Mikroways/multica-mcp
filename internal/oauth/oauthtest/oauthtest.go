// Package oauthtest signs test access tokens that look like Keycloak tokens.
// Only tests use it.
package oauthtest

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

const (
	Issuer   = "https://idp.example/auth/realms/mikroways"
	Audience = "multica-mcp"
	ClientID = "multica-mcp-claude"
	Email    = "ana.perez@example.com"
	Name     = "Ana Pérez"
)

// Signer signs tokens with one RSA key. KID is the "kid" header of the tokens.
type Signer struct {
	Key *rsa.PrivateKey
	KID string
}

// NewSigner generates a new RSA key.
func NewSigner() *Signer {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return &Signer{Key: k, KID: "test"}
}

// JWK returns the public key of s as a JWKS entry with use "sig".
func (s *Signer) JWK() jose.JSONWebKey {
	return jose.JSONWebKey{Key: &s.Key.PublicKey, KeyID: s.KID, Algorithm: "RS256", Use: "sig"}
}

// StaticKeySet verifies signatures with fixed public keys.
type StaticKeySet struct {
	Keys []*rsa.PublicKey
}

// VerifySignature implements oauth.KeySet.
func (k *StaticKeySet) VerifySignature(_ context.Context, jwt string) ([]byte, error) {
	jws, err := jose.ParseSigned(jwt, []jose.SignatureAlgorithm{jose.RS256, jose.RS384, jose.RS512})
	if err != nil {
		return nil, err
	}
	for _, key := range k.Keys {
		if payload, err := jws.Verify(key); err == nil {
			return payload, nil
		}
	}
	return nil, errors.New("no key verifies the signature")
}

// KeySet returns a key set that trusts the public key of s.
func (s *Signer) KeySet() *StaticKeySet {
	return &StaticKeySet{Keys: []*rsa.PublicKey{&s.Key.PublicKey}}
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
		"groups":             []string{"otro-grupo"},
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
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", s.KID))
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
