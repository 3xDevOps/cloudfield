package edgeagent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// errProvisioned refuses a claim code on a server a program made.
var errProvisioned = errors.New("this server takes its owner from its provisioning file, not from a claim code")

// firstOwnerOpen reports whether this server takes its first owner from
// an owner statement and has taken none yet, with the use an earlier
// enrollment began and did not finish.
func (a *Agent) firstOwnerOpen() (bool, *FirstOwnerUse, error) {
	if a.cfg.FirstOwner == nil {
		return false, nil, nil
	}
	return a.state.firstOwnerOpen()
}

func (a *Agent) firstOwnerRefused() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.firstOwnerRefusal
}

// takeFirstOwner gives a server a program made, which has taken no first
// owner, the owner its owner statement and the edge's record both name.
// A refusal makes nobody a member or an owner and is not an error of the
// connection: the edge keeps its record, no claim code can stand in, and
// the next enrollment tries again. A first member whose record as the
// owner failed is not a refusal: it ends the connection with that error,
// and the next enrollment finishes it.
func (a *Agent) takeFirstOwner(ctx context.Context, s *session, ready edgeproto.Ready, begun *FirstOwnerUse) error {
	owner, refusal, err := a.firstOwner(ctx, ready, begun)
	a.mu.Lock()
	a.firstOwnerRefusal = ""
	if refusal != nil {
		a.firstOwnerRefusal = refusal.Error()
	}
	a.mu.Unlock()
	switch {
	case refusal != nil:
		slog.Error("edge: this server has no owner: its owner statement was not taken; it is checked again at the next connection to the edge",
			"edge", a.origin, "server_id", a.serverID, "error", refusal)
		return nil
	case err != nil:
		return err
	}
	slog.Info("edge: owner taken from the owner statement", "edge", a.origin, "provider", owner.Provider, "subject", owner.Subject)
	return s.send(edgeproto.OwnerTransferred{ID: edgeproto.NewConnID(), Owner: edgeproto.AccountPrincipal(owner)})
}

// firstOwner returns the owner it recorded, or why the statement was not
// taken, or the failure to record the first member as the owner.
func (a *Agent) firstOwner(ctx context.Context, ready edgeproto.Ready, begun *FirstOwnerUse) (owner edgeproto.Account, refusal, err error) {
	switch {
	case ready.State != edgeproto.StateClaimed:
		return owner, fmt.Errorf("%s has no claimed record of server %s; its record is written before the server first connects", a.origin, a.serverID), nil
	case ready.Owner == nil:
		return owner, fmt.Errorf("%s named no owner for server %s: its record of the server is not from a signed order or has no owner, or the edge is of a release that names none", a.origin, a.serverID), nil
	}
	owner, refusal = a.cfg.FirstOwner(ctx, *ready.Owner, begun, a.state.beginFirstOwner)
	if refusal != nil {
		return owner, refusal, nil
	}
	if err = a.state.finishFirstOwner(owner); err != nil {
		return owner, nil, fmt.Errorf("edge: %s account %s is this server's first member, but recording it as the owner failed; the next connection to the edge finishes it: %w",
			owner.Provider, owner.Subject, err)
	}
	return owner, nil, nil
}
