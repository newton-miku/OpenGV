package main

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/ident"
	"opengv/internal/proto"
)

func qualitySwitchFixture(t *testing.T) (*livePresenter, *liveLink, ident.PeerInfo) {
	t.Helper()
	p, l := windowQualityFixture(t, 144)
	p.model.displaySwitchV1 = true
	p.model.displays = []string{"Screen A", "Screen B"}
	p.displayRequests = make(chan int, 1)
	if !p.requestDisplay(1) || <-p.displayRequests != 1 {
		t.Fatal("switch not admitted")
	}
	_, _, info := autoSessionFixture()
	info.DisplaySwitchV1, info.DisplaySwitchID, info.CaptureDisplay = true, 77, 2
	info.DisplayRefreshHz, info.ActiveVideoFPS, info.ActiveVideoKbps = 60, 144, 7500
	return p, l, info
}

func qualitySwitchPixels(p *livePresenter, id uint32, index int) {
	p.frame(1280, 720, make([]byte, 1280*720*3/2), &liveDisplayCommit{index: index, id: id})
}

func TestQualitySourceMatchBeforeOrAfterPixels(t *testing.T) {
	for _, order := range []string{"report first", "pixels first", "restore"} {
		t.Run(order, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, l, info := qualitySwitchFixture(t)
				q := &p.model.quality
				if order == "restore" {
					info.CaptureDisplay = 1 // same physical index, new stream boundary
				}
				if order != "pixels first" {
					l.applyPeerInfo(prefPeerInfo(t, info))
					if q.peerHz != 143 || !p.model.displayBusy {
						t.Fatal("reported new screen before receiving its frame")
					}
					p.adaptLocked(time.Now(), qualitySample{})
					requireQuietQuality(t, p)
				}
				qualitySwitchPixels(p, 77, int(info.CaptureDisplay)-1)
				if order == "pixels first" {
					if q.peerHz != 0 || !q.displaySwitched {
						t.Fatal("mode leaked across same-size switch")
					}
					healthyWindowFrames(p, 10)
					requireQuietQuality(t, p)
					l.applyPeerInfo(prefPeerInfo(t, info))
				}
				var view desktopui.Session
				p.model.projectQuality(&view, false)
				if view.LocalDisplayHz != 144 || view.HostDisplayHz != 60 || q.pendingSource.id != 0 {
					t.Fatalf("not bound to committed stream: %+v", q)
				}
				p.adaptLocked(time.Now(), qualitySample{})
				cut := takeAutoSettings(t, p)
				if cut.FPS != 60 || cut.Kbps != 3750 {
					t.Fatal("wrong new target", cut)
				}
				q.acceptSettings(cut)
				info.ActiveVideoFPS, info.ActiveVideoKbps = 60, 3750
				for range 12 {
					l.applyPeerInfo(prefPeerInfo(t, info))
					healthyWindowFrames(p, 1)
				}
				requireQuietQuality(t, p)
				if !p.requestDisplay(1 - p.model.displayIndex) {
					t.Fatal("switch back")
				}
				index := <-p.displayRequests
				qualitySwitchPixels(p, 78, index)
				info.DisplaySwitchID, info.CaptureDisplay, info.DisplayRefreshHz = 78, uint32(index+1), 144
				l.applyPeerInfo(prefPeerInfo(t, info))
				healthyWindowFrames(p, 7)
				requireQuietQuality(t, p)
				healthyWindowFrames(p, 1)
				if next := takeAutoSettings(t, p); next.FPS != 90 || next.Kbps != 4312 {
					t.Fatal("did not respect ramp on return", next)
				}
			})
		})
	}
}

