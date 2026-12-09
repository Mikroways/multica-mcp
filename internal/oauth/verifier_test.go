package oauth_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/Mikroways/multica-mcp/internal/oauth"
	"github.com/Mikroways/multica-mcp/internal/oauth/oauthtest"
)

func newVerifier(t *testing.T, s *oauthtest.Signer) *oauth.Verifier {
	t.Helper()
	v, err := oauth.NewVerifier(oauth.Config{
		Issuer:      oauthtest.Issuer,
		Audience:    oauthtest.Audience,
		AllowedAZP:  []string{oauthtest.ClientID},
		AllowedAlgs: []string{"RS256"},
		ClockSkew:   30 * time.Second,
	}, s.KeySet())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestAcceptsValidToken(t *testing.T) {
	s := oauthtest.NewSigner()
	v := newVerifier(t, s)
	exp := time.Now().Add(4 * time.Minute).Truncate(time.Second)
	tok := s.Token("user-a", func(c map[string]any) { c["exp"] = exp.Unix() })

	ti, err := v.Verify(context.Background(), tok, nil)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if ti.UserID != oauthtest.Issuer+"|user-a" {
		t.Errorf("UserID = %q", ti.UserID)
	}
	if !ti.Expiration.Equal(exp) {
		t.Errorf("Expiration = %v, want %v", ti.Expiration, exp)
	}
	id, ok := oauth.IdentityFromTokenInfo(ti)
	if !ok {
		t.Fatal("no identity")
	}
	want := oauth.Identity{
		Issuer: oauthtest.Issuer, Subject: "user-a", Email: oauthtest.Email,
		EmailVerified: true, Name: oauthtest.Name, PreferredUsername: "aperez",
		Groups: []string{oauthtest.Group},
	}
	if id.Issuer != want.Issuer || id.Subject != want.Subject || id.Email != want.Email ||
		!id.EmailVerified || id.Name != want.Name || id.PreferredUsername != want.PreferredUsername ||
		len(id.Groups) != 1 || id.Groups[0] != oauthtest.Group {
		t.Errorf("identity = %+v", id)
	}
}

func TestAcceptsAudienceAsString(t *testing.T) {
	s := oauthtest.NewSigner()
	tok := s.Token("user-a", func(c map[string]any) { c["aud"] = oauthtest.Audience })
	if _, err := newVerifier(t, s).Verify(context.Background(), tok, nil); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestAcceptsWithinClockSkew(t *testing.T) {
	s := oauthtest.NewSigner()
	tok := s.Token("user-a", func(c map[string]any) { c["exp"] = time.Now().Add(-10 * time.Second).Unix() })
	if _, err := newVerifier(t, s).Verify(context.Background(), tok, nil); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

// rejections lists every token that must fail with auth.ErrInvalidToken.
func rejections(s *oauthtest.Signer) map[string]string {
	return rejectionTokens(s)
}

// rejectionReasons maps each case of rejections to the expected error reason.
var rejectionReasons = map[string]string{
	"id token":        "not an access token",
	"no typ":          "not an access token",
	"other audience":  "audience not valid",
	"azp not allowed": "client not allowed",
	"no azp":          "client not allowed",
	"alg HS256":       "algorithm not allowed",
	"alg RS512":       "algorithm not allowed",
	"expired":         "token expired",
	"no exp":          "no expiration",
	"not yet valid":   "not valid yet",
	"wrong issuer":    "issuer not valid",
	"bad signature":   "signature not valid",
	"malformed":       "malformed",
	"empty":           "malformed",
	"missing sub":     "no subject",
}

func rejectionTokens(s *oauthtest.Signer) map[string]string {
	other := oauthtest.NewSigner()
	return map[string]string{
		"id token": s.Token("u", func(c map[string]any) { c["typ"] = "ID" }),
		"no typ":   s.Token("u", func(c map[string]any) { delete(c, "typ") }),
		"other audience": s.Token("u", func(c map[string]any) {
			c["aud"] = []string{"otro-client", "account"}
		}),
		"azp not allowed": s.Token("u", func(c map[string]any) { c["azp"] = "otro-client" }),
		"no azp":          s.Token("u", func(c map[string]any) { delete(c, "azp") }),
		"alg HS256":       s.Sign(jose.HS256, oauthtest.Claims("u")),
		"alg RS512":       s.Sign(jose.RS512, oauthtest.Claims("u")),
		"expired": s.Token("u", func(c map[string]any) {
			c["exp"] = time.Now().Add(-31 * time.Second).Unix()
		}),
		"no exp": s.Token("u", func(c map[string]any) { delete(c, "exp") }),
		"not yet valid": s.Token("u", func(c map[string]any) {
			c["nbf"] = time.Now().Add(2 * time.Minute).Unix()
		}),
		"wrong issuer":  s.Token("u", func(c map[string]any) { c["iss"] = "https://evil.example/realms/x" }),
		"bad signature": other.Token("u", nil),
		"malformed":     "eyJhbGciOiJSUzI1NiJ9.not-a-token",
		"empty":         "",
		"missing sub":   s.Token("", nil),
	}
}

func TestRejections(t *testing.T) {
	s := oauthtest.NewSigner()
	v := newVerifier(t, s)
	for name, tok := range rejections(s) {
		t.Run(name, func(t *testing.T) {
			ti, err := v.Verify(context.Background(), tok, nil)
			if err == nil {
				t.Fatalf("accepted: %+v", ti)
			}
			if !errors.Is(err, auth.ErrInvalidToken) {
				t.Fatalf("error does not wrap ErrInvalidToken: %v", err)
			}
			if want := rejectionReasons[name]; want == "" || !strings.Contains(err.Error(), want) {
				t.Fatalf("error = %q, want reason %q", err, want)
			}
		})
	}
}

func TestErrorsDoNotContainToken(t *testing.T) {
	s := oauthtest.NewSigner()
	v := newVerifier(t, s)
	for name, tok := range rejections(s) {
		_, err := v.Verify(context.Background(), tok, nil)
		if err == nil {
			continue
		}
		msg := err.Error()
		if (tok != "" && strings.Contains(msg, tok)) || strings.Contains(msg, "eyJ") {
			t.Errorf("%s: error leaks token: %s", name, msg)
		}
	}
}

func TestNewVerifierRejectsUnsafeConfig(t *testing.T) {
	base := oauth.Config{
		Issuer: oauthtest.Issuer, Audience: oauthtest.Audience,
		AllowedAZP: []string{oauthtest.ClientID}, AllowedAlgs: []string{"RS256"},
	}
	cases := map[string]func(*oauth.Config){
		"alg none":    func(c *oauth.Config) { c.AllowedAlgs = []string{"none"} },
		"alg HS256":   func(c *oauth.Config) { c.AllowedAlgs = []string{"RS256", "HS256"} },
		"no algs":     func(c *oauth.Config) { c.AllowedAlgs = nil },
		"unknown alg": func(c *oauth.Config) { c.AllowedAlgs = []string{"XX1"} },
		"no audience": func(c *oauth.Config) { c.Audience = "" },
		"no issuer":   func(c *oauth.Config) { c.Issuer = "" },
		"no azp":      func(c *oauth.Config) { c.AllowedAZP = nil },
		"azp equals audience": func(c *oauth.Config) {
			c.AllowedAZP = []string{oauthtest.ClientID, oauthtest.Audience}
		},
	}
	for name, mutate := range cases {
		c := base
		mutate(&c)
		if _, err := oauth.NewVerifier(c, oauthtest.NewSigner().KeySet()); err == nil {
			t.Errorf("%s: NewVerifier accepted unsafe config", name)
		}
	}
	if _, err := oauth.NewVerifier(base, oauthtest.NewSigner().KeySet()); err != nil {
		t.Errorf("base config rejected: %v", err)
	}
}
