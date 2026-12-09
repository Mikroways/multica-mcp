package httpserver

import (
	"net/http"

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
func NewInternal(reg *prometheus.Registry) http.Handler {
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	}
	mux.HandleFunc("GET /healthz", ok)
	mux.HandleFunc("GET /readyz", ok)
	mux.Handle("GET /metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	return mux
}
