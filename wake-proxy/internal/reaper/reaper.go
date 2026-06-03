// Package reaper runs a background loop that terminates idle user pods.
package reaper

import (
	"context"
	"log/slog"
	"time"

	"github.com/openclaw-serverless/wake-proxy/internal/config"
	"github.com/openclaw-serverless/wake-proxy/internal/podmanager"
)

// Reaper periodically scans for idle pods and deletes them.
type Reaper struct {
	cfg     config.Config
	pods    *podmanager.Manager
	logger  *slog.Logger
}

// New creates a reaper.
func New(cfg config.Config, pods *podmanager.Manager, logger *slog.Logger) *Reaper {
	return &Reaper{cfg: cfg, pods: pods, logger: logger}
}

// Run blocks until ctx is cancelled, checking for idle pods every ReaperInterval.
func (r *Reaper) Run(ctx context.Context) {
	ticker := time.NewTicker(r.cfg.ReaperInterval)
	defer ticker.Stop()

	r.logger.Info("idle reaper started", "interval", r.cfg.ReaperInterval, "timeout", r.cfg.IdleTimeout)

	for {
		select {
		case <-ctx.Done():
			r.logger.Info("idle reaper stopped")
			return
		case <-ticker.C:
			r.reap(ctx)
		}
	}
}

func (r *Reaper) reap(ctx context.Context) {
	for _, userID := range r.pods.IdlePods() {
		if err := r.pods.DeletePod(ctx, userID); err != nil {
			r.logger.Error("failed to reap pod", "user", userID, "error", err)
		}
	}
}
