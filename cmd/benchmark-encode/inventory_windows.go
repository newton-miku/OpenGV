//go:build windows && cgo

package main

/*
#cgo CXXFLAGS: -std=c++17
#cgo LDFLAGS: -static-libgcc -static-libstdc++ -lstdc++ -ldxgi -ld3d11 -lmfplat -lmfuuid -lole32 -luuid
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
int ogv_probe_inventory(void);
static long long ogv_qpc(int frequency) {
    LARGE_INTEGER value;
    BOOL ok = frequency ? QueryPerformanceFrequency(&value) : QueryPerformanceCounter(&value);
    return ok ? value.QuadPart : -1;
}
*/
import "C"

import "errors"

// Windows' shared time page can quantize sub-millisecond native calls to zero.
// QPC is diagnostic only: losing this clock must not invalidate picture evidence.
func qpcTick() int64      { return int64(C.ogv_qpc(0)) }
func qpcFrequency() int64 { return int64(C.ogv_qpc(1)) }

func printInventory() error {
	if C.ogv_probe_inventory() != 0 {
		return errors.New("inventory incomplete; inspect the enumeration HRESULTs above")
	}
	return nil
}
