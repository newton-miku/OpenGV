package host

import (
	"context"
	"io"
	"slices"
	"sync"
	"testing"
	"testing/synctest"

	"opengv/internal/proto"
)

// No process, real peer or desktop input. The link only records control
// frames. synctest.Wait observes the reader and writer at stable points.
type terminalTestLink struct {
	*stubLink
	replies      []proto.TerminalPacket
	legacyCloses int
}

func (l *terminalTestLink) WriteControl(_ context.Context, typ uint32, b []byte) error {
	if typ == proto.CtrlTerminalClose {
		l.legacyCloses++
		return nil
	}
	p, err := proto.ParseTerminalPacket(b[4:], false)
	if err == nil {
		l.replies = append(l.replies, p)
	}
	return err
}

func (l *terminalTestLink) expect(t *testing.T, ops ...byte) {
	t.Helper()
	synctest.Wait()
	var got []byte
	for _, p := range l.replies {
		got = append(got, p.Op)
	}
	if !slices.Equal(got, ops) {
		t.Fatalf("terminal replies %v, want %v", got, ops)
	}
	l.replies = nil
}

// Both pipes can stay blocked until Close; closing twice would panic.
type terminalTestConsole struct {
	closed chan struct{}
	writes []string
	stall  bool
}

func (c *terminalTestConsole) Read([]byte) (int, error) { <-c.closed; return 0, io.EOF }
func (c *terminalTestConsole) Write(b []byte) (int, error) {
	c.writes = append(c.writes, string(b))
	if c.stall {
		<-c.closed
		return 0, io.ErrClosedPipe
	}
	return len(b), nil
}
func (c *terminalTestConsole) Resize(int, int) error { return nil }
func (c *terminalTestConsole) Close()                { close(c.closed) }

func terminalTestSession(t *testing.T, prompt func(context.Context) bool) (*session, *terminalTestLink) {
	t.Helper()
	l := &terminalTestLink{stubLink: newStubLink()}
	s := &session{h: &Host{}, desktop: &desktopMediaLink{ctx: t.Context(), peer: l, approveTerminal: prompt}, inputOps: &sessionInputOps{}}
	t.Cleanup(s.closeTools)
	return s, l
}

func terminalRequest(t *testing.T, s *session, id uint32, op byte, data []byte) {
	t.Helper()
	if op == proto.TerminalCreate {
		data = proto.TerminalGeometry(80, 24)
	}
	b := proto.TerminalPacket{ID: id, Op: op, Data: data}.Marshal()
	if ok, err := s.toolControl(proto.CtrlTerminalMux, b); !ok || err != nil {
		t.Fatalf("op %d: handled=%v err=%v", op, ok, err)
	}
	clear(b) // the ingress buffer is not owned by an asynchronous worker
}

func TestTerminalMuxCancelPromptAndReopen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		prompts := 0
		s, l := terminalTestSession(t, func(ctx context.Context) bool {
			prompts++
			if prompts == 1 {
				<-ctx.Done()
				return false
			}
			return true
		})
		var consoles []*terminalTestConsole
		m := s.terminalGroup(false)
		m.open = func(_ context.Context, cols, rows int) (terminalConsole, error) {
			if cols != 80 || rows != 24 {
				t.Errorf("geometry %dx%d", cols, rows)
			}
			c := &terminalTestConsole{closed: make(chan struct{})}
			consoles = append(consoles, c)
			return c, nil
		}
		terminalRequest(t, s, 1, proto.TerminalCreate, nil)
		synctest.Wait()
		if !s.extraPrompt || prompts != 1 || len(consoles) != 0 {
			t.Fatal("missing local decision gate")
		}
		terminalRequest(t, s, 1, proto.TerminalWrite, []byte("ignored"))
		terminalRequest(t, s, 2, proto.TerminalCreate, nil)
		l.expect(t, proto.TerminalBusy)
		terminalRequest(t, s, 1, proto.TerminalEnd, nil)
		l.expect(t, proto.TerminalExited)
		if s.extraPrompt || m.denied || m.approved || len(m.active) != 0 || len(consoles) != 0 {
			t.Fatal("cancellation retained permission, refusal or process")
		}

		terminalRequest(t, s, 3, proto.TerminalCreate, nil)
		l.expect(t, proto.TerminalStarted)
		if prompts != 2 || len(consoles) != 1 || !m.approved {
			t.Fatal("retry did not require a new affirmative decision")
		}
		terminalRequest(t, s, 1, proto.TerminalWrite, []byte("late"))
		terminalRequest(t, s, 3, proto.TerminalWrite, []byte("中文"))
		terminalRequest(t, s, 3, proto.TerminalResize, proto.TerminalGeometry(96, 32))
		l.expect(t, proto.TerminalResized)
		if !slices.Equal(consoles[0].writes, []string{"中文"}) {
			t.Fatalf("input: %q", consoles[0].writes)
		}
		terminalRequest(t, s, 3, proto.TerminalEnd, nil)
		l.expect(t, proto.TerminalExited)
		terminalRequest(t, s, 4, proto.TerminalCreate, nil)
		l.expect(t, proto.TerminalStarted)
		if prompts != 2 || len(consoles) != 2 {
			t.Fatal("prompt repeated within an approved grant")
		}
		s.closeTools()
		l.expect(t)
		if len(m.active) != 0 || s.terminalGroup(false) != nil {
			t.Fatal("workspace survived link closure")
		}
	})
}

