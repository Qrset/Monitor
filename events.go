package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"sync"
	"time"
)

const maxEvents = 1000

const levelInfo level = "info"

type eventKind string

const (
	kindSite    eventKind = "site"
	kindServer  eventKind = "server"
	kindService eventKind = "service" // servisin kendisi ve yönetici girişleri
)

type Event struct {
	At    int64     `json:"at"`
	Kind  eventKind `json:"kind"`
	Level level     `json:"level"`
	Text  string    `json:"text"`
}

// EventLog, son olayları bellekte ve satır başına bir JSON nesnesi olarak dosyada tutar.
type EventLog struct {
	path string // boşsa yalnızca bellekte tutulur

	mu     sync.Mutex
	events []Event
	lines  int    // dosyadaki satır sayısı
	seq    uint64 // her eklemede artar; arayüz değişikliği bununla anlar
}

// openEventLog dosyaya erişilemezse kaydı bellekte sürdürür: izleme, kayıt yüzünden durmamalı.
func openEventLog(path string) *EventLog {
	l := &EventLog{path: path}
	if path == "" {
		return l
	}
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		l.disable(err)
		return l
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		var e Event
		// Ani kapanmada yarım kalmış satır atlanır.
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.At > 0 {
			l.events = append(l.events, e)
		}
	}
	if err := sc.Err(); err != nil {
		l.disable(err)
		return l
	}
	l.trim()
	l.seq = uint64(len(l.events))
	if err := l.rewrite(); err != nil {
		l.disable(err)
	}
	return l
}

func (l *EventLog) disable(err error) {
	log.Printf("Olay kaydı dosyaya yazılamıyor, yalnızca bellekte tutulacak: %v", err)
	l.path = ""
}

func (l *EventLog) add(kind eventKind, lv level, text string) Event {
	e := Event{At: time.Now().Unix(), Kind: kind, Level: lv, Text: text}
	log.Print(text)

	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
	l.trim()
	l.seq++
	if l.path == "" {
		return e
	}
	var err error
	if l.lines >= 2*maxEvents {
		err = l.rewrite()
	} else {
		err = l.appendLine(e)
	}
	if err != nil {
		l.disable(err)
	}
	return e
}

func (l *EventLog) trim() {
	if n := len(l.events) - maxEvents; n > 0 {
		l.events = append([]Event(nil), l.events[n:]...)
	}
}

func (l *EventLog) appendLine(e Event) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	l.lines++
	return errors.Join(err, f.Close())
}

// rewrite dosyayı bellektekilerle değiştirir. Önce yan dosyaya yazar ki yarıda kalırsa kayıt kaybolmasın.
func (l *EventLog) rewrite() error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, e := range l.events {
		if err := enc.Encode(e); err != nil {
			return err
		}
	}
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	l.lines = len(l.events)
	return os.Rename(tmp, l.path)
}

// list olayları yeniden eskiye doğru döner.
func (l *EventLog) list() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Event, len(l.events))
	for i, e := range l.events {
		out[len(out)-1-i] = e
	}
	return out
}

func (l *EventLog) version() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seq
}
