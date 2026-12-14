//go:build cgo && ogvnative

// Package main builds a LAN viewer C ABI. No Go pointers escape to native code.
package main

/*
#include <stdint.h>
#include <stdlib.h>
typedef struct {
 int64_t epoch, pts_us, width, height;
 int32_t key;
 void *sample, *sps, *pps;
 size_t sample_len, sps_len, pps_len;
} OGVFrame;
enum { OGV_ANNEX_B=0, OGV_LENGTH_PREFIXED=1 };
enum { OGV_REJECT=0, OGV_SUBMITTED=1, OGV_RENDERED=2 };
*/
import "C"

import (
	"opengv/mobile/mobileapi"
	"sync"
	"sync/atomic"
	"unsafe"
)

type viewer struct {
	client *mobileapi.Client
	id     int64
}

var sessions sync.Map
var serial atomic.Uint64

func lookup(handle C.uint64_t) *viewer {
	v, _ := sessions.Load(handle)
	s, _ := v.(*viewer)
	return s
}

// OGVOpenViewer starts an asynchronous watch-only LAN connection.
//export OGVOpenViewer
func OGVOpenViewer(addr, password, name *C.char) C.uint64_t {
	if addr == nil || password == nil {
		return 0
	}
	c, err := mobileapi.NewLANClient()
	if err != nil {
		return 0
	}
	id, err := c.ConnectLAN(C.GoString(addr), C.GoString(password), C.GoString(name), true)
	if err != nil {
		c.Close()
		return 0
	}
	handle := C.uint64_t(serial.Add(1))
	sessions.Store(handle, &viewer{c, id})
	return handle
}

//export OGVCloseViewer
func OGVCloseViewer(handle C.uint64_t) {
	if v, ok := sessions.LoadAndDelete(handle); ok {
		v.(*viewer).client.Close()
	}
}

//export OGVStatus
func OGVStatus(handle C.uint64_t) *C.char {
	if v := lookup(handle); v != nil {
		return C.CString(v.client.Status(v.id))
	}
	return nil
}

//export OGVFreeStatus
func OGVFreeStatus(status *C.char) { C.free(unsafe.Pointer(status)) }

func buffer(b []byte) (unsafe.Pointer, C.size_t) {
	if len(b) == 0 {
		return nil, 0
	}
	return C.CBytes(b), C.size_t(len(b))
}

//export OGVNextFrame
func OGVNextFrame(handle C.uint64_t, format C.int) *C.OGVFrame {
	v := lookup(handle)
	if v == nil || (format != C.OGV_ANNEX_B && format != C.OGV_LENGTH_PREFIXED) {
		return nil
	}
	f := v.client.NextFrame(v.id)
	if f == nil {
		return nil
	}
	var sample, sps, pps []byte
	if format == C.OGV_LENGTH_PREFIXED {
		sample, sps, pps = f.AVCSample(), f.RawSPS(), f.RawPPS()
	} else {
		sample, sps, pps = f.Data(), f.SPS(), f.PPS()
	}
	if len(sample) == 0 || f.Key() && (len(sps) == 0 || len(pps) == 0) {
		v.client.RejectFrame(v.id, f.Epoch(), f.TimeUs())
		return nil
	}
	p := (*C.OGVFrame)(C.calloc(1, C.sizeof_OGVFrame))
	if p == nil {
		v.client.RejectFrame(v.id, f.Epoch(), f.TimeUs())
		return nil
	}
	p.epoch, p.pts_us = C.int64_t(f.Epoch()), C.int64_t(f.TimeUs())
	p.width, p.height = C.int64_t(f.Width()), C.int64_t(f.Height())
	if f.Key() {
		p.key = 1
	}
	p.sample, p.sample_len = buffer(sample)
	p.sps, p.sps_len = buffer(sps)
	p.pps, p.pps_len = buffer(pps)
	return p
}

//export OGVFreeFrame
func OGVFreeFrame(p *C.OGVFrame) {
	if p != nil {
		C.free(p.sample)
		C.free(p.sps)
		C.free(p.pps)
		C.free(unsafe.Pointer(p))
	}
}

//export OGVAcknowledge
func OGVAcknowledge(handle C.uint64_t, epoch, pts C.int64_t, event C.int) C.int {
	v := lookup(handle)
	if v == nil {
		return 0
	}
	var ok bool
	switch event {
	case C.OGV_REJECT:
		ok = v.client.RejectFrame(v.id, int64(epoch), int64(pts))
	case C.OGV_SUBMITTED:
		ok = v.client.Submitted(v.id, int64(epoch), int64(pts))
	case C.OGV_RENDERED:
		ok = v.client.Rendered(v.id, int64(epoch), int64(pts))
	}
	if ok {
		return 1
	}
	return 0
}

func main() {}
