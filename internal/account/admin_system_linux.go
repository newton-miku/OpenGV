//go:build linux && !android

package account

import (
	"bufio"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func collectSystemHost(dir string) (systemHost, *cpuTicks) {
	host := systemHost{
		Load:   parseHostLoad(procFirstLine("/proc/loadavg")),
		Memory: parseHostMemory(procMeminfo()),
	}
	var stat unix.Statfs_t
	if unix.Statfs(dir, &stat) == nil {
		host.DataDisk = linuxDiskCapacity(stat)
	}
	return host, parseHostCPU(procFirstLine("/proc/stat"))
}

func linuxDiskCapacity(stat unix.Statfs_t) *systemCapacity {
	// statfs block counts are in fragment-size units, as in df.
	unit := stat.Frsize
	if unit == 0 {
		unit = stat.Bsize
	}
	if unit <= 0 {
		return nil
	}
	return diskCapacity(stat.Blocks, stat.Bfree, stat.Bavail, uint64(unit))
}

// /proc/stat also has per-CPU and interrupt rows. Read only the first line,
// with a fixed ceiling, regardless of the number of processors on the host.
func procFirstLine(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadSlice('\n')
	if err != nil && err != io.EOF {
		return ""
	}
	return string(line)
}

func procMeminfo() string {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return ""
	}
	defer f.Close()
	const maxBytes = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return ""
	}
	return string(data)
}
