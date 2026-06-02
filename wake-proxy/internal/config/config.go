package config

import (
	"os"
	"strconv"
	"time"
)

// Config holds all configurable parameters loaded from environment variables.
type Config struct {
	// Kubernetes
	Namespace string

	// OpenClaw user pod settings
	OpenClawImage   string
	PodCPURequest   string
	PodCPULimit     string
	PodMemRequest   string
	PodMemLimit     string
	PVCStorageSize  string
	PVCStorageClass string

	// Lifecycle timing
	IdleTimeout    time.Duration
	BufferTimeout  time.Duration
	ReaperInterval time.Duration

	// Telegram
	TelegramBotToken string

	// LLM Provider
	OpenAIAPIKey string

	// Server
	ListenAddr  string
	MetricsAddr string
	LogLevel    string
}

// Load reads configuration from environment variables with sensible defaults.
func Load() Config {
	return Config{
		Namespace:       envOr("NAMESPACE", "openclaw-serverless"),
		OpenClawImage:   envOr("OPENCLAW_IMAGE", "openclaw-serverless/openclaw:latest"),
		IdleTimeout:     envDuration("IDLE_TIMEOUT", 300),
		BufferTimeout:   envDuration("BUFFER_TIMEOUT", 90),
		ReaperInterval:  envDuration("REAPER_INTERVAL", 30),
		PodCPURequest:   envOr("POD_CPU_REQUEST", "250m"),
		PodCPULimit:     envOr("POD_CPU_LIMIT", "1000m"),
		PodMemRequest:   envOr("POD_MEMORY_REQUEST", "512Mi"),
		PodMemLimit:     envOr("POD_MEMORY_LIMIT", "1024Mi"),
		PVCStorageSize:  envOr("PVC_STORAGE_SIZE", "1Gi"),
		PVCStorageClass: envOr("PVC_STORAGE_CLASS", "standard"),
		TelegramBotToken: envOr("TELEGRAM_BOT_TOKEN", ""),
		OpenAIAPIKey:     envOr("OPENAI_API_KEY", ""),
		ListenAddr:      envOr("LISTEN_ADDR", ":8080"),
		MetricsAddr:     envOr("METRICS_ADDR", ":9090"),
		LogLevel:        envOr("LOG_LEVEL", "info"),
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envDuration(key string, defaultSec int) time.Duration {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return time.Duration(n) * time.Second
		}
	}
	return time.Duration(defaultSec) * time.Second
}
