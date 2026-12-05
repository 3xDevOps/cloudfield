package edgeagent

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// claimAttempt checks a claim code the client of the claim connection
// grant presented inside SSH; opened is the control connection the
// grant came on. The grant names the account; the code, which only this
// server can check and the edge never sees, authorizes it. The claim is
// bound to opened's edge key, which must still be pinned. An edge whose
// Ready offered to confirm claims is asked to: the claim waits in the
// claim record, which needs no live control connection, and the owner is
// recorded and the code destroyed only when the edge answers that it
// stored the claim. An older edge is not asked, and the owner is recorded
// once the report is written on the live control connection, which may
// have replaced opened: a claim the edge never heard of would leave the
// edge unclaimed, and the server would forget the owner at its next
// enrollment.
func (a *Agent) claimAttempt(opened *session, grant edgeproto.Grant) func(code string, claim func(admin string) error) error {
	return func(code string, claim func(admin string) error) error {
		confirm := opened.confirmsClaims
		var answer <-chan error
		var confirmConn string
		if confirm {
			confirmConn = grant.ConnID
			answer = a.awaitClaim(grant.ConnID)
			defer a.stopAwaitingClaim(grant.ConnID)
		}
		var reports uint64
		err := a.state.attemptClaim(code, grant.Account, opened.edgeKey, time.Now(), confirmConn, func(admin string) error {
			if err := claim(admin); err != nil || confirm {
				return err
			}
			s, r, err := a.liveSession()
			if err != nil {
				return err
			}
			reports = r
			return s.send(edgeproto.Claimed{ConnID: grant.ConnID, Owner: edgeproto.AccountPrincipal(grant.Account)})
		})
		if err == nil && confirm {
			err = a.confirmClaim(opened.edgeKey, answer, grant)
		}
		if err != nil {
			slog.Warn("edge: refused claim", "conn", grant.ConnID, "error", err)
			return err
		}
		if !confirm {
			// The claim is already recorded, so a failed write of the
			// advisory edge state is logged, not returned.
			if err := a.setClaimed(reports); err != nil {
				slog.Warn("edge: write edge state after claim", "conn", grant.ConnID, "error", err)
			}
		}
		slog.Info("edge: server claimed", "conn", grant.ConnID,
			"provider", grant.Account.Provider, "subject", grant.Account.Subject, "device", grant.DeviceID)
		return nil
	}
}

// awaitClaim registers a wait for the edge's answer to the claim on
// connID; settleClaim sends the outcome.
func (a *Agent) awaitClaim(connID string) <-chan error {
	answer := make(chan error, 1)
	a.mu.Lock()
	a.claimWaits[connID] = answer
	a.mu.Unlock()
	return answer
}

func (a *Agent) stopAwaitingClaim(connID string) {
	a.mu.Lock()
	delete(a.claimWaits, connID)
	a.mu.Unlock()
}

// settleClaim hands outcome to the claim on connID waiting in this
// process, if any. The first outcome wins.
func (a *Agent) settleClaim(connID string, outcome error) {
	a.mu.Lock()
	answer := a.claimWaits[connID]
	a.mu.Unlock()
	if answer == nil {
		return
	}
	select {
	case answer <- outcome:
	default:
	}
}

// errNoConfirm drops a claim waiting for an edge that no longer confirms
// claims.
var errNoConfirm = errors.New("the edge no longer confirms claims, as after it was rolled back, so the claim waiting for it is dropped; " +
	"claim again with the same code while it is valid")

// errClaimDropped is why a claim the claim record no longer holds, with
// the pin unchanged, records no owner.
var errClaimDropped = errors.New("the claim no longer waits for the edge: `cloudfield-server edge leave` ran, " +
	"or the owner removed this server at the edge, which cancels the claim code; no owner is recorded")

// dropped is why the claim through the edge holding key, which the claim
// record no longer holds, records no owner.
func (a *Agent) dropped(key ed25519.PublicKey) error {
	cur, err := a.state.PinnedKey()
	if err != nil {
		return err
	}
	if !cur.Equal(key) {
		return pinMoved(key, cur)
	}
	return errClaimDropped
}

