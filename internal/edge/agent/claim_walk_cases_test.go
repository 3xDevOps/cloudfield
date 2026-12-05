package edgeagent

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// deliverNext delivers the first message on its way to the edge.
func (w *claimWalk) deliverNext() {
	w.t.Helper()
	if len(w.toEdge) == 0 {
		w.fail("nothing on its way to the edge")
	}
	f := w.toEdge[0]
	w.toEdge = w.toEdge[1:]
	w.deliverToEdge(f)
}

// claimEndedWith is the error of the claim that reported last, once it
// ended.
func (w *claimWalk) claimEndedWith() error {
	w.t.Helper()
	w.reap()
	if len(w.claims) == 0 {
		w.fail("no claim reported")
	}
	c := w.claims[len(w.claims)-1]
	if !c.ended {
		w.fail("the claim on %s has not ended", c.connID)
	}
	return c.err
}

// wantLost fails unless err is the real cause, then the advice.
func (w *claimWalk) wantLost(err error, cause, advice string) {
	w.t.Helper()
	if err == nil {
		w.fail("claim ended without an error, want %q, then %q", cause, advice)
	}
	msg := err.Error()
	at, next := strings.Index(msg, cause), strings.Index(msg, advice)
	if at < 0 || next < at {
		w.fail("claim ended with %q, want %q, then %q", msg, cause, advice)
	}
}

// noOwners fails unless neither the server nor the edge records an
// owner.
func (w *claimWalk) noOwners() {
	w.t.Helper()
	if o := w.serverOwner(); o != nil || w.edge.owner != nil {
		w.fail("owner at the server %+v, at the edge %+v; want none", o, w.edge.owner)
	}
}

