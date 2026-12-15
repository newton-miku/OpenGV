package main

import (
	"fmt"
	"slices"
	"strings"

	"opengv/internal/desktopcore"
	"opengv/internal/desktopui"
	"opengv/internal/proto"
)

const (
	directMaxFPS  = 90
	directMaxKbps = 20000
	relayMaxFPS   = 30
	relayMaxKbps  = 12000
)

type initialQualityRoute uint8

const (
	qualityUnknown initialQualityRoute = iota
	qualityLAN
	qualityDirect
	qualityRelay
)

// Only facts from our live transport classify a route. In particular a host /
// host ICE pair proves direct delivery, not that the two devices share a LAN.
func classifyInitialQualityRoute(c desktopui.SessionConnection) initialQualityRoute {
	if c.ICEPair == "" {
		if c.IPVersion != "IPv4" && c.IPVersion != "IPv6" {
			return qualityUnknown
		}
		switch c.Transport {
		case "LAN P2P":
			return qualityLAN
		case "UDP 直连":
			return qualityDirect
		}
		return qualityUnknown
	}
	local, remote, ok := strings.Cut(c.ICEPair, " / ")
	if !ok || !knownDesktopCandidate(local) || !knownDesktopCandidate(remote) {
		return qualityUnknown
	}
	relay := local == "relay" || remote == "relay"
	switch {
	case relay && c.Transport == "UDP relay":
		return qualityRelay
	case !relay && (c.Transport == "ICE 直连" || c.Transport == "UDP P2P"):
		return qualityDirect
	}
	return qualityUnknown
}

// Display modes are upper bounds, not measured rendered or received FPS.
// Drivers commonly advertise 59/89/143 for 59.94/89.9/143.9 Hz.
func qualityRefreshTier(hz uint32) int32 {
	switch {
	case hz < 24 || hz > 1000:
		return -1 // absent or implausible
	case hz >= 239:
		return 240
	case hz >= 164:
		return 165
	case hz >= 143:
		return 144
	case hz >= 119:
		return 120
	case hz >= 89:
		return 90
	case hz >= 59:
		return 60
	case hz >= 29:
		return 30
	default:
		return 0 // real mode below our lowest selectable tier
	}
}

type initialQualityEvidence struct {
	w, h                  int // actual selected, validated NV12 frame
	route                 initialQualityRoute
	encoder               string // producing encoder reported by the peer
	localHz, peerHz       uint32 // specific window / selected capture output
	peerMaxFPS            int32
	activeKbps, activeFPS int32 // reported encoder targets, never link stats
	relayCap              int32 // admitted peer policy; meaningful only on TURN
}

type initialQualityChoice struct {
	kbps, fps int32
	reason    string
	done      bool // sufficient evidence, including a deliberate no-change decision
}

// Choose an initial encoder target, not a throughput estimate. Subsequent
// congestion control and route changes belong to the host; no observed FPS
// or receive bitrate enters this function (a static desktop may send neither).
func recommendInitialQuality(e initialQualityEvidence) initialQualityChoice {
	if _, ok := sessionNV12Size(e.w, e.h); !ok {
		return initialQualityChoice{reason: "等待所选屏幕的首帧"}
	}
	if !proto.ValidQualityKbps(uint32(e.activeKbps)) || e.activeFPS == 0 || !proto.ValidQualityFPS(uint32(e.activeFPS)) {
		return initialQualityChoice{reason: "编码目标尚未确认，沿用被控端"}
	}
	var path, encoder string
	var maxFPS, maxKbps int32
	switch e.route {
	case qualityLAN:
		path, maxFPS, maxKbps = "局域网直连", 240, 100000
	case qualityDirect:
		path, maxFPS, maxKbps = "已确认直连", directMaxFPS, directMaxKbps
	case qualityRelay:
		if !proto.ValidQualityKbps(uint32(e.relayCap)) {
			return initialQualityChoice{reason: "中转上限尚未确认，沿用被控端"}
		}
		path, maxFPS, maxKbps = fmt.Sprintf("中转上限 %g Mbps", float64(e.relayCap)/1000), relayMaxFPS, min(relayMaxKbps, e.relayCap)
	default:
		return initialQualityChoice{reason: "等待确认连接路径，沿用被控端"}
	}
	// The generic startup label H.264 · Media Foundation is not proof of
	// a producing hardware encoder. Only recognize the actual host labels.
	conservative := false
	switch e.encoder {
	case "H.264 · NVENC", "H.265 · NVENC", "AV1 · NVENC":
		encoder = "NVENC"
	case "H.264 · MF 硬件":
		encoder, maxFPS = "硬件编码", min(maxFPS, 90)
	case "H.264 · MF 软件":
		encoder, maxFPS, maxKbps, conservative = "软件编码", 30, min(maxKbps, 10000), true
	default:
		return initialQualityChoice{reason: "等待确认实际编码器，沿用被控端"}
	}
	// Round reported display modes, never the negotiated protocol ceiling.
	limit := desktopcore.PeerFPSLimit(e.peerMaxFPS)
	if limit < 30 {
		return initialQualityChoice{done: true, reason: "对端帧率上限低于 30，沿用被控端"}
	}
	for _, tier := range slices.Backward(desktopcore.FrameRateTiers()) {
		if tier <= limit && tier <= maxFPS {
			maxFPS = tier
			break
		}
	}
	local, peer := qualityRefreshTier(e.localHz), qualityRefreshTier(e.peerHz)
	if local == 0 || peer == 0 {
		return initialQualityChoice{done: true, reason: "屏幕刷新率低于 30 Hz，沿用被控端"}
	}
	hzText := "刷新率信息不全，保守选档"
	if local < 0 || peer < 0 {
		maxFPS, conservative = min(maxFPS, 30), true
	} else {
		maxFPS = min(maxFPS, local, peer)
		hzText = fmt.Sprintf("本机 %d / 对端 %d Hz", e.localHz, e.peerHz)
	}
	// Conservative H.264 starting ceilings at 30 fps. Pixel count is
	// orientation-independent; very large frames trade cadence for detail.
	var kbps int32
	pixels := e.w * e.h
	switch {
	case pixels <= 1280*720:
		kbps = 2500
	case pixels <= 1920*1200:
		kbps = 5000
	case pixels <= 2560*1600:
		kbps = 8000
	case pixels <= 3840*2160:
		kbps = 12000
		if e.route != qualityLAN || encoder != "NVENC" {
			maxFPS = min(maxFPS, 60)
		}
	default:
		kbps, maxFPS = 16000, min(maxFPS, 30)
	}
	if conservative {
		if e.activeFPS < maxFPS { // no lower supported tier; leave it alone
			return initialQualityChoice{done: true, reason: "保持被控端现有低帧率目标"}
		}
		maxKbps = min(maxKbps, e.activeKbps)
	}
	switch maxFPS {
	case 60:
		kbps = kbps * 3 / 2
	case 90:
		kbps *= 2
	case 120:
		kbps = kbps * 5 / 2
	case 144:
		kbps *= 3
	case 165:
		kbps = kbps * 7 / 2
	case 240:
		kbps *= 5
	}
	if pixels > 2560*1600 && maxFPS >= 120 {
		// Allocate more bits per picture for high-motion UHD on direct LAN.
		kbps = maxFPS * 420
	}
	return initialQualityChoice{kbps: min(kbps, maxKbps), fps: maxFPS, done: true,
		reason: fmt.Sprintf("%d×%d · %s · %s · %s", e.w, e.h, path, encoder, hzText)}
}