// confirmClaim reports the claim on grant's connection, pending for the
// edge holding key, on each live control connection that has not carried
// it while the claim record holds it, and waits for the edge's answer.
// One deadline, handshakeTimeout from now, bounds the reports and the
// wait. The claim outlives the wait: the server reports it again on each
// new connection and every directoryRefresh, and it then completes or is
// refused without the claimant. A live connection to an edge with
// another key, or one that does not confirm claims, drops it.
func (a *Agent) confirmClaim(key ed25519.PublicKey, answer <-chan error, grant edgeproto.Grant) error {
	deadline := time.Now().Add(handshakeTimeout)
	timeout := time.NewTimer(handshakeTimeout)
	defer timeout.Stop()
	report := edgeproto.Claimed{ConnID: grant.ConnID, Owner: edgeproto.AccountPrincipal(grant.Account), Confirm: true}
	var sent *session
	for {
		select {
		case err := <-answer:
			return err
		default:
		}
		s, changed := a.watchLive()
		held, err := a.state.holds(key, grant.ConnID)
		if err != nil {
			return err
		}
		switch {
		case s == nil || s == sent || !held:
			// Without the record's claim, the answer that settled it is on
			// the way, or the claim was dropped.
		case !s.edgeKey.Equal(key) || !s.confirmsClaims:
			why := errNoConfirm
			if !s.edgeKey.Equal(key) {
				why = pinMoved(key, s.edgeKey)
			}
			removed, err := a.state.removePendingIf(key, grant.ConnID)
			if err != nil {
				return err
			}
			if removed {
				return why
			}
			sent = s
		default:
			sent = s
			if err := s.sendBy(deadline, report); err != nil {
				slog.Info("edge: claim not reported yet; the next connection reports it", "conn", grant.ConnID, "error", err)
			}
		}
		select {
		case err := <-answer:
			return err
		case <-changed:
		case <-timeout.C:
			held, err := a.state.holds(key, grant.ConnID)
			if err != nil {
				return err
			}
			if !held {
				return a.dropped(key)
			}
			return fmt.Errorf("the edge has not confirmed the claim within %s; the server reports it again as it reconnects and every %s. "+
				"Check with `cloudfield link %s` in a minute", handshakeTimeout, a.directoryRefresh, a.serverID)
		}
	}
}

// reportPending reports the claim waiting for the edge s is enrolled
// with, when there is one, that edge's key is still pinned, and it
// confirms claims.
func (a *Agent) reportPending(s *session) error {
	if !s.confirmsClaims {
		return nil
	}
	p, err := a.state.waitingFor(s.edgeKey)
	if err != nil || p == nil {
		return err
	}
	return s.send(edgeproto.Claimed{ConnID: p.ConnID, Owner: edgeproto.AccountPrincipal(p.Owner), Confirm: true})
}

// replayPending reports a pending claim on s again every
// directoryRefresh, whatever else s sends: its answer may have been lost,
// or another server process wrote it after s enrolled.
func (a *Agent) replayPending(ctx context.Context, s *session) {
	t := time.NewTicker(a.directoryRefresh)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := a.reportPending(s); err != nil && ctx.Err() == nil {
				slog.Error("edge: report the pending claim", "error", err)
			}
		}
	}
}

// resolveClaims applies the edge's answers to claims, which serve queues
// on s.claimResults, under the state lock and off the read loop: a
// transfer holds that lock while it waits for the read loop to hand it
// its answer. A failed apply is logged; the server reports the claim
// again every directoryRefresh, and the edge answers again.
func (a *Agent) resolveClaims(ctx context.Context, s *session) {
	for {
		select {
		case <-ctx.Done():
			return
		case r := <-s.claimResults:
			if err := a.claimAnswered(s, r); err != nil && ctx.Err() == nil {
				slog.Error("edge: "+err.Error(), "conn", r.ConnID)
			}
		}
	}
}

