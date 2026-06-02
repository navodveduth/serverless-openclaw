// wake-proxy is the serverless control plane for OpenClaw on Kubernetes.
// It wakes per-user pods on demand and hibernates them when idle.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/openclaw-serverless/wake-proxy/internal/config"
	"github.com/openclaw-serverless/wake-proxy/internal/k8s"
	"github.com/openclaw-serverless/wake-proxy/internal/metrics"
	"github.com/openclaw-serverless/wake-proxy/internal/podmanager"
	"github.com/openclaw-serverless/wake-proxy/internal/proxy"
	"github.com/openclaw-serverless/wake-proxy/internal/reaper"
	"github.com/openclaw-serverless/wake-proxy/internal/telegram"
)

func main() {
	cfg := config.Load()
	logger := newLogger(cfg.LogLevel)
	slog.SetDefault(logger)

	// Kubernetes client
	client, err := k8s.NewClient()
	if err != nil {
		logger.Error("failed to create k8s client", "error", err)
		os.Exit(1)
	}

	// Core components
	pods := podmanager.New(cfg, client, logger.With("component", "podmanager"))
	idleReaper := reaper.New(cfg, pods, logger.With("component", "reaper"))
	proxyHandler := proxy.New(pods, logger.With("component", "proxy"))
	metricsHandler := metrics.New(pods)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Sync any pods that survived a proxy restart
	if err := pods.SyncExisting(ctx); err != nil {
		logger.Warn("failed to sync existing pods", "error", err)
	}

	// Background goroutines
	go idleReaper.Run(ctx)
	pods.StartWatcher(ctx)

	// Telegram bot (if token configured)
	if cfg.TelegramBotToken != "" {
		tgBot := telegram.New(cfg.TelegramBotToken, pods, logger.With("component", "telegram"))
		go tgBot.Run(ctx)
	}

	// Metrics server
	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", metricsHandler)
	metricsSrv := &http.Server{Addr: cfg.MetricsAddr, Handler: metricsMux}
	go serve(metricsSrv, logger, "metrics")

	// Main proxy server
	proxySrv := &http.Server{Addr: cfg.ListenAddr, Handler: proxyHandler}
	go func() {
		logger.Info("wake-proxy starting",
			"addr", cfg.ListenAddr,
			"metrics", cfg.MetricsAddr,
			"namespace", cfg.Namespace,
			"idle_timeout", cfg.IdleTimeout,
			"buffer_timeout", cfg.BufferTimeout,
			"image", cfg.OpenClawImage,
		)
		if err := proxySrv.ListenAndServe(); err != http.ErrServerClosed {
			logger.Error("proxy server error", "error", err)
			os.Exit(1)
		}
	}()

	// Graceful shutdown on SIGTERM / SIGINT
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	<-sig
	logger.Info("shutting down...")
	cancel()

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutCancel()
	_ = proxySrv.Shutdown(shutCtx)
	_ = metricsSrv.Shutdown(shutCtx)
}

func serve(srv *http.Server, logger *slog.Logger, name string) {
	logger.Info("server starting", "name", name, "addr", srv.Addr)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		logger.Error("server error", "name", name, "error", err)
	}
}

func newLogger(level string) *slog.Logger {
	lvl := slog.LevelInfo
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
}
