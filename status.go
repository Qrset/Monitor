package main

import (
	"fmt"
	"math"
	"sort"
	"time"
)

const (
	warnPct      = 85
	critPct      = 95
	certWarnDays = 14
	certCritDays = 3
	// loadWindow, anlık sıçramaların uyarı üretmemesi için CPU ve belleğin ortalandığı süre.
	loadWindow  = 5 * time.Minute
	siteBuckets = 60
	sysBuckets  = 120
	maxOutages  = 20
)

type level string

const (
	levelPending  level = "pending"
	levelOK       level = "ok"
	levelWarn     level = "warn"
	levelCritical level = "critical"
)

type issue struct {
	Level level  `json:"level"`
	Text  string `json:"text"`
}

type siteBucket struct {
	OK   int  `json:"ok"`
	Fail int  `json:"fail"`
	MS   *int `json:"ms"` // başarılı yanıtların ortalaması
}

type siteStatus struct {
	Name     string       `json:"name"`
	URL      string       `json:"url"`
	Level    level        `json:"level"`
	Code     int          `json:"code"`
	MS       int          `json:"ms"`
	Reason   string       `json:"reason"`
	Checked  int64        `json:"checked"`
	CertDays *int         `json:"certDays"`
	Uptime   *float64     `json:"uptime"`
	Buckets  []siteBucket `json:"buckets"`
}

type outage struct {
	Site   string `json:"site"`
	Start  int64  `json:"start"`
	End    int64  `json:"end"` // 0: sürüyor
	Reason string `json:"reason"`
}

type sysHistory struct {
	CPU []*float64 `json:"cpu"`
	Mem []*float64 `json:"mem"`
}

type statusResponse struct {
	Now      int64        `json:"now"`
	Start    int64        `json:"start"`
	End      int64        `json:"end"`
	Level    level        `json:"level"`
	Headline string       `json:"headline"`
	Issues   []issue      `json:"issues"`
	System   SystemNow    `json:"system"`
	History  sysHistory   `json:"history"`
	Sites    []siteStatus `json:"sites"`
	Outages  []outage     `json:"outages"`
	// EventsVersion değişince arayüz olay kaydını yeniden ister.
	EventsVersion uint64         `json:"eventsVersion"`
	Telegram      telegramStatus `json:"telegram"`
}

// window, aralığı kova sınırlarına hizalar; böylece her yenilemede grafik titremez.
func window(now time.Time, span time.Duration) (start, end int64) {
	step := int64(span/time.Second) / siteBuckets
	end = (now.Unix()/step + 1) * step
	return end - step*siteBuckets, end
}

func buildStatus(now time.Time, span time.Duration, sys *SystemMonitor, sites []*SiteMonitor) statusResponse {
	start, end := window(now, span)
	cur, samples := sys.snapshot()
	r := statusResponse{
		Now: now.Unix(), Start: start, End: end,
		System:  cur,
		History: bucketSystem(samples, start, end),
		Sites:   []siteStatus{}, Outages: []outage{},
	}
	for _, m := range sites {
		checks, expiry := m.snapshot()
		r.Sites = append(r.Sites, summarizeSite(m.cfg, checks, expiry, now, start, end))
		r.Outages = append(r.Outages, findOutages(m.cfg.Name, checks, start)...)
	}
	sort.SliceStable(r.Outages, func(i, j int) bool { return r.Outages[i].Start > r.Outages[j].Start })
	if len(r.Outages) > maxOutages {
		r.Outages = r.Outages[:maxOutages]
	}
	r.Level, r.Headline, r.Issues = diagnose(cur, recentLoad(samples, now), r.Sites, len(samples) > 0)
	return r
}

func bucketSystem(samples []sysSample, start, end int64) sysHistory {
	var cpu, mem [sysBuckets]float64
	var n [sysBuckets]int
	for _, s := range samples {
		if s.at < start || s.at >= end {
			continue
		}
		i := (s.at - start) * sysBuckets / (end - start)
		cpu[i] += float64(s.cpu)
		mem[i] += float64(s.mem)
		n[i]++
	}
	h := sysHistory{make([]*float64, sysBuckets), make([]*float64, sysBuckets)}
	for i, c := range n {
		if c > 0 {
			a, b := round1(cpu[i]/float64(c)), round1(mem[i]/float64(c))
			h.CPU[i], h.Mem[i] = &a, &b
		}
	}
	return h
}

func summarizeSite(cfg SiteConfig, checks []check, expiry, now time.Time, start, end int64) siteStatus {
	s := siteStatus{Name: cfg.Name, URL: cfg.URL, Level: levelPending, Buckets: make([]siteBucket, siteBuckets)}
	if len(checks) == 0 {
		return s
	}
	last := checks[len(checks)-1]
	s.Code, s.MS, s.Reason, s.Checked = int(last.code), int(last.ms), last.reason, last.at
	switch {
	case last.ok:
		s.Level = levelOK
	case len(checks) > 1 && checks[len(checks)-2].ok:
		s.Level = levelWarn // tek başarısız kontrol geçici olabilir
	default:
		s.Level = levelCritical
	}
	if !expiry.IsZero() {
		d := certDays(expiry, now)
		s.CertDays = &d
	}

	var sum [siteBuckets]int
	var ok, total int
	for _, c := range checks {
		if c.at < start || c.at >= end {
			continue
		}
		i := (c.at - start) * siteBuckets / (end - start)
		total++
		if c.ok {
			ok++
			s.Buckets[i].OK++
			sum[i] += int(c.ms)
		} else {
			s.Buckets[i].Fail++
		}
	}
	for i := range s.Buckets {
		if n := s.Buckets[i].OK; n > 0 {
			avg := sum[i] / n
			s.Buckets[i].MS = &avg
		}
	}
	if total > 0 {
		// Aşağı yuvarla: kesinti olduysa %100 görünmesin.
		u := math.Floor(10000*float64(ok)/float64(total)) / 100
		s.Uptime = &u
	}
	return s
}

