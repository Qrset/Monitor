package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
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

type Config struct {
	Listen          string       `json:"listen"`
	Password        string       `json:"password"`
	IntervalSeconds int          `json:"interval_seconds"`
	TimeoutSeconds  int          `json:"timeout_seconds"`
	Disks           []string     `json:"disks"`
	Sites           []SiteConfig `json:"sites"`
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
	}
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields() // yazım hatası sessizce yutulmasın
	if err := dec.Decode(cfg); err != nil {
		return nil, fmt.Errorf("%s okunamadı: %w", path, err)
	}
	if p := os.Getenv("MONITR_PASSWORD"); p != "" {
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
