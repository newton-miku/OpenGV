package account

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

const (
	historyRetentionHours = 30 * 24
	historyInterval       = time.Minute
	historyFileLayout     = "20060102T15.json" // UTC; one small aggregate per hour
	historySchema         = 1
	historyMaxFileBytes   = 8192
)

// The index order is part of the on-disk schema. No identities, credentials,
// addresses, individual request events, or session contents are stored here.
const (
	historyOnline = iota
	historyAccounts
	historyGuests
	historyActive
	historySignals
	historyCPU
	historyMemory
	historyDisk
	historyHeap
	historyGoroutines
	historyLoad
	historyGaugeCount
)

type historyGauge struct {
	N    int     `json:"n"`
	Avg  float64 `json:"avg"`
	Max  float64 `json:"max"`
	Last float64 `json:"last"`
}

func (g *historyGauge) add(value *float64) {
	if value == nil || !validHistoryNumber(*value) {
		return
	}
	g.N++
	g.Avg += (*value - g.Avg) / float64(g.N)
	g.Max = max(g.Max, *value)
	g.Last = *value
}

func validHistoryNumber(n float64) bool { return n >= 0 && !math.IsInf(n, 0) }

func (g historyGauge) valid(samples int) bool {
	return g.N >= 0 && g.N <= samples && validHistoryNumber(g.Avg) &&
		validHistoryNumber(g.Max) && validHistoryNumber(g.Last) &&
		g.Avg <= g.Max && g.Last <= g.Max && (g.N != 0 || g.Max == 0)
}

func (g historyGauge) view() *historyGauge {
	if g.N == 0 {
		return nil
	}
	return &g
}

type historyHTTP struct {
	Minutes int `json:"minutes"`
	adminOpMetrics
}

func (h *historyHTTP) add(c adminOpCounts) {
	h.Minutes++
	if c.requests == 0 || c.requests > math.MaxUint64-h.Requests {
		return
	}
	avg := c.meanMs
	if h.AvgLatencyMs != nil {
		avg = *h.AvgLatencyMs + (c.meanMs-*h.AvgLatencyMs)*(float64(c.requests)/float64(h.Requests+c.requests))
	}
	h.Requests += c.requests
	h.ClientErrors += c.clientErrors
	h.ServerErrors += c.serverErrors
	h.AvgLatencyMs = &avg
}

func (h historyHTTP) valid(samples int) bool {
	return h.Minutes >= 0 && h.Minutes <= samples && h.ClientErrors <= h.Requests &&
		h.ServerErrors <= h.Requests-h.ClientErrors && (h.Minutes != 0 || h.Requests == 0) &&
		((h.Requests == 0 && h.AvgLatencyMs == nil) ||
			(h.Requests != 0 && h.AvgLatencyMs != nil && validHistoryNumber(*h.AvgLatencyMs)))
}

type historyHour struct {
	Version      int                             `json:"version"`
	At           time.Time                       `json:"at"`
	LastSampleAt time.Time                       `json:"lastSampleAt"`
	Samples      int                             `json:"samples"`
	Gauges       [historyGaugeCount]historyGauge `json:"gauges"`
	HTTP         historyHTTP                     `json:"http"`
}

// Each sample belongs to the just-completed minute. Rounding in UTC keeps the
// store independent of the server or operator's time zone and of DST changes.
func historySlot(at time.Time) time.Time {
	return at.UTC().Truncate(historyInterval).Add(-historyInterval)
}

func (h historyHour) valid(at time.Time) bool {
	if h.Version != historySchema || !h.At.Equal(at) || h.LastSampleAt.IsZero() ||
		!historySlot(h.LastSampleAt).Truncate(time.Hour).Equal(at) ||
		h.Samples < 1 || h.Samples > historySlot(h.LastSampleAt).Minute()+1 || !h.HTTP.valid(h.Samples) {
		return false
	}
	for i, g := range h.Gauges {
		if !g.valid(h.Samples) || (i <= historySignals && g.N != h.Samples) ||
			(i >= historyCPU && i <= historyDisk && g.Max > 100) {
			return false
		}
	}
	return true
}

// The sampler alone writes. Responses read bounded copies under mu; disk IO
// never holds the broker lock or the history read lock.
type metricHistory struct {
	mu         sync.RWMutex
	dir        string
	hours      map[time.Time]historyHour
	files      map[time.Time]bool // sampler only; true means unreadable or invalid
	last       time.Time
	badFiles   int // mirrored under mu for the API
	writeError bool
	running    bool
}

