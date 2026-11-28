package account

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"time"
)

type historyBucket struct {
	At                   time.Time     `json:"at"`
	Samples              int           `json:"samples"`
	OnlineDevices        *historyGauge `json:"onlineDevices"`
	OnlineAccountDevices *historyGauge `json:"onlineAccountDevices"`
	OnlineGuestDevices   *historyGauge `json:"onlineGuestDevices"`
	ActiveRemoteSessions *historyGauge `json:"activeRemoteSessions"`
	SignalingSessions    *historyGauge `json:"signalingSessions"`
	CPUPercent           *historyGauge `json:"cpuPercent"`
	MemoryPercent        *historyGauge `json:"memoryPercent"`
	DataDiskPercent      *historyGauge `json:"dataDiskPercent"`
	HeapBytes            *historyGauge `json:"heapBytes"`
	Goroutines           *historyGauge `json:"goroutines"`
	Load1                *historyGauge `json:"load1"`
	HTTP                 *historyHTTP  `json:"http"`
}

type historySnapshot struct {
	SampledAt       time.Time       `json:"sampledAt"`
	IntervalSeconds int             `json:"intervalSeconds"`
	BucketSeconds   int             `json:"bucketSeconds"`
	RetentionHours  int             `json:"retentionHours"`
	Collecting      bool            `json:"collecting"`
	LastSampleAt    *time.Time      `json:"lastSampleAt"`
	CollectionError bool            `json:"collectionError"`
	UnreadableHours int             `json:"unreadableHours"`
	Buckets         []historyBucket `json:"buckets"`
}

func (m *metricHistory) snapshot(now time.Time, hours int) historySnapshot {
	out := historySnapshot{
		SampledAt: now.UTC(), IntervalSeconds: int(historyInterval / time.Second), BucketSeconds: 3600,
		RetentionHours: historyRetentionHours, Buckets: make([]historyBucket, hours),
	}
	if m != nil {
		m.mu.RLock()
		defer m.mu.RUnlock()
		out.Collecting, out.CollectionError, out.UnreadableHours = m.running, m.writeError || m.badFiles != 0, m.badFiles
		if !m.last.IsZero() {
			last := m.last
			out.LastSampleAt = &last
		}
	}
	begin := now.UTC().Truncate(time.Hour).Add(-time.Duration(hours-1) * time.Hour)
	for i := range out.Buckets {
		at := begin.Add(time.Duration(i) * time.Hour)
		out.Buckets[i].At = at
		if m == nil {
			continue
		}
		if h := m.hours[at]; h.Samples != 0 {
			g := h.Gauges
			b := historyBucket{
				At: at, Samples: h.Samples, OnlineDevices: g[historyOnline].view(),
				OnlineAccountDevices: g[historyAccounts].view(), OnlineGuestDevices: g[historyGuests].view(),
				ActiveRemoteSessions: g[historyActive].view(), SignalingSessions: g[historySignals].view(),
				CPUPercent: g[historyCPU].view(), MemoryPercent: g[historyMemory].view(), DataDiskPercent: g[historyDisk].view(),
				HeapBytes: g[historyHeap].view(), Goroutines: g[historyGoroutines].view(), Load1: g[historyLoad].view(),
			}
			if h.HTTP.Minutes != 0 {
				b.HTTP = &h.HTTP
			}
			out.Buckets[i] = b
		}
	}
	return out
}

func (s *Server) adminHistory(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q) != 0 && (len(q) != 1 || len(q["hours"]) != 1) {
		http.Error(w, "invalid history query", http.StatusBadRequest)
		return
	}
	hours := 24
	if len(q) != 0 {
		val := q.Get("hours")
		hours, err = strconv.Atoi(val)
		if err != nil || hours < 1 || hours > historyRetentionHours || strconv.Itoa(hours) != val {
			http.Error(w, "invalid history range", http.StatusBadRequest)
			return
		}
	}
	writeJSON(w, s.history.Load().snapshot(s.now(), hours))
}

