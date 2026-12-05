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
// grant opened presented inside SSH. The grant names the account; the
// code, which only this server can check and the edge never sees,
// authorizes it.
//
// The claim goes to the live control connection as it runs, which may
// have replaced the one that opened the claim connection; with none, it
// is refused before anyone is admitted. When that connection's edge
// declared in its ready that it confirms claims, the claim is reported
// there and the claimant admitted only once the edge answers that it
// recorded the claim (confirmClaim); the owner is then recorded and the
// code destroyed. Any other outcome records no owner and keeps the code
// with its attempt spent, and unless the edge refused the claim, closes
// the control connection: the next one tells the edge the server is
// ownerless.
//
// When that connection's edge declared it does not confirm claims, once
// claim succeeds the agent reports the owner on that connection and only
// then records it and destroys the code: a claim the edge never heard of
// would leave the edge unclaimed, and the server would forget the owner
// at its next enrollment.
func (a *Agent) claimAttempt(grant edgeproto.Grant) func(code string, check, admit func(admin string) error) error {
	return func(code string, check, admit func(admin string) error) error {
		if a.claimWaiting.Load() {
			slog.Warn("edge: refused claim", "conn", grant.ConnID, "error", errClaimWaits)
			return errClaimWaits
		}
		var (
			reports uint64
			c       confirmation
			hash    string
		)
		err := a.state.attemptClaim(code, grant.Account, time.Now(), func(rec ClaimCode, invalidate func() error) (ed25519.PublicKey, error) {
			hash = rec.Hash
			s, r, err := a.liveSession()
			if err != nil {
				return nil, claimLost{fmt.Errorf("the server's control connection to %s ended before the claim was reported", a.origin)}
			}
			reports = r
			if s.confirmsClaims {
				return s.edgeKey, a.confirmClaim(s, grant, rec.Admin, invalidate, check, admit, &c)
			}
			if err = admit(rec.Admin); err != nil {
				return nil, err
			}
			return s.edgeKey, s.send(edgeproto.Claimed{ConnID: grant.ConnID, Owner: edgeproto.AccountPrincipal(grant.Account)})
		})
		if c.on != nil {
			defer c.on.claimFinished(grant.ConnID)
		}
		var (
			lost claimLost
			left codeLeft
		)
		switch {
		case err == nil:
		case errors.As(err, &left):
			if serr := a.setClaimed(reports); serr != nil {
				slog.Warn("edge: write edge state after claim", "conn", grant.ConnID, "error", serr)
			}
			err = fmt.Errorf("%w. You are this server's owner: link it with `cloudfield link %s`", err, a.serverID)
			slog.Warn("edge: claimed, the claim code is left", "conn", grant.ConnID, "error", err)
			return err
		case c.admitted:
			err = a.unrecorded(fmt.Errorf("the edge recorded the claim, and the server failed to record its owner: %w", err), hash)
		case errors.As(err, &lost):
			err = a.unrecorded(err, hash)
		}
		if err != nil {
			if c.reported && !c.refused {
				_ = c.on.c.CloseNow()
			}
			slog.Warn("edge: refused claim", "conn", grant.ConnID, "error", err)
			return err
		}
		// The claim is already recorded, so a failed write of the advisory edge
		// state is logged, not returned.
		if err := a.setClaimed(reports); err != nil {
			slog.Warn("edge: write edge state after claim", "conn", grant.ConnID, "error", err)
		}
		slog.Info("edge: server claimed", "conn", grant.ConnID,
			"provider", grant.Account.Provider, "subject", grant.Account.Subject, "device", grant.DeviceID)
		return nil
	}
}

// errClaimWaits refuses a claim while another waits for the edge, before
// it spends an attempt.
var errClaimWaits = errors.New("a claim of this server waits for the edge to confirm it; retry in a minute")

// errRemovedAtEdge ends a control connection whose edge sent Unenroll:
// the owner removed the server there, which also destroys the claim code.
var errRemovedAtEdge = errors.New("the owner removed this server at the edge; it stays reachable directly and over the tailnet")

// confirmation is how far a claim the edge confirms got: on is the
// control connection it waited on, reported is set once its report was
// sent, refused when the edge refused it, and admitted once the edge
// recorded it and the server admitted the claimant.
type confirmation struct {
	on                          *session
	reported, refused, admitted bool
}

// claimLost is why a claim whose report may have reached the edge records
// no owner: the edge may hold the claimant as the owner until the next
// control connection tells it the server is ownerless.
type claimLost struct{ error }

func (e claimLost) Unwrap() error { return e.error }

