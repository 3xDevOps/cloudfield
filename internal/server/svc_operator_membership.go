package server

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type membershipAnswer struct {
	operator.MembershipRequest
	Member *membershipMember `json:"member"`
}

type membershipMember struct {
	Role     domain.Role `json:"role"`
	Revision string      `json:"revision"`
}

// membership never logs or stores the account it is asked about.
func (s *operatorService) membership(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		http.Error(w, "read the request: "+err.Error(), http.StatusBadRequest)
		return
	}
	req, err := operator.ParseMembershipRequest(data)
	if err != nil {
		http.Error(w, "read the request: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err = s.d.Config.Operator.CheckTeam(req.Team); err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, operator.ErrOtherTeam) {
			status = http.StatusConflict
		}
		http.Error(w, err.Error(), status)
		return
	}
	members, ok := s.d.Store.(store.MembershipStore)
	if !ok {
		http.Error(w, "membership store unavailable", http.StatusServiceUnavailable)
		return
	}
	found, err := members.LookupMembership(r.Context(), req.Provider, req.Subject)
	if err != nil {
		if !errors.Is(err, store.ErrMembershipUncertain) {
			slog.Warn("membership lookup", "error", err)
		}
		http.Error(w, "membership is not certain", http.StatusServiceUnavailable)
		return
	}
	answer := membershipAnswer{MembershipRequest: req}
	if found != nil {
		answer.Member = &membershipMember{Role: found.Role, Revision: found.Revision}
	}
	w.Header().Set("Content-Type", "application/json")
	if err = json.NewEncoder(w).Encode(answer); err != nil {
		slog.Warn("write membership answer", "error", err)
	}
}
