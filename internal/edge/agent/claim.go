package edgeagent

import (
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
// authorizes it. Once claim succeeds the agent reports the owner on the
// live control connection, which may have replaced the one that opened
// the claim. An edge whose Ready offered to confirm claims is asked to:
// the claim waits as a PendingClaim, and the owner is recorded and the
// code destroyed only when the edge answers that it stored the claim. An
// older edge is not asked, and the owner is recorded once the report is
// written: a claim the edge never heard of would leave the edge
// unclaimed, and the server would forget the owner at its next
// enrollment.
func (a *Agent) claimAttempt(grant edgeproto.Grant) func(code string, claim func(admin string) error) error {
	return func(code string, claim func(admin string) error) error {
		var reports uint64
		var s *session
		var answer chan error
		err := a.state.attemptClaim(code, grant.Account, time.Now(), func(admin string) (string, error) {
			if err := claim(admin); err != nil {
				return "", err
			}
			var err error
			if s, reports, err = a.liveSession(); err != nil {
				return "", err
			}
			if s.confirmsClaims {
				answer = a.awaitClaim(grant.ConnID)
				return grant.ConnID, nil
			}
			return "", s.send(edgeproto.Claimed{ConnID: grant.ConnID, Owner: edgeproto.AccountPrincipal(grant.Account)})
		})
		if answer != nil {
			defer a.stopAwaitingClaim(grant.ConnID)
			if err == nil {
				err = a.confirmClaim(s, answer, grant)
			}
		}
		if err != nil {
			slog.Warn("edge: refused claim", "conn", grant.ConnID, "error", err)
			return err
		}
		if answer == nil {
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
// connID; claimAnswered sends the outcome once it is applied.
func (a *Agent) awaitClaim(connID string) chan error {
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

// confirmClaim reports the pending claim on grant's connection on s and
// waits for the edge's answer for handshakeTimeout. A report s cannot
// carry, or one the edge drops as its connection is replaced, is sent
// again by the next session, so the claim outlives the wait: it then
// completes or is refused without the claimant.
func (a *Agent) confirmClaim(s *session, answer <-chan error, grant edgeproto.Grant) error {
	if err := s.send(edgeproto.Claimed{ConnID: grant.ConnID, Owner: edgeproto.AccountPrincipal(grant.Account), Confirm: true}); err != nil {
		slog.Info("edge: claim not reported yet; the next connection reports it", "conn", grant.ConnID, "error", err)
	}
	timeout := time.NewTimer(handshakeTimeout)
	defer timeout.Stop()
	select {
	case err := <-answer:
		return err
	case <-timeout.C:
		return fmt.Errorf("the edge has not confirmed the claim within %s; the server reports it again as it reconnects and every %s. "+
			"Check with `cloudfield link %s` in a minute", handshakeTimeout, a.directoryRefresh, a.serverID)
	}
}

// reportPending reports the claim waiting for the edge's confirmation on
// s, when there is one and s's edge confirms claims.
func (a *Agent) reportPending(s *session) error {
	p, err := a.state.PendingClaim()
	if err != nil || p == nil || !s.confirmsClaims {
		return err
	}
	return s.send(edgeproto.Claimed{ConnID: p.ConnID, Owner: edgeproto.AccountPrincipal(p.Owner), Confirm: true})
}

// claimAnswered applies the edge's answer r to the pending claim and
// hands the outcome to the claim waiting for it. An answer to a claim
// that is not pending, such as a repeat, changes nothing.
func (a *Agent) claimAnswered(r edgeproto.ClaimResult) error {
	applied, err := a.state.resolvePending(r)
	if err != nil {
		return fmt.Errorf("apply the edge's answer to the claim on %s: %w", r.ConnID, err)
	}
	if !applied {
		slog.Info("edge: answer to a claim that is not pending", "conn", r.ConnID,
			"owner_provider", r.Owner.Provider, "owner_subject", r.Owner.Subject, "error", r.Error)
		return nil
	}
	var outcome error
	if r.Error != "" {
		outcome = fmt.Errorf("the edge did not record the claim: %s. The server stays unclaimed; if the edge restarted or lost the claim, "+
			"claim again with a new code from `sudo cloudfield-server edge claim-code`", r.Error)
		slog.Warn("edge: "+outcome.Error(), "conn", r.ConnID)
	} else if err := a.setEdgeState(edgeproto.StateClaimed); err != nil {
		slog.Warn("edge: write edge state after claim", "conn", r.ConnID, "error", err)
	}
	a.mu.Lock()
	answer := a.claimWaits[r.ConnID]
	a.mu.Unlock()
	if answer != nil {
		select {
		case answer <- outcome:
		default:
		}
	}
	return nil
}

// PendingClaim is a claim this server accepted on claim connection ConnID
// for Owner and reported, at Since, to an edge that confirms claims. The
// code stays reserved and the owner unrecorded until the edge answers.
type PendingClaim struct {
	ConnID string            `json:"conn_id"`
	Owner  edgeproto.Account `json:"owner"`
	Since  time.Time         `json:"since"`
}

// errClaimPending refuses a claim while another waits for the edge.
var errClaimPending = errors.New("a claim of this server waits for the edge to confirm it; retry in a minute")

// PendingClaim returns the claim waiting for the edge holding the pinned
// key, nil when there is none.
func (s *State) PendingClaim() (*PendingClaim, error) {
	name, err := s.keyFile(pendingClaimFile)
	if err != nil || name == "" {
		return nil, err
	}
	var p PendingClaim
	ok, err := s.read(name, &p)
	if err != nil || !ok {
		return nil, err
	}
	return &p, nil
}

// RemovePendingClaim forgets the claim waiting for the edge.
func (s *State) RemovePendingClaim() error {
	name, err := s.keyFile(pendingClaimFile)
	if err != nil || name == "" {
		return err
	}
	return s.remove(name)
}

// resolvePending applies r, the edge's answer to a pending claim: on
// success it records the owner and destroys the code, on a refusal it
// forgets the claim, and the code keeps its spent attempt. An answer for
// another claim than the one pending changes nothing and returns false.
func (s *State) resolvePending(r edgeproto.ClaimResult) (bool, error) {
	unlock, err := s.lock()
	if err != nil {
		return false, err
	}
	defer unlock()
	p, err := s.PendingClaim()
	if err != nil || p == nil || p.ConnID != r.ConnID || edgeproto.AccountPrincipal(p.Owner) != r.Owner {
		return false, err
	}
	if r.Error != "" {
		return true, s.RemovePendingClaim()
	}
	if err := s.writeOwner(p.Owner); err != nil {
		return true, err
	}
	return true, errors.Join(s.remove(claimFile), s.RemovePendingClaim())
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
