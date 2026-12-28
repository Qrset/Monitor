package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseCPU(t *testing.T) {
	a, err := parseCPU(strings.NewReader("cpu  100 0 100 700 100 0 0 0 50 0\ncpu0 1 2 3 4\n"))
	if err != nil || a.total != 1000 || a.idle != 800 {
		t.Fatalf("got %+v, %v", a, err)
	}
	if p := cpuPercent(a, cpuTimes{idle: 850, total: 1200}); p != 75 {
		t.Errorf("cpu = %v, want 75", p)
	}
	if p := cpuPercent(a, a); p != 0 {
		t.Errorf("değişim yokken cpu = %v", p)
	}
	if _, err := parseCPU(strings.NewReader("")); err == nil {
		t.Error("boş girdi hata vermeli")
	}
}

func TestParseMem(t *testing.T) {
	total, avail, err := parseMem(strings.NewReader("MemTotal: 1000 kB\nMemFree: 10 kB\nMemAvailable: 400 kB\n"))
	if err != nil || total != 1000*1024 || avail != 400*1024 {
		t.Fatalf("got %d %d %v", total, avail, err)
	}
	if _, _, err := parseMem(strings.NewReader("MemTotal: 1000 kB\n")); err == nil {
		t.Error("MemAvailable yoksa hata vermeli")
	}
}

