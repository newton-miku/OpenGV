//go:build ogv_traffic_test

package media

/*
#cgo CXXFLAGS: -DOGV_TRAFFIC_TEST
int ogv_test_async_drain(void);
int ogv_test_repaint(int uhd, unsigned scene, unsigned i, int compare);
*/
import "C"

func preservesAsyncDrain() bool { return C.ogv_test_async_drain() != 0 }

// TestRepaint submits a generated NV12 texture and returns exact equality
// from the real pitched readback. Only built for the isolated host fixture.
func TestRepaint(uhd bool, scene, index int, compare bool) (identical, ok bool) {
	asInt := func(v bool) C.int {
		if v {
			return 1
		}
		return 0
	}
	status := C.ogv_test_repaint(asInt(uhd), C.uint(scene), C.uint(index), asInt(compare))
	return status == 1, status >= 0
}
