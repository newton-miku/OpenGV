package main

import (
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"opengv/internal/proto"
)

func TestTerminalStateSplitsLinesAndProgress(t *testing.T) {
	st := &terminalState{}
	st.appendData([]byte("Microsoft Windows\r\nC:\\>dir\r\nFILE.TXT"))
	lines, partial, _ := st.snapshot()
	if len(lines) != 2 || lines[0] != "Microsoft Windows" || lines[1] != "C:\\>dir" {
		t.Fatalf("lines = %q", lines)
	}
	if partial != "FILE.TXT" {
		t.Fatalf("partial = %q", partial)
	}
	st.appendData([]byte("\rdone\r\n"))
	lines, partial, _ = st.snapshot()
	if len(lines) != 3 || lines[2] != "done" || partial != "" {
		t.Fatalf("progress rewrite failed: lines = %q partial = %q", lines, partial)
	}
}

func TestTerminalStateKeepsScrollbackBounded(t *testing.T) {
	st := &terminalState{}
	var b strings.Builder
	for i := 0; i < toolScrollback+50; i++ {
		b.WriteString("line\r\n")
	}
	st.appendData([]byte(b.String()))
	lines, _, _ := st.snapshot()
	if len(lines) != toolScrollback {
		t.Fatalf("kept %d lines, want %d", len(lines), toolScrollback)
	}
}

func TestHandleToolRoutesTerminalAndRejectsUnknown(t *testing.T) {
	p := &livePresenter{}
	term := newTerminalWorkspace(func(uint32, []byte) error { return nil })
	p.term = term
	defer p.close()
	term.setLink("peer", terminalLegacy, "")
	id := term.create()
	l := &liveLink{presenter: p}
	if err := l.handleTool(proto.CtrlTerminalData, []byte("hello\r\nwor")); err != nil {
		t.Fatalf("terminal data: %v", err)
	}
	term.mu.Lock()
	state := term.tabs[id].legacy
	term.mu.Unlock()
	lines, partial, _ := state.snapshot()
	if len(lines) != 1 || lines[0] != "hello" || partial != "wor" {
		t.Fatalf("lines = %q partial = %q", lines, partial)
	}
	if err := l.handleTool(proto.CtrlTerminalClose, nil); err != nil {
		t.Fatalf("terminal close: %v", err)
	}
	if err := l.handleTool(proto.CtrlPortMapResult, []byte{0, 0, 0}); err == nil {
		t.Fatal("a truncated port map result has to be rejected")
	}
	if err := l.handleTool(200, nil); err == nil {
		t.Fatal("unknown tool messages have to be rejected")
	}
}

func TestSendToolFramesBodyWithBlobPrefix(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	l := &liveLink{ctrl: client}
	go func() { _ = l.sendTool(proto.CtrlTerminalInput, []byte("dir\r")) }()
	_ = server.SetReadDeadline(time.Now().Add(5 * time.Second))
	typ, err := proto.ReadType(server)
	if err != nil || typ != proto.CtrlTerminalInput {
		t.Fatalf("type = %d err = %v", typ, err)
	}
	body, err := proto.ReadBlob(server, 64)
	if err != nil || string(body) != "dir\r" {
		t.Fatalf("body = %q err = %v", body, err)
	}
}

func TestPortMapHubForwardsLocalConnections(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("probe listen: %v", err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	_ = probe.Close()
	sent := make(chan struct {
		typ  uint32
		body []byte
	}, 16)
	h := &portMapHub{
		conns: map[uint32]net.Conn{},
		send: func(typ uint32, body []byte) error {
			sent <- struct {
				typ  uint32
				body []byte
			}{typ, append([]byte(nil), body...)}
			return nil
		},
	}
	h.start(strconv.Itoa(port), "10.0.0.5:3389")
	defer h.stop("测试结束")
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 5*time.Second)
	if err != nil {
		t.Fatalf("dial the local forwarder: %v", err)
	}
	defer conn.Close()
	select {
	case msg := <-sent:
		if msg.typ != proto.CtrlPortMapOpen {
			t.Fatalf("first message = %d, want port map open", msg.typ)
		}
		ch := binary.LittleEndian.Uint32(msg.body)
		if got := string(msg.body[4:]); got != "10.0.0.5:3389" {
			t.Fatalf("target = %q", got)
		}
		h.result(ch, 1)
		h.data(ch, []byte("pong"))
		buf := make([]byte, 4)
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "pong" {
			t.Fatalf("local client read %q err %v", buf, err)
		}
		if _, err := conn.Write([]byte("ping")); err != nil {
			t.Fatalf("local client write: %v", err)
		}
		select {
		case msg = <-sent:
			if msg.typ != proto.CtrlPortMapData {
				t.Fatalf("second message = %d, want port map data", msg.typ)
			}
			if binary.LittleEndian.Uint32(msg.body) != ch || string(msg.body[4:]) != "ping" {
				t.Fatalf("forwarded body = %v", msg.body)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("local bytes were never forwarded to the host")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the hub never opened a host channel")
	}
}
