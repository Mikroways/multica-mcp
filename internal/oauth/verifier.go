// Package oauth validates the Keycloak access token (design §4.1).
package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

// KeySet verifies the signature of a JWT and returns its payload.
// *RemoteKeySet implements it.
type KeySet interface {
	VerifySignature(ctx context.Context, jwt string) ([]byte, error)
}

// Config holds the values that a valid access token must have.
type Config struct {
	Issuer      string        // exact value of "iss"
	Audience    string        // value that "aud" must contain
	AllowedAZP  []string      // allowed values of "azp" (client IDs)
	AllowedAlgs []string      // allowed signature algorithms
	ClockSkew   time.Duration // tolerance for "exp" and "nbf"
}

// Verifier validates Keycloak access tokens locally.
type Verifier struct {
	cfg  Config
	algs []jose.SignatureAlgorithm
	keys KeySet
	now  func() time.Time
}

// asymmetricAlgs are the algorithms that a Keycloak realm can use for access tokens.
var asymmetricAlgs = []jose.SignatureAlgorithm{
	jose.RS256, jose.RS384, jose.RS512,
	jose.PS256, jose.PS384, jose.PS512,
	jose.ES256, jose.ES384, jose.ES512, jose.EdDSA,
}

// NewVerifier checks cfg and returns a Verifier.
func NewVerifier(cfg Config, keys KeySet) (*Verifier, error) {
	algs, err := cfg.algorithms()
	if err != nil {
		return nil, err
	}
	if keys == nil {
		return nil, errors.New("oauth: key set is required")
	}
	return &Verifier{cfg: cfg, algs: algs, keys: keys, now: time.Now}, nil
}

// Validate checks cfg. It rejects "none", HMAC algorithms and an allowed
// azp equal to the audience.
func (cfg Config) Validate() error {
	_, err := cfg.algorithms()
	return err
}

func (cfg Config) algorithms() ([]jose.SignatureAlgorithm, error) {
	if cfg.Issuer == "" {
		return nil, errors.New("oauth: issuer is required")
	}
	if cfg.Audience == "" {
		return nil, errors.New("oauth: audience is required")
	}
	if len(cfg.AllowedAZP) == 0 {
		return nil, errors.New("oauth: at least one allowed azp is required")
	}
	if slices.Contains(cfg.AllowedAZP, cfg.Audience) {
		return nil, errors.New("oauth: the client ID (azp) must be different from the audience")
	}
	if len(cfg.AllowedAlgs) == 0 {
		return nil, errors.New("oauth: at least one signature algorithm is required")
	}
	var algs []jose.SignatureAlgorithm
	for _, a := range cfg.AllowedAlgs {
		alg := jose.SignatureAlgorithm(a)
		if !slices.Contains(asymmetricAlgs, alg) {
			return nil, fmt.Errorf("oauth: signature algorithm %q is not allowed", a)
		}
		algs = append(algs, alg)
	}
	return algs, nil
}

// claims are the access token claims that the server reads.
type claims struct {
	Issuer            string   `json:"iss"`
	Subject           string   `json:"sub"`
	Audience          audience `json:"aud"`
	AZP               string   `json:"azp"`
	Type              string   `json:"typ"`
	Expiry            *float64 `json:"exp"`
	NotBefore         *float64 `json:"nbf"`
	Email             string   `json:"email"`
	EmailVerified     any      `json:"email_verified"`
	Name              string   `json:"name"`
	PreferredUsername string   `json:"preferred_username"`
	Scope             string   `json:"scope"`
}

// audience accepts "aud" as a string or as a list of strings.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*a = audience{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

// reject returns an error that wraps auth.ErrInvalidToken.
// The reason is a fixed text. It never contains the token.
func reject(reason string) error {
	return fmt.Errorf("%w: %s", auth.ErrInvalidToken, reason)
}

func unixTime(f float64) time.Time {
	sec, frac := math.Modf(f)
	return time.Unix(int64(sec), int64(frac*1e9))
}

// Verify implements auth.TokenVerifier (design §4.1, steps 1 to 6, 9 and 10).
// Steps 7 and 8 (email_verified and group) are in RequireAuthorized,
// because they give 403 and not 401.
func (v *Verifier) Verify(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	// Step 1: algorithm and signature.
	if _, err := jose.ParseSignedCompact(token, v.algs); err != nil {
		return nil, reject("malformed token or algorithm not allowed")
	}
	payload, err := v.keys.VerifySignature(ctx, token)
	if errors.Is(err, ErrKeySetUnavailable) {
		// An IdP outage is not a bad token: the client must not log in again.
		return nil, fmt.Errorf("oauth: %w", ErrKeySetUnavailable)
	}
	if err != nil {
		return nil, reject("signature not valid")
	}
	var c claims
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, reject("claims not valid")
	}

	// Step 2: issuer.
	if c.Issuer != v.cfg.Issuer {
		return nil, reject("issuer not valid")
	}
	// Step 3: expiration and not-before, with clock skew.
	now := v.now()
	if c.Expiry == nil {
		return nil, reject("token has no expiration")
	}
	exp := unixTime(*c.Expiry)
	if now.After(exp.Add(v.cfg.ClockSkew)) {
		return nil, reject("token expired")
	}
	if c.NotBefore != nil && now.Add(v.cfg.ClockSkew).Before(unixTime(*c.NotBefore)) {
		return nil, reject("token not valid yet")
	}
	// Step 4: an access token, not an ID token.
	if c.Type != "Bearer" {
		return nil, reject("not an access token")
	}
	// Step 5: audience.
	if !slices.Contains(c.Audience, v.cfg.Audience) {
		return nil, reject("audience not valid")
	}
	// Step 6: authorized party (client ID).
	if !slices.Contains(v.cfg.AllowedAZP, c.AZP) {
		return nil, reject("client not allowed")
	}
	if c.Subject == "" {
		return nil, reject("token has no subject")
	}

	verified, _ := c.EmailVerified.(bool)
	id := Identity{
		Issuer:            c.Issuer,
		Subject:           c.Subject,
		Email:             c.Email,
		EmailVerified:     verified,
		Name:              c.Name,
		PreferredUsername: c.PreferredUsername,
	}
	// Steps 9 and 10: user key for the MCP session and for the account link.
	return &auth.TokenInfo{
		Scopes:     strings.Fields(c.Scope),
		Expiration: exp,
		UserID:     UserID(c.Issuer, c.Subject),
		Extra:      map[string]any{identityKey: id},
	}, nil
}
