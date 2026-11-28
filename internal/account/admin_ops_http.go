package account

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Wrap the entire account handler, including its checks before mux dispatch.
// Measure handler completion (monotonic duration), not client network/ACK time.
// net/http aborts unrecovered panics; do not invent a 500 for a dropped stream.
func (s *Server) serveObserved(w http.ResponseWriter, r *http.Request, next http.Handler) {
	start := time.Now()
	s.ops.start(start)
	ow := &adminOpWriter{ResponseWriter: w, http1: r.ProtoMajor < 2}
	ow.web = r.Method == http.MethodPost && r.URL != nil && (r.URL.Path == "/admin/login" || r.URL.Path == "/admin/logout")
	next.ServeHTTP(ow.wrap(), r)
	end := time.Now()
	if ow.status == 0 {
		if ow.hijacked {
			// Ownership left net/http without a final HTTP status. The raw
			// stream might never send a response; do not turn it into a 200.
			return
		}
		ow.status = http.StatusOK // normal return with no body/final header
	}
	event := adminOpAuditFor(r, ow.status, ow.redirect)
	s.ops.finish(end, end.Sub(start), ow.status, event)
}

type adminOpRedirect uint8

const (
	adminOpNoRedirect adminOpRedirect = iota
	adminOpDashboard
	adminOpInvalidLogin
	adminOpLoginPage
)

// Never retain a Location string (or inspect cookie/authorization headers).
// Only a known 303 on the browser endpoints can select one of these enums.
type adminOpWriter struct {
	http.ResponseWriter
	status   int
	redirect adminOpRedirect
	web      bool
	http1    bool
	hijacked bool
}

func (w *adminOpWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *adminOpWriter) commit(status int) {
	if w.status != 0 || w.hijacked {
		return
	}
	w.status = status
	if w.web && status == http.StatusSeeOther {
		switch w.Header().Get("Location") {
		case "/admin/dashboard":
			w.redirect = adminOpDashboard
		case "/admin/?error=invalid":
			w.redirect = adminOpInvalidLogin
		case "/admin/":
			w.redirect = adminOpLoginPage
		}
	}
}

func (w *adminOpWriter) WriteHeader(code int) {
	// HTTP/1 treats 101 as final; HTTP/2 treats the whole 1xx range as
	// informational. Forward every call and leave invalid-code handling and
	// duplicate-header diagnostics to the original writer.
	if (code >= 200 && code <= 999) || (w.http1 && code == http.StatusSwitchingProtocols) {
		w.commit(code)
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *adminOpWriter) Write(p []byte) (int, error) {
	w.commit(http.StatusOK)
	return w.ResponseWriter.Write(p)
}

func (w *adminOpWriter) WriteString(s string) (int, error) {
	w.commit(http.StatusOK)
	return io.WriteString(w.ResponseWriter, s)
}

func (w *adminOpWriter) FlushError() error {
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if !errors.Is(err, http.ErrNotSupported) {
		w.commit(http.StatusOK) // a supported net/http flush commits before I/O
	}
	return err
}

type adminOpFlush struct{ w *adminOpWriter }

func (f adminOpFlush) Flush() { _ = f.w.FlushError() }

type adminOpHijack struct{ w *adminOpWriter }

func (h adminOpHijack) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(h.w.ResponseWriter).Hijack()
	if err == nil {
		h.w.hijacked = true
	}
	return conn, rw, err
}

