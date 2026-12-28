package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	telegramAPI     = "https://api.telegram.org"
	telegramMaxText = 4000 // Telegram sınırı 4096
	telegramGiveUp  = time.Hour
	lateAfter       = time.Minute
)

var levelMark = map[level]string{levelCritical: "🔴", levelWarn: "🟡", levelOK: "🟢", levelInfo: "🔵"}

// Telegram, olayları sırayla ve arka planda gönderir. nil değer "kapalı" demektir.
type Telegram struct {
	api, token, chat, host string

	client  *http.Client
	queue   chan []Event
	backoff time.Duration
	events  *EventLog

	mu      sync.Mutex
	lastErr string
}

func newTelegram(cfg TelegramConfig, host string, events *EventLog) *Telegram {
	if cfg.BotToken == "" {
		return nil
	}
	return &Telegram{
		api: telegramAPI, token: cfg.BotToken, chat: string(cfg.ChatID), host: host,
		client:  &http.Client{Timeout: 15 * time.Second},
		queue:   make(chan []Event, 100),
		backoff: 2 * time.Second,
		events:  events,
	}
}

// notify olayları tek mesajda gönderilmek üzere sıraya koyar; izlemeyi asla bekletmez.
func (t *Telegram) notify(events ...Event) {
	if t == nil || len(events) == 0 {
		return
	}
	select {
	case t.queue <- events:
	default:
		t.setError("çok fazla bildirim birikti")
	}
}

func (t *Telegram) run(ctx context.Context) {
	if t == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case events := <-t.queue:
			t.deliver(ctx, events)
		}
	}
}

// deliver geçici hatalarda bir saate kadar yeniden dener, kalıcı hatada vazgeçer.
func (t *Telegram) deliver(ctx context.Context, events []Event) {
	deadline := time.Now().Add(telegramGiveUp)
	wait := t.backoff
	for {
		err := t.send(ctx, formatMessage(events, t.host, time.Now()))
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			t.setError("")
			return
		}
		t.setError(err.Error())
		var perm permanentError
		if errors.As(err, &perm) || time.Now().After(deadline) {
			return
		}
		pause := wait
		var rl rateLimitError
		if errors.As(err, &rl) {
			pause = max(pause, time.Duration(rl))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
		wait = min(2*wait, time.Minute)
	}
}

type permanentError string

func (e permanentError) Error() string { return string(e) }

type rateLimitError time.Duration

func (e rateLimitError) Error() string { return "Telegram mesaj sınırına ulaşıldı" }

// send hiçbir hatada adresi döndürmez: adres bot anahtarını içerir.
func (t *Telegram) send(ctx context.Context, text string) error {
	body, err := json.Marshal(map[string]any{
		"chat_id": t.chat, "text": text, "link_preview_options": map[string]bool{"is_disabled": true},
	})
	if err != nil {
		return permanentError("mesaj hazırlanamadı")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.api+"/bot"+t.token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return permanentError("bot_token geçersiz")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return errors.New(describeError(err))
	}
	defer resp.Body.Close()
	var r struct {
		Description string `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&r)
	switch code := resp.StatusCode; {
	case code == http.StatusOK:
		return nil
	case code == http.StatusTooManyRequests:
		return rateLimitError(time.Duration(r.Parameters.RetryAfter) * time.Second)
	case code == http.StatusUnauthorized, code == http.StatusNotFound:
		return permanentError("bot_token geçersiz")
	case code == http.StatusForbidden:
		return permanentError("bot bu sohbete yazamıyor; önce bota bir mesaj gönderin veya botu gruba ekleyin")
	case code == http.StatusBadRequest && strings.Contains(r.Description, "chat not found"):
		return permanentError("sohbet bulunamadı; chat_id değerini kontrol edin ve önce bota bir mesaj gönderin")
	case code >= 400 && code < 500:
		return permanentError(fmt.Sprintf("Telegram isteği reddetti (HTTP %d)", code))
	default:
		return fmt.Errorf("Telegram yanıt vermiyor (HTTP %d)", code)
	}
}

// setError durumu saklar; olay kaydına yalnızca çalışır hâlden hataya geçişte yazar.
func (t *Telegram) setError(msg string) {
	t.mu.Lock()
	first := t.lastErr == "" && msg != ""
	t.lastErr = msg
	t.mu.Unlock()
	if first {
		t.events.add(kindService, levelWarn, "Telegram bildirimi gönderilemedi: "+msg)
	}
}

type telegramStatus struct {
	Enabled bool   `json:"enabled"`
	Error   string `json:"error"`
}

func (t *Telegram) status() telegramStatus {
	if t == nil {
		return telegramStatus{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return telegramStatus{true, t.lastErr}
}

func formatMessage(events []Event, host string, now time.Time) string {
	var b strings.Builder
	for _, e := range events {
		fmt.Fprintf(&b, "%s %s", levelMark[e.Level], e.Text)
		if at := time.Unix(e.At, 0); now.Sub(at) > lateAfter {
			fmt.Fprintf(&b, " (saat %s)", at.Format("15:04")) // geç ulaşan bildirim yanıltmasın
		}
		b.WriteByte('\n')
	}
	text := []rune(b.String())
	if len(text) > telegramMaxText {
		text = append(text[:telegramMaxText], '…', '\n')
	}
	return string(text) + "\nSunucu: " + host
}
