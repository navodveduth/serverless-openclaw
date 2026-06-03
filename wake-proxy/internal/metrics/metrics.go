// Package metrics exposes Prometheus-format metrics about user pods.
package metrics

import (
	"fmt"
	"net/http"

	"github.com/openclaw-serverless/wake-proxy/internal/podmanager"
)

// Handler serves /metrics in Prometheus exposition format.
type Handler struct {
	pods *podmanager.Manager
}

// New creates a metrics handler.
func New(pods *podmanager.Manager) *Handler {
	return &Handler{pods: pods}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	snap := h.pods.Snapshot()

	total := len(snap)
	ready := 0
	creating := 0
	for _, s := range snap {
		switch s.Status {
		case podmanager.StatusReady:
			ready++
		case podmanager.StatusCreating:
			creating++
		}
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintf(w, "# HELP openclaw_pods_total Total tracked user pods\n")
	fmt.Fprintf(w, "# TYPE openclaw_pods_total gauge\n")
	fmt.Fprintf(w, "openclaw_pods_total %d\n", total)
	fmt.Fprintf(w, "# HELP openclaw_pods_ready User pods in ready state\n")
	fmt.Fprintf(w, "# TYPE openclaw_pods_ready gauge\n")
	fmt.Fprintf(w, "openclaw_pods_ready %d\n", ready)
	fmt.Fprintf(w, "# HELP openclaw_pods_creating User pods currently starting\n")
	fmt.Fprintf(w, "# TYPE openclaw_pods_creating gauge\n")
	fmt.Fprintf(w, "openclaw_pods_creating %d\n", creating)
}
