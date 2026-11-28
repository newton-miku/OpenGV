package account

import (
	"encoding/json"
	"math"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestSystemProcLoad(t *testing.T) {
	got := parseHostLoad("0.00 2.50 13.75 1/100 42\n")
	if got == nil || *got != [3]float64{0, 2.5, 13.75} {
		t.Fatalf("1/5/15-minute load: %v", got)
	}
	for _, text := range []string{"", "1 2", "NaN 1 2", "0 +Inf 2", "0 1 -2", "1e500 0 0", "bad 0 0"} {
		if got := parseHostLoad(text); got != nil {
			t.Errorf("load %q: got %v, want nil", text, *got)
		}
	}
}

func TestSystemProcMemory(t *testing.T) {
	got := parseHostMemory("MemFree: 1 kB\nMemAvailable: 40 kB\nMemTotal: 100 kB\nCached: 12 kB\n")
	if got == nil || *got != (systemCapacity{Total: 102400, Available: 40960, Used: 61440}) {
		t.Fatalf("physical memory (including reclaimable): %+v", got)
	}
	if full := parseHostMemory("MemTotal: 4 kB\nMemAvailable: 0 kB"); full == nil || full.Available != 0 || full.Used != full.Total {
		t.Fatalf("zero available is a real measurement: %+v", full)
	}
	for _, text := range []string{
		"", "MemTotal: 100 kB\nMemFree: 10 kB", "MemAvailable: 1 kB", "MemTotal: 0 kB\nMemAvailable: 0 kB",
		"MemTotal: 1 kB\nMemAvailable: 2 kB", "MemTotal: 10 MB\nMemAvailable: 2 kB", "MemTotal: 10 kB\nMemAvailable: -1 kB",
		"MemTotal: 18014398509481984 kB\nMemAvailable: 1 kB", "MemTotal: 5 kB\nMemAvailable: 4 kB\nMemAvailable: 3 kB",
		"MemTotal: wrong kB\nMemTotal: 15 kB\nMemAvailable: 10 kB",
	} {
		if got := parseHostMemory(text); got != nil {
			t.Errorf("meminfo %q: got %+v, want nil", text, got)
		}
	}
}

func TestSystemProcCPUTicks(t *testing.T) {
	before := parseHostCPU("cpu  100 10 30 850 10 0 0 0 1 2")
	after := parseHostCPU("cpu 115 12 42 897 15 6 8 5 12 4\n")
	if before == nil || *before != (cpuTicks{100, 10, 30, 850, 10, 0, 0, 0}) {
		t.Fatalf("aggregate counters including iowait, excluding guest: %v", before)
	}
	if percent := cpuBusyPercent(before, after); percent == nil || *percent != 48 {
		t.Fatalf("busy interval = 48 of 100 ticks, got %v", percent)
	}
	if old := parseHostCPU("cpu 1 2 3 4"); old == nil || *old != (cpuTicks{1, 2, 3, 4}) {
		t.Fatalf("four-field kernel counters: %v", old)
	}
	for _, text := range []string{"", "cpu 1 2 3", "cpu0 1 2 3 4", "cpu 1 2 -3 4", "cpu 0 0 0 0", "cpu 18446744073709551615 1 0 0", "cpu 18446744073709551616 0 0 0", "cpu 1 2 3 4 0 0 0 0 bad"} {
		if got := parseHostCPU(text); got != nil {
			t.Errorf("stat %q: got %v, want nil", text, *got)
		}
	}
}

func TestSystemCPUInvalidAndEndpoints(t *testing.T) {
	before := &cpuTicks{30, 5, 5, 55, 5}
	for _, after := range []*cpuTicks{nil, {}, before, {40, 4, 20, 75, 6}, {30, 5, 5, 56, 4}, {math.MaxUint64, 1}} {
		if got := cpuBusyPercent(before, after); got != nil {
			t.Errorf("invalid/unchanged counts %v -> %v: got %v", before, after, *got)
		}
	}
	if cpuBusyPercent(nil, before) != nil {
		t.Fatal("first valid reading must be null")
	}
	for _, tt := range []struct {
		before, after cpuTicks
		want          float64
	}{
		{*before, cpuTicks{30, 5, 5, 59, 6}, 0},
		{*before, cpuTicks{31, 5, 5, 55, 5}, 100},
		{cpuTicks{1 << 57, 0, 0, 1 << 57}, cpuTicks{1<<57 + 1, 0, 0, 1<<57 + 3}, 25},
	} {
		if got := cpuBusyPercent(&tt.before, &tt.after); got == nil || *got != tt.want {
			t.Errorf("%v -> %v: got %v, want %v", tt.before, tt.after, got, tt.want)
		}
	}
}

func TestSystemDiskUsageExcludesReservedBlocks(t *testing.T) {
	const block = 4096
	got := diskCapacity(100, 28, 20, block)
	want := systemCapacity{Total: 100 * block, Available: 20 * block, Used: 72 * block}
	if got == nil || *got != want || got.Total-got.Used-got.Available != 8*block {
		t.Fatalf("8 reserved blocks are neither used nor available: got %+v, want %+v", got, want)
	}
	if got := diskCapacity(100, 6, 0, block); got == nil || got.Used != 94*block || got.Available != 0 {
		t.Fatalf("all remaining blocks reserved: %+v", got)
	}
	for _, args := range [][4]uint64{{0, 0, 0, 1}, {1, 0, 0, 0}, {5, 6, 1, 1}, {5, 3, 4, 1}, {math.MaxUint64, 1, 1, 4096}} {
		if got := diskCapacity(args[0], args[1], args[2], args[3]); got != nil {
			t.Errorf("invalid filesystem %v: %+v", args, got)
		}
	}
}

func TestSystemSamplerCacheAndBaseline(t *testing.T) {
	clock := processStarted.Add(30 * time.Second)
	now := func() time.Time { return clock }
	var a, b Server
	var calls int
	counters := []*cpuTicks{{10, 0, 0, 90}, {30, 0, 0, 170}, nil, {40, 0, 0, 200}, {45, 0, 0, 205}, {10, 0, 0, 90}, {15, 0, 0, 95}}
	collect := func(dir string) (systemHost, *cpuTicks) {
		if dir != "store" || calls >= len(counters) {
			t.Fatalf("unexpected collection for %q (call %d)", dir, calls+1)
		}
		reading := counters[calls]
		calls++
		// Collection may be slower than the TTL. Waiters should still hit the cache.
		clock = clock.Add(2 * systemSampleTTL)
		return systemHost{}, reading
	}
	sample := func() systemSnapshot { return a.system.sample("store", now, collect) }
	first := sample()
	if first.Host.CPUPercent != nil || !first.SampledAt.Equal(clock) || first.SampledAt.Location() != time.UTC {
		t.Fatalf("first sample: %+v", first)
	}
	clock = clock.Add(systemSampleTTL - time.Nanosecond)
	if cached := sample(); cached != first || calls != 1 {
		t.Fatalf("cache hit changed sample/time/baseline: %+v (%d reads)", cached, calls)
	}
	clock = clock.Add(time.Nanosecond) // exact TTL, not TTL since the cache hit
	for i, want := range []float64{20, -1, -1, 50, -1, 50} {
		s := sample()
		p := s.Host.CPUPercent
		if !s.SampledAt.Equal(clock) || calls != i+2 || (want < 0 && p != nil) || (want >= 0 && (p == nil || *p != want)) {
			t.Fatalf("reading %d: percent=%v, want %g, reads=%d, sampledAt=%s clock=%s", i+2, p, want, calls, s.SampledAt, clock)
		}
		clock = clock.Add(systemSampleTTL)
	}
	if got := b.system.sample("different-store", now, func(string) (systemHost, *cpuTicks) { return systemHost{}, &cpuTicks{80, 0, 0, 400} }); got.Host.CPUPercent != nil {
		t.Fatal("a different server reused CPU counters")
	}
	clock = clock.Add(-time.Hour)
	if got := a.system.sample("store", now, func(string) (systemHost, *cpuTicks) { return systemHost{}, &cpuTicks{200, 0, 0, 500} }); got.Host.CPUPercent != nil || !got.SampledAt.Equal(clock) || got.Uptime < 0 {
		t.Fatalf("clock went backwards: %+v", got)
	}
}

func TestSystemSamplerConcurrentPolls(t *testing.T) {
	var s Server
	now := time.Now()
	started, release := make(chan struct{}), make(chan struct{})
	calls := 0
	collect := func(string) (systemHost, *cpuTicks) {
		calls++
		if calls == 1 {
			close(started)
			<-release
		}
		return systemHost{}, &cpuTicks{1}
	}
	const readers = 12
	var wg sync.WaitGroup
	results := make([]systemSnapshot, readers)
	for i := range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = s.system.sample("store", func() time.Time { return now }, collect)
		}()
	}
	<-started
	unlocked := s.mu.TryLock()
	if unlocked {
		s.mu.Unlock()
	}
	close(release)
	wg.Wait()
	if !unlocked || calls != 1 {
		t.Fatalf("directory available while reading=%t, collection count=%d, want true/1", unlocked, calls)
	}
	for _, result := range results {
		if result != results[0] {
			t.Fatalf("concurrent readers got different snapshots: %+v and %+v", results[0], result)
		}
	}
}