// Preserve optional capabilities without telling HTTP/2 handlers that they
// can hijack, or telling a plain writer that it can flush. The base Unwrap
// method also lets ResponseController reach read/write deadlines and duplex.
func (w *adminOpWriter) wrap() http.ResponseWriter {
	var flush, hijack bool
	var push http.Pusher
	for raw := w.ResponseWriter; raw != nil; {
		_, f := raw.(http.Flusher)
		_, fe := raw.(interface{ FlushError() error })
		_, h := raw.(http.Hijacker)
		flush, hijack = flush || f || fe, hijack || h
		if push == nil {
			push, _ = raw.(http.Pusher)
		}
		u, ok := raw.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		raw = u.Unwrap()
	}
	f, h := adminOpFlush{w}, adminOpHijack{w}
	switch {
	case flush && hijack && push != nil:
		return struct {
			*adminOpWriter
			http.Flusher
			http.Hijacker
			http.Pusher
		}{w, f, h, push}
	case flush && hijack:
		return struct {
			*adminOpWriter
			http.Flusher
			http.Hijacker
		}{w, f, h}
	case flush && push != nil:
		return struct {
			*adminOpWriter
			http.Flusher
			http.Pusher
		}{w, f, push}
	case hijack && push != nil:
		return struct {
			*adminOpWriter
			http.Hijacker
			http.Pusher
		}{w, h, push}
	case flush:
		return struct {
			*adminOpWriter
			http.Flusher
		}{w, f}
	case hijack:
		return struct {
			*adminOpWriter
			http.Hijacker
		}{w, h}
	case push != nil:
		return struct {
			*adminOpWriter
			http.Pusher
		}{w, push}
	default:
		return w
	}
}

// Pattern is populated by the actual ServeMux dispatch. Verify the literal
// method and escaped path too: a not-found, path-cleaning redirect, encoded
// alias, or pre-mux rejection is a health observation, not an admin action.
func adminOpAuditFor(r *http.Request, status int, redirect adminOpRedirect) adminOpEvent {
	var action string
	var success bool
	switch r.Pattern {
	case "POST /admin/login":
		action, success = "admin.web.login", status == http.StatusSeeOther && redirect == adminOpDashboard
	case "POST /admin/logout":
		// A successful browser logout means cookie cleanup, even for an
		// anonymous client. It is not evidence of a live session/revocation.
		action, success = "admin.web.logout", status == http.StatusSeeOther && redirect == adminOpLoginPage
	case "POST /v1/admin/login":
		action, success = "admin.api.login", status == http.StatusOK
	case "POST /v1/admin/logout":
		action, success = "admin.api.logout", status == http.StatusOK
	case "POST /v1/admin/accounts":
		action, success = "account.create", status == http.StatusCreated
	case "PUT /v1/admin/config":
		action, success = "config.update", status == http.StatusOK
	case "POST /v1/admin/risk-rules":
		action, success = "risk.create", status == http.StatusCreated
	case "DELETE /v1/admin/risk-rules/{id}":
		action, success = "risk.delete", status == http.StatusNoContent
	case "POST /v1/admin/announcements":
		action, success = "announcement.create", status == http.StatusCreated
	case "PUT /v1/admin/announcements/{id}":
		action, success = "announcement.update", status == http.StatusOK
	case "DELETE /v1/admin/announcements/{id}":
		action, success = "announcement.delete", status == http.StatusNoContent
	case "POST /v1/admin/password":
		action, success = "admin.password", status == http.StatusNoContent
	default:
		return adminOpEvent{}
	}
	method, path, _ := strings.Cut(r.Pattern, " ")
	// Validate the canonical route without retaining the resource ID or query.
	if prefix, ok := strings.CutSuffix(path, "/{id}"); ok {
		id := r.PathValue("id")
		if !validAnnouncementID(id) {
			return adminOpEvent{}
		}
		path = prefix + "/" + id
	}
	if r.Method != method || r.URL == nil || r.URL.EscapedPath() != path {
		return adminOpEvent{}
	}
	result := "failed" // bad input, conflict, persistence failure, unexpected reply, etc.
	switch {
	case success:
		result = "success"
	case status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests:
		result = "denied"
	case action == "admin.web.login" && status == http.StatusSeeOther && redirect == adminOpInvalidLogin:
		result = "denied"
	}
	return adminOpEvent{Action: action, Result: result}
}
