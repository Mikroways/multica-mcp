package oauth

import "github.com/modelcontextprotocol/go-sdk/auth"

// identityKey is the key of the Identity in auth.TokenInfo.Extra.
const identityKey = "identity"

// Identity is the user data that the server takes from a verified access token.
type Identity struct {
	Issuer            string
	Subject           string
	Email             string
	EmailVerified     bool // true only if the claim is the JSON boolean true
	Name              string
	PreferredUsername string
	Groups            []string
}

// UserID returns the user key: issuer and subject.
// The MCP SDK uses it to bind a session to one user.
func UserID(iss, sub string) string { return iss + "|" + sub }

// DisplayName returns the name to show to the user.
func (id Identity) DisplayName() string {
	switch {
	case id.Name != "":
		return id.Name
	case id.PreferredUsername != "":
		return id.PreferredUsername
	default:
		return "usuario"
	}
}

// IdentityFromTokenInfo returns the Identity that the Verifier put in ti.
func IdentityFromTokenInfo(ti *auth.TokenInfo) (Identity, bool) {
	if ti == nil || ti.Extra == nil {
		return Identity{}, false
	}
	id, ok := ti.Extra[identityKey].(Identity)
	return id, ok
}