func TestSystemHostUnavailableJSON(t *testing.T) {
	var s systemSampler
	snap := s.sample("", time.Now, func(string) (systemHost, *cpuTicks) { return systemHost{}, nil })
	if snap.Platform != runtime.GOOS || snap.CPUs != runtime.NumCPU() || snap.Uptime < 0 || snap.Goroutines < 1 || snap.Heap == 0 || snap.SampledAt.IsZero() {
		t.Fatalf("process metrics must survive unavailable host counters: %+v", snap)
	}
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil || len(object) != 7 {
		t.Fatalf("snapshot shape: %s (%v)", data, err)
	}
	for _, key := range []string{"sampledAt", "platform", "cpus", "uptimeSeconds", "goroutines", "heapBytes", "host"} {
		if object[key] == nil {
			t.Fatalf("missing %q: %s", key, data)
		}
	}
	var host map[string]json.RawMessage
	if err := json.Unmarshal(object["host"], &host); err != nil || len(host) != 4 {
		t.Fatalf("host shape: %s (%v)", object["host"], err)
	}
	for _, key := range []string{"load", "cpuPercent", "memory", "dataDisk"} {
		if string(host[key]) != "null" {
			t.Errorf("missing host counter %q must be explicit null, got %s", key, host[key])
		}
	}
	c := systemCapacity{Total: 100, Available: 20, Used: 70}
	if b, err := json.Marshal(c); err != nil || string(b) != `{"totalBytes":100,"availableBytes":20,"usedBytes":70}` {
		t.Fatalf("capacity shape: %s (%v)", b, err)
	}
}