func TestProbe(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/500":
			w.WriteHeader(500)
		case "/moved":
			http.Redirect(w, r, "/", http.StatusFound)
		case "/slow":
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
		}
	}))
	defer ts.Close()
	tlsServer := httptest.NewTLSServer(http.NotFoundHandler())
	defer tlsServer.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	for _, c := range []struct {
		name, url string
		expect    int
		ok        bool
		code      int16
		reason    string
	}{
		{"ok", ts.URL, 0, true, 200, ""},
		{"500", ts.URL + "/500", 0, false, 500, "HTTP 500 döndü"},
		{"beklenen kod", ts.URL + "/500", 500, true, 500, ""},
		{"beklenmeyen kod", ts.URL, 204, false, 200, "HTTP 200 döndü, 204 bekleniyordu"},
		{"yönlendirme izlenir", ts.URL + "/moved", 0, true, 200, ""},
		{"yönlendirme beklenir", ts.URL + "/moved", 302, true, 302, ""},
		{"zaman aşımı", ts.URL + "/slow", 0, false, 0, "Zaman aşımı"},
		{"kapalı", closed.URL, 0, false, 0, "Bağlantı reddedildi"},
		{"güvenilmeyen sertifika", tlsServer.URL, 0, false, 0, "SSL sertifikası geçersiz"},
	} {
		m := newSiteMonitor(SiteConfig{URL: c.url, Expect: c.expect}, time.Minute, 300*time.Millisecond)
		got, _ := m.probe(context.Background())
		if got.ok != c.ok || got.code != c.code || got.reason != c.reason {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

func TestSummarizeAndOutages(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	start, end := window(now, time.Hour)
	if end-start != 3600 || now.Unix() < start || now.Unix() >= end {
		t.Fatalf("pencere %d-%d", start, end)
	}
	at := func(i int64) int64 { return now.Unix() - 300 + i*30 }
	checks := []check{
		{at: at(0), ok: true, ms: 100, code: 200},
		{at: at(1), reason: "Zaman aşımı"},
		{at: at(2), reason: "HTTP 502 döndü", code: 502},
		{at: at(3), ok: true, ms: 200, code: 200},
		{at: at(4), reason: "Zaman aşımı"},
	}
	s := summarizeSite(SiteConfig{Name: "a"}, checks, now.Add(36*time.Hour), now, start, end)
	if s.Level != levelWarn || *s.Uptime != 40 || *s.CertDays != 1 {
		t.Errorf("özet: %+v uptime=%v cert=%v", s, *s.Uptime, *s.CertDays)
	}
	out := findOutages("a", checks, start)
	if len(out) != 2 || out[0].End-out[0].Start != 60 || out[0].Reason != "HTTP 502 döndü" || out[1].End != 0 {
		t.Errorf("kesintiler: %+v", out)
	}
	checks = append(checks, check{at: at(5), reason: "Zaman aşımı"})
	if s := summarizeSite(SiteConfig{}, checks, time.Time{}, now, start, end); s.Level != levelCritical || s.CertDays != nil {
		t.Errorf("iki hata kritik olmalı: %+v", s)
	}
}

func TestDiagnose(t *testing.T) {
	up := siteStatus{Name: "Blog", Level: levelOK}
	down := siteStatus{Name: "API", Level: levelCritical, Reason: "Zaman aşımı"}
	days := 5
	cert := siteStatus{Name: "Blog", Level: levelOK, CertDays: &days}
	fullDisk := SystemNow{Disks: []DiskUsage{{Path: "/", Pct: 96}}}
	for _, c := range []struct {
		name     string
		sys      SystemNow
		avg      load
		sites    []siteStatus
		ready    bool
		level    level
		headline string
		issues   int
	}{
		{"sağlıklı", SystemNow{}, load{}, []siteStatus{up}, true, levelOK, "Her şey yolunda", 0},
		{"ilk açılış", SystemNow{}, load{}, []siteStatus{{Level: levelPending}}, true, levelPending, "İlk kontrol yapılıyor", 0},
		{"site kapalı", SystemNow{}, load{mem: 90}, []siteStatus{up, down}, true, levelCritical, "API çalışmıyor", 2},
		{"iki site kapalı", SystemNow{}, load{}, []siteStatus{down, down}, true, levelCritical, "2 site çalışmıyor", 2},
		{"sertifika", SystemNow{}, load{}, []siteStatus{cert}, true, levelWarn, "Göz atmakta fayda var", 1},
		{"disk dolu", fullDisk, load{cpu: 90}, nil, true, levelCritical, "Hemen bakılması gerekiyor", 2},
	} {
		l, h, issues := diagnose(c.sys, c.avg, c.sites, c.ready)
		if l != c.level || h != c.headline || len(issues) != c.issues {
			t.Errorf("%s: %s %q %+v", c.name, l, h, issues)
		}
	}
}

func post(h http.Handler, password, xff string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/login", strings.NewReader(url.Values{"password": {password}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = "127.0.0.1:5000"
	if xff != "" {
		r.Header.Set("X-Forwarded-For", xff)
		r.Header.Set("X-Forwarded-Proto", "https")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func get(h http.Handler, path string, c *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAuth(t *testing.T) {
	h := newServer("dogru-parola", newSystemMonitor(nil), nil, openEventLog(""), nil).handler()
	if w := get(h, "/api/status", nil); w.Code != 401 {
		t.Errorf("oturumsuz api: %d", w.Code)
	}
	if w := get(h, "/", nil); !strings.Contains(w.Body.String(), "Yönetici parolası") {
		t.Error("oturumsuz ana sayfa giriş formu göstermeli")
	}
	if w := get(h, "/dashboard.html", nil); w.Code != 404 {
		t.Errorf("dashboard.html doğrudan sunulmamalı: %d", w.Code)
	}

	w := post(h, "dogru-parola", "203.0.113.1")
	if w.Code != 303 || w.Header().Get("Location") != "./" {
		t.Fatalf("giriş: %d %q", w.Code, w.Header().Get("Location"))
	}
	c := w.Result().Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
		t.Errorf("çerez bayrakları: %+v", c)
	}
	if w := get(h, "/api/status?range=24h", c); w.Code != 200 {
		t.Errorf("oturumlu api: %d", w.Code)
	}

	r := httptest.NewRequest("POST", "/logout", nil)
	r.AddCookie(c)
	h.ServeHTTP(httptest.NewRecorder(), r)
	if w := get(h, "/api/status", c); w.Code != 401 {
		t.Errorf("çıkıştan sonra oturum geçerli kaldı: %d", w.Code)
	}
}

func TestLoginRateLimit(t *testing.T) {
	h := newServer("dogru-parola", newSystemMonitor(nil), nil, openEventLog(""), nil).handler()
	for i := range maxAttempts {
		// İstemcinin uydurduğu ilk değer sınırı aşmaya yaramamalı.
		if w := post(h, "yanlis", "1.1.1."+string(rune('0'+i%10))+", 203.0.113.1"); w.Code != 401 {
			t.Fatalf("deneme %d: %d", i, w.Code)
		}
	}
	if w := post(h, "dogru-parola", "203.0.113.1"); w.Code != 429 {
		t.Errorf("sınır uygulanmadı: %d", w.Code)
	}
	if w := post(h, "dogru-parola", "203.0.113.2"); w.Code != 303 {
		t.Errorf("başka adres etkilenmemeli: %d", w.Code)
	}
}

func TestLoadConfig(t *testing.T) {
	write := func(s string) string {
		p := filepath.Join(t.TempDir(), "c.json")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	c, err := loadConfig(write(`{"sites":[{"url":"ornek.com/x"}]}`))
	if err != nil || c.Sites[0].URL != "https://ornek.com/x" || c.Sites[0].Name != "ornek.com" || c.IntervalSeconds != 30 {
		t.Errorf("%+v %v", c, err)
	}
	for _, bad := range []string{`{"site":[]}`, `{"password":"kisa"}`, `{"sites":[{"url":"ftp://x"}]}`, `{"interval_seconds":1}`} {
		if _, err := loadConfig(write(bad)); err == nil {
			t.Errorf("kabul edilmemeliydi: %s", bad)
		}
	}
	if _, err := loadConfig("config.example.json"); err != nil {
		t.Errorf("örnek ayar geçersiz: %v", err)
	}
}
