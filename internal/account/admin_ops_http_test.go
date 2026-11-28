package account

import (
	"bufio"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

// A recorder does not implement HTTP's multiple informational-response
// semantics. Check these cases against the real net/http loopback servers.
func TestAdminOpsInformationalOnWire(t *testing.T) {
	for _, version := range []string{"http1", "http2"} {
		t.Run(version, func(t *testing.T) {
			var s Server
			mux := http.NewServeMux()
			mux.HandleFunc("GET /empty", func(http.ResponseWriter, *http.Request) {})
			mux.HandleFunc("GET /hints", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusProcessing)
				w.WriteHeader(http.StatusEarlyHints)
				w.WriteHeader(http.StatusServiceUnavailable)
				w.WriteHeader(http.StatusBadRequest) // too late
			})
			mux.HandleFunc("GET /info-only", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusEarlyHints)
			})
			mux.HandleFunc("GET /write", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusEarlyHints)
				_, _ = io.WriteString(w, "kept intact")
				w.WriteHeader(http.StatusBadRequest)
			})
			mux.HandleFunc("GET /flush", func(w http.ResponseWriter, _ *http.Request) {
				if err := http.NewResponseController(w).Flush(); err != nil {
					t.Error(err)
				}
				w.WriteHeader(http.StatusBadGateway)
			})
			mux.HandleFunc("GET /legacy-flush", func(w http.ResponseWriter, _ *http.Request) {
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				} else {
					t.Error("lost legacy Flusher")
				}
				w.WriteHeader(http.StatusBadGateway)
			})
			mux.HandleFunc("GET /client-error", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusForbidden)
			})
			mux.HandleFunc("POST /admin/login", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", "/admin/dashboard") // provisional, not a successful login
				w.WriteHeader(http.StatusEarlyHints)
				w.Header().Set("Location", "/admin/?error=invalid")
				w.WriteHeader(http.StatusSeeOther)
				w.Header().Set("Location", "/admin/dashboard") // mutation after commit has no effect
			})
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.serveObserved(w, r, mux) }))
			srv.Config.ErrorLog = log.New(io.Discard, "", 0) // expected duplicate WriteHeader diagnostics
			srv.EnableHTTP2 = version == "http2"
			if srv.EnableHTTP2 {
				srv.StartTLS()
			} else {
				srv.Start()
			}
			t.Cleanup(srv.Close)
			client := srv.Client()
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			paths := []struct {
				method, path string
				status       int
			}{
				{"GET", "/empty", 200}, {"GET", "/hints", 503}, {"GET", "/info-only", 200},
				{"GET", "/write", 200}, {"GET", "/flush", 200}, {"GET", "/legacy-flush", 200},
				{"GET", "/client-error", 403}, {"POST", "/admin/login", 303},
			}
			for _, row := range paths {
				r, err := http.NewRequestWithContext(t.Context(), row.method, srv.URL+row.path, nil)
				if err != nil {
					t.Fatal(err)
				}
				res, err := client.Do(r)
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(res.Body)
				res.Body.Close()
				if err != nil || res.StatusCode != row.status || (res.ProtoMajor == 2) != srv.EnableHTTP2 {
					t.Fatalf("%s: protocol %s, status %d, read %v", row.path, res.Proto, res.StatusCode, err)
				}
				if row.path == "/write" && string(body) != "kept intact" {
					t.Fatal("writing through wrapper corrupted data")
				}
				if row.path == "/admin/login" && res.Header.Get("Location") != "/admin/?error=invalid" {
					t.Fatal("committed redirect changed")
				}
			}
			h, a := s.ops.health(time.Now), s.ops.audit(time.Now)
			if h.Requests != uint64(len(paths)) || h.ClientErrors != 1 || h.ServerErrors != 1 {
				t.Fatalf("aggregate disagrees with wire statuses: %+v", h.adminOpMetrics)
			}
			if len(a.Events) != 1 || a.Events[0].Action != "admin.web.login" || a.Events[0].Result != "denied" || a.Events[0].Status != 303 {
				t.Fatal("provisional or late header overrode the final browser login outcome")
			}
		})
	}
}

// Deliberately exposes only the core http.ResponseWriter methods.
type adminOpsPlainWriter struct{ http.ResponseWriter }
type adminOpsOuterWriter struct{ http.ResponseWriter }