// claimAnswered applies r, the answer of the edge s is enrolled with, to
// the claim pending for it, and hands the outcome to the claim waiting
// for it. An answer to a claim that is not pending, such as a repeat,
// changes nothing; a claim waiting for it here is told why it was
// dropped.
func (a *Agent) claimAnswered(s *session, r edgeproto.ClaimResult) error {
	applied, refused, err := a.state.resolvePending(s.edgeKey, r)
	if err != nil {
		return fmt.Errorf("apply the edge's answer to the claim on %s: %w", r.ConnID, err)
	}
	if !applied {
		slog.Info("edge: answer to a claim that is not pending", "conn", r.ConnID,
			"owner_provider", r.Owner.Provider, "owner_subject", r.Owner.Subject, "error", r.Error)
		held, err := a.state.holds(s.edgeKey, r.ConnID)
		if err == nil && !held {
			a.settleClaim(r.ConnID, a.dropped(s.edgeKey))
		}
		return err
	}
	if refused != nil {
		slog.Warn("edge: "+refused.Error(), "conn", r.ConnID)
	} else if err := a.setEdgeState(edgeproto.StateClaimed); err != nil {
		slog.Warn("edge: write edge state after claim", "conn", r.ConnID, "error", err)
	}
	a.settleClaim(r.ConnID, refused)
	return nil
}

// PendingClaim is a claim this server admitted on claim connection ConnID
// for Owner, through the edge holding EdgeKey, and reported, from Since,
// to that edge, which confirms claims. The claim record holds it, so the
// code stays reserved and the owner unrecorded until the edge answers.
// It is written before the claimant is admitted, and Admitted is set once
// they are: one without it is what a crash during admission left, and
// nothing reports it.
type PendingClaim struct {
	ConnID   string            `json:"conn_id"`
	Owner    edgeproto.Account `json:"owner"`
	Since    time.Time         `json:"since"`
	EdgeKey  ed25519.PublicKey `json:"edge_key"`
	Admitted bool              `json:"admitted,omitempty"`
}

// waiting returns c's claim that waits for the edge holding key, nil
// when there is none.
func (c ClaimCode) waiting(key ed25519.PublicKey) *PendingClaim {
	if c.Pending == nil || !c.Pending.Admitted || !c.Pending.EdgeKey.Equal(key) {
		return nil
	}
	return c.Pending
}

// errClaimPending refuses a claim while another waits for the edge.
var errClaimPending = errors.New("a claim of this server waits for the edge to confirm it; retry in a minute")

// pinMoved is why a claim through the edge holding key is refused once
// `edge trust` pinned pinned in its place.
func pinMoved(key, pinned ed25519.PublicKey) error {
	if pinned == nil {
		return fmt.Errorf("no edge key is pinned any more, so the claim through the edge holding %s is not recorded", edgeproto.EdgeKeyFingerprint(key))
	}
	return fmt.Errorf("the pinned edge key is now %s, not %s, the key of the edge this claim came through (`cloudfield-server edge trust` changed it, "+
		"which cancels the claim code), so the claim is not recorded; claim again with a new code from `sudo cloudfield-server edge claim-code` "+
		"once the server is connected to the edge holding the pinned key",
		edgeproto.EdgeKeyFingerprint(pinned), edgeproto.EdgeKeyFingerprint(key))
}

// checkPinned refuses unless key is the pinned edge key.
func (s *State) checkPinned(key ed25519.PublicKey) error {
	cur, err := s.PinnedKey()
	if err != nil {
		return err
	}
	if !cur.Equal(key) {
		return pinMoved(key, cur)
	}
	return nil
}

// PendingClaim returns the claim waiting for the edge holding the pinned
// key, nil when there is none.
func (s *State) PendingClaim() (*PendingClaim, error) {
	key, err := s.PinnedKey()
	if err != nil || key == nil {
		return nil, err
	}
	return s.waitingFor(key)
}

// waitingFor returns the claim waiting for the edge holding key, nil when
// there is none or key is no longer pinned.
func (s *State) waitingFor(key ed25519.PublicKey) (*PendingClaim, error) {
	cur, err := s.PinnedKey()
	if err != nil || !cur.Equal(key) {
		return nil, err
	}
	c, _, err := s.ClaimCode()
	if err != nil {
		return nil, err
	}
	return c.waiting(key), nil
}