// WindowList has no transient refusal; it must not cache a terminal's
// decision. In the opposite order the terminal can explicitly return busy.
func TestTerminalMuxSeparateWindowConsent(t *testing.T) {
	for _, order := range []string{"terminal first", "window first", "disconnect waiting", "window cancelled"} {
		t.Run(order, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				deferredRelease := sync.OnceFunc(func() { close(release) })
				defer deferredRelease()
				termCalls, appCalls := 0, 0
				s, link := terminalTestSession(t, func(context.Context) bool {
					termCalls++
					if order != "window first" {
						<-release
					}
					return false
				})
				s.apps = newAppWindowHub()
				peerDone := make(chan struct{})
				s.inputPeerDone = peerDone
				s.desktop.approveApps = func(ctx context.Context) bool {
					appCalls++
					if s.extraPrompt || !s.apps.prompt || ctx.Err() != nil {
						t.Error("overlapping or stale prompt")
					}
					if order == "window first" {
						<-release
					}
					return true
				}
				answer := make(chan bool, 1)
				if order != "window first" {
					terminalRequest(t, s, 1, proto.TerminalCreate, nil)
					synctest.Wait()
					if termCalls != 1 || !s.extraPrompt {
						t.Fatal("terminal prompt not visible")
					}
				}
				go func() { answer <- s.approveAppWindows() }()
				synctest.Wait()
				select {
				case <-answer:
					t.Fatal("window request returned before user action")
				default:
				}
				if order == "window first" {
					terminalRequest(t, s, 1, proto.TerminalCreate, nil)
					link.expect(t, proto.TerminalBusy)
					if termCalls != 0 || s.mux.denied || s.mux.approved {
						t.Fatal("busy was cached as consent or refusal")
					}
				} else if appCalls != 0 {
					t.Fatal("prompt presented over terminal")
				}
				if order == "disconnect waiting" || order == "window cancelled" {
					if order == "disconnect waiting" {
						close(peerDone)
					} else {
						close(s.apps.done)
					}
					synctest.Wait()
					select {
					case ok := <-answer:
						if ok || appCalls != 0 {
							t.Fatal("cancelled request was admitted")
						}
					default:
						t.Fatal("cancelled request stuck behind terminal")
					}
					deferredRelease()
					synctest.Wait()
					return
				}
				deferredRelease()
				synctest.Wait()
				if !<-answer || appCalls != 1 || s.extraPrompt || s.apps.prompt {
					t.Fatal("window confirmation did not get its own decision")
				}
				if order == "window first" {
					terminalRequest(t, s, 2, proto.TerminalCreate, nil)
				}
				link.expect(t, proto.TerminalDenied)
				if termCalls != 1 || !s.mux.denied || s.mux.approved || len(s.apps.promptSlot) != 0 {
					t.Fatal("terminal decision did not stay separate")
				}
			})
		})
	}
}

