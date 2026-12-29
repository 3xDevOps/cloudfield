package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"

	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/provision"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type firstOwnerAnswer struct {
	operator.FirstOwnerRequest
	ClaimedAt  time.Time `json:"claimed_at"`
	ObservedAt time.Time `json:"observed_at"`
}

func (s *operatorService) firstOwnerAcceptance(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	req, err := operator.ParseFirstOwnerRequest(data)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	answer, ok := s.currentFirstOwner(r.Context(), req)
	if !ok {
		w.WriteHeader(http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err = json.NewEncoder(w).Encode(answer); err != nil {
		slog.Warn("write first owner answer", "error", err)
	}
}

func (s *operatorService) currentFirstOwner(ctx context.Context, req operator.FirstOwnerRequest) (firstOwnerAnswer, bool) {
	var none firstOwnerAnswer
	cfg := s.d.Config
	if cfg.Operator.CheckTeam(req.Team) != nil {
		return none, false
	}
	srv := s.d.SSHServer()
	claims, ok := s.d.Store.(store.FirstOwnerStore)
	if !ok || srv == nil || edgeproto.ServerID(srv.HostKey().PublicKey()) != req.ServerID {
		return none, false
	}
	file, digest, err := provision.ReadOrder(cfg.ProvisioningFile)
	if err != nil || digest != req.ProvisioningSHA256 {
		return none, false
	}
	principal := edgeproto.Principal{Type: edgeproto.PrincipalAccount, Provider: req.Provider, Subject: req.Subject}
	state := edgeagent.OpenState(s.d.DataDir)
	original, err := state.OriginalFirstOwner(req.StatementID, digest, principal)
	if err != nil || !original {
		return none, false
	}
	claimed, err := claims.FirstOwnerAcceptance(ctx, req.ServerID, req.Team, req.StatementID, digest, req.Provider, req.Subject)
	if err != nil {
		return none, false
	}
	// The original statement can have expired since the first claim.
	st, err := file.FirstOwner(req.ServerID, claimed)
	if err != nil || st.TeamID != req.Team || st.StatementID != req.StatementID || st.Owner != principal ||
		claimed.Before(st.IssuedAt) || !claimed.Before(st.NotAfter) {
		return none, false
	}
	observed := time.Now().UTC().Truncate(time.Second)
	if observed.Before(claimed) {
		return none, false
	}
	return firstOwnerAnswer{FirstOwnerRequest: req, ClaimedAt: claimed, ObservedAt: observed}, true
}
