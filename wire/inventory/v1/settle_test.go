package inventoryv1

import (
	"errors"
	"testing"
	"time"
)

// sealed is testHeader as the worker sent it, and what the service holds
// before and after it settles it.
func sealed(t *testing.T) (h Header, before, after Applied) {
	t.Helper()
	h, _, err := SignSnapshot(workerKey, testHeader(), testSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	return h, h.Applied, h.Settled()
}

func TestAgainst(t *testing.T) {
	h, before, after := sealed(t)
	chain := Staged{Through: 92, Digest: digest(0xe1)}
	want := testEnrolment()
	if after != (Applied{Seq: 5, Digest: snapshotDigest, Cursor: 94}) {
		t.Fatalf("Settled = %+v", after)
	}
	if replay, err := h.Against(want, h.Challenge, before, Staged{}); err != nil || replay {
		t.Fatalf("a snapshot that follows what is applied: replay %v, %v", replay, err)
	}
	// A snapshot that carries every event itself is taken whatever chain
	// the service holds.
	if replay, err := h.Against(want, h.Challenge, before, chain); err != nil || replay {
		t.Errorf("a snapshot that uses no chain: replay %v, %v", replay, err)
	}
	// The snapshot again once it is applied, as after a lost answer: the
	// recorded answer, with or without a challenge in force, and nothing
	// new.
	for _, challenge := range []string{h.Challenge, "", nonce(0xb9)} {
		if replay, err := h.Against(want, challenge, after, Staged{}); err != nil || !replay {
			t.Errorf("the applied snapshot again: replay %v, %v", replay, err)
		}
	}
	next := h
	next.Applied, next.Seq, next.Cursor = after, 6, 94
	for name, tc := range map[string]struct {
		h         Header
		enrolment func(*Enrolment)
		challenge string
		applied   Applied
		staged    Staged
		want      error
	}{
		"a renewed certificate":                 {h, func(e *Enrolment) { e.Certificate = digest(0xc2) }, h.Challenge, before, Staged{}, ErrEnrolment},
		"the applied snapshot, then a renewal":  {h, func(e *Enrolment) { e.Certificate = digest(0xc2) }, h.Challenge, after, Staged{}, ErrEnrolment},
		"the same worker id in another cell":    {h, func(e *Enrolment) { e.Cell = "c2" }, h.Challenge, before, Staged{}, ErrEnrolment},
		"a snapshot below the one applied":      {h, nil, h.Challenge, Applied{Seq: 6, Digest: digest(0xd6), Cursor: 99}, Staged{}, ErrStale},
		"another snapshot under the number":     {h, nil, h.Challenge, Applied{Seq: 5, Digest: digest(0xd5), Cursor: 94}, Staged{}, ErrConflict},
		"the same digest at another cursor":     {h, nil, h.Challenge, Applied{Seq: 5, Digest: snapshotDigest, Cursor: 93}, Staged{}, ErrConflict},
		"a gap: the service is one behind":      {next, nil, h.Challenge, before, Staged{}, ErrPredecessor},
		"a fork: another digest at the number":  {h, nil, h.Challenge, Applied{Seq: 4, Digest: digest(0xd9), Cursor: 90}, Staged{}, ErrPredecessor},
		"a fork: another cursor at the number":  {h, nil, h.Challenge, Applied{Seq: 4, Digest: digest(0xd4), Cursor: 89}, Staged{}, ErrPredecessor},
		"a service that lost what it applied":   {h, nil, h.Challenge, Applied{}, Staged{}, ErrPredecessor},
		"a challenge that is not the one given": {h, nil, nonce(0xb2), before, Staged{}, ErrChallenge},
		"no challenge in force, as on restart":  {h, nil, "", before, Staged{}, ErrChallenge},
	} {
		enrolment := testEnrolment()
		if tc.enrolment != nil {
			tc.enrolment(&enrolment)
		}
		if replay, err := tc.h.Against(enrolment, tc.challenge, tc.applied, tc.staged); replay || !errors.Is(err, tc.want) {
			t.Errorf("%s: Against = replay %v, %v, want %v", name, replay, err, tc.want)
		}
	}
	// A snapshot that follows a chain is taken only over that very chain.
	chained := testHeader()
	chained.Staged = chain
	for name, staged := range map[string]Staged{
		"no chain":            {},
		"a longer chain":      {Through: 93, Digest: digest(0xe1)},
		"another chain there": {Through: 92, Digest: digest(0xe2)},
	} {
		if _, err := chained.Against(want, chained.Challenge, before, staged); !errors.Is(err, ErrPredecessor) {
			t.Errorf("a snapshot over a chain, the service holding %s: %v", name, err)
		}
	}
	if replay, err := chained.Against(want, chained.Challenge, before, chain); err != nil || replay {
		t.Errorf("a snapshot over the chain the service holds: replay %v, %v", replay, err)
	}
}

func TestOutcome(t *testing.T) {
	h, before, after := sealed(t)
	if settled, err := h.Outcome(after); err != nil || !settled {
		t.Fatalf("the snapshot's own tuple: settled %v, %v", settled, err)
	}
	// A lost answer, then a cursor read: still the one before, so nothing
	// is forgotten.
	if settled, err := h.Outcome(before); err != nil || settled {
		t.Errorf("the tuple the snapshot followed: settled %v, %v", settled, err)
	}
	for name, applied := range map[string]Applied{
		"the same number, another digest": {Seq: 5, Digest: digest(0xd5), Cursor: 94},
		"the same digest, a cursor short": {Seq: 5, Digest: snapshotDigest, Cursor: 93},
		"the same digest, a cursor past":  {Seq: 5, Digest: snapshotDigest, Cursor: 95},
		"a later snapshot":                {Seq: 6, Digest: digest(0xd6), Cursor: 120},
		"an earlier one":                  {Seq: 3, Digest: digest(0xd3), Cursor: 70},
		"nothing at all":                  {},
	} {
		if settled, err := h.Outcome(applied); settled || !errors.Is(err, ErrDiverged) {
			t.Errorf("%s: Outcome = settled %v, %v", name, settled, err)
		}
	}
	if settled, err := h.Outcome(Applied{Seq: 5, Digest: "", Cursor: 94}); settled || err == nil {
		t.Errorf("a tuple with no digest: settled %v, %v", settled, err)
	}

	good := Settlement{Worker: "w1", Applied: after}
	if settled, err := good.Check(h); err != nil || !settled {
		t.Errorf("Check = settled %v, %v", settled, err)
	}
	for name, s := range map[string]Settlement{
		"another worker":              {Worker: "w2", Applied: after},
		"a chain behind what it says": {Worker: "w1", Applied: after, Staged: Staged{Through: 94, Digest: digest(0xe1)}},
	} {
		if settled, err := s.Check(h); settled || err == nil {
			t.Errorf("%s: Check = settled %v, %v", name, settled, err)
		}
	}
	// A staged chain is never a settlement: the answer to a snapshot the
	// service only staged batches for still names what the snapshot
	// followed.
	staged := Settlement{Worker: "w1", Applied: before, Staged: Staged{Through: 94, Digest: digest(0xe1)}}
	if settled, err := staged.Check(h); err != nil || settled {
		t.Errorf("a staged chain through the snapshot's cursor: settled %v, %v", settled, err)
	}
}

// The service restarts after it applied the snapshot and before its
// answer left, the worker's certificate is renewed, and the worker asks
// again: the snapshot under the old certificate is not taken a second
// time, the applied tuple still settles it, and the next snapshot
// follows it under the new enrolment.
func TestLostAnswerRestartAndRenewal(t *testing.T) {
	h, _, after := sealed(t)
	renewed := testEnrolment()
	renewed.Certificate = digest(0xc2)
	if _, err := h.Against(renewed, "", after, Staged{}); !errors.Is(err, ErrEnrolment) {
		t.Fatalf("the old certificate's snapshot after the renewal: %v", err)
	}
	if settled, err := h.Outcome(after); err != nil || !settled {
		t.Fatalf("the cursor read after the renewal: settled %v, %v", settled, err)
	}
	next := Header{
		Version: Version, Op: OpSnapshot, Enrolment: renewed, Challenge: nonce(0xb3),
		Applied: after, Seq: 6, Cursor: 94, CapturedAt: at(time.Minute),
	}
	s := testSnapshot()
	s.Events = []Event{}
	next, _, err := SignSnapshot(workerKey, next, s)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := next.Against(renewed, next.Challenge, after, Staged{}); err != nil || replay {
		t.Errorf("the next snapshot: replay %v, %v", replay, err)
	}
	if _, err := next.Against(testEnrolment(), next.Challenge, after, Staged{}); !errors.Is(err, ErrEnrolment) {
		t.Errorf("the next snapshot against the old enrolment: %v", err)
	}
}

// What a snapshot's events say reaches no further than their identity.
func TestEventsNameOneIdentity(t *testing.T) {
	s := testSnapshot()
	refusal, held, twin := s.Events[3], s.Holdings[2], s.Holdings[0]
	if refusal.Team != held.Team || refusal.Session != held.Session || refusal.Identity == held.Identity {
		t.Error("the refusal of an older generation is the identity of the one held")
	}
	if twin.Session != held.Session || twin.Generation != held.Generation || twin.Identity == held.Identity {
		t.Error("two teams' sessions of one id and generation are one identity")
	}
	other := s.Holdings[1].Identity
	other.CreateID = "aaaaaaaaaaaaaaa3"
	if other == s.Holdings[1].Identity {
		t.Error("two creates under one lease with different create ids are one identity")
	}
	other = s.Holdings[1].Identity
	other.Under, other.Seq = UnderOrder, 12
	if other == s.Holdings[1].Identity {
		t.Error("a create under a serve order is the identity of one under a lease of the same seq")
	}
}
