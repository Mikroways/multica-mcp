// Package logging builds the JSON logger of the server.
//
// The code must not log secrets. This package adds a second barrier: it
// replaces every value that looks like a token with "[REDACTED]".
package logging

import (
	"io"
	"log/slog"
	"strings"
)

const redacted = "[REDACTED]"

// tokenMarkers are substrings that identify a secret value:
// a JWT ("eyJ"), a Multica PAT ("mul_"), a Multica task token ("mat_")
// and an Authorization header value ("bearer ").
var tokenMarkers = []string{"eyj", "mul_", "mat_", "bearer "}

// Redact returns "[REDACTED]" if s looks like it contains a token.
// Otherwise it returns s.
func Redact(s string) string {
	lower := strings.ToLower(s)
	for _, m := range tokenMarkers {
		if strings.Contains(lower, m) {
			return redacted
		}
	}
	return s
}

// New returns a JSON logger that writes to w and redacts token-shaped values.
func New(w io.Writer, level slog.Level) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: replaceAttr,
	}))
}

func replaceAttr(_ []string, a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		a.Value = slog.StringValue(Redact(v.String()))
	case slog.KindAny:
		switch x := v.Any().(type) {
		case error:
			a.Value = slog.StringValue(Redact(x.Error()))
		case interface{ String() string }:
			a.Value = slog.StringValue(Redact(x.String()))
		default:
			a.Value = slog.StringValue(Redact(v.String()))
		}
	}
	return a
}
