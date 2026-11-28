package account

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"
)

type adminAccountRow struct {
	Username        string `json:"username"`
	EnrolledDevices int    `json:"enrolledDevices"`
	SignedInDevices int    `json:"signedInDevices"`
}

// withAdminAuth keeps authorization ahead of the directory's origin and body checks.
func (s *Server) withAdminAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.requireAdmin(w, r) {
			next.ServeHTTP(w, r)
		}
	})
}

func (s *Server) adminGetAccounts(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	now := s.now()
	rows := make([]adminAccountRow, 0, len(s.data.Users))
	for name, user := range s.data.Users {
		row := adminAccountRow{Username: name, EnrolledDevices: len(user.Devices)}
		// Count installations, not tokens or recent heartbeats. A logout keeps
		// the enrollment but removes its live account session.
		for installation := range user.Devices {
			if s.enrollmentLive(enrollment{name, installation}, now) {
				row.SignedInDevices++
			}
		}
		rows = append(rows, row)
	}
	s.mu.RUnlock()
	slices.SortFunc(rows, func(a, b adminAccountRow) int { return strings.Compare(a.Username, b.Username) })
	writeJSON(w, struct {
		Accounts []adminAccountRow `json:"accounts"`
	}{rows})
}

func (s *Server) adminCreateAccount(w http.ResponseWriter, r *http.Request) {
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	if r.ContentLength > maxRequest {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequest+1))
	if len(body) > maxRequest {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err != nil || !utf8.Valid(body) || json.Unmarshal(body, &req) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// AddUser validates credentials and checks for a duplicate under the
	// same lock as the directory write. Never send its error or the request.
	switch err := s.AddUser(req.Username, req.Password); {
	case err == nil:
		w.WriteHeader(http.StatusCreated)
	case errors.Is(err, errInvalidAccount):
		w.WriteHeader(http.StatusBadRequest)
	case errors.Is(err, ErrUserExists):
		w.WriteHeader(http.StatusConflict)
	case errors.Is(err, errAccountLimit):
		w.WriteHeader(http.StatusUnprocessableEntity)
	default:
		w.WriteHeader(http.StatusInternalServerError)
	}
}
