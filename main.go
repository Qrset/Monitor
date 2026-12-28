// Monit-r: sitelerin HTTP durumunu ve sunucu kaynaklarını izleyen tek dosyalık servis.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"log"
	"net/http"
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

	sys := newSystemMonitor(cfg.Disks)
	go sys.run(ctx)
	sites := make([]*SiteMonitor, len(cfg.Sites))
	for i, sc := range cfg.Sites {
		sites[i] = newSiteMonitor(sc, cfg.Interval(), cfg.Timeout())
		go sites[i].run(ctx)
	}

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           newServer(cfg.Password, sys, sites).handler(),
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
	log.Printf("Monit-r http://%s adresinde çalışıyor, %d site izleniyor", cfg.Listen, len(sites))
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