func historyCutoff(now time.Time) time.Time {
	return now.UTC().Truncate(time.Hour).Add(-(historyRetentionHours - 1) * time.Hour)
}

func (m *metricHistory) load(dir string, now time.Time) error {
	if err := os.Mkdir(dir, 0o700); err == nil {
		if err := syncHistoryDirectory(filepath.Dir(dir)); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("history path is not a real directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	m.dir = dir
	m.hours = make(map[time.Time]historyHour)
	m.files = make(map[time.Time]bool)
	for _, entry := range entries {
		at, err := time.Parse(historyFileLayout, entry.Name())
		if err != nil || at.Format(historyFileLayout) != entry.Name() || !entry.Type().IsRegular() {
			continue
		}
		m.files[at] = false
		if at.Before(historyCutoff(now)) {
			continue
		}
		hour, err := readHistoryHour(filepath.Join(dir, entry.Name()), at)
		if err != nil {
			m.files[at] = true
			m.badFiles++
			continue
		}
		m.hours[at] = hour
		if hour.LastSampleAt.After(m.last) {
			m.last = hour.LastSampleAt
		}
	}
	return nil
}

func readHistoryHour(path string, at time.Time) (historyHour, error) {
	var h historyHour
	f, err := os.Open(path)
	if err != nil {
		return h, err
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, historyMaxFileBytes+1))
	if err != nil {
		return h, err
	}
	if len(body) > historyMaxFileBytes || json.Unmarshal(body, &h) != nil || !h.valid(at) {
		return h, errors.New("invalid hourly history file")
	}
	return h, nil
}

func (m *metricHistory) record(observed time.Time, values [historyGaugeCount]*float64, http adminOpCounts, hasHTTP bool) error {
	observed = observed.UTC()
	minute := historySlot(observed)
	at := minute.Truncate(time.Hour)
	m.mu.RLock()
	last := m.last
	h := m.hours[at]
	m.mu.RUnlock()
	if !last.IsZero() && !minute.After(historySlot(last)) {
		return nil // restarts, overlapping ticks and clock regressions cannot double-count
	}
	if m.files[at] {
		return errors.New("existing hourly history is unreadable; left unchanged")
	}
	if h.Samples == 0 {
		// Do not replace an unrecognized file or symlink with an aggregate.
		if _, err := os.Lstat(filepath.Join(m.dir, at.Format(historyFileLayout))); !errors.Is(err, os.ErrNotExist) {
			return errors.New("unexpected hourly history path; left unchanged")
		}
		h = historyHour{Version: historySchema, At: at}
	}
	h.LastSampleAt = observed
	h.Samples++
	for i, v := range values {
		h.Gauges[i].add(v)
	}
	if hasHTTP {
		h.HTTP.add(http)
	}
	if !h.valid(at) {
		return errors.New("invalid history sample")
	}
	body, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if err := writePrivateFile(filepath.Join(m.dir, at.Format(historyFileLayout)), body, ".history-*.tmp"); err != nil {
		return fmt.Errorf("write hourly history: %w", err)
	}
	m.files[at] = false
	m.mu.Lock()
	m.hours[at] = h
	m.last = observed
	m.mu.Unlock()
	return syncHistoryDirectory(m.dir)
}

// The atomic writer already syncs the file. Linux also needs the containing
// directory synced to guarantee rename durability after a power loss.
func syncHistoryDirectory(dir string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// Only recognized, expired hourly files are removed; other files are untouched.
func (m *metricHistory) prune(now time.Time) error {
	cutoff := historyCutoff(now)
	var err error
	removed := false
	for at := range m.files {
		if !at.Before(cutoff) {
			continue
		}
		if e := os.Remove(filepath.Join(m.dir, at.Format(historyFileLayout))); e != nil && !errors.Is(e, os.ErrNotExist) {
			if err == nil {
				err = fmt.Errorf("prune hourly history: %w", e)
			}
			continue
		}
		delete(m.files, at)
		removed = true
	}
	bad := 0
	for at, invalid := range m.files {
		if invalid && !at.Before(cutoff) {
			bad++
		}
	}
	m.mu.Lock()
	for at := range m.hours {
		if at.Before(cutoff) {
			delete(m.hours, at)
		}
	}
	m.badFiles = bad
	m.mu.Unlock()
	if removed {
		err = errors.Join(err, syncHistoryDirectory(m.dir))
	}
	return err
}
