// Package telegram implements a Telegram bot that wakes OpenClaw pods on demand.
// It polls Telegram only when the user's pod is NOT running. Once the pod is up,
// OpenClaw's built-in Telegram channel takes over message handling.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/openclaw-serverless/wake-proxy/internal/podmanager"
)

// Bot manages Telegram long-polling for wake-on-message.
type Bot struct {
	token   string
	ownerID string // single-user: Telegram user ID that owns this instance
	pods    *podmanager.Manager
	logger  *slog.Logger
	client  *http.Client
}

// New creates a Telegram bot instance.
func New(token string, pods *podmanager.Manager, logger *slog.Logger) *Bot {
	return &Bot{
		token:  token,
		pods:   pods,
		logger: logger,
		client: &http.Client{Timeout: 60 * time.Second},
	}
}

// Run starts the wake-on-message polling loop. Blocks until ctx is cancelled.
// Strategy:
//   - If user pod is NOT running: poll Telegram, wake pod on message, reply "waking up..."
//   - If user pod IS running: stop polling (OpenClaw handles messages natively), check every 10s
func (b *Bot) Run(ctx context.Context) {
	b.logger.Info("telegram wake-bot starting")
	offset := 0

	for {
		select {
		case <-ctx.Done():
			b.logger.Info("telegram wake-bot stopping")
			return
		default:
		}

		// Check if any user pod is already running with telegram configured
		if b.isAnyPodActive() {
			// OpenClaw is handling Telegram natively; sleep and re-check
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
			continue
		}

		// No active pod - poll Telegram for incoming messages to trigger wake
		updates, err := b.getUpdates(ctx, offset)
		if err != nil {
			b.logger.Error("telegram getUpdates failed", "error", err)
			time.Sleep(3 * time.Second)
			continue
		}

		for _, u := range updates {
			offset = u.UpdateID + 1
			if u.Message == nil || u.Message.Text == "" {
				continue
			}
			b.handleWakeMessage(ctx, u)
		}
	}
}

func (b *Bot) isAnyPodActive() bool {
	snap := b.pods.Snapshot()
	for _, s := range snap {
		if s.Status == podmanager.StatusReady || s.Status == podmanager.StatusCreating {
			return true
		}
	}
	return false
}

func (b *Bot) handleWakeMessage(ctx context.Context, u update) {
	chatID := u.Message.Chat.ID
	userID := strconv.FormatInt(u.Message.From.ID, 10)
	text := u.Message.Text

	b.logger.Info("telegram wake trigger",
		"user", userID, "chat", chatID, "text_len", len(text))

	// Handle /start
	if text == "/start" {
		b.sendMessage(chatID, "Welcome to OpenClaw! Send me any message and I'll wake your personal AI assistant.")
		return
	}

	// Send "waking up" message
	b.sendMessage(chatID, "Waking up your assistant... please wait a moment.")

	// Wake the pod
	_, err := b.pods.EnsurePod(ctx, userID)
	if err != nil {
		b.logger.Error("failed to wake pod for telegram user", "user", userID, "error", err)
		b.sendMessage(chatID, fmt.Sprintf("Failed to wake assistant: %s", err))
		return
	}
	b.pods.TouchActivity(userID)

	// Pod is now ready - OpenClaw's built-in Telegram channel will connect
	// and pick up messages. Sleep to avoid any getUpdates race.
	b.logger.Info("pod woken via telegram, yielding to OpenClaw", "user", userID)
}

// ---------- Telegram API ----------

func (b *Bot) getUpdates(ctx context.Context, offset int) ([]update, error) {
	url := fmt.Sprintf("https://api.telegram.org/bot%s/getUpdates?offset=%d&timeout=5&allowed_updates=[\"message\"]", b.token, offset)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result apiResponse[[]update]
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}
	if !result.OK {
		return nil, fmt.Errorf("telegram API error: %d %s", result.ErrorCode, result.Description)
	}
	return result.Result, nil
}

func (b *Bot) sendMessage(chatID int64, text string) {
	if len(text) > 4096 {
		text = text[:4093] + "..."
	}

	payload := map[string]interface{}{
		"chat_id": chatID,
		"text":    text,
	}
	body, _ := json.Marshal(payload)

	url := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", b.token)
	resp, err := b.client.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		b.logger.Error("telegram sendMessage failed", "chat", chatID, "error", err)
		return
	}
	resp.Body.Close()
}

// ---------- types ----------

type apiResponse[T any] struct {
	OK          bool   `json:"ok"`
	Result      T      `json:"result"`
	ErrorCode   int    `json:"error_code,omitempty"`
	Description string `json:"description,omitempty"`
}

type update struct {
	UpdateID int      `json:"update_id"`
	Message  *message `json:"message,omitempty"`
}

type message struct {
	MessageID int    `json:"message_id"`
	From      *user  `json:"from,omitempty"`
	Chat      chat   `json:"chat"`
	Text      string `json:"text"`
}

type user struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

type chat struct {
	ID int64 `json:"id"`
}
