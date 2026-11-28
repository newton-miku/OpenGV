package account

import (
	"net/http"
	"runtime"
	"runtime/debug"
	"sort"
	"sync"
	"time"
)

const (
	adminOpsMinutes = 60
	adminAuditLimit = 128
)

type adminOpMetrics struct {
	Requests     uint64   `json:"requests"`
	ClientErrors uint64   `json:"clientErrors"`
	ServerErrors uint64   `json:"serverErrors"`
	AvgLatencyMs *float64 `json:"avgLatencyMs"`
}

type adminOpBucket struct {
	At time.Time `json:"at"`
	adminOpMetrics
}

type adminOpBuild struct {
	Version   string `json:"version"`
	GoVersion string `json:"goVersion"`
}

type adminHealthSnapshot struct {
	SampledAt time.Time `json:"sampledAt"`
	StartedAt time.Time `json:"startedAt"`
	adminOpMetrics
	Buckets []adminOpBucket `json:"buckets"`
	Build   adminOpBuild    `json:"build"`
}

type adminOpEvent struct {
	At     time.Time `json:"at"`
	Action string    `json:"action"`
	Result string    `json:"result"`
	Status int       `json:"status"`
}

type adminAuditSnapshot struct {
	SampledAt time.Time      `json:"sampledAt"`
	StartedAt time.Time      `json:"startedAt"`
	Capacity  int            `json:"capacity"`
	Events    []adminOpEvent `json:"events"`
}

// The online mean avoids summing nanoseconds into a time.Duration, which
// would overflow under sustained load. At count saturation freeze the tuple
// rather than wrapping to zero or publishing an inconsistent denominator.
type adminOpCounts struct {
	requests, clientErrors, serverErrors uint64
	meanMs                               float64
}

func (c *adminOpCounts) add(status int, elapsed time.Duration) {
	if c.requests == ^uint64(0) {
		return
	}
	c.requests++
	switch {
	case 400 <= status && status < 500:
		c.clientErrors++
	case 500 <= status && status < 600:
		c.serverErrors++
	}
	ms := float64(max(elapsed, 0)) / float64(time.Millisecond)
	c.meanMs += (ms - c.meanMs) / float64(c.requests)
}

func (c adminOpCounts) snapshot() adminOpMetrics {
	m := adminOpMetrics{Requests: c.requests, ClientErrors: c.clientErrors, ServerErrors: c.serverErrors}
	if c.requests != 0 {
		m.AvgLatencyMs = &c.meanMs // points to the detached value copy
	}
	return m
}

type adminOpMinute struct {
	at time.Time
	adminOpCounts
}

// adminOps is per Server, zero-value ready, and intentionally volatile. It
// never contains requests, response writers, headers, errors, or identities.
// Only fixed action/result literals enter events. Never persist these arrays.
type adminOps struct {
	once      sync.Once
	startedAt time.Time
	mu        sync.Mutex
	total     adminOpCounts
	minutes   [adminOpsMinutes]adminOpMinute
	events    [adminAuditLimit]adminOpEvent // newest completion timestamp first
	nEvents   int
}

func (o *adminOps) start(at time.Time) {
	o.once.Do(func() { o.startedAt = at.UTC() })
}

// finish attributes the request to its completion minute, not the minute
// in which a potentially long-running handler started.
func (o *adminOps) finish(at time.Time, elapsed time.Duration, status int, event adminOpEvent) {
	o.start(at)
	at = at.UTC()
	minute := at.Truncate(time.Minute)
	o.mu.Lock()
	defer o.mu.Unlock()
	o.total.add(status, elapsed)
	b := &o.minutes[minute.Minute()]
	// A delayed goroutine or clock correction must not evict a newer hour.
	if b.at.IsZero() || !b.at.After(minute) {
		if b.at != minute {
			*b = adminOpMinute{at: minute}
		}
		b.add(status, elapsed)
	}
	if event.Action != "" {
		event.At, event.Status = at, status
		o.addEvent(event)
	}
}

// Caller holds mu. Concurrent handlers may arrive at the lock out of finish
// order. Keep the newest 128 by completion time even at the eviction boundary.
func (o *adminOps) addEvent(event adminOpEvent) {
	i := sort.Search(o.nEvents, func(i int) bool { return !o.events[i].At.After(event.At) })
	if i == len(o.events) {
		return
	}
	o.nEvents = min(o.nEvents+1, len(o.events))
	copy(o.events[i+1:o.nEvents], o.events[i:o.nEvents-1])
	o.events[i] = event
}

var adminOpsBuildInfo = sync.OnceValue(func() adminOpBuild {
	build := adminOpBuild{Version: "devel", GoVersion: runtime.Version()}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		build.Version = info.Main.Version
	}
	return build
})

func (o *adminOps) health(now func() time.Time) adminHealthSnapshot {
	build := adminOpsBuildInfo()
	o.mu.Lock()
	defer o.mu.Unlock()
	at := now().UTC()
	o.start(at)
	h := adminHealthSnapshot{
		SampledAt: at, StartedAt: o.startedAt, adminOpMetrics: o.total.snapshot(),
		Buckets: make([]adminOpBucket, 0, adminOpsMinutes), Build: build,
	}
	last := at.Truncate(time.Minute)
	first := last.Add(-(adminOpsMinutes - 1) * time.Minute)
	if start := o.startedAt.Truncate(time.Minute); first.Before(start) {
		first = start
	}
	for m := first; !m.After(last); m = m.Add(time.Minute) {
		row := adminOpBucket{At: m}
		if b := &o.minutes[m.Minute()]; b.at == m {
			row.adminOpMetrics = b.snapshot()
		}
		h.Buckets = append(h.Buckets, row)
	}
	return h
}

func (o *adminOps) audit(now func() time.Time) adminAuditSnapshot {
	o.mu.Lock()
	defer o.mu.Unlock()
	at := now().UTC()
	o.start(at)
	snapshot := adminAuditSnapshot{
		SampledAt: at, StartedAt: o.startedAt, Capacity: len(o.events), Events: make([]adminOpEvent, o.nEvents),
	}
	copy(snapshot.Events, o.events[:o.nEvents])
	return snapshot
}

// The mux authenticates before calling either handler. Encode the detached
// snapshot outside the lock; a slow reader must not stall request recording.
func (s *Server) adminHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, s.ops.health(time.Now))
}

func (s *Server) adminAudit(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, s.ops.audit(time.Now))
}
