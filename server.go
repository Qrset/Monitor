package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"html/template"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFS embed.FS

var loginPage = template.Must(template.ParseFS(webFS, "web/login.html"))

const (
	cookieName   = "monitr_session"
	sessionTTL   = 7 * 24 * time.Hour
	maxAttempts  = 10
	attemptReset = 10 * time.Minute
)

var spans = map[string]time.Duration{"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour}

type attempts struct {
	count int
	until time.Time
}

type Server struct {
	passHash [32]byte
	sys      *SystemMonitor
	sites    []*SiteMonitor

	mu       sync.Mutex
	sessions map[string]time.Time
	attempts map[string]attempts
}

func newServer(password string, sys *SystemMonitor, sites []*SiteMonitor) *Server {
	return &Server{
		passHash: sha256.Sum256([]byte(password)),
		sys:      sys,
		sites:    sites,
		sessions: map[string]time.Time{},
		attempts: map[string]attempts{},
	}
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) { redirectHome(w) })
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /api/status", s.status)
	for _, f := range []string{"style.css", "app.js", "fonts/instrument-sans-latin.woff2", "fonts/instrument-sans-latin-ext.woff2"} {
		mux.HandleFunc("GET /"+f, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			if strings.HasSuffix(f, ".woff2") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.ServeFileFS(w, r, webFS, "web/"+f)
		})
	}
	return secure(mux)
}

func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Robots-Tag", "noindex")
		next.ServeHTTP(w, r)
	})
}

// redirectHome göreli yönlendirir; http.Redirect yolu mutlaklaştırdığı için
// ters vekil arkasındaki /yonetim/ gibi alt yollarda çalışmaz.
func redirectHome(w http.ResponseWriter) {
	w.Header().Set("Location", "./")
	w.WriteHeader(http.StatusSeeOther)
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.authed(r) {
		renderLogin(w, http.StatusOK, "")
		return
	}
	http.ServeFileFS(w, r, webFS, "web/dashboard.html")
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.authed(r) {
		http.Error(w, "oturum gerekli", http.StatusUnauthorized)
		return
	}
	span, ok := spans[r.URL.Query().Get("range")]
	if !ok {
		span = time.Hour
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(buildStatus(time.Now(), span, s.sys, s.sites))
}

func renderLogin(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	loginPage.Execute(w, msg)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !s.allowAttempt(ip) {
		renderLogin(w, http.StatusTooManyRequests, "Çok fazla hatalı deneme yapıldı. 10 dakika sonra yeniden deneyin.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	got := sha256.Sum256([]byte(r.PostFormValue("password")))
	if subtle.ConstantTimeCompare(got[:], s.passHash[:]) != 1 {
		renderLogin(w, http.StatusUnauthorized, "Parola yanlış.")
		return
	}

	token := rand.Text()
	now := time.Now()
	s.mu.Lock()
	delete(s.attempts, ip)
	for t, exp := range s.sessions {
		if now.After(exp) {
			delete(s.sessions, t)
		}
	}
	s.sessions[token] = now.Add(sessionTTL)
	s.mu.Unlock()

	http.SetCookie(w, sessionCookie(r, token, int(sessionTTL/time.Second)))
	redirectHome(w)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.mu.Lock()
		delete(s.sessions, c.Value)
		s.mu.Unlock()
	}
	http.SetCookie(w, sessionCookie(r, "", -1))
	redirectHome(w)
}

func sessionCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: cookieName, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	}
}

func (s *Server) authed(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.sessions[c.Value]
	return ok && time.Now().Before(exp)
}

// allowAttempt denemeyi parola karşılaştırmasından önce sayar; böylece
// eşzamanlı istekler sınırı aşamaz. Başarılı giriş sayacı sıfırlar.
func (s *Server) allowAttempt(ip string) bool {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, a := range s.attempts {
		if now.After(a.until) {
			delete(s.attempts, k)
		}
	}
	a, ok := s.attempts[ip]
	if !ok {
		a.until = now.Add(attemptReset)
	}
	if a.count >= maxAttempts {
		return false
	}
	a.count++
	s.attempts[ip] = a
	return true
}

// clientIP, X-Forwarded-For başlığına yalnızca istek yerel ters vekilden
// geliyorsa ve yalnızca vekilin eklediği son değere güvenir.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		xff := r.Header.Values("X-Forwarded-For")
		if len(xff) > 0 {
			parts := strings.Split(xff[len(xff)-1], ",")
			if last := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(last) != nil {
				return last
			}
		}
	}
	return host
}
