package nat

import (
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/proto"
)

func TestSwitchLinkControlBurst(t *testing.T) {
	for _, action := range []string{"resume", "timeout", "close", "replace"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ice := newStubLink()
				link := NewSwitchLink(ice, false)
				defer link.Close()
				// Fill the pump and leave the final key-up waiting for a reader.
				count := cap(link.messages) + 2
				for i := range count {
					ice.push(DesktopMessage{Type: proto.CtrlInputEvent, Payload: []byte{byte(i)}})
				}
				synctest.Wait()
				time.Sleep(1999 * time.Millisecond)
				if link.check() != nil || len(link.messages) != cap(link.messages) {
					t.Fatal("short pause lost the reliable link or dropped input")
				}
				switch action {
				case "resume":
					for i := range count {
						msg, err := link.ReadControl(t.Context())
						if err != nil || msg.Type != proto.CtrlInputEvent || len(msg.Payload) != 1 || msg.Payload[0] != byte(i) {
							t.Fatalf("reordered or missing input at %d: %v", i, err)
						}
					}
					synctest.Wait()
					if len(link.messages) != 0 || link.check() != nil {
						t.Fatal("duplicate input or closed link after recovery")
					}
				case "timeout":
					time.Sleep(time.Millisecond)
					synctest.Wait()
					if link.check() != ErrDesktopClosed {
						t.Fatal("stalled pump did not close after two seconds")
					}
				case "close":
					link.Close()
					synctest.Wait()
					if link.check() != ErrDesktopClosed {
						t.Fatal("closed pump still accepting messages")
					}
				case "replace":
					next := newStubLink()
					if err := link.Swap(next); err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Second)
					synctest.Wait()
					if link.current() != next {
						t.Fatal("old pump timeout closed the new link")
					}
				}
			})
		})
	}
}
