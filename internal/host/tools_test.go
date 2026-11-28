package host

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"opengv/internal/proto"
)

func TestToolControlRejectsMalformedMessages(t *testing.T) {
	s := &session{}
	cases := []struct {
		name    string
		typ     uint32
		body    []byte
		handled bool
		wantErr bool
	}{
		{"terminal open short", proto.CtrlTerminalOpen, make([]byte, 7), true, true},
		{"terminal input empty", proto.CtrlTerminalInput, nil, true, true},
		{"terminal input oversized", proto.CtrlTerminalInput, make([]byte, toolInputLimit+1), true, true},
		{"terminal resize short", proto.CtrlTerminalResize, make([]byte, 4), true, true},
		{"terminal close with body", proto.CtrlTerminalClose, []byte{1}, true, true},
		{"port map open short", proto.CtrlPortMapOpen, make([]byte, 6), true, true},
		{"port map open oversized", proto.CtrlPortMapOpen, make([]byte, 5+256), true, true},
		{"port map data short", proto.CtrlPortMapData, make([]byte, 4), true, true},
		{"port map close short", proto.CtrlPortMapClose, make([]byte, 7), true, true},
		{"unrelated message", proto.CtrlPong, nil, false, false},
	}
	for _, tc := range cases {
		handled, err := s.toolControl(tc.typ, tc.body)
		if handled != tc.handled {
			t.Fatalf("%s: handled = %v, want %v", tc.name, handled, tc.handled)
		}
		if (err != nil) != tc.wantErr {
			t.Fatalf("%s: err = %v, want error %v", tc.name, err, tc.wantErr)
		}
	}
}

// portMapOpenBody builds the inner body a controller sends for one channel.
func portMapOpenBody(ch uint32, target string) []byte {
	b := make([]byte, 4+len(target))
	binary.LittleEndian.PutUint32(b, ch)
	copy(b[4:], target)
	return b
}

func TestPortMapDialFailureAnswersWithoutDroppingSession(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	s := &session{c: client, ports: map[uint32]*portSession{}}
	done := make(chan error, 1)
	go func() {
		_, err := s.toolControl(proto.CtrlPortMapOpen, portMapOpenBody(9, "127.0.0.1:1"))
		done <- err
	}()
	_ = server.SetReadDeadline(time.Now().Add(10 * time.Second))
	typ, err := proto.ReadType(server)
	if err != nil {
		t.Fatalf("read result type: %v", err)
	}
	if typ != proto.CtrlPortMapResult {
		t.Fatalf("type = %d, want port map result", typ)
	}
	pl, err := proto.ReadBlob(server, 64)
	if err != nil {
		t.Fatalf("read result body: %v", err)
	}
	if len(pl) != 8 || binary.LittleEndian.Uint32(pl) != 9 || binary.LittleEndian.Uint32(pl[4:]) != 0 {
		t.Fatalf("result = %v, want channel 9 status 0", pl)
	}
	if err := <-done; err != nil {
		t.Fatalf("a refused target must not end the session: %v", err)
	}
}

func TestPortMapForwardsBytesBothWays(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	s := &session{c: client, ports: map[uint32]*portSession{}}
	go func() { _, _ = s.toolControl(proto.CtrlPortMapOpen, portMapOpenBody(3, ln.Addr().String())) }()
	_ = server.SetReadDeadline(time.Now().Add(10 * time.Second))
	typ, err := proto.ReadType(server)
	if err != nil || typ != proto.CtrlPortMapResult {
		t.Fatalf("type = %d err = %v, want port map result", typ, err)
	}
	pl, err := proto.ReadBlob(server, 64)
	if err != nil || len(pl) != 8 || binary.LittleEndian.Uint32(pl[4:]) != 1 {
		t.Fatalf("result = %v err = %v, want status 1", pl, err)
	}
	var target net.Conn
	select {
	case target = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("the target never saw the forwarded connection")
	}
	defer target.Close()
	if err := s.writePortMap(3, []byte("ping")); err != nil {
		t.Fatalf("writePortMap: %v", err)
	}
	got := make([]byte, 4)
	_ = target.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(target, got); err != nil || string(got) != "ping" {
		t.Fatalf("target read %q err %v", got, err)
	}
	if _, err := target.Write([]byte("pong")); err != nil {
		t.Fatalf("target write: %v", err)
	}
	typ, err = proto.ReadType(server)
	if err != nil || typ != proto.CtrlPortMapData {
		t.Fatalf("type = %d err = %v, want port map data", typ, err)
	}
	pl, err = proto.ReadBlob(server, 64)
	if err != nil || len(pl) != 8 || binary.LittleEndian.Uint32(pl) != 3 || string(pl[4:]) != "pong" {
		t.Fatalf("data = %v err = %v, want channel 3 pong", pl, err)
	}
}
