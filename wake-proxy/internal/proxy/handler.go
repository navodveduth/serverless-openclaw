// Package proxy implements the HTTP reverse proxy that routes inbound requests
// to user pods, waking them on demand.
package proxy

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/openclaw-serverless/wake-proxy/internal/podmanager"
)

// ignoredPaths are browser/crawler noise that should never create pods.
var ignoredPaths = map[string]bool{
	"favicon.ico": true,
	"robots.txt":  true,
	".well-known": true,
}

// Handler implements http.Handler for the wake proxy.
type Handler struct {
	pods   *podmanager.Manager
	logger *slog.Logger
}

// New creates a proxy handler.
func New(pods *podmanager.Manager, logger *slog.Logger) *Handler {
	return &Handler{pods: pods, logger: logger}
}

// ServeHTTP routes requests.
//
//	/healthz      → 200 OK
//	/api/pods     → JSON list of tracked pods
//	/{userID}/... → wake pod if needed, reverse-proxy to it
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	switch path {
	case "/healthz":
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"ok"}`)
		return
	case "/api/pods":
		h.handleListPods(w)
		return
	}

	// Extract user ID: /{userID}/...
	parts := strings.SplitN(strings.TrimPrefix(path, "/"), "/", 2)
	if len(parts) == 0 || parts[0] == "" {
		http.Error(w, `{"error":"missing user ID in path, use /{userID}/..."}`, http.StatusBadRequest)
		return
	}

	userID := parts[0]
	if ignoredPaths[userID] {
		http.NotFound(w, r)
		return
	}

	h.proxyToUser(w, r, userID, parts)
}

func (h *Handler) proxyToUser(w http.ResponseWriter, r *http.Request, userID string, parts []string) {
	state, err := h.pods.EnsurePod(r.Context(), userID)
	if err != nil {
		h.logger.Error("failed to ensure pod", "user", userID, "error", err)
		http.Error(w, fmt.Sprintf(`{"error":"failed to wake pod: %s"}`, err), http.StatusServiceUnavailable)
		return
	}

	h.pods.TouchActivity(userID)

	target, _ := url.Parse(fmt.Sprintf("http://%s:18789", state.PodIP))
	rp := httputil.NewSingleHostReverseProxy(target)
	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		h.logger.Error("proxy error", "user", userID, "target", target, "error", err)
		http.Error(w, `{"error":"upstream unavailable"}`, http.StatusBadGateway)
	}

	// Strip /{userID} prefix before forwarding.
	if len(parts) > 1 {
		r.URL.Path = "/" + parts[1]
	} else {
		r.URL.Path = "/"
	}
	rp.ServeHTTP(w, r)
}

func (h *Handler) handleListPods(w http.ResponseWriter) {
	snap := h.pods.Snapshot()

	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, "[")
	for i, s := range snap {
		if i > 0 {
			fmt.Fprint(w, ",")
		}
		fmt.Fprintf(w,
			`{"user":%q,"pod":%q,"status":%q,"idle_seconds":%d}`,
			s.UserID, s.PodName, s.Status,
			int(s.IdleSeconds()))
	}
	fmt.Fprint(w, "]")
}
