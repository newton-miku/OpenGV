package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// On an idle interactive desktop, set OGV_TEST_RETAINED_MINIMIZE=1 and
// OGV_RETAINED_TEST_CLIENT to a local tools/build-video.ps1 -RetainedViewer
// build. Run with OGV_TEST_SHARED=1 or OGV_DISABLE_SHARED_VIDEO=1 separately.
func TestMyGoRetainedMinimizeLoopback(t *testing.T) {
	if os.Getenv("OGV_TEST_RETAINED_MINIMIZE") != "1" {
		t.Skip("set OGV_TEST_RETAINED_MINIMIZE=1 to exercise a real retained window")
	}
	shared := os.Getenv("OGV_TEST_SHARED") == "1"
	readback := os.Getenv("OGV_DISABLE_SHARED_VIDEO") == "1"
	if shared && readback {
		t.Fatal("test shared video and forced readback in separate runs")
	}
	path := os.Getenv("OGV_RETAINED_TEST_CLIENT")
	if path == "" {
		t.Fatal("set OGV_RETAINED_TEST_CLIENT to the -RetainedViewer build with DXGI feedback")
	}
	exe, err := filepath.Abs(path)
	if err != nil || len(filepath.VolumeName(exe)) != 2 || !strings.EqualFold(filepath.Ext(exe), ".exe") {
		t.Fatal("expected a local retained viewer executable")
	}

	live := encodeMyGoFixture(t, fixtureWidth, fixtureHeight)
	still := minimizeStillIDR(t)
	// WatchHello/WatchReady, bound loopback media and no control-session
	// reporting flag. The fixture answers pings but never supplies extra IDRs.
	s := startMinimizeFixture(t, exe, &mygoFixtureSwitch{}, true)
	var last retainedMinimizeReading
	s.samples = func() (uintptr, []loopbackReading) {
		r, data, err := retainedMinimizeSamples(s.events.String(), s.minimized)
		if err != nil && !t.Failed() {
			t.Fatal(err)
		}
		last = r
		return r.HWND, data
	}
	idle, nextID := s.checkMinimizeLive(t, live)
	s.setMinimized(t, true)
	// IsIconic can change before WindowHidden reaches the decode worker.
	// Don't let the first still race that notification.
	s.wait(t, "retained decoder acknowledged minimize", func(_, b loopbackReading) bool {
		if !sameMinimizeFrames(idle, b) {
			t.Fatal("video changed after the live stream drained")
		}
		return last.Hidden == 1
	})
	s.checkMinimizeStill(t, idle, nextID, still)
	if err := last.checkRestore(shared, readback); err != nil {
		t.Fatalf("%v: %+v", err, last)
	}
	t.Logf("restored decoder output %d, last shared output %d", last.LastPresented, last.LastShared)
	s.closeFixture(t, false)
}

type retainedMinimizeReading struct {
	loopbackReading
	HWND                      uintptr
	Hidden                    uint32
	LastShared, LastPresented uint64
}

func (r retainedMinimizeReading) checkRestore(shared, readback bool) error {
	if r.Hidden != 0 || r.Presented == 0 || r.Decoded == 0 || r.LastPresented != r.Decoded {
		return errors.New("DXGI did not present the newest parked output")
	}
	if shared && r.LastShared != r.Decoded {
		return errors.New("restored picture was not a shared D3D11 texture")
	}
	if readback && r.LastShared != 0 {
		return errors.New("shared output despite forced NV12 readback")
	}
	return nil
}

// Parse only complete records from this child's stdout, never stderr logs,
// titles, a process list or a desktop enumeration. Pin the very first HWND.
func retainedMinimizeSamples(log string, minimized bool) (retainedMinimizeReading, []loopbackReading, error) {
	var last retainedMinimizeReading
	var data []loopbackReading
	for line := range strings.Lines(log) {
		if !strings.HasSuffix(line, "\n") {
			break
		}
		var r retainedMinimizeReading
		if json.Unmarshal([]byte(line), &r) != nil || r.HWND == 0 || r.Hidden > 1 ||
			last.HWND != 0 && r.HWND != last.HWND || r.ElapsedMS <= last.ElapsedMS {
			return last, nil, errors.New("invalid or stale retained viewer diagnostics")
		}
		last = r
		// A heartbeat can race the native transition. Require both fresh
		// samples to reflect the decoder's view of the requested state.
		if (r.Hidden == 1) == minimized {
			data = append(data, r.loopbackReading)
		}
	}
	return last, data, nil
}

func TestRetainedMinimizeSamples(t *testing.T) {
	const visible = `{"HWND":42,"Hidden":0,"ElapsedMS":1000,"Received":4,"Decoded":3,"Submitted":3,"Drawn":2,"Presented":2,"LastPresented":3}`
	const hidden = `{"HWND":42,"Hidden":1,"ElapsedMS":2000,"Received":7,"Decoded":6,"Submitted":3,"Drawn":2,"Presented":2,"LastPresented":3}`
	log := visible + "\n" + hidden + "\n"
	r, data, err := retainedMinimizeSamples(log+visible[:12], true)
	if err != nil || r.HWND != 42 || len(data) != 1 || data[0].Decoded != 6 || data[0].Submitted != 3 {
		t.Fatalf("hidden snapshot or split write: %+v %v", data, err)
	}
	_, data, err = retainedMinimizeSamples(log, false)
	if err != nil || len(data) != 1 || data[0].ElapsedMS != 1000 {
		t.Fatal("visibility transition mixed sample intervals")
	}
	for _, bad := range []string{hidden, "bad", `{"HWND":43,"ElapsedMS":3000}`, `{"HWND":42,"ElapsedMS":3000,"Hidden":2}`} {
		if _, _, err := retainedMinimizeSamples(log+bad+"\n", false); err == nil {
			t.Fatal("accepted stale, malformed or replaced window")
		}
	}
}

func TestRetainedMinimizeRestore(t *testing.T) {
	r := retainedMinimizeReading{loopbackReading: loopbackReading{Decoded: 7, Presented: 3}, LastPresented: 6}
	if r.checkRestore(false, false) == nil {
		t.Fatal("a delayed DXGI callback passed for the newest picture")
	}
	r.LastPresented = 7
	if r.checkRestore(false, true) != nil || r.checkRestore(true, false) == nil {
		t.Fatal("NV12 picture passed as a shared texture")
	}
	r.LastShared = 6
	if r.checkRestore(false, true) == nil || r.checkRestore(true, false) == nil || r.checkRestore(false, false) != nil {
		t.Fatal("early sharing followed by fallback should pass only in automatic mode")
	}
	r.LastShared = 7
	if r.checkRestore(true, false) != nil || r.checkRestore(false, true) == nil {
		t.Fatal("restored shared texture passed as forced readback")
	}
}