func TestQualitySourceNoStaleOrUnboundMode(t *testing.T) {
	for _, bad := range []string{"legacy", "no index", "no id", "other id", "other index", "outside", "zero", "implausible"} {
		t.Run(bad, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, l, valid := qualitySwitchFixture(t)
				q := &p.model.quality
				info := valid
				switch bad {
				case "legacy":
					info.DisplaySwitchID, info.CaptureDisplay = 0, 0
				case "no index":
					info.CaptureDisplay = 0
				case "no id":
					info.DisplaySwitchID = 0
				case "other id":
					info.DisplaySwitchID--
				case "other index":
					info.CaptureDisplay = 1
				case "outside":
					info.CaptureDisplay = ^uint32(0)
				case "zero":
					info.DisplayRefreshHz = 0
				case "implausible":
					info.DisplayRefreshHz = 4294967295
				}
				l.applyPeerInfo(prefPeerInfo(t, info))
				qualitySwitchPixels(p, 77, 1)
				l.applyPeerInfo(prefPeerInfo(t, info))
				healthyWindowFrames(p, 18)
				if q.peerHz != 0 || !q.displaySwitched {
					t.Fatal("accepted unrelated mode", q.peerHz)
				}
				requireQuietQuality(t, p)
				l.applyPeerInfo(prefPeerInfo(t, valid))
				if bad != "zero" && bad != "implausible" {
					info.ActiveVideoKbps, info.ActiveVideoFPS, info.Encoder = 4000, 30, "H.264 · MF 软件"
					l.applyPeerInfo(prefPeerInfo(t, info))
					if q.peerHz != 60 || q.applied != 7500 || q.appliedFPS != 144 || p.model.conn.Codec != valid.Encoder {
						t.Fatal("stale report replaced a validated source")
					}
				}
				p.adaptLocked(time.Now(), qualitySample{})
				if cut := takeAutoSettings(t, p); cut.FPS != 60 {
					t.Fatal(cut)
				}
			})
		})
	}
}

func TestQualitySourceRejectedOrManual(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, l, info := qualitySwitchFixture(t)
		q := &p.model.quality
		l.applyPeerInfo(prefPeerInfo(t, info))
		p.model.displaySettled("rejected")
		l.applyPeerInfo(prefPeerInfo(t, info))
		if q.peerHz != 143 || q.pendingSource.id != 0 || q.sourceID != 0 {
			t.Fatal("rejected switch replaced mode")
		}
		if !p.requestSettings(4800, 60, 0) {
			t.Fatal("manual refused")
		}
		q.acceptSettings(takeAutoSettings(t, p))
		if !p.requestDisplay(1) {
			t.Fatal("switch")
		}
		info.DisplaySwitchID = 78
		qualitySwitchPixels(p, 78, 1)
		l.applyPeerInfo(prefPeerInfo(t, info))
		healthyWindowFrames(p, 18)
		if q.automatic || q.peerHz != 60 || q.window.retarget {
			t.Fatal("overrode manual mode or lost verified limit")
		}
		requireQuietQuality(t, p)
	})
}

