package nat

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"opengv/internal/proto"
)

type switchMediaStub struct {
	*stubLink
	video, audio           int
	kbps, fps              int32
	err                    error
	routeBlock, writeBlock chan struct{}
}

func newSwitchMediaStub() *switchMediaStub {
	return &switchMediaStub{stubLink: newStubLink()}
}

func (*switchMediaStub) ReadControl(context.Context) (DesktopMessage, error) {
	panic("media-only link must never be a control source")
}
func (m *switchMediaStub) WritePacedVideo(_ context.Context, _ uint16, _ []byte, kbps, fps int32) error {
	m.video++
	m.kbps, m.fps = kbps, fps
	if m.writeBlock != nil {
		<-m.writeBlock
	}
	return m.err
}
func (m *switchMediaStub) WriteAudioPacket(context.Context, []byte) error {
	m.audio++
	return m.err
}
func (m *switchMediaStub) Route() (ProbeResult, error) {
	if m.routeBlock != nil {
		<-m.routeBlock
	}
	return ProbeResult{Route: "direct", LocalCandidate: "srflx", RemoteCandidate: "prflx"}, nil
}
func (*switchMediaStub) DirectOnly() bool { return true }
func (*switchMediaStub) LocalCandidates() LocalCandidateSet {
	return LocalCandidateSet{ServerReflexive: 1}
}

func TestSwitchLinkMediaControlBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ice, media := newStubLink(), newSwitchMediaStub()
		s := NewSwitchLink(ice, false)
		defer s.Close()
		for i := range cap(s.messages) + 2 {
			ice.push(DesktopMessage{Type: proto.CtrlInputEvent, Payload: []byte{byte(i)}})
		}
		synctest.Wait()
		if s.SwapMedia(media) != nil || s.SwapMedia(media) != nil || s.Swap(media) == nil {
			t.Fatal("media installation, idempotency or promotion guard failed")
		}
		synctest.Wait()
		if s.Swaps() != 1 || s.current() != ice || s.DirectOnly() || s.LocalCandidates().ServerReflexive != 1 {
			t.Fatal("wrong route, switch count or consent after media switch")
		}
		for i := range cap(s.messages) + 2 {
			if i == 1 {
				media.Close()
				synctest.Wait()
			}
			m, err := s.ReadControl(t.Context())
			if err != nil || m.Type != proto.CtrlInputEvent || len(m.Payload) != 1 || m.Payload[0] != byte(i) {
				t.Fatalf("lost or reordered control message %d", i)
			}
			if i < 2 && s.WriteControl(t.Context(), proto.CtrlPong, nil) != nil {
				t.Fatal("lost control writer")
			}
		}
		if len(media.sent()) != 0 || len(ice.sent()) != 2 || s.Swaps() != 2 || s.LocalCandidates().Reflexive() != 0 {
			t.Fatal("control or candidates did not stay consistent across fallback")
		}
		if s.SwapMedia(media) == nil || s.Swaps() != 2 {
			t.Fatal("reinstalled dead media")
		}
	})
}

func TestSwitchLinkMediaWriteFailures(t *testing.T) {
	for _, failVideo := range []bool{false, true} {
		ice, media := newStubLink(), newSwitchMediaStub()
		s := NewSwitchLink(ice, false)
		if err := s.SwapMedia(media); err != nil {
			t.Fatal(err)
		}
		media.err = ErrDesktopBackpressure
		if err := WriteProfileVideo(s, t.Context(), 7, []byte{1}, 60000, 144); err != ErrDesktopBackpressure ||
			media.kbps != 60000 || media.fps != 144 || s.Swaps() != 1 {
			t.Fatal("lost pacing or retired a congested link")
		}
		media.err = errors.New("media write failed")
		var err error
		if failVideo {
			err = s.WriteVideoFrame(t.Context(), 8, []byte{2})
		} else {
			err = s.WriteAudioPacket(t.Context(), []byte{2})
		}
		if err != ErrDesktopBackpressure || media.video+media.audio != 2 || s.Swaps() != 2 {
			t.Fatal("a failed optional write must drop the packet and retire only media")
		}
		if s.WriteVideoFrame(t.Context(), 9, []byte{3}) != nil || s.WriteAudioPacket(t.Context(), []byte{3}) != nil ||
			media.video+media.audio != 2 || s.current() != ice {
			t.Fatal("subsequent media did not use ICE")
		}
		s.Close()
		if err := s.WriteVideoFrame(t.Context(), 10, nil); err != ErrDesktopClosed {
			t.Fatal("closed switch must reject video")
		}
	}
}

func TestSwitchLinkMediaStaleGeneration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewSwitchLink(newStubLink(), false)
		defer s.Close()
		old, next := newSwitchMediaStub(), newSwitchMediaStub()
		old.err = ErrDesktopClosed
		old.writeBlock = make(chan struct{})
		if err := s.SwapMedia(old); err != nil {
			t.Fatal(err)
		}
		write := make(chan error, 1)
		go func() { write <- s.WriteVideoFrame(t.Context(), 1, nil) }()
		synctest.Wait()
		if err := s.SwapMedia(next); err != nil {
			t.Fatal(err)
		}
		close(old.writeBlock)
		if <-write != ErrDesktopBackpressure || s.Swaps() != 2 {
			t.Fatal("a late write failure retired the replacement")
		}
		next.routeBlock = make(chan struct{})
		generation := s.Swaps()
		query := make(chan ProbeResult, 1)
		go func() {
			route, _ := s.Route()
			query <- route
		}()
		synctest.Wait()
		next.Close()
		synctest.Wait()
		close(next.routeBlock)
		if r := <-query; r.Route != "ice" || s.Swaps() != 3 {
			t.Fatal("stale direct route reported after fallback")
		}
		if err := s.WriteVideoAt(t.Context(), generation, 2, []byte{1}, 60000, 144); err != ErrDesktopBackpressure {
			t.Fatal("frame approved on a retired direct route escaped to ICE")
		}
	})
}

type countedSwitchLink struct {
	*stubLink
	closes atomic.Int32
}

func (l *countedSwitchLink) Close() {
	l.closes.Add(1)
	l.stubLink.Close()
}

func TestSwitchLinkMediaConcurrentShutdown(t *testing.T) {
	for n := range 40 {
		ice := newStubLink()
		s := NewSwitchLink(ice, n%2 == 0)
		a := &countedSwitchLink{stubLink: newStubLink()}
		b := &countedSwitchLink{stubLink: newStubLink()}
		if err := s.SwapMedia(a); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Go(func() { s.SwapMedia(b) })
		wg.Go(func() { s.lost(a) })
		wg.Go(func() { s.lost(ice) })
		wg.Go(func() { s.WriteAudioPacket(t.Context(), nil) })
		wg.Go(func() { s.Route(); s.LocalCandidates() })
		wg.Go(s.Close)
		wg.Wait()
		s.Close()
		if a.closes.Load() != 1 || b.closes.Load() != 1 || s.check() == nil {
			t.Fatal("racing loss, replacement and close leaked or double-closed media")
		}
	}
}