// TestClaimWalkCases runs scripted cases of the claim walk: what each
// review round of #2017 and its design found, as far as it still applies.
func TestClaimWalkCases(t *testing.T) {
	quietLogs(t)
	root := walkRoot(t)
	for i, tc := range []struct {
		name  string
		admin bool
		run   func(w *claimWalk)
	}{
		{"the edge records the claim, its answer is lost, and the same command claims", false, func(w *claimWalk) {
			w.claim(alice)
			w.deliverNext()
			w.disconnect("the edge did not answer the claim within 10s")
			w.wantLost(w.claimEndedWith(), "the edge did not answer the claim within 10s", rerunAdvice)
			if len(w.members.everAdmitted) != 0 || w.attemptsLeft() != edgeproto.ClaimCodeAttempts-1 {
				w.fail("after a lost answer: admitted %v, %d attempts left", w.members.everAdmitted, w.attemptsLeft())
			}
			w.connect()
			w.settle()
			w.noOwners()
			w.claim(alice)
			w.settle()
			w.owned(alice)
			if w.attemptsLeft() != -1 {
				w.fail("claim code after the claim: %d attempts left, want none", w.attemptsLeft())
			}
		}},
		{"a second account cannot claim once the claimant was admitted", false, func(w *claimWalk) {
			w.members.failDevice = true
			w.claim(alice)
			w.settle()
			w.wantLost(w.claimEndedWith(), "approve device", rerunAdvice)
			w.connect()
			w.settle()
			w.claim(bob)
			if !errors.Is(w.lastClaim, edgeproto.RefusalClaimed) {
				w.fail("bob with alice's code after alice was admitted: %v", w.lastClaim)
			}
			w.claim(alice)
			w.settle()
			w.owned(alice)
		}},
		{"an --admin code whose device approval failed binds no second account", true, func(w *claimWalk) {
			w.members.failDevice = true
			w.claim(alice)
			w.settle()
			w.wantLost(w.claimEndedWith(), "approve device", newCodeAdvice)
			if w.attemptsLeft() != -1 {
				w.fail("the --admin code is left after its admission ran")
			}
			w.connect()
			w.settle()
			w.claim(bob)
			if !errors.Is(w.lastClaim, edgeproto.RefusalClaimWrong) {
				w.fail("bob after the --admin code was destroyed: %v", w.lastClaim)
			}
			w.issue()
			w.claim(alice)
			w.settle()
			w.owned(alice)
		}},
		{"an account the server refuses is never reported", false, func(w *claimWalk) {
			w.claim(carol)
			if !errors.Is(w.lastClaim, errClaimRefusedHere) || len(w.toEdge) != 0 {
				w.fail("carol: %v, %d messages to the edge", w.lastClaim, len(w.toEdge))
			}
			w.claim(alice)
			w.settle()
			w.owned(alice)
		}},
		{"the admin the code names is removed while the claim waits", true, func(w *claimWalk) {
			w.claim(alice)
			w.removeMember(nil)
			w.settle()
			w.wantLost(w.claimEndedWith(), "not found", newCodeAdvice)
			w.connect()
			w.settle()
			w.noOwners()
		}},
		{"an older edge trust moves the pin while the claim waits", false, func(w *claimWalk) {
			w.claim(alice)
			w.deliverNext()
			w.trustOther(true)
			w.settle()
			w.wantLost(w.claimEndedWith(), "the pinned edge key changed", rerunAdvice)
			if o := w.serverOwner(); o != nil || len(w.members.everAdmitted) != 0 {
				w.fail("after the pin moved: owner %+v, admitted %v", o, w.members.everAdmitted)
			}
			w.connect()
			w.settle()
			w.claim(alice)
			w.settle()
			w.owned(alice)
		}},
		{"the edge restarts while the claim waits", false, func(w *claimWalk) {
			w.claim(alice)
			w.restartEdge()
			w.wantLost(w.claimEndedWith(), "the edge restarted", rerunAdvice)
			w.connect()
			w.claim(alice)
			w.settle()
			w.owned(alice)
		}},
		{"a server rolled back to the older binary reconciles a lost answer and claims", false, func(w *claimWalk) {
			w.claim(alice)
			w.deliverNext()
			w.restartServer(true)
			w.connect()
			w.settle()
			w.noOwners()
			w.claim(alice)
			w.settle()
			w.owned(alice)
		}},
		{"a second claim while one waits is refused without spending an attempt", false, func(w *claimWalk) {
			w.claim(alice)
			left := w.attemptsLeft()
			w.claim(alice)
			if !errors.Is(w.lastClaim, errClaimWaits) || w.attemptsLeft() != left {
				w.fail("second claim: %v, %d attempts left, want %d", w.lastClaim, w.attemptsLeft(), left)
			}
			w.settle()
			w.owned(alice)
		}},
		{"a removal at the edge while the claim waits cancels the code", false, func(w *claimWalk) {
			w.claim(alice)
			w.removeAtEdge()
			if w.claimEndedWith() == nil || w.attemptsLeft() != -1 {
				w.fail("after the removal: claim %v, %d attempts left", w.claimEndedWith(), w.attemptsLeft())
			}
			w.connect()
			w.settle()
			w.noOwners()
		}},
		{"a removal while the server is offline leaves the code usable", false, func(w *claimWalk) {
			w.claim(alice)
			w.deliverNext()
			w.disconnect("the connection dropped")
			w.removeAtEdge()
			w.connect()
			w.settle()
			w.noOwners()
			w.claim(alice)
			w.settle()
			w.owned(alice)
		}},
		{"a failed owner write closes the connection, and the next one reconciles", false, func(w *claimWalk) {
			w.claim(alice)
			w.deliverNext()
			w.failOwnerWrite()
			if w.s != nil {
				w.fail("the control connection stays open after the owner write failed")
			}
			w.wantLost(w.claimEndedWith(), "the server failed to record its owner", newCodeAdvice)
			w.connect()
			w.settle()
			w.noOwners()
		}},
		{"a lost answer with the last attempt spent says to get a new code", false, func(w *claimWalk) {
			rec, _, _ := w.a.state.ClaimCode()
			rec.AttemptsLeft = 1
			if err := w.a.state.write(claimFile, rec); err != nil {
				w.fail("write the claim code: %v", err)
			}
			w.claim(alice)
			w.disconnect("the connection dropped")
			w.wantLost(w.claimEndedWith(), "the connection dropped", newCodeAdvice)
		}},
		{"issuance refuses an owned server", false, func(w *claimWalk) {
			w.claim(alice)
			w.settle()
			w.owned(alice)
			if _, _, err := w.a.state.IssueClaimCode(w.a.serverID, "", time.Now()); err == nil || !strings.Contains(err.Error(), "already claimed") {
				w.fail("claim code for an owned server: %v", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newClaimWalk(t, uint64(i+1), filepath.Join(root, strconv.Itoa(i)), tc.admin)
			w.step("case: %s", tc.name)
			tc.run(w)
			w.check()
			w.finish()
		})
	}
}
