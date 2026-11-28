package account

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestHealthz(t *testing.T) {
	s, err := OpenServer(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close server: %v", err)
		}
	})

	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, httptest.NewRequest(method, "/healthz", nil))
			want := http.StatusNoContent
			if method == http.MethodPost {
				want = http.StatusMethodNotAllowed
			}
			if rec.Code != want {
				t.Fatalf("status = %d, want %d", rec.Code, want)
			}
			if want == http.StatusNoContent && rec.Body.Len() != 0 {
				t.Errorf("unexpected probe body: %q", rec.Body.String())
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
			if rec.Header().Get("Set-Cookie") != "" {
				t.Error("probe set a cookie")
			}
		})
	}
}
