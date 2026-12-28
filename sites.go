package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"syscall"
	"time"
)

type check struct {
	at     int64 // unix saniye
	ms     int32
	code   int16
	ok     bool
	reason string // yalnızca ok=false iken dolu
}

// SiteMonitor tek bir adresi düzenli aralıklarla yoklar.
type SiteMonitor struct {
	cfg      SiteConfig
	interval time.Duration
	client   *http.Client

	mu         sync.RWMutex
	history    []check
	certExpiry time.Time
	fails      int   // art arda başarısız kontrol sayısı
	failSince  int64 // bu serinin başlangıcı
}

type siteState struct {
	last       check
	fails      int
	failSince  int64
	certExpiry time.Time
}

func (m *SiteMonitor) state() siteState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := siteState{fails: m.fails, failSince: m.failSince, certExpiry: m.certExpiry}
	if n := len(m.history); n > 0 {
		s.last = m.history[n-1]
	}
	return s
}

func newSiteMonitor(cfg SiteConfig, interval, timeout time.Duration) *SiteMonitor {
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			// Her kontrol yeni bağlantı açar: DNS, TCP ve TLS sorunları da görünsün.
			DisableKeepAlives: true,
			ForceAttemptHTTP2: true,
		},
	}
	if cfg.Expect >= 300 && cfg.Expect < 400 {
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return &SiteMonitor{cfg: cfg, interval: interval, client: client}
}

func (m *SiteMonitor) run(ctx context.Context) {
	t := time.NewTicker(m.interval)
	defer t.Stop()
	for {
		c, expiry := m.probe(ctx)
		if ctx.Err() != nil {
			return // kapanırken yarım kalan istek kesinti sayılmaz
		}
		m.record(c, expiry)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *SiteMonitor) record(c check, expiry time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !expiry.IsZero() {
		m.certExpiry = expiry
	}
	if c.ok {
		m.fails = 0
	} else {
		if m.fails == 0 {
			m.failSince = c.at
		}
		m.fails++
	}
	m.history = append(m.history, c)
	if len(m.history) > int(keepHistory/m.interval) {
		m.history = m.history[1:]
	}
}

func (m *SiteMonitor) snapshot() ([]check, time.Time) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]check(nil), m.history...), m.certExpiry
}

func (m *SiteMonitor) probe(ctx context.Context) (c check, certExpiry time.Time) {
	start := time.Now()
	c.at = start.Unix()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.cfg.URL, nil)
	if err != nil {
		c.reason = "Adres geçersiz"
		return c, certExpiry
	}
	req.Header.Set("User-Agent", "Monitor/1.0")
	resp, err := m.client.Do(req)
	c.ms = int32(time.Since(start).Milliseconds())
	if err != nil {
		c.reason = describeError(err)
		return c, certExpiry
	}
	defer resp.Body.Close()
	io.CopyN(io.Discard, resp.Body, 64<<10)

	c.code = int16(resp.StatusCode)
	if m.cfg.Expect != 0 {
		c.ok = resp.StatusCode == m.cfg.Expect
	} else {
		c.ok = resp.StatusCode >= 200 && resp.StatusCode < 400
	}
	if !c.ok {
		c.reason = fmt.Sprintf("HTTP %d döndü", resp.StatusCode)
		if m.cfg.Expect != 0 {
			c.reason += fmt.Sprintf(", %d bekleniyordu", m.cfg.Expect)
		}
	}
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		certExpiry = resp.TLS.PeerCertificates[0].NotAfter
	}
	return c, certExpiry
}

func describeError(err error) string {
	var (
		dns      *net.DNSError
		certErr  *tls.CertificateVerificationError
		certInv  x509.CertificateInvalidError
		netErr   net.Error
		recordEr tls.RecordHeaderError
	)
	switch {
	case errors.As(err, &certInv) && certInv.Reason == x509.Expired:
		return "SSL sertifikasının süresi dolmuş"
	case errors.As(err, &certErr):
		return "SSL sertifikası geçersiz"
	case errors.As(err, &recordEr):
		return "SSL bağlantısı kurulamadı"
	case errors.As(err, &dns) && !dns.IsTimeout:
		return "Alan adı çözümlenemedi"
	case errors.As(err, &netErr) && netErr.Timeout():
		return "Zaman aşımı"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "Bağlantı reddedildi"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, io.EOF):
		return "Bağlantı yarıda kesildi"
	}
	return "Bağlantı kurulamadı"
}
