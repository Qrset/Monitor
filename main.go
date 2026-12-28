// Monitor: sitelerin HTTP durumunu ve sunucu kaynaklarını izleyen tek dosyalık servis.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	log.SetFlags(0) // zaman damgasını journald ekler
	path := flag.String("config", "config.json", "ayar dosyası")
	flag.Parse()

	cfg, err := loadConfig(*path)
	if err != nil {
		log.Fatal(err)
	}
	if cfg.Password == "" {
		cfg.Password = rand.Text()
		log.Printf("Parola ayarlanmamış. Bu çalışma için geçici parola: %s", cfg.Password)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Olay yazıp bildirim göndermeden önce adresin boş olduğundan emin ol.
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Fatal(err)
	}

	events := openEventLog(cfg.LogFile)
	host, _ := os.Hostname()
	tg := newTelegram(cfg.Telegram, host, events)
	go tg.run(ctx)

	sys := newSystemMonitor(cfg.Disks)
	go sys.run(ctx)
	sites := make([]*SiteMonitor, len(cfg.Sites))
	for i, sc := range cfg.Sites {
		sites[i] = newSiteMonitor(sc, cfg.Interval(), cfg.Timeout())
		go sites[i].run(ctx)
	}

	srv := &http.Server{
		Handler:           newServer(cfg.Password, sys, sites, events, tg).handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       time.Minute,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	log.Printf("Yönetici sayfası: http://%s", cfg.Listen)
	tg.notify(events.add(kindService, levelInfo, fmt.Sprintf("Monitor başladı, %d site izleniyor", len(sites))))
	go newWatcher(sys, sites, events, tg).run(ctx)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	events.add(kindService, levelInfo, "Monitor durduruldu")
}
