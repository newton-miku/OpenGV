//go:build ogv_readback_test

package media

/*
#cgo CXXFLAGS: -DOGV_READBACK_TEST
#include <stdbool.h>
#include <stddef.h>
bool ogv_test_readback_copy(unsigned char* dst, size_t n, unsigned w, unsigned h, bool cropped);
int ogv_test_readback_step(long long previous, long long input, long long duration, long long output,
                           unsigned samples, bool flagged, bool retry, bool noTexture, bool change, bool failed);
bool ogv_test_readback_guards(void);
bool ogv_test_readback_queue(unsigned newer);
*/
import "C"

import "unsafe"

func readbackCopy(dst []byte, w, h int, cropped bool) bool {
	return bool(C.ogv_test_readback_copy((*C.uchar)(unsafe.Pointer(unsafe.SliceData(dst))),
		C.size_t(len(dst)), C.uint(w), C.uint(h), C.bool(cropped)))
}

type readbackCase struct {
	previous, input, duration, output         int64
	samples                                   int
	flagged, retry, noTexture, change, failed bool
}

func (c readbackCase) result() ReadbackResult {
	return ReadbackResult(C.ogv_test_readback_step(
		C.longlong(c.previous), C.longlong(c.input), C.longlong(c.duration), C.longlong(c.output),
		C.uint(c.samples), C.bool(c.flagged), C.bool(c.retry), C.bool(c.noTexture), C.bool(c.change), C.bool(c.failed)))
}

func readbackGuardsOK() bool { return bool(C.ogv_test_readback_guards()) }

func readbackQueueOK(newer int) bool {
	return bool(C.ogv_test_readback_queue(C.uint(newer)))
}