// findOutages, art arda başarısız kontrolleri tek kesintide toplar.
func findOutages(site string, checks []check, since int64) []outage {
	var out []outage
	var cur *outage
	for _, c := range checks {
		switch {
		case !c.ok && cur == nil:
			cur = &outage{Site: site, Start: c.at, Reason: c.reason}
		case !c.ok:
			cur.Reason = c.reason
		case cur != nil:
			cur.End = c.at
			if cur.End >= since {
				out = append(out, *cur)
			}
			cur = nil
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

type load struct {
	cpu, mem float64
	full     bool // örnekler pencerenin neredeyse tamamını kapsıyor
}

func recentLoad(samples []sysSample, now time.Time) load {
	since := now.Add(-loadWindow).Unix()
	var l load
	var n float64
	for i := len(samples) - 1; i >= 0 && samples[i].at >= since; i-- {
		l.cpu += float64(samples[i].cpu)
		l.mem += float64(samples[i].mem)
		n++
		l.full = samples[i].at <= since+int64(loadWindow/time.Second)/5
	}
	if n > 0 {
		l.cpu, l.mem = l.cpu/n, l.mem/n
	}
	return l
}

func certDays(expiry, now time.Time) int {
	return int(math.Floor(expiry.Sub(now).Hours() / 24))
}

func certLevel(days int) level {
	switch {
	case days < certCritDays:
		return levelCritical
	case days < certWarnDays:
		return levelWarn
	}
	return levelOK
}

func certText(site string, days int) string {
	switch {
	case days < 0:
		return site + ": SSL sertifikasının süresi dolmuş"
	case days == 0:
		return site + ": SSL sertifikası bugün doluyor"
	}
	return fmt.Sprintf("%s: SSL sertifikasının bitmesine %d gün kaldı", site, days)
}

func diskText(d DiskUsage) string {
	return fmt.Sprintf("%s diski %%%.0f dolu", d.Path, math.Floor(d.Pct))
}

func memText(avg load) string {
	return fmt.Sprintf("Bellek son 5 dakikada ortalama %%%.0f dolu", math.Floor(avg.mem))
}

func cpuText(avg load) string {
	return fmt.Sprintf("İşlemci son 5 dakikada ortalama %%%.0f yükte", math.Floor(avg.cpu))
}

func severity(pct float64) level {
	switch {
	case pct >= critPct:
		return levelCritical
	case pct >= warnPct:
		return levelWarn
	}
	return levelOK
}

// diagnose, tüm ölçümleri tek bir başlığa ve önem sırasına dizilmiş sorun listesine çevirir.
func diagnose(sys SystemNow, avg load, sites []siteStatus, sysReady bool) (level, string, []issue) {
	issues := []issue{}
	add := func(l level, format string, args ...any) {
		issues = append(issues, issue{l, fmt.Sprintf(format, args...)})
	}

	var down []string
	pending := !sysReady
	for _, s := range sites {
		switch s.Level {
		case levelPending:
			pending = true
		case levelCritical:
			down = append(down, s.Name)
			add(levelCritical, "%s: %s", s.Name, s.Reason)
		case levelWarn:
			add(levelWarn, "%s son kontrolde başarısız oldu: %s", s.Name, s.Reason)
		}
		if s.CertDays != nil {
			if l := certLevel(*s.CertDays); l != levelOK {
				add(l, "%s", certText(s.Name, *s.CertDays))
			}
		}
	}
	for _, d := range sys.Disks {
		if d.Error != "" {
			add(levelWarn, "%s diski okunamadı", d.Path)
		} else if l := severity(d.Pct); l != levelOK {
			add(l, "%s", diskText(d))
		}
	}
	if l := severity(avg.mem); l != levelOK {
		add(l, "%s", memText(avg))
	}
	if l := severity(avg.cpu); l != levelOK {
		add(l, "%s", cpuText(avg))
	}
	sort.SliceStable(issues, func(i, j int) bool {
		return issues[i].Level == levelCritical && issues[j].Level != levelCritical
	})

	switch {
	case len(down) == 1:
		return levelCritical, down[0] + " çalışmıyor", issues
	case len(down) > 1:
		return levelCritical, fmt.Sprintf("%d site çalışmıyor", len(down)), issues
	case len(issues) > 0 && issues[0].Level == levelCritical:
		return levelCritical, "Hemen bakılması gerekiyor", issues
	case len(issues) > 0:
		return levelWarn, "Göz atmakta fayda var", issues
	case pending:
		return levelPending, "İlk kontrol yapılıyor", issues
	}
	return levelOK, "Her şey yolunda", issues
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
