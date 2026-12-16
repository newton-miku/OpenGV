package main

import (
	"fmt"
	"sort"
	"time"

	"opengv/internal/proto"
)

const (
	liveDisplayAckTimeout   = 10 * time.Second
	liveDisplayFrameTimeout = 8 * time.Second
	liveDisplayIDRInterval  = 500 * time.Millisecond
	liveDisplayTailUnits    = 8
	liveDisplayTailBytes    = 8 << 20
)

func liveDisplayNames(displays []proto.DisplayDesc) []string {
	names := make([]string, len(displays))
	for i, d := range displays {
		names[i] = fmt.Sprintf("显示屏 %d", i+1)
		if name := livePeerText(d.Name, 80); name != "" {
			names[i] += "（" + name + "）"
		}
	}
	return names
}

func (l *liveLink) readDisplayResult() error {
	b, err := proto.ReadN(l.ctrl, proto.DisplaySwitchResultSize)
	if err != nil {
		return err
	}
	return l.applyDisplayResult(b)
}

func (l *liveLink) applyDisplayResult(b []byte) error {
	r, err := proto.ParseDisplaySwitchResult(b)
	if err != nil {
		return err
	}
	select {
	case l.displayResults <- r:
		return nil
	default:
		return fmt.Errorf("收到过多的切屏回执")
	}
}

// The decode worker owns one in-flight request. Preserve a small tail of
// complete UDP access units while waiting for the TCP reply: the new stream
// may arrive first, including its first IDR on an otherwise static desktop.
type liveDisplayTransition struct {
	request proto.DisplaySwitchRequest
	reply   proto.DisplaySwitchResult
	tail    []sessionAccessUnit
	bytes   int
	started bool
}

func (t *liveDisplayTransition) remember(u sessionAccessUnit) {
	if len(u.data) > liveDisplayTailBytes {
		return
	}
	for len(t.tail) >= liveDisplayTailUnits || t.bytes+len(u.data) > liveDisplayTailBytes {
		t.bytes -= len(t.tail[0].data)
		copy(t.tail, t.tail[1:])
		t.tail[len(t.tail)-1] = sessionAccessUnit{}
		t.tail = t.tail[:len(t.tail)-1]
	}
	t.tail = append(t.tail, u)
	t.bytes += len(u.data)
}

// replay restores sequence order within the bounded tail, including wraparound.
// Drop late packets from the previous stream before replaying the new one.
func (t *liveDisplayTransition) replay(from uint16) []sessionAccessUnit {
	frames := t.tail[:0]
	for _, u := range t.tail {
		if int16(u.id-from) >= 0 {
			frames = append(frames, u)
		}
	}
	clear(t.tail[len(frames):])
	t.tail, t.bytes = nil, 0
	sort.Slice(frames, func(i, j int) bool { return frames[i].id-from < frames[j].id-from })
	return frames
}

func (t *liveDisplayTransition) acknowledge(r proto.DisplaySwitchResult, active, count int) (bool, error) {
	if r.ID != t.request.ID || t.reply.ID != 0 {
		return false, nil // stale or duplicate reply
	}
	want := uint32(active)
	switch r.Status {
	case proto.DisplaySwitchApplied:
		want = t.request.Index
	case proto.DisplaySwitchRejected, proto.DisplaySwitchRestored:
	default:
		return false, fmt.Errorf("被控端返回了未知的切屏结果")
	}
	if r.Index != want || r.Index >= uint32(count) {
		return false, fmt.Errorf("切屏回执的显示屏与请求不一致")
	}
	if r.Status != proto.DisplaySwitchRejected && !proto.ValidNV12Dimensions(r.Width, r.Height) {
		return false, fmt.Errorf("切屏回执的视频尺寸无效")
	}
	t.reply = r
	return true, nil
}

// The host's frame counter is monotonic modulo 2^16. A switch is bounded to
// seconds, well below a half cycle; ordinary decode ordering takes over once
// the first new frame is ready.
func (t *liveDisplayTransition) accepts(id uint16) bool {
	return int16(id-t.reply.FirstFrame) >= 0
}

type liveDisplayCommit struct {
	index  int
	id     uint32 // validated DisplaySwitchResult; never inferred from dimensions
	notice string
}
