package edgeagent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// errProvisioned refuses a claim code on a server a program made.
var errProvisioned = errors.New("this server takes its owner from its provisioning file, not from a claim code")

// provisionedOwner reports whether this server takes its first owner from
// an owner statement and has no owner yet.
func (a *Agent) provisionedOwner() (bool, error) {
	if a.cfg.FirstOwner == nil {
		return false, nil
	}
	owner, err := a.state.Owner()
	return owner == nil, err
}

// takeFirstOwner gives a server a program made, which has no owner, the
// owner its owner statement and the edge's record both name. A refusal
// leaves the server without an owner and is not an error of the
// connection: the edge keeps its record, no claim code can stand in, and
// the next enrollment tries again.
func (a *Agent) takeFirstOwner(ctx context.Context, s *session, ready edgeproto.Ready) error {
	owner, err := a.firstOwner(ctx, ready)
	a.mu.Lock()
	a.firstOwnerRefusal = ""
	if err != nil {
		a.firstOwnerRefusal = err.Error()
	}
	a.mu.Unlock()
	if err != nil {
		slog.Error("edge: this server has no owner: its owner statement was not taken; it is checked again at the next connection to the edge",
			"edge", a.origin, "server_id", a.serverID, "error", err)
		return nil
	}
	slog.Info("edge: owner taken from the owner statement", "edge", a.origin, "provider", owner.Provider, "subject", owner.Subject)
	return s.send(edgeproto.OwnerTransferred{ID: edgeproto.NewConnID(), Owner: edgeproto.AccountPrincipal(owner)})
}

func (a *Agent) firstOwner(ctx context.Context, ready edgeproto.Ready) (edgeproto.Account, error) {
	switch {
	case ready.State != edgeproto.StateClaimed:
		return edgeproto.Account{}, fmt.Errorf("%s has no claimed record of server %s; its record is written before the server first connects", a.origin, a.serverID)
	case ready.Owner == nil:
		return edgeproto.Account{}, fmt.Errorf("%s named no owner for server %s: its record has none, or the edge is of a release that names none", a.origin, a.serverID)
	}
	owner, err := a.cfg.FirstOwner(ctx, *ready.Owner)
	if err != nil {
		return edgeproto.Account{}, err
	}
	return owner, a.state.setFirstOwner(owner)
}
