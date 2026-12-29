package relay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// confirmSoon runs confirmClaim for m beside the control channel's
// reader, which keeps reading while the report waits for the server's
// turn. A registration has one report running: one that arrives
// meanwhile waits for it, and replaces any other waiting report, since a
// server repeats the report it waits on.
func (r *Relay) confirmSoon(reg *registration, m edgeproto.Claimed) {
	r.mu.Lock()
	if reg.confirming {
		reg.nextConfirm = &m
		r.mu.Unlock()
		return
	}
	reg.confirming = true
	r.mu.Unlock()
	go func() {
		for {
			r.confirmClaim(reg, m)
			r.mu.Lock()
			next := reg.nextConfirm
			reg.nextConfirm = nil
			if next == nil || reg.ctx.Err() != nil {
				reg.confirming = false
				r.mu.Unlock()
				return
			}
			r.mu.Unlock()
			m = *next
		}
	}()
}

// confirmClaim records, in the server's turn, the claim reg's server
// reported with Confirm set, and answers it with a ClaimResult. Only the
// server's current registration records: an older one answers nothing,
// and its server reports again on its next connection, which finds the
// grant kept. A report whose grant is gone, recorded before with its
// answer lost or dropped by a leave or a removal, records nothing and is
// answered from the server's row. One on a connection whose messages are
// not signed records nothing and keeps the grant. A failure to record or read closes the
// control channel and keeps the grant.
func (r *Relay) confirmClaim(reg *registration, m edgeproto.Claimed) {
	ctx, cancel := context.WithTimeout(reg.ctx, directoryTimeout)
	defer cancel()
	release, err := r.turn(ctx, reg.id)
	if err != nil {
		if reg.ctx.Err() == nil {
			reg.cancel(fmt.Errorf("relay: wait for the running enrollment, leave or removal of %s: %w", reg.id, err))
		}
		return
	}
	refusal, err := r.recordConfirmed(reg, m)
	release()
	if errors.Is(err, errReplaced) {
		return
	}
	if err != nil {
		slog.Error("relay: ownership report not recorded", "server", reg.id, "error", err)
		if !errors.As(err, new(signingWriteError)) && !errors.As(err, new(claimWriteError)) {
			err = reportRefused("internal error")
		}
		reg.cancel(err)
		return
	}
	res := edgeproto.ClaimResult{ConnID: m.ConnID, Owner: m.Owner}
	if refusal != nil {
		res.Error = refusal.Error()
	}
	if err := reg.send(res); err != nil {
		reg.cancel(err)
	}
}

// recordConfirmed is confirmClaim's part in the server's turn. It returns
// the refusal to answer, or errReplaced when reg is not the server's
// current registration.
func (r *Relay) recordConfirmed(reg *registration, m edgeproto.Claimed) (refusal, err error) {
	r.mu.Lock()
	current := r.servers[reg.id] == reg && reg.ctx.Err() == nil
	unsigned := unsignedLocked(reg)
	signs := reg.signing
	g, ok := r.claims[m.ConnID]
	if ok && g.serverID == reg.id && time.Now().After(g.expires) {
		delete(r.claims, m.ConnID)
		ok = false
	}
	r.mu.Unlock()
	switch {
	case !current:
		return nil, errReplaced
	case unsigned != "":
		return reportRefused("%s", unsigned), nil
	case ok && g.serverID != reg.id:
		return reportRefused("connection %s is not to this server", m.ConnID), nil
	case ok && m.Owner != edgeproto.AccountPrincipal(g.account):
		r.dropClaim(m.ConnID)
		return reportRefused("the owner is not the account connection %s was opened for", m.ConnID), nil
	}
	ctx, cancel := context.WithTimeout(r.ctx, directoryTimeout)
	defer cancel()
	if !ok {
		var owned bool
		if owned, err = r.dir.ClaimedBy(ctx, reg.id, m.Owner); err != nil {
			return nil, err
		}
		if !owned {
			return reportRefused("no claim grant remains for connection %s; the owner was not recorded", m.ConnID), nil
		}
		r.markClaimed(reg)
		if err = r.recordSigningInTurn(ctx, reg); err != nil {
			slog.Info("relay: control channel closed", "server", reg.id, "error", err)
			reg.cancel(err)
		}
		return nil, nil
	}
	err = r.dir.RecordClaim(ctx, reg.id, reg.name, reg.policy, g.account, reg.origin, reg.agentVersion, signs)
	var ref edgeproto.Refusal
	switch {
	case errors.As(err, &ref):
		r.dropClaim(m.ConnID)
		return reportRefused("%s", ref), nil
	case err != nil:
		return nil, claimWriteFailed(reg.id, err, signs)
	}
	r.dropClaim(m.ConnID)
	if signs {
		r.signingRecorded(reg)
	}
	r.markClaimed(reg)
	return nil, nil
}

func (r *Relay) dropClaim(connID string) {
	r.mu.Lock()
	delete(r.claims, connID)
	r.mu.Unlock()
}

// dropClaimsLocked forgets the claim connections serverID may still
// report, as it leaves the edge or its owner removes it, and closes its
// registration to new ones until it ends: a report that arrives later
// finds no grant, and no row to answer it from.
func (r *Relay) dropClaimsLocked(serverID string) {
	if reg := r.servers[serverID]; reg != nil {
		reg.claimsClosed = true
	}
	maps.DeleteFunc(r.claims, func(_ string, g claimGrant) bool { return g.serverID == serverID })
}
