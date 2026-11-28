package account

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"slices"
)

const adminRiskRulesPath = "/v1/admin/risk-rules"

func (s *Server) registerRiskRules(dir string, origin *http.CrossOriginProtection) error {
	store, err := openRiskRuleStore(filepath.Join(dir, riskRulesFile))
	if err != nil {
		return err
	}
	s.risk = store
	s.mux.Handle("GET "+adminRiskRulesPath, s.withAdminAuth(http.HandlerFunc(s.adminRiskRules)))
	for _, pattern := range []string{"POST " + adminRiskRulesPath, "DELETE " + adminRiskRulesPath + "/{id}"} {
		s.mux.Handle(pattern, s.withAdminAuth(origin.Handler(http.HandlerFunc(s.mutateRiskRules))))
	}
	return nil
}

func (s *Server) adminRiskRules(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.EscapedPath() != adminRiskRulesPath {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.mu.RLock()
	rows := slices.Clone(s.risk.rules)
	s.mu.RUnlock()
	writeJSON(w, riskList{Rules: rows})
}

func readRiskInput(w http.ResponseWriter, r *http.Request) (riskInput, bool) {
	var in riskInput
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return in, false
	}
	const limit = 4096
	if r.ContentLength > limit {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return in, false
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if len(b) > limit {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return in, false
	}
	if err != nil || !decodeRiskFields(b, map[string]any{
		"kind": &in.Kind, "value": &in.Value, "reason": &in.Reason, "expiresAt": &in.ExpiresAt,
	}) {
		w.WriteHeader(http.StatusBadRequest)
		return in, false
	}
	return in, true
}

func riskRuleError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, errInvalidRiskRule):
		status = http.StatusBadRequest
	case errors.Is(err, errDuplicateRiskRule):
		status = http.StatusConflict
	case errors.Is(err, errMissingRiskRule):
		status = http.StatusNotFound
	case errors.Is(err, errRiskRulesFull):
		status = http.StatusUnprocessableEntity
	}
	w.WriteHeader(status)
}

func (s *Server) mutateRiskRules(w http.ResponseWriter, r *http.Request) {
	path := adminRiskRulesPath
	var in riskInput
	id := r.PathValue("id")
	if r.Method == http.MethodDelete {
		if !validRiskID(id) || r.ContentLength != 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		path += "/" + id
	}
	if r.URL.RawQuery != "" || r.URL.EscapedPath() != path {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodPost {
		var ok bool
		in, ok = readRiskInput(w, r)
		if !ok {
			return
		}
	}
	if !s.requireAdmin(w, r) {
		return
	}
	s.mu.Lock()
	if r.Method == http.MethodDelete {
		err := s.risk.remove(id)
		s.mu.Unlock()
		if err != nil {
			riskRuleError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	now := s.now()
	row, err := s.risk.create(in, now)
	if err == nil {
		s.applyRiskPolicyLocked(now, row)
	}
	s.mu.Unlock()
	if err != nil {
		riskRuleError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(row)
}
