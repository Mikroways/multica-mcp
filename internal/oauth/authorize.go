package oauth

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

// Rejection reasons of RequireAuthorized. They are safe to log and to use as metric labels.
const (
	ReasonNoIdentity       = "no_identity"
	ReasonEmailNotVerified = "email_not_verified"
)

// RequireAuthorized applies step 7 of design §4.1.
// It must run after auth.RequireBearerToken.
//
// The user must have an email with email_verified = true (the JSON boolean).
// Step 8 (group) does not apply: decision D2 lets every user of the realm
// with a verified email operate.
// If the check fails, the handler responds 403 and calls onReject with the reason.
func RequireAuthorized(onReject func(r *http.Request, reason string)) func(http.Handler) http.Handler {
	if onReject == nil {
		onReject = func(*http.Request, string) {}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, ok := IdentityFromTokenInfo(auth.TokenInfoFromContext(r.Context()))
			switch {
			case !ok:
				onReject(r, ReasonNoIdentity)
				http.Error(w, "No pude leer tu identidad.", http.StatusForbidden)
			case id.Email == "" || !id.EmailVerified:
				onReject(r, ReasonEmailNotVerified)
				http.Error(w, "Tu email no está verificado en Keycloak.", http.StatusForbidden)
			default:
				next.ServeHTTP(w, r)
			}
		})
	}
}
