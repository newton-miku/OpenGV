package account

import (
	"math"
	"strconv"
	"strings"
)

func parseHostLoad(line string) *[3]float64 {
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return nil
	}
	var load [3]float64
	for i := range load {
		n, err := strconv.ParseFloat(fields[i], 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
			return nil
		}
		load[i] = n
	}
	return &load
}

func parseHostMemory(text string) *systemCapacity {
	var total, available uint64
	var haveTotal, haveAvailable bool
	for line := range strings.SplitSeq(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || (fields[0] != "MemTotal:" && fields[0] != "MemAvailable:") {
			continue
		}
		if len(fields) != 3 || fields[2] != "kB" {
			return nil
		}
		n, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil || n > math.MaxUint64/1024 {
			return nil
		}
		if fields[0] == "MemTotal:" {
			if haveTotal {
				return nil
			}
			total, haveTotal = n*1024, true
		} else {
			if haveAvailable {
				return nil
			}
			available, haveAvailable = n*1024, true
		}
	}
	if !haveTotal || !haveAvailable {
		return nil
	}
	// MemAvailable (not MemFree) includes memory the kernel can reclaim.
	return memoryCapacity(total, available)
}

func parseHostCPU(line string) *cpuTicks {
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return nil
	}
	var ticks cpuTicks
	for i, field := range fields[1:] {
		n, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return nil
		}
		// guest and guest_nice are already included in user and nice.
		if i < len(ticks) {
			ticks[i] = n
		}
	}
	if !ticks.valid() {
		return nil
	}
	return &ticks
}
