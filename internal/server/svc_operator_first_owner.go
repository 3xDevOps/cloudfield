package server

import (
	"bytes"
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
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type firstOwnerAnswer struct {
	operator.FirstOwnerRequest
	ClaimedAt  time.Time `json:"claimed_at"`
	ObservedAt time.Time `json:"observed_at"`
}

// Use the committed initial position even if a later transaction has
// advanced the stream. The caller compares it with a fresh position.
func (s *operatorService) startFirstOwnerHistory(ctx context.Context, recorder membershipRecorder, team string) (store.MembershipPosition, error) {
	use, found, err := edgeagent.OpenState(s.d.DataDir).FirstOwnerUse()
	if err != nil || !found || !use.Taken {
		return store.MembershipPosition{}, store.ErrMembershipUncertain
	}
	srv := s.d.SSHServer()
	if srv == nil {
		return store.MembershipPosition{}, store.ErrMembershipUncertain
	}
	req := operator.FirstOwnerRequest{
		MembershipRequest: operator.MembershipRequest{Team: team, Provider: use.Owner.Provider, Subject: use.Owner.Subject},
		ServerID:          edgeproto.ServerID(srv.HostKey().PublicKey()), StatementID: use.StatementID, ProvisioningSHA256: use.ProvisioningSHA256,
	}
	owner, ok := s.currentFirstOwner(ctx, req)
	if !ok {
		return store.MembershipPosition{}, store.ErrMembershipUncertain
	}
	return recorder.StartFirstOwnerHistory(ctx, store.AcceptedOwner{
		ServerID: req.ServerID, Team: team, StatementID: req.StatementID, ProvisioningSHA256: req.ProvisioningSHA256,
		Provider: req.Provider, Subject: req.Subject, ClaimedAt: owner.ClaimedAt,
	})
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
	if cfg.OperatorMembership {
		key, err := sshd.LoadHostKey(HostKeyPath(s.d.DataDir))
		if err != nil || !bytes.Equal(key.PublicKey().Marshal(), srv.HostKey().PublicKey().Marshal()) {
			return none, false
		}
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