// holds reports whether the claim on connID waits for the edge holding
// key.
func (s *State) holds(key ed25519.PublicKey, connID string) (bool, error) {
	p, err := s.waitingFor(key)
	return p != nil && p.ConnID == connID, err
}

// removePendingIf forgets the claim on connID waiting for the edge
// holding key, keeping the code reserved for its account, and reports
// whether it still waited.
func (s *State) removePendingIf(key ed25519.PublicKey, connID string) (bool, error) {
	unlock, err := s.lock()
	if err != nil {
		return false, err
	}
	defer unlock()
	c, _, err := s.ClaimCode()
	if err != nil || c.Pending == nil || !c.Pending.EdgeKey.Equal(key) || c.Pending.ConnID != connID {
		return false, err
	}
	c.Pending = nil
	return true, s.write(claimFile, c)
}

// resolvePending applies r, the answer of the edge holding key to the
// claim pending for it, under the state lock. On success it records the
// owner, unless one is recorded already, then removes the claim record
// with the code, so a crash between
// them leaves the claim pending beside its owner. A refusal, or a success
// after a pin of another key, forgets that owner when one is left beside
// the claim, then the claim, and returns why in refused; the code keeps
// its spent attempt and its account. An answer for another claim than
// the one pending changes nothing and returns false.
func (s *State) resolvePending(key ed25519.PublicKey, r edgeproto.ClaimResult) (applied bool, refused, err error) {
	unlock, err := s.lock()
	if err != nil {
		return false, nil, err
	}
	defer unlock()
	c, _, err := s.ClaimCode()
	p := c.waiting(key)
	if err != nil || p == nil || p.ConnID != r.ConnID || edgeproto.AccountPrincipal(p.Owner) != r.Owner {
		return false, nil, err
	}
	cur, err := s.PinnedKey()
	switch {
	case err != nil:
		return true, nil, err
	case r.Error != "":
		refused = fmt.Errorf("the edge did not record the claim: %s. The server stays unclaimed; claim again with the same code while it is valid, "+
			"otherwise with a new one from `sudo cloudfield-server edge claim-code --admin <member id>`", r.Error)
	case !cur.Equal(key):
		refused = pinMoved(key, cur)
	}
	ownerName := keyDirFile(key, ownerFile)
	var owner edgeproto.Account
	hasOwner, err := s.read(ownerName, &owner)
	if err != nil {
		return true, refused, err
	}
	if refused == nil {
		// An owner a transfer recorded after a crash left this claim
		// pending is newer than the claim.
		if !hasOwner {
			if err = s.write(ownerName, p.Owner); err != nil {
				return true, nil, err
			}
		}
		return true, nil, s.remove(claimFile)
	}
	if hasOwner && edgeproto.AccountPrincipal(owner) == r.Owner {
		if err = s.remove(ownerName); err != nil {
			return true, refused, err
		}
	}
	c.Pending = nil
	return true, refused, s.write(claimFile, c)
}

// forgetClaim forgets, under the state lock, the owner at the edge
// holding key and, when all is set or a claim waits for that edge, the
// claim record with its code: an answer to that claim applied at the
// same time records nothing after them. It returns the claim that waited.
func (s *State) forgetClaim(key ed25519.PublicKey, all bool) (*PendingClaim, error) {
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	c, _, err := s.ClaimCode()
	if err != nil {
		return nil, err
	}
	p := c.waiting(key)
	err = s.remove(keyDirFile(key, ownerFile))
	if all || p != nil {
		err = errors.Join(err, s.remove(claimFile))
	}
	return p, err
}

// liveSession returns the enrolled control connection and the count of
// edge states recorded up to its enrollment.
func (a *Agent) liveSession() (*session, uint64, error) {
	a.mu.Lock()
	s, reports := a.live, a.edgeReports
	a.mu.Unlock()
	if s == nil {
		return nil, 0, fmt.Errorf("the server is not connected to %s; retry once `cloudfield-server edge status` shows it connected", a.origin)
	}
	return s, reports, nil
}

