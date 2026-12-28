package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const minPasswordLen = 8

type SiteConfig struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	// Expect, beklenen HTTP kodudur. 0 ise 200-399 arası başarılı sayılır.
	Expect int `json:"expect"`
}

type TelegramConfig struct {
	BotToken string `json:"bot_token"`
	ChatID   chatID `json:"chat_id"`
}

// chatID hem 12345 hem "12345" veya "@kanal" olarak yazılabilir.
type chatID string

func (c *chatID) UnmarshalJSON(b []byte) error {
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return err
	}
	switch v := v.(type) {
	case string:
		*c = chatID(strings.TrimSpace(v))
	case json.Number:
		*c = chatID(v)
	default:
		return fmt.Errorf("chat_id sayı veya metin olmalı")
	}
	return nil
}

var (
	botTokenPattern = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)
	chatIDPattern   = regexp.MustCompile(`^(-?[0-9]+|@[A-Za-z0-9_]+)$`)
)

type Config struct {
	Listen          string       `json:"listen"`
	Password        string       `json:"password"`
	IntervalSeconds int          `json:"interval_seconds"`
	TimeoutSeconds  int          `json:"timeout_seconds"`
	Disks           []string     `json:"disks"`
	Sites           []SiteConfig `json:"sites"`
	// LogFile, olay kaydı dosyasıdır. Boşsa kayıt yalnızca bellekte tutulur.
	LogFile  string         `json:"log_file"`
	Telegram TelegramConfig `json:"telegram"`
}

func (c *Config) Interval() time.Duration { return time.Duration(c.IntervalSeconds) * time.Second }
func (c *Config) Timeout() time.Duration  { return time.Duration(c.TimeoutSeconds) * time.Second }

func loadConfig(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("ayar dosyası açılamadı: %w (config.example.json dosyasını kopyalayarak başlayın)", err)
	}
	defer f.Close()

	cfg := &Config{
		Listen:          "127.0.0.1:8090",
		IntervalSeconds: 30,
		TimeoutSeconds:  10,
		Disks:           []string{"/"},
		// systemd, StateDirectory= ayarını bu değişkenle bildirir.
		LogFile: filepath.Join(os.Getenv("STATE_DIRECTORY"), "events.jsonl"),
	}
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields() // yazım hatası sessizce yutulmasın
	if err := dec.Decode(cfg); err != nil {
		return nil, fmt.Errorf("%s okunamadı: %w", path, err)
	}
	if p := os.Getenv("MONITOR_PASSWORD"); p != "" {
		cfg.Password = p
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

func (c *Config) validate() error {
	if c.Password != "" && len(c.Password) < minPasswordLen {
		return fmt.Errorf("password en az %d karakter olmalı", minPasswordLen)
	}
	if c.IntervalSeconds < 5 {
		return fmt.Errorf("interval_seconds en az 5 olmalı")
	}
	if c.TimeoutSeconds < 1 {
		return fmt.Errorf("timeout_seconds en az 1 olmalı")
	}
	if tg := c.Telegram; tg != (TelegramConfig{}) {
		if !botTokenPattern.MatchString(tg.BotToken) {
			return fmt.Errorf("telegram.bot_token eksik veya hatalı; BotFather'ın verdiği 123456:ABC... biçimindeki değeri yazın")
		}
		if !chatIDPattern.MatchString(string(tg.ChatID)) {
			return fmt.Errorf("telegram.chat_id eksik veya hatalı")
		}
	}
	for i := range c.Sites {
		s := &c.Sites[i]
		s.URL = strings.TrimSpace(s.URL)
		if s.URL != "" && !strings.Contains(s.URL, "://") {
			s.URL = "https://" + s.URL
		}
		u, err := url.Parse(s.URL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("sites[%d]: geçersiz url %q", i, s.URL)
		}
		if s.Expect != 0 && (s.Expect < 100 || s.Expect > 599) {
			return fmt.Errorf("sites[%d]: geçersiz expect %d", i, s.Expect)
		}
		if s.Name == "" {
			s.Name = u.Host
		}
	}
	return nil
}
