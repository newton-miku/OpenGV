package main

import (
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"opengv/internal/proto"
)

// TestGDIPasswordPipeLoopback uses the built GDI client and a local protocol
// fixture. It verifies the child process up through authentication, not media.
func TestGDIPasswordPipeLoopback(t *testing.T) {
	exe := os.Getenv("OGV_SESSION_TEST_CLIENT")
	if exe == "" {
		t.Skip("set OGV_SESSION_TEST_CLIENT to a built ogv-client.exe")
	}
	exe, err := filepath.Abs(exe)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	deadline := time.Now().Add(15 * time.Second)
	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}

	const samplePassword = " 测试口令 & "
	cmd, err := newSessionCommand(exe, ln.Addr().String(), samplePassword)
	if err != nil {
		t.Fatal(err)
	}
	profile := t.TempDir()
	cmd.Dir = profile
	cmd.Env = append(cmd.Environ(), "APPDATA="+profile, "LOCALAPPDATA="+profile)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	conn, err := ln.AcceptTCP()
	if err != nil {
		t.Fatalf("GDI client did not connect to the loopback listener: %v", err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	expectType := func(want uint32) {
		t.Helper()
		if got, err := proto.ReadType(conn); err != nil || got != want {
			t.Fatalf("received control message %d (%v), want %d", got, err, want)
		}
	}
	expectType(proto.CtrlHello)
	version, err := proto.ReadN(conn, 4)
	if err != nil || binary.LittleEndian.Uint32(version) != proto.ProtoVersion {
		t.Fatalf("invalid hello: %x (%v)", version, err)
	}
	if err := proto.WriteMsg(conn, proto.CtrlAuthResult, proto.U32(proto.AuthRequired)); err != nil {
		t.Fatal(err)
	}
	expectType(proto.CtrlAuthReq)
	secret, err := proto.ReadBlob(conn, 63)
	if err != nil || string(secret) != samplePassword {
		t.Fatalf("child did not send the password from stdin exactly (read error: %v)", err)
	}
	if err := proto.WriteMsg(conn, proto.CtrlAuthResult, proto.U32(proto.AuthOK)); err != nil {
		t.Fatal(err)
	}
	expectType(proto.CtrlClientInfo)
	if info, err := proto.ReadBlob(conn, 8192); err != nil || len(info) == 0 {
		t.Fatalf("client did not send post-auth metadata: %v", err)
	}
}
