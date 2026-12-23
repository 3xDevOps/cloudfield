package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/3xDevOps/cloudfield/internal/children"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func (s *operatorService) returns(w http.ResponseWriter) (*children.Service, bool) {
	svc, ok := s.d.SSH.Services.Children.(*children.Service)
	if !ok {
		http.Error(w, "this server runs no subsessions", http.StatusServiceUnavailable)
	}
	return svc, ok
}

func (s *operatorService) planReturns(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.returns(w)
	if !ok {
		return
	}
	plan, err := svc.ReturnPlan(r.Context())
	writeReturns(w, plan, err)
}

func (s *operatorService) applyReturns(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.returns(w)
	if !ok {
		return
	}
	audit, ok := s.d.Store.(store.AuditStore)
	if !ok {
		http.Error(w, "audit store unavailable", http.StatusServiceUnavailable)
		return
	}
	var plan []children.ReviewedReturn
	body := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	body.DisallowUnknownFields()
	if err := body.Decode(&plan); err != nil {
		http.Error(w, "read the request: "+err.Error(), http.StatusBadRequest)
		return
	}
	done, err := svc.ReturnReviewed(r.Context(), plan, func(item children.ReviewedReturn) error {
		saved, err := json.Marshal(item.Saved)
		if err != nil {
			return err
		}
		return audit.AddAudit(r.Context(), &store.AuditEntry{At: time.Now().UTC(), Via: "operator", Method: "operator.return_subsession",
			Target: fmt.Sprintf("%s parent=%s report=%s saved=%s", item.Run, item.Parent, item.Report, saved), Security: true})
	})
	writeReturns(w, done, err)
}

func writeReturns(w http.ResponseWriter, list []children.ReviewedReturn, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err = json.NewEncoder(w).Encode(list); err != nil {
		slog.Warn("write the subsessions to return", "error", err)
	}
}