func TestQualitySourceStreamSizeReport(t *testing.T) {
	for _, order := range []string{"report first", "pixels first", "restored", "manual quality"} {
		t.Run(order, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, l := windowQualityFixture(t, 144)
				m, q := &p.model, &p.model.quality
				p.displayRequests = make(chan int, 1)
				m.displaySwitchV1, m.stream.enabled = true, true
				m.displays = []string{"A", "B"}
				m.stream.sources = []proto.DisplayDesc{{Width: 3840, Height: 2160}, {Width: 1920, Height: 1080}}
				m.smartMouse, m.relativeDisplay, m.relativeUntil = true, 1, time.Now().Add(time.Second)
				if order == "manual quality" {
					if !p.requestSettings(4800, 60, 0) {
						t.Fatal("manual quality refused")
					}
					q.acceptSettings(takeAutoSettings(t, p))
				}
				q.adaptive = adaptiveQuality{bad: 2, good: 7, severe: 1, displayBad: 2, base: time.Second, throughput: 7000}
				p.requestStreamSize(1080)
				if m.displayBusy || m.mouseDeadline().IsZero() || m.stream.pending != 1080 || len(p.displayRequests) != 1 || <-p.displayRequests != 0 {
					t.Fatal("same-display resize stole input or was not queued")
				}
				if p.requestDisplay(1) || p.requestQuality(4000) || p.requestAutomaticQuality(policyFrameRate) {
					t.Fatal("overlapping encoder transaction")
				}
				var view desktopui.Session
				m.projectQuality(&view, false)
				if !view.QualityBusy {
					t.Fatal("quality editor enabled during resize")
				}
				_, _, info := autoSessionFixture()
				info.DisplaySwitchV1, info.StreamSizeV1 = true, true
				info.CaptureDisplay, info.DisplaySwitchID = 1, 9
				info.ActiveVideoKbps, info.ActiveVideoFPS, info.DisplayRefreshHz = 4800, 60, 60
				if order != "pixels first" {
					l.applyPeerInfo(prefPeerInfo(t, info))
					stale := info
					stale.DisplayRefreshHz, stale.DisplaySwitchID = 120, 8
					l.applyPeerInfo(prefPeerInfo(t, stale))
					stale.DisplaySwitchID, stale.CaptureDisplay = 10, 2
					l.applyPeerInfo(prefPeerInfo(t, stale))
					if q.peerHz != 143 || q.pendingSource.id != 9 || q.pendingSource.display != 1 || m.stream.manual != 0 {
						t.Fatalf("early report lost or applied before frame: %+v", q)
					}
				}
				w, h, notice := 1920, 1080, ""
				if order == "restored" {
					w, h, notice = 1280, 720, "已恢复原画质"
				}
				p.frame(w, h, make([]byte, w*h*3/2), &liveDisplayCommit{index: 0, id: 9, notice: notice})
				if order == "pixels first" {
					m.observeSource(ident.PeerInfo{DisplayRefreshHz: 30, ActiveVideoKbps: 1000})
					if q.peerHz != 143 || q.displaySwitched || q.applied != 7500 {
						t.Fatal("untagged old capture reached new stream")
					}
					l.applyPeerInfo(prefPeerInfo(t, info))
				}
				m.projectQuality(&view, false)
				if view.QualityBusy || strings.Contains(q.autoReason, "切换显示屏") || q.peerHz != 60 || q.applied != 4800 ||
					q.negWidth != w || q.negHeight != h || q.sourceID != 9 || q.pendingSource.id != 0 || q.displaySwitched ||
					m.stream.pending != 0 || (m.stream.manual == 1080) != (notice == "") {
					t.Fatalf("wrong resize commit: %+v, %+v", q, m.stream)
				}
				if a := q.adaptive; a.bad != 0 || a.severe != 0 || a.good != 0 || a.displayBad != 0 || a.base != 0 || a.throughput != 0 {
					t.Fatal("old decoder samples leaked", a)
				}
				if order == "manual quality" {
					if q.automatic || q.window.retarget || q.selected != 4800 {
						t.Fatal("manual quality lost on resize")
					}
				} else if !q.window.newSource || !q.window.retarget || !strings.Contains(q.autoReason, "传输分辨率") {
					t.Fatal("resize did not re-evaluate automatic quality")
				}
				requireQuietQuality(t, p)
			})
		})
	}
}

func TestQualitySourceWrappedStreamReport(t *testing.T) {
	m := liveSessionModel{displaySwitchV1: true, displays: []string{"A"}}
	m.quality.sourceID, m.stream.pending = ^uint32(0), 720
	for _, id := range []uint32{1, ^uint32(0) - 1} {
		m.observeSource(ident.PeerInfo{DisplaySwitchID: id, CaptureDisplay: 1, DisplayRefreshHz: 60})
	}
	m.commitSource(1, 1280, 720)
	if m.quality.peerHz != 60 || m.quality.pendingSource.id != 0 {
		t.Fatal("wrapped report was discarded or displaced")
	}
}

func TestQualityWindowMinimizeBeforeEncoder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, l, info := autoSessionFixture()
		installAutoChoice(p)
		info.Encoder = "H.264 · Media Foundation"
		l.applyPeerInfo(prefPeerInfo(t, info))
		initialSyntheticFrame(p)
		p.probeQualityWindow()
		requireQuietQuality(t, p)
		p.setMinimized(true)
		info.Encoder = "H.264 · NVENC"
		l.applyPeerInfo(prefPeerInfo(t, info))
		p.probeQualityWindow()
		requireQuietQuality(t, p)
		p.readWindowHz = func() uint32 { return 60 }
		p.setMinimized(false)
		time.Sleep(time.Second)
		p.probeQualityWindow()
		if r := takeAutoSettings(t, p); r.FPS != 60 || r.Kbps != 3750 {
			t.Fatal("used pre-minimize display", r)
		}
	})
}
