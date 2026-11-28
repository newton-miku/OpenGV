package account

import (
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	systemKernel32      = windows.NewLazySystemDLL("kernel32.dll")
	getSystemTimes      = systemKernel32.NewProc("GetSystemTimes")
	getActiveGroupCount = systemKernel32.NewProc("GetActiveProcessorGroupCount")
	globalMemoryStatus  = systemKernel32.NewProc("GlobalMemoryStatusEx")
	getDiskSpaceInfo    = windows.NewLazySystemDLL("kernelbase.dll").NewProc("GetDiskSpaceInformationW")
)

func collectSystemHost(dir string) (systemHost, *cpuTicks) {
	return systemHost{Memory: windowsMemory(), DataDisk: windowsDisk(dir)}, windowsCPU()
}

func windowsCPU() *cpuTicks {
	if getActiveGroupCount.Find() != nil || getSystemTimes.Find() != nil {
		return nil
	}
	// GetSystemTimes reports only the calling thread's processor group.
	// A single group is the entire machine; otherwise leave host CPU unknown.
	groups, _, _ := getActiveGroupCount.Call()
	if uint16(groups) != 1 {
		return nil
	}
	var idle, kernel, user windows.Filetime
	ok, _, _ := getSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	if ok == 0 {
		return nil
	}
	return windowsCPUTicks(idle, kernel, user)
}

func windowsCPUTicks(idle, kernel, user windows.Filetime) *cpuTicks {
	// These are durations in 100 ns ticks, not FILETIME calendar timestamps.
	ticks := func(t windows.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
	i, k := ticks(idle), ticks(kernel)
	if k < i { // kernel time includes idle time
		return nil
	}
	cpu := &cpuTicks{0: ticks(user), 2: k - i, 3: i}
	if !cpu.valid() {
		return nil
	}
	return cpu
}

// Win32 MEMORYSTATUSEX, including the trailing fields required by dwLength.
type windowsMemoryStatus struct {
	length, load     uint32
	total, available uint64 // physical RAM only
	_                [5]uint64
}

func windowsMemory() *systemCapacity {
	if globalMemoryStatus.Find() != nil {
		return nil
	}
	var m windowsMemoryStatus
	m.length = uint32(unsafe.Sizeof(m))
	ok, _, _ := globalMemoryStatus.Call(uintptr(unsafe.Pointer(&m)))
	if ok == 0 {
		return nil
	}
	return memoryCapacity(m.total, m.available)
}

// DISK_SPACE_INFORMATION from fileapi.h. Unlike GetDiskFreeSpaceExW,
// it distinguishes actual volume usage from reserves and caller quotas.
type windowsDiskSpace struct {
	total, available uint64
	_                uint64 // actual pool-unavailable allocation units
	_                uint64 // caller total allocation units
	callerAvailable  uint64
	_                uint64 // caller pool-unavailable allocation units
	used             uint64
	_                [4]uint64 // reserves, committed and pool availability
	sectorsPerUnit   uint32
	bytesPerSector   uint32
}

func (d *windowsDiskSpace) capacity() *systemCapacity {
	if d.used > d.total || d.available > d.total-d.used || d.callerAvailable > d.available {
		return nil
	}
	return diskCapacity(d.total, d.total-d.used, d.callerAvailable, uint64(d.sectorsPerUnit)*uint64(d.bytesPerSector))
}

func windowsDisk(dir string) *systemCapacity {
	if getDiskSpaceInfo.Find() != nil {
		return nil // no reliable used-vs-reserved breakdown on older Windows
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return nil
	}
	path, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return nil
	}
	// The data directory may be on a mounted volume below the drive root.
	root := make([]uint16, len(abs)+windows.MAX_PATH+1)
	if err := windows.GetVolumePathName(path, &root[0], uint32(len(root))); err != nil {
		return nil
	}
	var d windowsDiskSpace
	hr, _, _ := getDiskSpaceInfo.Call(uintptr(unsafe.Pointer(&root[0])), uintptr(unsafe.Pointer(&d)))
	if int32(hr) < 0 { // FAILED(hr), not a Win32 BOOL
		return nil
	}
	return d.capacity()
}
