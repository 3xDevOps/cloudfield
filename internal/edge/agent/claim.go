package edgeagent

import (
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
// Ready offered to confirm claims is asked to on opened, and the owner is
// recorded and the code destroyed only when the edge answers there that
// it stored the claim. An older edge is not asked, and the owner is
// recorded once the report is written on the live control connection,
// which may have replaced opened: a claim the edge never heard of would
// leave the edge unclaimed, and the server would forget the owner at its
// next enrollment.
func (a *Agent) claimAttempt(opened *session, grant edgeproto.Grant) func(code string, claim func(admin string) error) error {
	return func(code string, claim func(admin string) error) error {
		confirm := opened.confirmsClaims
		var confirmConn string
		if confirm {
			confirmConn = grant.ConnID
		}
		var reports uint64
		err := a.state.attemptClaim(code, grant.Account, opened.edgeKey, time.Now(), confirmConn, func(admin string) error {
			if err := claim(admin); err != nil {
				return admissionRefused{err}
			}
			if confirm {
				return nil
			}
			s, r, err := a.liveSession()
			if err != nil {
				return err
			}
			reports = r
			return s.send(edgeproto.Claimed{ConnID: grant.ConnID, Owner: edgeproto.AccountPrincipal(grant.Account)})
		})
		if err == nil && confirm {
			// No code is issued while the claim waits, so the record still
			// holds the code it reserved.
			var rec ClaimCode
			if rec, _, err = a.state.ClaimCode(); err == nil {
				err = a.confirmClaim(opened, grant, rec.ReservedHash)
			}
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

// admissionRefused is why the server did not admit a claimant: nothing
// was reported to the edge.
type admissionRefused struct{ err error }

func (e admissionRefused) Error() string { return e.err.Error() }

func (e admissionRefused) Unwrap() error { return e.err }

// claimRerun ends the refusal of a claim whose answer was lost, once the
// edge has applied what the server's next control connection told it.
const claimRerun = "The claim was not confirmed; run the same command again."

// claimNotReconnected ends it when the server has not connected to the
// edge again within the claim's wait.
const claimNotReconnected = "The claim was not confirmed, and the server has not connected to the edge again yet; " +
	"the same command claims with this code once `cloudfield-server edge status` on the server shows it connected."

// errClaimDropped is why a claim the claim record no longer holds, with
// the pin unchanged, records no owner.
var errClaimDropped = errors.New("the claim no longer waits for the edge: `cloudfield-server edge leave` ran, " +
	"the owner removed this server at the edge, or a new claim code was issued, which cancels the code; no owner is recorded")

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

// confirmClaim reports the claim on grant's connection, waiting for the
// edge s is enrolled with, on s, and applies the edge's answer. The edge
// answers only on the control connection that carried the report, and
// only while it is the server's current one, so the claim waits for s
// alone: once s is no longer live, or no answer came within
// handshakeTimeout, the answer is lost, and s is closed.
func (a *Agent) confirmClaim(s *session, grant edgeproto.Grant, hash string) error {
	answer := s.awaitClaim(grant.ConnID)
	var lost error
	live, changed := a.watchLive()
	if live != s {
		lost = errors.New("the control connection the claim came through ended before the server reported the claim to the edge")
	} else if err := s.send(edgeproto.Claimed{ConnID: grant.ConnID, Owner: edgeproto.AccountPrincipal(grant.Account), Confirm: true}); err != nil {
		lost = fmt.Errorf("the claim's report to the edge failed: %w", err)
	} else {
		timeout := time.NewTimer(handshakeTimeout)
		defer timeout.Stop()
		select {
		case r := <-answer:
			return a.claimAnswered(s, grant, hash, r)
		case <-changed:
			lost = fmt.Errorf("the control connection that carried the claim's report to the edge ended before the edge answered: %w", s.endCause())
		case <-timeout.C:
			lost = fmt.Errorf("the edge did not answer the claim within %s, so the server reconnects to it", handshakeTimeout)
		}
	}
	_ = s.c.CloseNow()
	s.stopAwaitingClaim(grant.ConnID)
	select {
	case r := <-answer:
		return a.claimAnswered(s, grant, hash, r)
	default:
	}
	return a.claimLost(s, grant, hash, lost)
}

// claimAnswered applies r, the answer of the edge s is enrolled with, to
// the claim on grant's connection. When the edge recorded the claim and
// the server cannot record its owner, s is closed: the next connection
// tells the edge the server is ownerless.
func (a *Agent) claimAnswered(s *session, grant edgeproto.Grant, hash string, r edgeproto.ClaimResult) error {
	a.mu.Lock()
	reports := a.edgeReports
	a.mu.Unlock()
	applied, refused, err := a.state.resolvePending(s.edgeKey, r)
	switch {
	case err != nil && r.Error == "":
		_ = s.c.CloseNow()
		return a.claimLost(s, grant, hash, fmt.Errorf("the edge recorded the claim, and the server failed to record its owner: %w", err))
	case err != nil:
		return fmt.Errorf("apply the edge's answer to the claim on %s: %w", r.ConnID, err)
	case !applied:
		return a.claimLost(s, grant, hash, fmt.Errorf("the edge answered the claim for %s account %s, not for the claim waiting", r.Owner.Provider, r.Owner.Subject))
	case refused != nil:
		return refused
	}
	// A state recorded since reports, as by an Unenroll, is newer than
	// this claim.
	if err := a.setClaimed(reports); err != nil {
		slog.Warn("edge: write edge state after claim", "conn", r.ConnID, "error", err)
	}
	return nil
}

// claimLost stops the claim on grant's connection, which waited for the
// edge s is enrolled with and whose answer is lost, and returns why it
// records no owner and what the claimant does next. An edge that stored
// the claim refuses a claim connection to a server it records an owner
// for until the server's next connection tells it the server is
// ownerless, so the claimant is told to run the same command again only
// once a later connection's edge applied what reconcile sent it; the
// claim waits up to retryWait for that.
func (a *Agent) claimLost(s *session, grant edgeproto.Grant, hash string, lost error) error {
	if _, err := a.state.removePendingIf(s.edgeKey, grant.ConnID); err != nil {
		return err
	}
	owner := edgeproto.AccountPrincipal(grant.Account)
	if err := a.cannotRerun(s.edgeKey, owner, hash, lost); err != nil {
		return err
	}
	reconciled := a.reconciledAfter(s)
	if err := a.cannotRerun(s.edgeKey, owner, hash, lost); err != nil {
		return err
	}
	next := claimRerun
	if !reconciled {
		next = claimNotReconnected
	}
	return fmt.Errorf("%w; no owner is recorded, and the claim code stays reserved for this account. %s", lost, next)
}

// cannotRerun returns why the claim by owner through the edge holding
// key, whose answer was lost, cannot run again with its code, whose hash
// is hash: the server has an owner, the claim record no longer reserves
// that code for it, the code is used up or expired, or another claim with
// it waits for the edge. It returns nil when the claim can run again.
func (a *Agent) cannotRerun(key ed25519.PublicKey, owner edgeproto.Principal, hash string, lost error) error {
	if err := a.state.checkPinned(key); err != nil {
		return err
	}
	o, err := a.state.Owner()
	if err != nil {
		return err
	}
	if o != nil {
		return fmt.Errorf("%w; the server has since been claimed by %s account %s", lost, o.Provider, o.Subject)
	}
	c, ok, err := a.state.ClaimCode()
	switch {
	case err != nil:
		return err
	case !ok || c.Claimant == nil || *c.Claimant != owner || !c.ClaimantKey.Equal(key):
		return a.dropped(key)
	case !c.Usable(time.Now()):
		return fmt.Errorf("%w; no owner is recorded, and the claim code has no attempts left or has expired, so the same command cannot claim with it; "+
			"claim with a new code from `sudo cloudfield-server edge claim-code --admin <member id>`", lost)
	case c.ReservedHash != hash:
		return a.dropped(key)
	case c.waiting(key) != nil:
		return fmt.Errorf("%w; no owner is recorded, and another claim with this code waits for the edge to confirm it", lost)
	}
	return nil
}

// reconciledAfter waits, up to retryWait, for a control connection that
// replaced lost and whose edge answered the ping reconcile sent after it
// reconciled the owner, and reports whether one did. It returns false
// when the server stops first.
func (a *Agent) reconciledAfter(lost *session) bool {
	a.mu.Lock()
	run := a.runCtx
	a.mu.Unlock()
	var stopping <-chan struct{}
	if run != nil {
		stopping = run.Done()
	}
	timeout := time.NewTimer(a.retryWait)
	defer timeout.Stop()
	for {
		live, changed := a.watchLive()
		var settled <-chan struct{}
		if live != nil && live != lost {
			settled = live.settled
		}
		select {
		case <-settled:
			return true
		case <-changed:
		case <-timeout.C:
			return false
		case <-stopping:
			return false
		}
	}
}

// dropLostClaim stops a claim this server left waiting for the edge s is
// enrolled with, as a connection that ended or a process that stopped
// leaves it: that claim's answer is lost, and the claimant runs the same
// command again.
func (a *Agent) dropLostClaim(s *session) error {
	p, err := a.state.waitingFor(s.edgeKey)
	if err != nil || p == nil {
		return err
	}
	slog.Warn("edge: the edge's answer to a claim was lost; the claimant runs the same command again",
		"edge", a.origin, "conn", p.ConnID, "owner_provider", p.Owner.Provider, "owner_subject", p.Owner.Subject)
	return a.state.dropLeftClaim(s.edgeKey, p.ConnID)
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

// dropLeftClaim stops the claim on connID waiting for the edge holding
// key, keeping the code reserved for its account. An owner recorded
// beside it is what a crash left after the edge confirmed the claim: the
// code is then destroyed, as the confirmation would have.
func (s *State) dropLeftClaim(key ed25519.PublicKey, connID string) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	c, _, err := s.ClaimCode()
	if p := c.waiting(key); err != nil || p == nil || p.ConnID != connID {
		return err
	}
	owned, err := s.read(keyDirFile(key, ownerFile), &edgeproto.Account{})
	switch {
	case err != nil:
		return err
	case owned:
		return s.remove(claimFile)
	}
	c.Pending = nil
	return s.write(claimFile, c)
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
// holding key and, when all is set or a claim used the code, the claim
// record with its code: the edge may have recorded that claim before its
// answer was lost, and an answer applied at the same time records
// nothing after them.
func (s *State) forgetClaim(key ed25519.PublicKey, all bool) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	c, _, err := s.ClaimCode()
	if err != nil {
		return err
	}
	err = s.remove(keyDirFile(key, ownerFile))
	if all || c.Claimant != nil {
		err = errors.Join(err, s.remove(claimFile))
	}
	return err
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

// awaitClaim registers the claim on connID as waiting for the edge's
// answer on s.
func (s *session) awaitClaim(connID string) <-chan edgeproto.ClaimResult {
	answer := make(chan edgeproto.ClaimResult, 1)
	s.mu.Lock()
	s.claims[connID] = answer
	s.mu.Unlock()
	return answer
}

func (s *session) stopAwaitingClaim(connID string) {
	s.mu.Lock()
	delete(s.claims, connID)
	s.mu.Unlock()
}

// claimAnswerArrived hands r to the claim waiting for it, the first
// answer only. An answer no claim waits for, a late one, is logged.
func (s *session) claimAnswerArrived(r edgeproto.ClaimResult) {
	s.mu.Lock()
	answer := s.claims[r.ConnID]
	delete(s.claims, r.ConnID)
	s.mu.Unlock()
	if answer == nil {
		slog.Info("edge: answer to a claim that no longer waits", "conn", r.ConnID,
			"owner_provider", r.Owner.Provider, "owner_subject", r.Owner.Subject, "error", r.Error)
		return
	}
	answer <- r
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
