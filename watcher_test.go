package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func texts(events []Event) string {
	var out []string
	for _, e := range events {
		out = append(out, string(e.Level)+"|"+e.Text)
	}
	return strings.Join(out, "\n")
}

func TestWatcherSite(t *testing.T) {
	now := time.Now()
	m := newSiteMonitor(SiteConfig{Name: "API"}, time.Minute, time.Second)
	w := newWatcher(newSystemMonitor(nil), []*SiteMonitor{m}, openEventLog(""), nil)
	step := func(at int64, ok bool, expiry time.Time, want string) {
		t.Helper()
		m.record(check{at: now.Unix() + at, ok: ok, reason: map[bool]string{false: "Zaman aşımı"}[ok]}, expiry)
		if got := texts(w.scan(now)); got != want {
			t.Errorf("t=%d: %q, beklenen %q", at, got, want)
		}
		if got := texts(w.scan(now)); got != "" {
			t.Errorf("t=%d: değişiklik yokken yeniden olay üretildi: %q", at, got)
		}
	}
	soon, renewed := now.Add(5*24*time.Hour+time.Hour), now.Add(90*24*time.Hour+time.Hour)
	step(0, true, time.Time{}, "")
	step(30, false, time.Time{}, "") // tek hata geçici olabilir
	step(60, false, time.Time{}, "critical|API çalışmıyor: Zaman aşımı")
	step(90, false, time.Time{}, "")
	step(210, true, time.Time{}, "ok|API yeniden çalışıyor, 3 dk kapalı kaldı")
	step(240, true, soon, "warn|API: SSL sertifikasının bitmesine 5 gün kaldı")
	step(270, true, renewed, "ok|API: SSL sertifikası yenilendi, 90 gün geçerli")
}

func TestWatcherServer(t *testing.T) {
	now := time.Now()
	sys := newSystemMonitor(nil)
	w := newWatcher(sys, nil, openEventLog(""), nil)
	for _, c := range []struct {
		pct  float64
		want string
	}{
		{80, ""},
		{86, "warn|/ diski %86 dolu"},
		{84, ""}, // eşik çevresinde gidip gelme
		{86, ""},
		{96, "critical|/ diski %96 dolu"},
		{93, ""},
		{91, "warn|/ diski %91 dolu"},
		{70, "ok|/ diski normale döndü, %70 dolu"},
	} {
		sys.now.Disks = []DiskUsage{{Path: "/", Pct: c.pct}}
		if got := texts(w.scan(now)); got != c.want {
			t.Errorf("%%%v: %q, beklenen %q", c.pct, got, c.want)
		}
	}

	// Açılıştaki kısa CPU sıçraması bildirim üretmemeli, 5 dakikalık yük üretmeli.
	for i := int64(60); i >= 0; i -= 5 {
		sys.history = append(sys.history, sysSample{now.Unix() - i, 99, 10})
	}
	if got := texts(w.scan(now)); got != "" {
		t.Errorf("kısa sıçrama: %q", got)
	}
	sys.history = nil
	for i := int64(400); i >= 0; i -= 5 {
		sys.history = append(sys.history, sysSample{now.Unix() - i, 99, 10})
	}
	if got := texts(w.scan(now)); got != "critical|İşlemci son 5 dakikada ortalama %99 yükte" {
		t.Errorf("sürekli yük: %q", got)
	}
}

func TestEventLogPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	l := openEventLog(path)
	for range 2*maxEvents + 50 {
		l.add(kindSite, levelInfo, "eski")
	}
	l.add(kindSite, levelInfo, "son")
	// Ani kapanmada yarım kalan satır
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"at":1,"te`)
	f.Close()

	l = openEventLog(path)
	l.add(kindSite, levelInfo, "yeniden açıldı")
	got := openEventLog(path).list()
	if len(got) != maxEvents || got[0].Text != "yeniden açıldı" || got[1].Text != "son" {
		t.Errorf("%d olay, ilk ikisi %+v", len(got), got[:2])
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("dosya izni %v", st.Mode().Perm())
	}

	// Yazılamayan yol izlemeyi durdurmamalı.
	l = openEventLog(filepath.Join(t.TempDir(), "yok", "events.jsonl"))
	l.add(kindSite, levelInfo, "bellekte")
	if len(l.list()) != 1 {
		t.Error("bellekte tutulmadı")
	}
}

const testToken = "123:gizli-anahtar"

func testTelegram(api string) (*Telegram, *EventLog) {
	events := openEventLog("")
	tg := newTelegram(TelegramConfig{BotToken: testToken, ChatID: "42"}, "web-01", events)
	tg.api, tg.backoff = api, time.Millisecond
	return tg, events
}

