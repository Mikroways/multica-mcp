package httpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Mikroways/multica-mcp/internal/oauth"
)

// requestInfo collects safe data about a request for the access log.
// The inner handlers fill it; the access log writes it.
type requestInfo struct {
	sub    string
	reason string
}

type requestInfoKey struct{}

func infoFrom(ctx context.Context) *requestInfo {
	ri, _ := ctx.Value(requestInfoKey{}).(*requestInfo)
	return ri
}

// statusRecorder keeps the response status. It passes Flush to the
// underlying writer, because Streamable HTTP uses server-sent events.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// accessLog writes one log line per request. It logs only the matched route
// pattern (never the raw path or the query), the method, the status,
// the duration and the Keycloak subject. It never logs headers or bodies.
func accessLog(log *slog.Logger, mux *http.ServeMux) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ri := &requestInfo{}
			r = r.WithContext(context.WithValue(r.Context(), requestInfoKey{}, ri))
			rec := &statusRecorder{ResponseWriter: w}
			next.ServeHTTP(rec, r)

			route := "unmatched"
			if _, pattern := mux.Handler(r); pattern != "" {
				route = pattern
			}
			attrs := []any{
				slog.String("method", r.Method),
				slog.String("route", route),
				slog.Int("status", rec.status),
				slog.Int64("duration_ms", time.Since(start).Milliseconds()),
			}
			if ri.sub != "" {
				attrs = append(attrs, slog.String("sub", ri.sub))
			}
			if ri.reason != "" {
				attrs = append(attrs, slog.String("reason", ri.reason))
			}
			log.Info("request", attrs...)
		})
	}
}

// recoverer turns a panic into a 500. It never logs the panic value,
// because it can contain request data.
func recoverer(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if v := recover(); v != nil {
					if v == http.ErrAbortHandler {
						panic(v)
					}
					log.Error("panic recovered", slog.String("method", r.Method))
					http.Error(w, "internal error", http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// recordSubject copies the Keycloak subject to the request info.
// It runs after auth.RequireBearerToken.
func recordSubject(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, ok := oauth.IdentityFromTokenInfo(auth.TokenInfoFromContext(r.Context())); ok {
			if ri := infoFrom(r.Context()); ri != nil {
				ri.sub = id.Subject
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Errors that the client sees. They do not say which check failed (review B1).
var (
	errClientInvalidToken = auth.ErrInvalidToken
	errClientUnavailable  = errors.New("service unavailable")
)

// countingVerifier wraps verify. On failure it records the reason for
// the access log and the metrics, and returns a fixed error to the client.
// The reason is the verifier error text, which never contains the token
// (see oauth.Verifier).
func countingVerifier(verify auth.TokenVerifier, m *Metrics) auth.TokenVerifier {
	return func(ctx context.Context, token string, r *http.Request) (*auth.TokenInfo, error) {
		ti, err := verify(ctx, token, r)
		if err == nil {
			return ti, nil
		}
		reason, clientErr := "invalid_token", errClientInvalidToken
		if !errors.Is(err, auth.ErrInvalidToken) {
			reason, clientErr = "verifier_error", errClientUnavailable
		}
		m.AuthRejections.WithLabelValues(reason).Inc()
		if ri := infoFrom(r.Context()); ri != nil {
			ri.reason = err.Error()
		}
		return nil, clientErr
	}
}

// errInternal is the error that the client gets after a recovered panic.
var errInternal = errors.New("internal error")

// instrumentTools wraps every MCP method handler of s:
//   - It recovers a panic. The MCP SDK runs each request in its own goroutine,
//     so the HTTP recoverer does not see these panics. It never logs the panic value.
//   - It logs and counts each tools/call. It logs only names of registered
//     tools: a client can send any text as the tool name. It never logs the arguments.
//
// NewPublic reads the tool names once: register all tools before NewPublic.
func instrumentTools(s *mcp.Server, known []string, log *slog.Logger, m *Metrics) {
	s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (res mcp.Result, err error) {
			call, isCall := req.(*mcp.CallToolRequest)
			isCall = isCall && method == "tools/call"
			start := time.Now()
			panicked := false
			func() {
				defer func() {
					if v := recover(); v != nil {
						panicked = true
						res, err = nil, errInternal
					}
				}()
				res, err = next(ctx, method, req)
			}()

			if !isCall {
				if panicked {
					log.Error("panic recovered", slog.String("method", "mcp"))
				}
				return res, err
			}
			tool := "unknown"
			if call.Params != nil && slices.Contains(known, call.Params.Name) {
				tool = call.Params.Name
			}
			result := "ok"
			switch {
			case panicked:
				result = "panic"
			case err != nil:
				result = "error"
			default:
				if r, ok := res.(*mcp.CallToolResult); ok && r.IsError {
					result = "tool_error"
				}
			}
			m.ToolCalls.WithLabelValues(tool, result).Inc()

			attrs := []any{
				slog.String("tool", tool),
				slog.String("result", result),
				slog.Int64("duration_ms", time.Since(start).Milliseconds()),
			}
			if call.Extra != nil {
				if id, ok := oauth.IdentityFromTokenInfo(call.Extra.TokenInfo); ok {
					attrs = append(attrs, slog.String("sub", id.Subject))
				}
			}
			if panicked {
				log.Error("tool panic recovered", attrs...)
			} else {
				log.Info("tool call", attrs...)
			}
			return res, err
		}
	})
}
