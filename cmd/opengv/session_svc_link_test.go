package main

import (
	"io"
	"testing"
	"time"

	"opengv/internal/proto"
)

// The file service rides the control channel in toolChunkBytes fragments, so one
// large service frame must not become one oversized control message.
func TestSvcLinkAdapterFragmentsWrites(t *testing.T) {
	var sent [][]byte
	link := newSvcLink(func(typ uint32, body []byte) error {
		if typ != proto.CtrlSvcData {
			t.Fatalf("wrong tool type %d", typ)
		}
		sent = append(sent, append([]byte(nil), body...))
		return nil
	})
	payload := make([]byte, toolChunkBytes*2+17)
	for i := range payload {
		payload[i] = byte(i)
	}
	n, err := link.Write(payload)
	if err != nil || n != len(payload) {
		t.Fatalf("write = %d, %v; want %d", n, err, len(payload))
	}
	if len(sent) != 3 {
		t.Fatalf("fragments = %d, want 3", len(sent))
	}
	for i := 0; i < 2; i++ {
		if len(sent[i]) != toolChunkBytes {
			t.Fatalf("fragment %d = %d bytes, want %d", i, len(sent[i]), toolChunkBytes)
		}
	}
	if len(sent[2]) != 17 {
		t.Fatalf("tail fragment = %d bytes, want 17", len(sent[2]))
	}
	joined := append(append(append([]byte(nil), sent[0]...), sent[1]...), sent[2]...)
	if string(joined) != string(payload) {
		t.Fatal("fragments do not reassemble the written stream")
	}
}

// Inbound fragments are handed back in arrival order, and closing the window
// ends a reader that is already blocked instead of stranding it.
func TestSvcLinkAdapterReadsFragmentsAndEndsOnClose(t *testing.T) {
	link := newSvcLink(func(uint32, []byte) error { return nil })
	link.deliver([]byte("ab"))
	link.deliver([]byte("cdef"))
	got := make([]byte, 3)
	if n, err := link.Read(got); err != nil || string(got[:n]) != "abc" {
		t.Fatalf("first read = %q, %v", got[:n], err)
	}
	rest := make([]byte, 8)
	if n, err := link.Read(rest); err != nil || string(rest[:n]) != "def" {
		t.Fatalf("second read = %q, %v", rest[:n], err)
	}
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 4)
		_, err := link.Read(buf)
		done <- err
	}()
	time.Sleep(20 * time.Millisecond) // let the reader block
	if err := link.Close(); err != nil {
		t.Fatalf("close = %v", err)
	}
	select {
	case err := <-done:
		if err != io.EOF {
			t.Fatalf("blocked read = %v, want io.EOF", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked read did not end when the window closed")
	}
	if _, err := link.Write([]byte("x")); err != io.ErrClosedPipe {
		t.Fatalf("write after close = %v, want io.ErrClosedPipe", err)
	}
}

// Fragments that arrive with no window open are dropped by the presenter, and a
// closed link ignores them instead of growing a queue nobody drains.
func TestSvcLinkAdapterDropsAfterClose(t *testing.T) {
	link := newSvcLink(func(uint32, []byte) error { return nil })
	_ = link.Close()
	link.deliver([]byte("late"))
	link.mu.Lock()
	queued := len(link.chunks)
	link.mu.Unlock()
	if queued != 0 {
		t.Fatalf("closed link queued %d fragments", queued)
	}
}

// Fragments may reach the window in any order on the wire; Read still hands them
// back in the order they arrived, because the service framing depends on it.
func TestSvcLinkAdapterKeepsArrivalOrder(t *testing.T) {
	link := newSvcLink(func(uint32, []byte) error { return nil })
	for _, part := range []string{"cc", "a", "bbb", "dd"} {
		link.deliver([]byte(part))
	}
	got := make([]byte, 32)
	n, err := link.Read(got)
	if err != nil || string(got[:n]) != "ccabbbdd" {
		t.Fatalf("read = %q, %v; want %q", got[:n], err, "ccabbbdd")
	}
}

// A window that stops draining its stream is closed rather than having bytes
// dropped from the middle: the service must see a broken link, not a corrupt one.
func TestSvcLinkAdapterOverflowClosesStream(t *testing.T) {
	link := newSvcLink(func(uint32, []byte) error { return nil })
	chunk := make([]byte, 64<<10)
	for i := 0; i < svcLinkQueueBytes/len(chunk); i++ {
		link.deliver(chunk)
	}
	link.mu.Lock()
	queued, closed := link.queued, link.closed
	link.mu.Unlock()
	if closed || queued != svcLinkQueueBytes {
		t.Fatalf("queue = %d bytes, closed = %v; want %d bytes and open", queued, closed, svcLinkQueueBytes)
	}
	link.deliver([]byte("x"))
	link.mu.Lock()
	closed = link.closed
	link.mu.Unlock()
	if !closed {
		t.Fatal("overflow did not close the stream")
	}
	if _, err := link.Read(make([]byte, 8)); err != io.EOF {
		t.Fatalf("read after overflow = %v, want io.EOF", err)
	}
	if _, err := link.Write([]byte("x")); err != io.ErrClosedPipe {
		t.Fatalf("write after overflow = %v, want io.ErrClosedPipe", err)
	}
}

// Read after Close ends at once instead of blocking for a fragment that will
// never arrive.
func TestSvcLinkAdapterReadAfterCloseReturnsEOF(t *testing.T) {
	link := newSvcLink(func(uint32, []byte) error { return nil })
	_ = link.Close()
	done := make(chan error, 1)
	go func() {
		_, err := link.Read(make([]byte, 4))
		done <- err
	}()
	select {
	case err := <-done:
		if err != io.EOF {
			t.Fatalf("read after close = %v, want io.EOF", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("read after close blocked")
	}
}