// TransferOwner records owner, an admin's edge identity, as this server's
// owner and reports it on the live control connection. It refuses a
// server that has no owner, which only a claim code from this host gives
// one, and keeps the previous owner unless the edge answers that it
// recorded the new one.
func (a *Agent) TransferOwner(owner edgeproto.Account) error {
	s, _, err := a.liveSession()
	if err != nil {
		return err
	}
	return a.state.transferOwner(a.origin, owner, func() error {
		return s.transfer(edgeproto.AccountPrincipal(owner))
	})
}

// IssueClaimCode replaces any claim code with a fresh one whose claim
// binds the claiming account to the existing admin member admin.
func (a *Agent) IssueClaimCode(admin domain.MemberID) (string, time.Time, error) {
	return a.state.IssueClaimCode(a.serverID, string(admin), time.Now())
}

// Owner returns this server's owner at the edge, nil when it has none.
func (a *Agent) Owner() (*edgeproto.Account, error) { return a.state.Owner() }

// Origin is the edge's https origin.
func (a *Agent) Origin() string { return a.origin }

// Connected reports whether the control connection is enrolled.
func (a *Agent) Connected() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.live != nil
}

// EdgeState is the edge's last reported state for this server,
// edgeproto.StateClaimed or StateUnclaimed, empty until it answers.
func (a *Agent) EdgeState() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.edgeState
}

// transfer reports owner as the new owner and waits for the edge's answer
// to this report.
func (s *session) transfer(owner edgeproto.Principal) error {
	id := edgeproto.NewConnID()
	answer := make(chan edgeproto.OwnerTransferResult, 1)
	s.mu.Lock()
	s.transfers[id] = answer
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.transfers, id)
		s.mu.Unlock()
	}()
	if err := s.send(edgeproto.OwnerTransferred{ID: id, Owner: owner}); err != nil {
		return err
	}
	timeout := time.NewTimer(handshakeTimeout)
	defer timeout.Stop()
	select {
	case r := <-answer:
		switch {
		case r.Owner != owner:
			return fmt.Errorf("the edge answered report %s for owner %s %s, not %s %s",
				id, r.Owner.Provider, r.Owner.Subject, owner.Provider, owner.Subject)
		case r.Error != "":
			return errors.New(r.Error)
		}
		return nil
	case <-timeout.C:
		return fmt.Errorf("no answer within %s", handshakeTimeout)
	}
}

// transferAnswered hands r to the transfer waiting for it. The answer to
// the owner reported at enrollment, and a late or repeated answer, has
// none.
func (s *session) transferAnswered(r edgeproto.OwnerTransferResult) {
	s.mu.Lock()
	answer := s.transfers[r.ID]
	delete(s.transfers, r.ID)
	s.mu.Unlock()
	if answer == nil {
		slog.Info("edge: answer to an ownership report no transfer waits for", "report", r.ID,
			"owner_provider", r.Owner.Provider, "owner_subject", r.Owner.Subject, "error", r.Error)
		return
	}
	answer <- r
}

// isMember reports whether owner is a member in the directory entries.
func isMember(entries []edgeproto.DirectoryEntry, owner edgeproto.Account) bool {
	for _, e := range entries {
		if e.Kind == edgeproto.EntryMember && e.Provider == owner.Provider && e.Subject == owner.Subject {
			return true
		}
	}
	return false
}

// disown forgets owner, whose identity left this server, and tells the
// edge the server is ownerless.
func (a *Agent) disown(s *session, owner edgeproto.Account) error {
	cleared, err := a.state.clearOwnerIf(owner)
	if err != nil || !cleared {
		return err
	}
	slog.Warn("edge: the owner's identity is no longer a member here; the server is ownerless until a code from `cloudfield-server edge claim-code` claims it",
		"edge", a.origin, "owner_provider", owner.Provider, "owner_subject", owner.Subject)
	return s.send(edgeproto.Ownerless{})
}