func TestTelegramDelivery(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	fail := 2
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/bot"+testToken+"/sendMessage" {
			t.Errorf("yol %s", r.URL.Path)
		}
		if fail > 0 {
			fail--
			w.WriteHeader(502)
			return
		}
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		w.Write([]byte(`{"ok":true}`))
	}))
	defer ts.Close()

	tg, events := testTelegram(ts.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tg.run(ctx)
	now := time.Now().Unix()
	tg.notify(Event{now, kindSite, levelCritical, "API çalışmıyor: Zaman aşımı"}, Event{now, kindServer, levelWarn, "/ diski %86 dolu"})
	tg.notify(Event{now, kindSite, levelOK, "API yeniden çalışıyor"})
	for range 200 {
		mu.Lock()
		n := len(bodies)
		mu.Unlock()
		if n == 2 && tg.status().Error == "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("%d mesaj ulaştı", len(bodies))
	}
	if want := "🔴 API çalışmıyor: Zaman aşımı\n🟡 / diski %86 dolu\n\nSunucu: web-01"; bodies[0]["text"] != want || bodies[0]["chat_id"] != "42" {
		t.Errorf("mesaj %q", bodies[0])
	}
	if n := len(events.list()); n != 1 {
		t.Errorf("iki deneme hatası tek kayıt olmalı: %d", n)
	}
}

func TestTelegramErrors(t *testing.T) {
	reply := func(code int, body string) string {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			w.Write([]byte(body))
		}))
		defer ts.Close()
		tg, events := testTelegram(ts.URL)
		tg.deliver(context.Background(), []Event{{Text: "x"}}) // kalıcı hatada hemen dönmeli
		return texts(events.list())
	}
	if got := reply(400, `{"description":"Bad Request: chat not found"}`); !strings.Contains(got, "sohbet bulunamadı") {
		t.Error(got)
	}
	if got := reply(401, ""); !strings.Contains(got, "bot_token geçersiz") {
		t.Error(got)
	}

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	tg, _ := testTelegram(closed.URL)
	if err := tg.send(context.Background(), "x"); err == nil || strings.Contains(err.Error(), "gizli") || err.Error() != "Bağlantı reddedildi" {
		t.Errorf("hata anahtarı sızdırmamalı: %v", err)
	}

	late := formatMessage([]Event{{At: time.Now().Add(-time.Hour).Unix(), Text: "x"}}, "h", time.Now())
	if !strings.Contains(late, "(saat ") {
		t.Errorf("geç bildirimde saat olmalı: %q", late)
	}
}

func TestTelegramConfig(t *testing.T) {
	for in, ok := range map[string]bool{
		`{"telegram":{"bot_token":"123:abc","chat_id":-100123456789}}`: true,
		`{"telegram":{"bot_token":"123:abc","chat_id":"@kanal"}}`:      true,
		`{"telegram":{"bot_token":"","chat_id":""}}`:                   true,
		`{"telegram":{"bot_token":"123:abc"}}`:                         false,
		`{"telegram":{"bot_token":"123:a/../b","chat_id":1}}`:          false,
	} {
		p := filepath.Join(t.TempDir(), "c.json")
		os.WriteFile(p, []byte(in), 0o600)
		if c, err := loadConfig(p); (err == nil) != ok {
			t.Errorf("%s: %v", in, err)
		} else if ok && strings.Contains(in, "-100") && c.Telegram.ChatID != "-100123456789" {
			t.Errorf("chat_id %q", c.Telegram.ChatID)
		}
	}
}

func TestLoginEvents(t *testing.T) {
	events := openEventLog("")
	h := newServer("dogru-parola", newSystemMonitor(nil), nil, events, nil).handler()
	if w := get(h, "/api/events", nil); w.Code != 401 {
		t.Errorf("oturumsuz kayıtlar: %d", w.Code)
	}
	for range maxAttempts + 5 {
		post(h, "yanlis", "203.0.113.1")
	}
	w := post(h, "dogru-parola", "203.0.113.2")
	got := texts(events.list())
	if strings.Count(got, "\n") != 1 || !strings.Contains(got, "203.0.113.1 adresi 10 hatalı") || !strings.Contains(got, "girişi yapıldı, adres 203.0.113.2") {
		t.Errorf("%q", got)
	}
	if w := get(h, "/api/events", w.Result().Cookies()[0]); w.Code != 200 || !strings.Contains(w.Body.String(), "203.0.113.2") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
