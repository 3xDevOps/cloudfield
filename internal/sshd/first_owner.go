package sshd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/attribution"
	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/provision"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// FirstOwner is the edge agent's FirstOwner for a server a program made
// with the provisioning file at path. It reads the file at each call,
// checks its owner statement for this server, and requires the statement
// and the edge to name the same account: the statement alone, or the
// edge's record alone, makes nobody an owner. It then makes that account
// the server's first member, a super admin.
//
// The statement is good once. A server with members takes no owner from
// it, except to finish a call that stopped after it created the member:
// the account is then already the super admin the statement made.
func (s *Server) FirstOwner(path string) func(ctx context.Context, edgeOwner edgeproto.Account) (edgeproto.Account, error) {
	serverID := edgeproto.ServerID(s.hostKey.PublicKey())
	return func(ctx context.Context, edgeOwner edgeproto.Account) (edgeproto.Account, error) {
		file, err := provision.Read(path)
		if err != nil {
			return edgeproto.Account{}, err
		}
		st, err := file.FirstOwner(serverID, time.Now())
		if err != nil {
			return edgeproto.Account{}, err
		}
		if st.Owner != edgeproto.AccountPrincipal(edgeOwner) {
			return edgeproto.Account{}, fmt.Errorf("sshd: owner statement %s names %s account %s, but the edge records %s account %s as this server's owner; nobody was made owner",
				st.StatementID, st.Owner.Provider, st.Owner.Subject, edgeOwner.Provider, edgeOwner.Subject)
		}
		m, err := s.firstMember(ctx, edgeOwner)
		if err != nil {
			return edgeproto.Account{}, fmt.Errorf("sshd: owner statement %s: %w", st.StatementID, err)
		}
		slog.Info("sshd: first owner set by owner statement", "member", m.ID, "statement", st.StatementID,
			"team", st.TeamID, "provider", edgeOwner.Provider, "subject", edgeOwner.Subject)
		return edgeOwner, nil
	}
}

func (s *Server) firstMember(ctx context.Context, account edgeproto.Account) (*domain.Member, error) {
	ids, err := s.identityStore()
	if err != nil {
		return nil, err
	}
	s.registerMu.Lock()
	defer s.registerMu.Unlock()
	owner := &domain.Member{DisplayName: displayNameOf(account), Color: attribution.NextColor(nil), Role: domain.RoleSuperAdmin}
	err = ids.ClaimMember(ctx, owner, identityOf(account))
	if err == nil {
		s.notifyDirectory()
		return owner, nil
	}
	if !errors.Is(err, store.ErrConflict) {
		return nil, err
	}
	m, err := ids.GetMemberByIdentity(ctx, account.Provider, account.Subject)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, fmt.Errorf("the server already has members and %s is not one of them; an owner statement sets only a first owner", accountName(account))
	case err != nil:
		return nil, err
	case m.Role != domain.RoleSuperAdmin:
		return nil, fmt.Errorf("the server already has members and %s is %s there, not its super admin; an owner statement sets only a first owner", accountName(account), m.Role)
	}
	return m, nil
}
