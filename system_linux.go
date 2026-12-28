package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	sampleEvery = 5 * time.Second
	keepHistory = 24 * time.Hour
)

type sysSample struct {
	at       int64 // unix saniye
	cpu, mem float32
}

type DiskUsage struct {
	Path  string  `json:"path"`
	Used  uint64  `json:"used"`
	Total uint64  `json:"total"`
	Pct   float64 `json:"pct"`
	Error string  `json:"error,omitempty"`
}

type SystemNow struct {
	Host     string      `json:"host"`
	Cores    int         `json:"cores"`
	Uptime   int64       `json:"uptime"`
	Load     [3]float64  `json:"load"`
	CPU      float64     `json:"cpu"`
	Mem      float64     `json:"mem"`
	MemUsed  uint64      `json:"memUsed"`
	MemTotal uint64      `json:"memTotal"`
	Disks    []DiskUsage `json:"disks"`
}

// SystemMonitor, /proc ve statfs üzerinden sunucu kaynaklarını örnekler.
type SystemMonitor struct {
	disks []string

	mu      sync.RWMutex
	now     SystemNow
	history []sysSample
}

func newSystemMonitor(disks []string) *SystemMonitor {
	host, _ := os.Hostname()
	return &SystemMonitor{
		disks: disks,
		now:   SystemNow{Host: host, Cores: runtime.NumCPU(), Disks: []DiskUsage{}},
	}
}

func (m *SystemMonitor) run(ctx context.Context) {
	prev, err := readCPU()
	if err != nil {
		log.Printf("işlemci okunamadı: %v", err)
	}
	// CPU yüzdesi iki okuma arasındaki farktır; ilk değer için kısa bir ara yeter.
	wait := time.NewTimer(500 * time.Millisecond)
	defer wait.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wait.C:
			prev = m.sample(prev)
			wait.Reset(sampleEvery)
		}
	}
}

func (m *SystemMonitor) sample(prev cpuTimes) cpuTimes {
	cur, cpuErr := readCPU()
	total, avail, memErr := readMem()
	if err := errors.Join(cpuErr, memErr); err != nil {
		log.Printf("sistem örneği alınamadı: %v", err)
		return prev
	}
	cpu := cpuPercent(prev, cur)
	used := total - avail
	mem := percent(used, total)

	disks := make([]DiskUsage, 0, len(m.disks))
	for _, p := range m.disks {
		disks = append(disks, readDisk(p))
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.now.CPU, m.now.Mem = cpu, mem
	m.now.MemUsed, m.now.MemTotal = used, total
	m.now.Disks = disks
	m.now.Uptime = readUptime()
	m.now.Load = readLoad()
	m.history = append(m.history, sysSample{time.Now().Unix(), float32(cpu), float32(mem)})
	if len(m.history) > int(keepHistory/sampleEvery) {
		m.history = m.history[1:]
	}
	return cur
}

// snapshot, anlık değerleri ve geçmişin kopyasını döner.
func (m *SystemMonitor) snapshot() (SystemNow, []sysSample) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.now, append([]sysSample(nil), m.history...)
}

// current, geçmişi kopyalamadan anlık değerleri ve son dakikaların ortalamasını döner.
func (m *SystemMonitor) current(now time.Time) (SystemNow, load) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.now, recentLoad(m.history, now)
}

type cpuTimes struct{ idle, total uint64 }

func readCPU() (cpuTimes, error) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return cpuTimes{}, err
	}
	defer f.Close()
	return parseCPU(f)
}

func parseCPU(r io.Reader) (cpuTimes, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && err != io.EOF {
		return cpuTimes{}, err
	}
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return cpuTimes{}, fmt.Errorf("beklenmeyen /proc/stat satırı: %q", line)
	}
	// user nice system idle iowait irq softirq steal; sonrası (guest) zaten user içinde sayılır.
	var t cpuTimes
	for i, s := range fields[1:min(len(fields), 9)] {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return cpuTimes{}, err
		}
		t.total += v
		if i == 3 || i == 4 {
			t.idle += v
		}
	}
	return t, nil
}

func cpuPercent(a, b cpuTimes) float64 {
	if b.total <= a.total {
		return 0
	}
	total := float64(b.total - a.total)
	idle := float64(b.idle) - float64(a.idle) // iowait çekirdekte geriye gidebilir
	return max(0, min(100, 100*(total-idle)/total))
}

func readMem() (total, avail uint64, err error) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	return parseMem(f)
}

func parseMem(r io.Reader) (total, avail uint64, err error) {
	var haveTotal, haveAvail bool
	sc := bufio.NewScanner(r)
	for sc.Scan() && !(haveTotal && haveAvail) {
		f := strings.Fields(sc.Text())
		if len(f) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			total, haveTotal = v*1024, true
		case "MemAvailable:":
			avail, haveAvail = v*1024, true
		}
	}
	if err := sc.Err(); err != nil {
		return 0, 0, err
	}
	if !haveTotal || !haveAvail || avail > total {
		return 0, 0, errors.New("/proc/meminfo içinde MemTotal/MemAvailable bulunamadı")
	}
	return total, avail, nil
}

func readDisk(path string) DiskUsage {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return DiskUsage{Path: path, Error: err.Error()}
	}
	bs := uint64(st.Bsize)
	used := (st.Blocks - st.Bfree) * bs
	// df ile aynı hesap: root'a ayrılan alan kullanılabilir sayılmaz.
	return DiskUsage{Path: path, Used: used, Total: st.Blocks * bs, Pct: percent(used, used+st.Bavail*bs)}
}

func readUptime() int64 {
	b, _ := os.ReadFile("/proc/uptime")
	s, _, _ := strings.Cut(string(b), ".")
	v, _ := strconv.ParseInt(s, 10, 64)
	return v
}

func readLoad() (load [3]float64) {
	b, _ := os.ReadFile("/proc/loadavg")
	for i, s := range strings.Fields(string(b)) {
		if i == len(load) {
			break
		}
		load[i], _ = strconv.ParseFloat(s, 64)
	}
	return load
}

func percent(part, whole uint64) float64 {
	if whole == 0 {
		return 0
	}
	return 100 * float64(part) / float64(whole)
}
