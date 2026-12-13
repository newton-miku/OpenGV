package account

import (
	"math"
	"net/http"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"sync"
	"time"
)

var processStarted = time.Now()

const systemSampleTTL = time.Second

type systemCapacity struct {
	Total     uint64 `json:"totalBytes"`
	Available uint64 `json:"availableBytes"`
	Used      uint64 `json:"usedBytes"`
}

func memoryCapacity(total, available uint64) *systemCapacity {
	if total == 0 || available > total {
		return nil
	}
	return &systemCapacity{Total: total, Available: available, Used: total - available}
}

// free includes blocks reserved for privileged writers; available does not.
// Reserved free space is neither used nor available to the account daemon.
func diskCapacity(blocks, free, available, blockBytes uint64) *systemCapacity {
	if blockBytes == 0 || blocks == 0 || free > blocks || available > free || blocks > math.MaxUint64/blockBytes {
		return nil
	}
	return &systemCapacity{
		Total:     blocks * blockBytes,
		Available: available * blockBytes,
		Used:      (blocks - free) * blockBytes,
	}
}

type systemHost struct {
	Load       *[3]float64     `json:"load"`
	CPUPercent *float64        `json:"cpuPercent"`
	Memory     *systemCapacity `json:"memory"`
	DataDisk   *systemCapacity `json:"dataDisk"`
}

type systemSnapshot struct {
	SampledAt  time.Time  `json:"sampledAt"`
	Platform   string     `json:"platform"`
	CPUs       int        `json:"cpus"`
	Uptime     int64      `json:"uptimeSeconds"`
	Goroutines int        `json:"goroutines"`
	Heap       uint64     `json:"heapBytes"`
	Host       systemHost `json:"host"`
}

// Exclusive cumulative times in Linux /proc/stat order: user, nice, system,
// idle, iowait, irq, softirq, steal. Windows maps user, kernel-busy and idle
// into the same slots. A single regressed counter invalidates the interval.
type cpuTicks [8]uint64

func (t *cpuTicks) valid() bool {
	if t == nil {
		return false
	}
	var sum uint64
	for _, n := range t {
		if n > math.MaxUint64-sum {
			return false
		}
		sum += n
	}
	return sum > 0
}

func cpuBusyPercent(before, after *cpuTicks) *float64 {
	if !before.valid() || !after.valid() {
		return nil
	}
	var total, idle uint64
	for i, n := range after {
		if n < before[i] {
			return nil
		}
		delta := n - before[i]
		total += delta
		if i == 3 || i == 4 { // idle and I/O wait
			idle += delta
		}
	}
	if total == 0 {
		return nil
	}
	percent := 100 * (float64(total-idle) / float64(total))
	return &percent
}

// Owned by one Server. Serializing only metric readers coalesces simultaneous
// polls without taking the account directory lock or running a background task.
type systemSampler struct {
	mu       sync.Mutex
	last     time.Time // retains the monotonic clock for cache age
	cached   systemSnapshot
	previous *cpuTicks
}

func (m *systemSampler) sample(dir string, now func() time.Time, collect func(string) (systemHost, *cpuTicks)) systemSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.last.IsZero() {
		age := now().Sub(m.last)
		if age >= 0 && age < systemSampleTTL {
			return m.cached
		}
		if age < 0 {
			m.previous = nil
		}
	}
	host, ticks := collect(dir)
	host.CPUPercent = cpuBusyPercent(m.previous, ticks)
	m.previous = ticks

	heap := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(heap)
	m.last = now() // start the cache lifetime after even a slow filesystem query
	m.cached = systemSnapshot{
		SampledAt:  m.last.UTC(),
		Platform:   runtime.GOOS,
		CPUs:       runtime.NumCPU(),
		Uptime:     max(0, int64(m.last.Sub(processStarted)/time.Second)),
		Goroutines: runtime.NumGoroutine(),
		Heap:       heap[0].Value.Uint64(),
		Host:       host,
	}
	return m.cached
}

func (s *Server) adminSystem(w http.ResponseWriter, _ *http.Request) {
	if s.hasRelayStats {
		w.Header().Set("X-OpenGV-Relay-Stats", "1")
	}
	writeJSON(w, s.system.sample(filepath.Dir(s.path), time.Now, collectSystemHost))
}