func TestTerminalMuxDenyAndUnsupported(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		prompts := 0
		s, l := terminalTestSession(t, func(context.Context) bool { prompts++; return false })
		s.watchOnly = true
		terminalRequest(t, s, 1, proto.TerminalCreate, nil)
		s.watchOnly = false
		s.limitedAssist = true
		terminalRequest(t, s, 2, proto.TerminalCreate, nil)
		s.limitedAssist = false
		s.h.webInvite = true
		terminalRequest(t, s, 3, proto.TerminalCreate, nil)
		s.h.webInvite = false
		l.expect(t, proto.TerminalDenied, proto.TerminalDenied, proto.TerminalDenied)
		if prompts != 0 || s.mux != nil {
			t.Fatal("terminal available in a restricted session")
		}
		m := s.terminalGroup(false)
		m.open = func(context.Context, int, int) (terminalConsole, error) {
			t.Error("opened without consent")
			return nil, io.ErrClosedPipe
		}
		terminalRequest(t, s, 4, proto.TerminalCreate, nil)
		l.expect(t, proto.TerminalDenied)
		terminalRequest(t, s, 5, proto.TerminalCreate, nil)
		l.expect(t, proto.TerminalDenied)
		if prompts != 1 || !m.denied || m.approved || s.terminalGroup(true) != nil {
			t.Fatal("retried denial or allowed protocol switch")
		}
	})
}

func TestTerminalMuxBlockedPipes(t *testing.T) {
	for _, how := range []string{"end", "disconnect", "overflow"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, l := terminalTestSession(t, func(context.Context) bool { return true })
				m := s.terminalGroup(false)
				c := &terminalTestConsole{closed: make(chan struct{}), stall: true}
				m.open = func(context.Context, int, int) (terminalConsole, error) { return c, nil }
				terminalRequest(t, s, 1, proto.TerminalCreate, nil)
				l.expect(t, proto.TerminalStarted)
				terminalRequest(t, s, 1, proto.TerminalWrite, []byte("first"))
				synctest.Wait()
				terminalRequest(t, s, 1, proto.TerminalWrite, []byte("queued"))
				switch how {
				case "disconnect":
					s.closeTools()
					l.expect(t)
				case "end":
					terminalRequest(t, s, 1, proto.TerminalEnd, nil)
					l.expect(t, proto.TerminalExited)
				case "overflow":
					for range cap(m.active[1].writes) {
						terminalRequest(t, s, 1, proto.TerminalWrite, []byte("overflow"))
					}
					l.expect(t, proto.TerminalExited)
				}
				if !slices.Equal(c.writes, []string{"first"}) || len(m.active) != 0 {
					t.Fatalf("writes=%q active=%d", c.writes, len(m.active))
				}
				select {
				case <-c.closed:
				default:
					t.Fatal("console leaked")
				}
			})
		})
	}
}

func TestTerminalLegacyCancelPromptNoLateClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		prompts := 0
		s, l := terminalTestSession(t, func(ctx context.Context) bool {
			prompts++
			if prompts == 1 {
				<-ctx.Done()
			}
			return false
		})
		send := func(typ uint32, b []byte) {
			t.Helper()
			if err := s.legacyDesktopTerminal(typ, b); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		send(proto.CtrlTerminalOpen, make([]byte, 8))
		send(proto.CtrlTerminalInput, []byte("ignored"))
		send(proto.CtrlTerminalClose, nil)
		if l.legacyCloses != 0 || s.term != nil || s.extraPrompt || s.mux.asking {
			t.Fatal("cancelled legacy prompt replied to a later open")
		}
		send(proto.CtrlTerminalOpen, make([]byte, 8))
		if prompts != 2 || l.legacyCloses != 1 || s.term != nil || s.mux.approved {
			t.Fatal("legacy denial did not send exactly one close")
		}
	})
}

func TestTerminalLegacyReopenWhilePromptIsClosing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		closing := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(closing) })
		defer unblock()
		prompts := 0
		s, l := terminalTestSession(t, func(ctx context.Context) bool {
			prompts++
			if prompts == 1 {
				<-ctx.Done()
				<-closing // simulate local UI still withdrawing the prompt
			}
			return false
		})
		open := func() {
			t.Helper()
			if err := s.legacyDesktopTerminal(proto.CtrlTerminalOpen, make([]byte, 8)); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		open()
		if err := s.legacyDesktopTerminal(proto.CtrlTerminalClose, nil); err != nil {
			t.Fatal(err)
		}
		open()
		open()
		if prompts != 1 || !s.extraPrompt || l.legacyCloses != 0 {
			t.Fatal("overlapping prompts or spurious close while reopening")
		}
		unblock()
		synctest.Wait()
		if prompts != 2 || s.extraPrompt || l.legacyCloses != 1 || !s.mux.denied || s.mux.approved || s.term != nil {
			t.Fatal("replacement did not get a fresh decision")
		}
		open()
		if prompts != 2 || l.legacyCloses != 2 {
			t.Fatal("prompted again after refusal")
		}
	})
}