// StartMetricHistory is for the serving process only; invoking administrative
// CLI commands never starts the sampler. Stop it before releasing the DB lock.
func (s *Server) StartMetricHistory(ctx context.Context, report func(error)) (stop func(), err error) {
	m := &metricHistory{running: true}
	dir := filepath.Dir(s.path)
	if err := m.load(filepath.Join(dir, "history"), s.now()); err != nil {
		return nil, fmt.Errorf("open metric history: %w", err)
	}
	if !s.history.CompareAndSwap(nil, m) {
		return nil, errors.New("metric history already started")
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			m.mu.Lock()
			m.running = false
			m.mu.Unlock()
		}()
		m.run(ctx, s, dir, report)
	}()
	return func() { cancel(); <-done }, nil
}

func (m *metricHistory) run(ctx context.Context, s *Server, dir string, report func(error)) {
	var system systemSampler                            // dashboard polls do not affect history CPU intervals
	_ = system.sample(dir, time.Now, collectSystemHost) // establish a CPU baseline, not a historical sample
	var pruned time.Time
	var failed bool
	setResult := func(err error) {
		m.mu.Lock()
		m.writeError = err != nil
		m.mu.Unlock()
		if err != nil && !failed && report != nil {
			report(err)
		}
		failed = err != nil
	}
	prune := func(now time.Time) error {
		hour := now.UTC().Truncate(time.Hour)
		if pruned.Equal(hour) {
			return nil
		}
		if err := m.prune(now); err != nil {
			return err
		}
		pruned = hour
		return nil
	}
	setResult(prune(s.now()))
	for ctx.Err() == nil {
		now := s.now()
		next := now.UTC().Truncate(historyInterval).Add(historyInterval)
		timer := time.NewTimer(next.Sub(now))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		at := s.now()
		if ctx.Err() != nil || at.Before(next) {
			continue // for example the wall clock was stepped backwards
		}
		host := system.sample(dir, time.Now, collectSystemHost)
		gauges := s.historyGauges(at, host)
		http, observed := s.ops.completedHistoryMinute(historySlot(at))
		setResult(errors.Join(m.record(at, gauges, http, observed), prune(at)))
	}
}

func (o *adminOps) completedHistoryMinute(minute time.Time) (adminOpCounts, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if minute.Before(o.startedAt) {
		return adminOpCounts{}, false // no partial or synthetic zero minute after restart
	}
	row := &o.minutes[minute.Minute()]
	if row.at.After(minute) {
		return adminOpCounts{}, false
	}
	if row.at.Equal(minute) {
		return row.adminOpCounts, true
	}
	return adminOpCounts{}, true // a full observed minute with no completed requests
}

func historyNumber(n float64) *float64 { return &n }

func historyUsage(c *systemCapacity) *float64 {
	if c == nil || c.Total == 0 || c.Used > c.Total {
		return nil
	}
	return historyNumber(100 * (float64(c.Used) / float64(c.Total)))
}

func (s *Server) historyGauges(now time.Time, sys systemSnapshot) [historyGaugeCount]*float64 {
	var account, guest, active, signaling int
	s.mu.RLock()
	for device := range s.byDevice {
		if s.onlineAccountDeviceLocked(device, now) {
			account++
		}
	}
	s.visitOnlineGuestsLocked(now, func(_ *guestReceiverLease) { guest++ })
	s.visitLiveDesktopSignalsLocked(now, func(_ *viewExchange, reported bool) {
		signaling++
		if reported {
			active++
		}
	})
	s.mu.RUnlock()
	var load *float64
	if sys.Host.Load != nil {
		load = historyNumber(sys.Host.Load[0])
	}
	return [historyGaugeCount]*float64{
		historyOnline: historyNumber(float64(account + guest)), historyAccounts: historyNumber(float64(account)),
		historyGuests: historyNumber(float64(guest)), historyActive: historyNumber(float64(active)),
		historySignals: historyNumber(float64(signaling)), historyCPU: sys.Host.CPUPercent,
		historyMemory: historyUsage(sys.Host.Memory), historyDisk: historyUsage(sys.Host.DataDisk),
		historyHeap: historyNumber(float64(sys.Heap)), historyGoroutines: historyNumber(float64(sys.Goroutines)), historyLoad: load,
	}
}
