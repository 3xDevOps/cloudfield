package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type holdRequest struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
}

type heldSession struct {
	RunID  string    `json:"run_id"`
	Source string    `json:"source"`
	Reason string    `json:"reason"`
	HeldAt time.Time `json:"held_at"`
}

func readHoldRequest(w http.ResponseWriter, r *http.Request) (holdRequest, bool) {
	var req holdRequest
	body := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	body.DisallowUnknownFields()
	if err := body.Decode(&req); err != nil {
		http.Error(w, "read the request: "+err.Error(), http.StatusBadRequest)
		return req, false
	}
	return req, true
}

func holdStatus(err error) int {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, scheduler.ErrHoldNotFrozen):
		return http.StatusServiceUnavailable
	case errors.Is(err, scheduler.ErrInvalidTransition):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

func (s *operatorService) holdSession(w http.ResponseWriter, r *http.Request) {
	req, ok := readHoldRequest(w, r)
	if !ok {
		return
	}
	if err := s.d.Runs.HoldForOperator(r.Context(), domain.RunID(r.PathValue("run")), req.Source, req.Reason); err != nil {
		http.Error(w, err.Error(), holdStatus(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *operatorService) releaseSession(w http.ResponseWriter, r *http.Request) {
	req, ok := readHoldRequest(w, r)
	if !ok {
		return
	}
	if req.Source != "" {
		http.Error(w, "a release takes only a reason", http.StatusBadRequest)
		return
	}
	if err := s.d.Runs.ReleaseOperatorHold(r.Context(), domain.RunID(r.PathValue("run")), scheduler.HoldActor{}, req.Reason); err != nil {
		http.Error(w, err.Error(), holdStatus(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *operatorService) pauseUnattended(w http.ResponseWriter, r *http.Request) {
	req, ok := readHoldRequest(w, r)
	if !ok {
		return
	}
	if req.Source != "" {
		http.Error(w, "a pause takes only a reason", http.StatusBadRequest)
		return
	}
	if err := s.d.Runs.PauseUnattended(r.Context(), domain.RunID(r.PathValue("run")), req.Reason); err != nil {
		http.Error(w, err.Error(), holdStatus(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *operatorService) listHolds(w http.ResponseWriter, _ *http.Request) {
	holds := []heldSession{}
	for _, h := range s.d.Runs.OperatorHolds() {
		holds = append(holds, heldSession{RunID: string(h.Run), Source: h.Source, Reason: h.Reason, HeldAt: h.At})
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(holds); err != nil {
		slog.Warn("write the operator's holds", "error", err)
	}
}
