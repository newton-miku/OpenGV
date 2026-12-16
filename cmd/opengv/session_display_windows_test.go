package main

import (
	"fmt"
	"net"
	"time"

	"opengv/internal/proto"
)

type mygoFixtureSwitch struct {
	video              *net.UDPConn
	dst                *net.UDPAddr
	initial, alternate []byte
	stopInitial        func() (uint16, error)
	requests           int
	lastRequest        uint32
	boundary           uint16
	waiting, retried   bool
	onKeyframe         func()
	onHeartbeat        func(net.Conn) error
}

func (s *mygoFixtureSwitch) respond(c net.Conn, req proto.DisplaySwitchRequest) error {
	s.requests++
	if s.alternate == nil || req.ID <= s.lastRequest || s.requests > 4 {
		return fmt.Errorf("unexpected switch request %+v (number %d)", req, s.requests)
	}
	s.lastRequest = req.ID
	want := uint32(1)
	if s.requests == 4 {
		want = 0
	}
	if req.Index != want {
		return fmt.Errorf("switch request chose %d, want %d", req.Index, want)
	}
	r := proto.DisplaySwitchResult{ID: req.ID}
	switch s.requests {
	case 1:
		r.Status = proto.DisplaySwitchRejected
	case 2:
		next, err := s.stopInitial()
		if err != nil {
			return err
		}
		s.boundary = next
		r.Status, r.Width, r.Height, r.FirstFrame = proto.DisplaySwitchRestored, fixtureWidth, fixtureHeight, s.boundary
		if err := proto.WriteMsg(c, proto.CtrlDisplaySwitched, r.Marshal()); err != nil {
			return err
		}
		return sendMyGoFixtureAU(s.video, s.dst, s.boundary, s.initial)
	case 3:
		next := s.boundary + 1
		s.boundary = next + 1
		r.Index, r.Width, r.Height, r.FirstFrame = 1, fixtureNextWidth, fixtureNextHeight, s.boundary
		// A single new IDR overtakes TCP, followed by a late old IDR.
		if err := sendMyGoFixtureAU(s.video, s.dst, s.boundary, s.alternate); err != nil {
			return err
		}
		if err := sendMyGoFixtureAU(s.video, s.dst, next, s.initial); err != nil {
			return err
		}
		time.Sleep(250 * time.Millisecond)
	case 4:
		// Lose the first keyframe on a static screen. No subsequent video
		// arrives until the viewer explicitly asks for another keyframe.
		s.boundary++
		r.Width, r.Height, r.FirstFrame = fixtureWidth, fixtureHeight, s.boundary
		s.waiting = true
	}
	return proto.WriteMsg(c, proto.CtrlDisplaySwitched, r.Marshal())
}

func (s *mygoFixtureSwitch) keyframe() error {
	if s.onKeyframe != nil {
		s.onKeyframe()
	}
	if !s.waiting {
		return nil
	}
	s.waiting, s.retried = false, true
	return sendMyGoFixtureAU(s.video, s.dst, s.boundary+1, s.initial)
}
