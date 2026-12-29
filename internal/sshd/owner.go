package sshd

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerMethod(protocol.MethodServerOwnerTransfer, (*Server).serverOwnerTransfer)
}

// EdgeOwner is the edge agent's record of who owns this server at its
// edge.
type EdgeOwner interface {
	// TransferOwner records owner as the server's owner and reports it to
	// the edge. It refuses when the server has no owner: only a claim
	// code from the machine's console, or one server.edge.claimcode issued
	// to a super admin, gives it one.
	TransferOwner(owner edgeproto.Account) error
	// Owner returns the server's owner at its edge, nil when it has none.
	Owner() (*edgeproto.Account, error)
	// Origin is the edge's https origin.
	Origin() string
	// Connected reports whether the control connection to the edge is up.
	Connected() bool
	// EdgeVersion is the protocol version of the control connection, 0
	// while there is none. Below edgeproto.VersionHTTP the edge forwards
	// no connector requests.
	EdgeVersion() int
	// RelayOrigins are the relay origins of the edge the connector takes
	// requests at, Origin among them.
	RelayOrigins() []string
	// EdgeKey is the key of the edge the control connection is
	// enrolled with, nil while there is none.
	EdgeKey() ed25519.PublicKey
	// EdgeState is the edge's last reported state for this server,
	// edgeproto.StateClaimed or StateUnclaimed, empty until it answers.
	EdgeState() string
	// Notices are the notices the edge holding the pinned key signed at
	// the server's latest enrollment, verified.
	Notices() (edgeagent.StoredNotices, error)
	// IssueClaimCode replaces any claim code with a fresh one whose
	// claim binds the claiming account to the existing admin member
	// admin, issued from device, empty when the caller holds no edge
	// device.
	IssueClaimCode(admin domain.MemberID, device domain.DeviceID) (code string, expires time.Time, err error)
	// ConnectorOrigins are the relay origins a connector can be added at
	// now: those the live control connection announced at
	// edgeproto.VersionRelayOrigin or later while the edge reports the
	// server claimed, read as one snapshot; none otherwise.
	ConnectorOrigins() []string
}

// SetEdgeOwner connects the edge agent that records ownership. Call it
// before Serve.
func (s *Server) SetEdgeOwner(o EdgeOwner) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.edgeOwner = o
}

func (s *Server) currentEdgeOwner() EdgeOwner {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.edgeOwner
}

// serverOwnerTransfer lets a super admin make an admin or super admin,
// through one of their edge identities, the server's owner at its edge.
// It never creates an admin and never changes a role.
func (s *Server) serverOwnerTransfer(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodServerOwnerTransfer
	if perr := s.requireSuperAdmin(ctx, member, method); perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.ServerOwnerTransferParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.MemberID == "" {
		return nil, invalidParams("member_id is required")
	}
	owner := s.currentEdgeOwner()
	if owner == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": this server is not enrolled with an edge (edge-url is empty)"}
	}
	ids, perr := s.rpcIdentityStore()
	if perr != nil {
		return nil, perr
	}
	// No registerMu here: a claim holds the edge state lock that
	// TransferOwner takes while it waits for registerMu. A role change or
	// removal that lands after these checks has the effect it would have
	// landing just after the transfer.
	target, err := s.cfg.Store.GetMember(ctx, domain.MemberID(p.MemberID))
	if err != nil {
		return nil, rpcError(err)
	}
	if !target.Role.Admin() {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			"%s: ownership goes to an admin or a super admin, and %s is %s; a super admin changes their role first with member.role", method, target.ID, target.Role)}
	}
	all, err := ids.ListIdentities(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	var matched []*domain.Identity
	var names, others []string
	for _, id := range all {
		if id.Member != target.ID {
			continue
		}
		if id.Provider != edgeproto.ProviderGitHub {
			others = append(others, id.Provider+":"+id.Subject)
			continue
		}
		matched = append(matched, id)
		names = append(names, id.Provider+":"+id.Subject)
	}
	switch {
	case len(matched) == 0 && len(others) == 0:
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			"%s: %s has no edge identity; they link one with member.identity.link first", method, target.ID)}
	case len(matched) == 0:
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			"%s: %s has no GitHub identity, only %s, which cannot sign in at an edge; they link a GitHub account with member.identity.link first",
			method, target.ID, strings.Join(others, ", "))}
	case len(matched) > 1:
		return nil, invalidParams(fmt.Sprintf("%s has the GitHub identities %s and ownership goes to one; remove the others with member.identity.remove",
			target.ID, strings.Join(names, ", ")))
	}
	id := matched[0]
	account := edgeproto.Account{Provider: id.Provider, Subject: id.Subject, Email: id.Email, Login: id.Login}
	if err := owner.TransferOwner(account); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": " + err.Error()}
	}
	slog.Info("sshd: ownership transferred at the edge", "actor", member, "member", target.ID,
		"provider", id.Provider, "subject", id.Subject)
	return protocol.ServerOwnerTransferResult{MemberID: string(target.ID), Provider: id.Provider,
		Subject: id.Subject, Login: id.Login, Email: id.Email}, nil
}
