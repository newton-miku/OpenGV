package account

import (
	"math"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestSystemWindowsTimeAccounting(t *testing.T) {
	// FILETIME high/low halves are a raw duration; kernel already includes idle.
	ft := func(n uint64) windows.Filetime {
		return windows.Filetime{HighDateTime: uint32(n >> 32), LowDateTime: uint32(n)}
	}
	const base = 1 << 35
	before := windowsCPUTicks(ft(base+80), ft(base+90), ft(10))
	after := windowsCPUTicks(ft(base+125), ft(base+150), ft(50))
	if before == nil || *before != (cpuTicks{0: 10, 2: 10, 3: base + 80}) {
		t.Fatalf("FILETIME conversion: %v", before)
	}
	if got := cpuBusyPercent(before, after); got == nil || math.Abs(*got-55) > 1e-10 {
		t.Fatalf("kernel 60 incl. 45 idle, user 40: want 55%%, got %v", got)
	}
	for _, times := range [][3]uint64{{10, 9, 100}, {0, 0, 0}, {0, math.MaxUint64, 1}} {
		if ticks := windowsCPUTicks(ft(times[0]), ft(times[1]), ft(times[2])); ticks != nil {
			t.Errorf("invalid Windows CPU times %v: %v", times, *ticks)
		}
	}
}

func TestSystemWindowsSpaceAccounting(t *testing.T) {
	if a, b := unsafe.Sizeof(windowsMemoryStatus{}), unsafe.Sizeof(windowsDiskSpace{}); a != 64 || b != 96 {
		t.Fatalf("Win32 ABI mismatch: MEMORYSTATUSEX=%d DISK_SPACE_INFORMATION=%d", a, b)
	}
	d := windowsDiskSpace{total: 100, available: 20, callerAvailable: 15, used: 72, sectorsPerUnit: 8, bytesPerSector: 512}
	want := systemCapacity{Total: 409600, Available: 61440, Used: 294912}
	if got := d.capacity(); got == nil || *got != want {
		t.Fatalf("reserved clusters/quotas are not used clusters: got %+v want %+v", got, want)
	}
	for _, change := range []func(*windowsDiskSpace){
		func(d *windowsDiskSpace) { d.used = d.total + 1 },
		func(d *windowsDiskSpace) { d.available = d.total - d.used + 1 },
		func(d *windowsDiskSpace) { d.callerAvailable = d.available + 1 },
		func(d *windowsDiskSpace) { d.sectorsPerUnit = 0 },
		func(d *windowsDiskSpace) { d.total = math.MaxUint64 },
	} {
		invalid := d
		change(&invalid)
		if got := invalid.capacity(); got != nil {
			t.Errorf("invalid native capacity %+v: got %+v", invalid, *got)
		}
	}
}

func TestSystemWindowsNativeHost(t *testing.T) {
	dir := t.TempDir()
	host, cpu := collectSystemHost(dir)
	if host.Load != nil || host.Memory == nil || host.Memory.Total == 0 || host.Memory.Available > host.Memory.Total || host.Memory.Used != host.Memory.Total-host.Memory.Available {
		t.Fatalf("native memory / unavailable load average: %+v", host)
	}
	if err := getActiveGroupCount.Find(); err != nil {
		t.Fatal(err)
	}
	groups, _, _ := getActiveGroupCount.Call()
	if (uint16(groups) == 1) != cpu.valid() {
		t.Fatalf("processor groups=%d, host CPU counters=%v", uint16(groups), cpu)
	}
	if err := getDiskSpaceInfo.Find(); err != nil {
		if host.DataDisk != nil {
			t.Fatalf("missing disk API supplied a made-up capacity: %+v", host.DataDisk)
		}
		t.Skipf("exact volume allocation API absent: %v", err)
	}
	if d := host.DataDisk; d == nil || d.Total == 0 || d.Used > d.Total || d.Available > d.Total-d.Used {
		t.Fatalf("native data-volume allocations: %+v", d)
	}
	if missing := windowsDisk(filepath.Join(dir, "missing")); missing != nil {
		t.Fatalf("nonexistent data directory reported a disk: %+v", missing)
	}
	t.Logf("native Windows: groups=%d memory=%+v dataDisk=%+v", uint16(groups), *host.Memory, *host.DataDisk)
}