func (w adminOpsOuterWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type adminOpsCapableWriter struct {
	http.ResponseWriter
	conn                    net.Conn
	read, write             time.Time
	duplex, flushed, pushed bool
}

func (w *adminOpsCapableWriter) FlushError() error { w.flushed = true; w.WriteHeader(200); return nil }
func (w *adminOpsCapableWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}
func (w *adminOpsCapableWriter) Push(string, *http.PushOptions) error { w.pushed = true; return nil }
func (w *adminOpsCapableWriter) SetReadDeadline(d time.Time) error    { w.read = d; return nil }
func (w *adminOpsCapableWriter) SetWriteDeadline(d time.Time) error   { w.write = d; return nil }
func (w *adminOpsCapableWriter) EnableFullDuplex() error              { w.duplex = true; return nil }

func TestAdminOpsWriterCapabilitiesAndAborts(t *testing.T) {
	var s Server
	r := httptest.NewRequest(http.MethodGet, "http://localhost/check", nil)
	plain := adminOpsPlainWriter{httptest.NewRecorder()}
	s.serveObserved(plain, r, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if w.(interface{ Unwrap() http.ResponseWriter }).Unwrap() != plain {
			t.Fatal("writer identity changed")
		}
		if _, ok := w.(http.Flusher); ok {
			t.Fatal("advertised unsupported legacy flush")
		}
		if _, ok := w.(http.Hijacker); ok {
			t.Fatal("advertised unsupported hijack")
		}
		if _, ok := w.(http.Pusher); ok {
			t.Fatal("advertised unsupported push")
		}
		rc := http.NewResponseController(w)
		if err := rc.Flush(); !errors.Is(err, http.ErrNotSupported) {
			t.Fatalf("unsupported Flush: %v", err)
		}
		if _, _, err := rc.Hijack(); !errors.Is(err, http.ErrNotSupported) {
			t.Fatalf("unsupported Hijack: %v", err)
		}
		w.WriteHeader(500) // failed optional operations never committed a 200
	}))
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	raw := &adminOpsCapableWriter{ResponseWriter: httptest.NewRecorder(), conn: a}
	outer := adminOpsOuterWriter{raw}
	deadline := time.Unix(123, 0)
	s.serveObserved(outer, r, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rc := http.NewResponseController(w)
		if rc.SetReadDeadline(deadline) != nil || rc.SetWriteDeadline(deadline) != nil || rc.EnableFullDuplex() != nil {
			t.Fatal("lost response control through nested Unwrap")
		}
		if p, ok := w.(http.Pusher); !ok || p.Push("/test", nil) != nil {
			t.Fatal("lost supported Push")
		}
		if f, ok := w.(http.Flusher); !ok {
			t.Fatal("lost supported flushing")
		} else {
			f.Flush()
		}
		w.WriteHeader(502) // response was already flushed
	}))
	if raw.read != deadline || raw.write != deadline || !raw.duplex || !raw.flushed || !raw.pushed {
		t.Fatal("nested response capability did not reach underlying writer")
	}
	s.serveObserved(outer, r, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil || conn != a {
			t.Fatal("successful raw takeover did not pass through")
		}
	}))
	h := s.ops.health(time.Now)
	if h.Requests != 2 || h.ServerErrors != 1 {
		t.Fatalf("invented a response on raw hijack or unsupported flush: %+v", h.adminOpMetrics)
	}

	// HTTP/1 101 commits, while HTTP/2 never upgrades a stream via 101.
	for _, major := range []int{1, 2} {
		r := httptest.NewRequest(http.MethodGet, "http://localhost/check", nil)
		r.ProtoMajor = major
		s.serveObserved(httptest.NewRecorder(), r, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusSwitchingProtocols)
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
	}
	if h = s.ops.health(time.Now); h.Requests != 4 || h.ServerErrors != 2 {
		t.Fatal("wrong upgrade semantics")
	}
	func() {
		defer func() {
			if recover() != http.ErrAbortHandler {
				t.Error("observer swallowed/replaced abort")
			}
		}()
		s.serveObserved(plain, r, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503); panic(http.ErrAbortHandler) }))
	}()
	if s.ops.health(time.Now).Requests != 4 {
		t.Fatal("an aborted handler was counted as a completed response")
	}
}

func TestAdminOpsConcurrentCompletion(t *testing.T) {
	var s Server
	entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		s.serveObserved(httptest.NewRecorder(), httptest.NewRequest("GET", "/hold", nil), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(500)
			close(entered)
			<-release
		}))
	}()
	<-entered
	before := s.ops.health(time.Now)
	close(release)
	<-finished
	if before.Requests != 0 || before.AvgLatencyMs != nil || s.ops.health(time.Now).Requests != 1 {
		t.Fatal("request was recorded before handler completion")
	}

	const workers, reps = 12, 18
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/admin/logout", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) })
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range reps {
				s.serveObserved(httptest.NewRecorder(), httptest.NewRequest("POST", "/v1/admin/logout", nil), mux)
				if h := s.ops.health(time.Now); h.Requests != h.ClientErrors+1 || h.ServerErrors != 1 {
					t.Error("torn count tuple")
				}
				a := s.ops.audit(time.Now)
				if len(a.Events) > 128 || !slices.IsSortedFunc(a.Events, func(x, y adminOpEvent) int { return y.At.Compare(x.At) }) {
					t.Error("torn or unordered audit snapshot")
				}
			}
		})
	}
	wg.Wait()
	h, a := s.ops.health(time.Now), s.ops.audit(time.Now)
	if h.Requests != workers*reps+1 || h.ClientErrors != workers*reps || h.ServerErrors != 1 || len(a.Events) != 128 {
		t.Fatalf("lost concurrent updates: requests=%d client=%d server=%d events=%d", h.Requests, h.ClientErrors, h.ServerErrors, len(a.Events))
	}
}
