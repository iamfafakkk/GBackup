package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"gobackup-web/internal/models"
)

// Send dispatches backup status alerts to Telegram and/or Webhook (e.g. WhatsApp gateway, Discord, Slack).
func Send(ctx context.Context, cfg models.NotificationSettings, title, message, status string) error {
	if !cfg.Enabled {
		return nil
	}
	var errs []string
	client := &http.Client{Timeout: 15 * time.Second}

	if token := strings.TrimSpace(cfg.TelegramToken); token != "" {
		chatID := strings.TrimSpace(cfg.TelegramChatID)
		if chatID == "" {
			errs = append(errs, "telegram_chat_id kosong")
		} else {
			if err := sendTelegram(ctx, client, token, chatID, title, message); err != nil {
				errs = append(errs, "telegram: "+err.Error())
			}
		}
	}

	if wh := strings.TrimSpace(cfg.WebhookURL); wh != "" {
		if err := sendWebhook(ctx, client, wh, cfg.WebhookSecret, title, message, status); err != nil {
			errs = append(errs, "webhook: "+err.Error())
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func sendTelegram(ctx context.Context, client *http.Client, token, chatID, title, message string) error {
	endpoint := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", token)
	payload := map[string]any{
		"chat_id": chatID,
		"text":    title + "\n\n" + message,
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func sendWebhook(ctx context.Context, client *http.Client, url, secret, title, message, status string) error {
	payload := map[string]any{
		"event":     "backup." + status,
		"status":    status,
		"title":     title,
		"message":   message,
		"timestamp": time.Now().Format(time.RFC3339),
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(secret) != "" {
		req.Header.Set("X-GoBackup-Secret", secret)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
