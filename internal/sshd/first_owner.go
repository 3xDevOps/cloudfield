package sshd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/provision"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// errHasMembers refuses an owner statement on a server that has members.
var errHasMembers = errors.New("the server already has members; an owner statement sets only a first owner")

// FirstOwner is the edge agent's FirstOwner for a server a program made
// with the provisioning file at path. It reads the file at each call,
// checks its owner statement for this server, and requires the statement
// and the edge to name the same account: the statement alone, or the
// edge's record alone, makes nobody an owner. It then records the
// statement with begin and makes that account the server's first member,
// a super admin.
//
// The statement is good once. A server with members takes no owner from
// one. The one exception finishes begun, the use an earlier call
// recorded: when the account begun names is a member, that call made it,
// and it is returned again, with no statement read, only while the edge
// still names it and it still is a super admin.
func (s *Server) FirstOwner(path string, record bool) func(ctx context.Context, edgeOwner edgeproto.Account, begun *edgeagent.FirstOwnerUse, begin func(edgeagent.FirstOwnerUse) error) (edgeproto.Account, error) {
	serverID := edgeproto.ServerID(s.hostKey.PublicKey())
	return func(ctx context.Context, edgeOwner edgeproto.Account, begun *edgeagent.FirstOwnerUse, begin func(edgeagent.FirstOwnerUse) error) (edgeproto.Account, error) {
		ids, err := s.identityStore()
		if err != nil {
			return edgeproto.Account{}, err
		}
		// Lock order: registerMu, then the edge state lock begin takes. A
		// claim takes them the other way round, and this server refuses
		// every claim before it takes either.
		s.registerMu.Lock()
		defer s.registerMu.Unlock()
		if begun != nil {
			m, merr := ids.GetMemberByIdentity(ctx, begun.Owner.Provider, begun.Owner.Subject)
			switch {
			case merr == nil:
				return edgeOwner, finishFirstOwner(*begun, m, edgeOwner)
			case !errors.Is(merr, store.ErrNotFound):
				return edgeproto.Account{}, merr
			}
		}
		var file provision.File
		var digest string
		var claims store.FirstOwnerStore
		if record {
			var ok bool
			claims, ok = ids.(store.FirstOwnerStore)
			if !ok {
				return edgeproto.Account{}, errors.New("sshd: first owner store unavailable")
			}
			file, digest, err = provision.ReadOrder(path)
		} else {
			file, err = provision.Read(path)
		}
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
		members, err := s.cfg.Store.ListMembers(ctx)
		if err != nil {
			return edgeproto.Account{}, err
		}
		if len(members) > 0 {
			return edgeproto.Account{}, fmt.Errorf("sshd: owner statement %s: %w", st.StatementID, errHasMembers)
		}
		if err = begin(edgeagent.FirstOwnerUse{StatementID: st.StatementID, Owner: st.Owner, ProvisioningSHA256: digest}); err != nil {
			return edgeproto.Account{}, err
		}
		owner := &domain.Member{DisplayName: displayNameOf(edgeOwner), Role: domain.RoleSuperAdmin}
		if record {
			err = claims.ClaimFirstOwner(ctx, owner, identityOf(edgeOwner), store.FirstOwnerClaim{
				ServerID: serverID, Team: st.TeamID, StatementID: st.StatementID, ProvisioningSHA256: digest,
				IssuedAt: st.IssuedAt, NotAfter: st.NotAfter,
			})
		} else {
			err = ids.ClaimMember(ctx, owner, identityOf(edgeOwner))
		}
		if errors.Is(err, store.ErrConflict) {
			err = errHasMembers
		}
		if err != nil {
			return edgeproto.Account{}, fmt.Errorf("sshd: owner statement %s: %w", st.StatementID, err)
		}
		s.notifyDirectory()
		slog.Info("sshd: first owner set by owner statement", "member", owner.ID, "statement", st.StatementID,
			"team", st.TeamID, "provider", edgeOwner.Provider, "subject", edgeOwner.Subject)
		return edgeOwner, nil
	}
}

// finishFirstOwner checks that m, the member the use begun made, can be
// recorded as the owner the edge names.
func finishFirstOwner(begun edgeagent.FirstOwnerUse, m *domain.Member, edgeOwner edgeproto.Account) error {
	switch {
	case begun.Owner != edgeproto.AccountPrincipal(edgeOwner):
		return fmt.Errorf("sshd: owner statement %s made %s account %s this server's first member, but the edge now records %s account %s as its owner; nobody else was made a member or an owner",
			begun.StatementID, begun.Owner.Provider, begun.Owner.Subject, edgeOwner.Provider, edgeOwner.Subject)
	case m.Role != domain.RoleSuperAdmin:
		return fmt.Errorf("sshd: owner statement %s made %s account %s this server's first member, and it is %s there now, not a super admin; it was not recorded as the owner",
			begun.StatementID, begun.Owner.Provider, begun.Owner.Subject, m.Role)
	}
	slog.Info("sshd: first owner set by owner statement, finishing an earlier connection's", "member", m.ID, "statement", begun.StatementID,
		"provider", edgeOwner.Provider, "subject", edgeOwner.Subject)
	return nil
}
