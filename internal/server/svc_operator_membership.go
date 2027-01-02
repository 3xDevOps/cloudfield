package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type membershipRecorder interface {
	StartMembershipHistory(context.Context) error
	StartFirstOwnerHistory(context.Context, store.AcceptedOwner) (store.MembershipPosition, error)
	MembershipPosition(context.Context) (store.MembershipPosition, error)
}

// Return only the position. The roster and change records stay in the store.
// Starting is explicit and one-shot, even when the first reply was lost.
func (s *operatorService) membershipPosition(start bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		team, err := operator.ParseMembershipTeam(data)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err = s.d.Config.Operator.CheckTeam(team); err != nil {
			if errors.Is(err, operator.ErrOtherTeam) {
				w.WriteHeader(http.StatusConflict)
			} else {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			return
		}
		recorder, ok := s.d.Store.(membershipRecorder)
		if !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var pos store.MembershipPosition
		if start && s.d.Config.OperatorFirstOwner {
			pos, err = s.startFirstOwnerHistory(r.Context(), recorder, team)
		} else {
			if start {
				err = recorder.StartMembershipHistory(r.Context())
			}
			if err == nil {
				pos, err = recorder.MembershipPosition(r.Context())
			}
		}
		if err != nil || s.d.Config.Operator.CheckTeam(team) != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err = json.NewEncoder(w).Encode(pos); err != nil {
			slog.Warn("write membership position", "error", err)
		}
	}
}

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
