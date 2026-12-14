package httpserver

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Mikroways/multica-mcp/internal/logging"
)

func TestPanicIsRecovered(t *testing.T) {
	const secret = "s3cr3t-value-in-panic"
	var buf bytes.Buffer
	h := recoverer(logging.New(&buf, slog.LevelDebug))(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(secret)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), secret) || strings.Contains(buf.String(), secret) {
		t.Fatalf("panic value leaked: body=%q logs=%q", rec.Body, buf.String())
	}
	if !strings.Contains(buf.String(), "panic recovered") {
		t.Fatalf("no log line: %q", buf.String())
	}
}
