package main

import (
	"syscall"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/proto"
)

// This exercises the real MyGo window procedure without moving the desktop
// cursor or typing into another application. The authenticated loopback
// peer records packets; it does not inject them into the operating system.
func checkMyGoWindowInput(t *testing.T, hwnd uintptr, pid int, events <-chan proto.InputEvent) {
	t.Helper()
	if hwnd == 0 || sessionWindowPID(hwnd) != pid {
		t.Fatal("no window owned by the loopback child")
	}
	findChild := sessionUser32.NewProc("FindWindowExW")
	getClientRect := sessionUser32.NewProc("GetClientRect")
	sendMessage := sessionUser32.NewProc("SendMessageTimeoutW")
	child, _, err := findChild.Call(hwnd, 0, uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr("MyGoSurface"))), 0)
	if child == 0 || sessionWindowPID(child) != pid {
		t.Fatalf("find loopback MyGo surface: %v", err)
	}
	var rect struct{ left, top, right, bottom int32 }
	if ok, _, err := getClientRect.Call(child, uintptr(unsafe.Pointer(&rect))); ok == 0 || rect.right < 200 || rect.bottom < 200 {
		t.Fatalf("read MyGo surface geometry: %+v, %v", rect, err)
	}
	const (
		setFocus  = 0x0007
		killFocus = 0x0008
		keyDown   = 0x0100
		keyUp     = 0x0101
		leftDown  = 0x0201
		leftUp    = 0x0202
	)
	// Send only to the HWND verified above. No global input or focus change.
	send := func(message, wparam, lparam uintptr) {
		t.Helper()
		if ok, _, err := sendMessage.Call(child, message, wparam, lparam, 0x0003, 1000, 0); ok == 0 {
			t.Fatalf("dispatch MyGo window message %#x: %v", message, err)
		}
	}
	position := uintptr(uint32(uint16(rect.right/2)) | uint32(uint16(rect.bottom/2))<<16)
	var lastMotion proto.InputEvent
	expect := func(want proto.InputEvent) {
		t.Helper()
		until := time.NewTimer(3 * time.Second)
		defer until.Stop()
		for {
			select {
			case <-until.C:
				t.Fatalf("missing input packet %+v (last motion %+v)", want, lastMotion)
			case got := <-events:
				if got.Type == proto.InMouseAbs {
					lastMotion = got
					continue
				}
				if got != want {
					t.Fatalf("input packet %+v, want %+v", got, want)
				}
				return
			}
		}
	}
	const aScan = 0x1e
	const bScan = 0x30
	const cScan = 0x2e
	send(setFocus, 0, 0)
	// Focus without a click does not arm the canvas.
	send(keyDown, 'B', 1|bScan<<16)
	send(keyUp, 'B', 0xc0000001|bScan<<16)
	send(leftDown, 1, position)
	expect(proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1})
	if lastMotion.Type != proto.InMouseAbs || lastMotion.P1 < 25000 || lastMotion.P1 > 40000 || lastMotion.P2 < 25000 || lastMotion.P2 > 40000 {
		t.Fatalf("click did not map into the center of the source: %+v", lastMotion)
	}
	send(leftUp, 0, position)
	expect(proto.InputEvent{Type: proto.InMouseBtn, P1: 1})
	send(keyDown, 'A', 1|aScan<<16)
	expect(proto.InputEvent{Type: proto.InKey, P1: 'A', P2: aScan, P3: 1})
	send(killFocus, 0, 0)
	expect(proto.InputEvent{Type: proto.InKey, P1: 'A', P2: aScan})
	// A new focus notification by itself still leaves the session disarmed.
	// The subsequent button and key packets establish order without a sleep.
	send(setFocus, 0, 0)
	send(keyDown, 'B', 1|bScan<<16)
	send(keyUp, 'B', 0xc0000001|bScan<<16)
	send(leftDown, 1, position)
	expect(proto.InputEvent{Type: proto.InMouseBtn, P1: 1, P2: 1})
	send(leftUp, 0, position)
	expect(proto.InputEvent{Type: proto.InMouseBtn, P1: 1})
	send(keyDown, 'C', 1|cScan<<16)
	expect(proto.InputEvent{Type: proto.InKey, P1: 'C', P2: cScan, P3: 1})
	send(keyUp, 'C', 0xc0000001|cScan<<16)
	expect(proto.InputEvent{Type: proto.InKey, P1: 'C', P2: cScan})
	send(killFocus, 0, 0)
	t.Log("MyGo native surface: click-to-arm, scaled pointer, scan codes and focus-loss release reached the loopback peer")
}