// confirmClaim reports the claim on grant's connection on s, the live
// control connection, whose edge confirms claims, and admits the
// claimant with admit only once the edge answered there that it recorded
// the claim and its key is still the pinned one. A code that names an
// admin member is destroyed with invalidate before admit writes
// anything, so it binds no second account to them even if the process
// stops in between. check refuses a claimant admit would refuse before
// anything is reported. It runs under the state lock, which it holds
// while it waits, up to claimWait for the report and the answer
// together.
func (a *Agent) confirmClaim(s *session, grant edgeproto.Grant, admin string, invalidate func() error, check, admit func(string) error, c *confirmation) error {
	answer, err := s.awaitClaim(grant.ConnID)
	if err != nil {
		return claimLost{fmt.Errorf("the server's control connection ended before the claim was reported: %w", err)}
	}
	c.on = s
	if err = check(admin); err != nil {
		return err
	}
	a.claimWaiting.Store(true)
	defer a.claimWaiting.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), a.claimWait)
	defer cancel()
	owner := edgeproto.AccountPrincipal(grant.Account)
	c.reported = true
	if err = s.sendCtx(ctx, edgeproto.Claimed{ConnID: grant.ConnID, Owner: owner, Confirm: true}); err != nil {
		return claimLost{fmt.Errorf("report the claim to the edge: %w", err)}
	}
	var r edgeproto.ClaimResult
	select {
	case r = <-answer:
	case <-s.ended:
		select {
		case r = <-answer:
		default:
			return claimLost{fmt.Errorf("the control connection ended before the edge answered the claim: %w", s.cause())}
		}
	case <-ctx.Done():
		return claimLost{fmt.Errorf("the edge did not answer the claim within %s", a.claimWait)}
	}
	switch {
	case r.Owner != owner:
		return claimLost{fmt.Errorf("the edge answered the claim on %s for %s account %s", r.ConnID, r.Owner.Provider, r.Owner.Subject)}
	case r.Error != "":
		c.refused = true
		return fmt.Errorf("the edge did not record the claim: %s", r.Error)
	}
	pinned, err := a.state.PinnedKey()
	if err == nil && !pinned.Equal(s.edgeKey) {
		err = fmt.Errorf("the pinned edge key changed from %s, the key of the edge that recorded the claim, while the claim waited",
			edgeproto.EdgeKeyFingerprint(s.edgeKey))
	}
	if err != nil {
		return claimLost{err}
	}
	if admin != "" {
		if err = invalidate(); err != nil {
			return claimLost{fmt.Errorf("the edge recorded the claim, and the server could not destroy the --admin claim code before admitting the claimant: %w", err)}
		}
	}
	if err = admit(admin); err != nil {
		return claimLost{fmt.Errorf("the edge recorded the claim, and the server did not admit the claimant: %w", err)}
	}
	c.admitted = true
	return nil
}

// Lines that end the error of a claim whose answer was lost: what the
// claimant does next.
const (
	claimRerun = "No owner is recorded on the server; it reconnects and tells the edge it is unowned. " +
		"Run the same command again; if the edge answers that the server is already claimed or not connected, it has not reconnected yet: wait a few seconds."
	claimNewCode = "No owner is recorded on the server; it reconnects and tells the edge it is unowned. " +
		"Claim with a new code from `sudo cloudfield-server edge claim-code --admin <member id>` (without --admin while the server has no members)."
)

// unrecorded is err, why a claim with the code whose hash is hash records
// no owner after its report may have reached the edge, with what the
// claimant does next: the same command again while that code can claim,
// or a new code once it is gone, replaced, spent, expired, or about to be
// destroyed by a removal at the edge.
func (a *Agent) unrecorded(err error, hash string) error {
	next := claimRerun
	c, ok, cerr := a.state.ClaimCode()
	if cerr != nil || !ok || c.Hash != hash || !c.Usable(time.Now()) || errors.Is(err, errRemovedAtEdge) {
		next = claimNewCode
	}
	return fmt.Errorf("%w. %s", err, next)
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

// awaitClaim registers the claim on connection connID as waiting for the
// edge's answer on s, which then counts it as running until
// claimFinished. It refuses once s ended.
func (s *session) awaitClaim(connID string) (<-chan edgeproto.ClaimResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.endCause != nil {
		return nil, s.endCause
	}
	answer := make(chan edgeproto.ClaimResult, 1)
	s.claims[connID] = answer
	s.claimsRunning.Add(1)
	return answer, nil
}

// claimFinished ends the claim on connection connID that awaitClaim
// registered.
func (s *session) claimFinished(connID string) {
	s.mu.Lock()
	delete(s.claims, connID)
	s.mu.Unlock()
	s.claimsRunning.Done()
}

// claimAnswered hands r to the claim waiting for it. A late or repeated
// answer has none.
func (s *session) claimAnswered(r edgeproto.ClaimResult) {
	s.mu.Lock()
	answer := s.claims[r.ConnID]
	delete(s.claims, r.ConnID)
	s.mu.Unlock()
	if answer == nil {
		slog.Info("edge: answer to a claim report no claim waits for", "conn", r.ConnID,
			"owner_provider", r.Owner.Provider, "owner_subject", r.Owner.Subject, "error", r.Error)
		return
	}
	answer <- r
}

// end records cause as why s ended, unless it ended already, stops the
// claims waiting on s, and waits until every claim that waited on it
// finished: the next control connection reconciles the owner they leave.
func (s *session) end(cause error) {
	s.mu.Lock()
	if s.endCause == nil {
		if cause == nil {
			cause = errors.New("the control connection ended")
		}
		s.endCause = cause
		close(s.ended)
	}
	s.mu.Unlock()
	s.claimsRunning.Wait()
}

// cause is why s ended, once it did.
func (s *session) cause() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.endCause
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
