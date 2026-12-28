package main

import (
	"context"
	"fmt"
	"math"
	"time"
)

const (
	watchEvery = 2 * time.Second
	// recoverMargin, eşik çevresinde gidip gelen değerlerin art arda bildirim üretmesini önler.
	recoverMargin = 3
)

// Watcher ölçümlerdeki durum değişikliklerini olaya çevirir, kaydeder ve bildirir.
type Watcher struct {
	sys      *SystemMonitor
	sites    []*SiteMonitor
	events   *EventLog
	telegram *Telegram
	active   map[string]problem
}

type problem struct {
	level level
	since int64
}

func newWatcher(sys *SystemMonitor, sites []*SiteMonitor, events *EventLog, tg *Telegram) *Watcher {
	return &Watcher{sys: sys, sites: sites, events: events, telegram: tg, active: map[string]problem{}}
}

func (w *Watcher) run(ctx context.Context) {
	t := time.NewTicker(watchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			w.telegram.notify(w.scan(now)...)
		}
	}
}

// scan son taramadan bu yana değişenleri döner. Aynı anda olanlar tek mesajda toplanır.
func (w *Watcher) scan(now time.Time) []Event {
	var out []Event
	// change, seviye değiştiyse olay ekler. levelOK sorunun bittiği anlamına gelir.
	change := func(key string, kind eventKind, lv level, since int64, text func(prev problem) string) {
		prev, was := w.active[key]
		switch {
		case lv == levelOK && !was, was && prev.level == lv:
			return
		case lv == levelOK:
			delete(w.active, key)
		default:
			w.active[key] = problem{lv, since}
		}
		out = append(out, w.events.add(kind, lv, text(prev)))
	}

	for i, m := range w.sites {
		s := m.state()
		if s.last.at == 0 {
			continue
		}
		name, key := m.cfg.Name, fmt.Sprintf("site:%d", i)
		switch {
		case s.last.ok:
			change(key, kindSite, levelOK, 0, func(p problem) string {
				return fmt.Sprintf("%s yeniden çalışıyor, %s kapalı kaldı", name, humanDuration(s.last.at-p.since))
			})
		case s.fails >= 2:
			change(key, kindSite, levelCritical, s.failSince, func(problem) string {
				return fmt.Sprintf("%s çalışmıyor: %s", name, s.last.reason)
			})
		}
		if !s.certExpiry.IsZero() {
			days := certDays(s.certExpiry, now)
			change("cert:"+key, kindSite, certLevel(days), now.Unix(), func(problem) string {
				if certLevel(days) == levelOK {
					return fmt.Sprintf("%s: SSL sertifikası yenilendi, %d gün geçerli", name, days)
				}
				return certText(name, days)
			})
		}
	}

	cur, avg := w.sys.current(now)
	for _, d := range cur.Disks {
		key := "disk:" + d.Path
		if d.Error != "" {
			change(key, kindServer, levelWarn, now.Unix(), func(problem) string { return d.Path + " diski okunamadı" })
			continue
		}
		change(key, kindServer, stickySeverity(w.active[key].level, d.Pct), now.Unix(), func(problem) string {
			if severity(d.Pct) == levelOK {
				return fmt.Sprintf("%s diski normale döndü, %%%.0f dolu", d.Path, math.Floor(d.Pct))
			}
			return diskText(d)
		})
	}
	if avg.full {
		change("mem", kindServer, stickySeverity(w.active["mem"].level, avg.mem), now.Unix(), func(problem) string {
			if severity(avg.mem) == levelOK {
				return fmt.Sprintf("Bellek kullanımı normale döndü, %%%.0f", math.Floor(avg.mem))
			}
			return memText(avg)
		})
		change("cpu", kindServer, stickySeverity(w.active["cpu"].level, avg.cpu), now.Unix(), func(problem) string {
			if severity(avg.cpu) == levelOK {
				return fmt.Sprintf("İşlemci yükü normale döndü, %%%.0f", math.Floor(avg.cpu))
			}
			return cpuText(avg)
		})
	}
	return out
}

// stickySeverity severity gibidir, ama seviyenin düşmesi için eşiğin belirgin biçimde altına inilmesini bekler.
func stickySeverity(prev level, pct float64) level {
	cur, relaxed := severity(pct), severity(pct+recoverMargin)
	if prev == levelCritical && relaxed == levelCritical {
		return levelCritical
	}
	if (prev == levelCritical || prev == levelWarn) && cur == levelOK && relaxed != levelOK {
		return levelWarn
	}
	return cur
}

func humanDuration(sec int64) string {
	d, h, m := sec/86400, sec%86400/3600, sec%3600/60
	switch {
	case sec < 60:
		return fmt.Sprintf("%d sn", max(sec, 0))
	case sec < 3600:
		return fmt.Sprintf("%d dk", m)
	case d > 0 && h == 0:
		return fmt.Sprintf("%d gün", d)
	case d > 0:
		return fmt.Sprintf("%d gün %d sa", d, h)
	}
	if m == 0 {
		return fmt.Sprintf("%d sa", h)
	}
	return fmt.Sprintf("%d sa %d dk", h, m)
}
