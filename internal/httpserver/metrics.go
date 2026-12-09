package httpserver

import (
	"context"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds the Prometheus metrics of the server.
type Metrics struct {
	ToolCalls      *prometheus.CounterVec // labels: tool, result
	AuthRejections *prometheus.CounterVec // labels: reason
}

// NewMetrics creates the metrics and registers them in reg.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		ToolCalls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "multica_mcp_tool_calls_total",
			Help: "MCP tool calls by tool and result.",
		}, []string{"tool", "result"}),
		AuthRejections: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "multica_mcp_auth_rejections_total",
			Help: "Requests to /mcp rejected by authentication or authorization, by reason.",
		}, []string{"reason"}),
	}
	reg.MustRegister(m.ToolCalls, m.AuthRejections,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// NewInternal returns the handler of the internal listener: /healthz, /readyz and /metrics.
// Do not publish it outside the cluster.
//
// /readyz calls ready: the pod gets traffic only when the JWKS is loaded and
// the store answers (review M1). The body never has the error text.
func NewInternal(reg *prometheus.Registry, ready func(context.Context) error) http.Handler {
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	}
	mux.HandleFunc("GET /healthz", ok)
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err := ready(ctx); err != nil {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		ok(w, r)
	})
	mux.Handle("GET /metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	return mux
}
