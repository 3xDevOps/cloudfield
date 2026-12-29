package workeradmission

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"
	"time"

	admissionv1 "github.com/cloudfield-ai/cloudfield/wire/admission/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const (
	cursorA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	cursorB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// snapped is a controller snapshot of c's scope numbered seq, which
// assigns w1 and w9 at revision 7 and denies the named workers, issued
// beside the documents of identity key number 1 and signed with it. edit
// changes it before it is signed.
func (c *cell) snapped(identity ed25519.PrivateKey, seq int64, edit func(*admissionv1.Snapshot), denied ...string) SnapshotEvidence {
	c.t.Helper()
	e := SnapshotEvidence{KeyCertificate: c.keyCertificate(c.root, 1, identity, nil), Floor: c.floor(1), TeamCertificate: c.team(identity, 3)}
	k := &trusted{c: c}
	row := func(worker string) admissionv1.Worker {
		r := k.row(worker)
		return admissionv1.Worker{Worker: worker, Action: admissionv1.ActionAssign, Epoch: int64(r.OrderEpoch), Seq: int64(r.OrderSeq), Ref: r.OrderRef}
	}
	s := admissionv1.Snapshot{
		Scope: admissionv1.Scope{
			Operator: c.scope.Operator, Cell: c.scope.Cell, Team: c.scope.Team, ControllerKey: c.scope.ControllerKey, Epoch: int64(c.scope.Epoch),
		},
		Generation: 1, Cursor: cursorA, Seq: seq, IssuedAt: signed.At(c.at.Add(-time.Minute)), NotAfter: signed.At(c.at.Add(12 * time.Hour)),
		KeyCertificateSHA256: admissionv1.SHA256(e.KeyCertificate), FloorSHA256: admissionv1.SHA256(e.Floor),
		TeamCertificateSHA256: admissionv1.SHA256(e.TeamCertificate),
		DeniedWorkers:         append([]string{}, denied...),
		Status:                admissionv1.StatusCurrent, Revision: 7, Issuance: 11 + seq, Workers: []admissionv1.Worker{row("w1"), row("w9")},
	}
	if edit != nil {
		edit(&s)
	}
	payload, err := json.Marshal(s)
	if err != nil {
		c.t.Fatal(err)
	}
	if e.Snapshot, err = signed.Seal(identity, signed.ControllerSnapshot, payload); err != nil {
		c.t.Fatal(err)
	}
	return e
}

func superseded(s *admissionv1.Snapshot) {
	s.Status, s.Revision, s.Issuance, s.Workers, s.MinRevision = admissionv1.StatusSuperseded, 0, 0, nil, 8
}

// A snapshot is returned only when it and the three documents beside it
// verified whole, and what it denies is kept from then on: across a
// restart, beside a snapshot that is refused, and when a later snapshot
// leaves a denial out.
func TestASnapshotsRestrictionsAreKeptAndNeverLifted(t *testing.T) {
	c := newCell(t)
	identity := testKey(1)
	store := &trustStore{}
	tr := c.trust(store)
	if !tr.Denied("w1") {
		t.Fatal("a trust that took nothing gives a worker")
	}
	take := func(e SnapshotEvidence, wantRestricted bool, want error) admissionv1.Snapshot {
		t.Helper()
		s, restricted, err := tr.ApplySnapshot(e, t0)
		if want == nil && err != nil || want != nil {
			wantErr(t, err, want)
		}
		if restricted != wantRestricted || err != nil && s.Seq != 0 {
			t.Fatalf("ApplySnapshot = snapshot %d, restricted %v, %v", s.Seq, restricted, err)
		}
		return s
	}
	denied := func(when string, workers ...string) {
		t.Helper()
		for _, w := range []string{"w1", "w5", "w9"} {
			want := false
			for _, d := range workers {
				want = want || d == w
			}
			if tr.Denied(w) != want {
				t.Fatalf("%s: %s denied %v", when, w, tr.Denied(w))
			}
		}
	}

	if s := take(c.snapped(identity, 1, nil, "w9"), true, nil); s.Seq != 1 || s.Revision != 7 {
		t.Fatalf("the snapshot taken is %+v", s)
	}
	denied("after the first snapshot", "w9")
	if keys(tr, t0) != 1 {
		t.Fatal("the identity key beside the snapshot is not in force")
	}
	if doc, err := tr.TeamCertificate(t0); err != nil || doc != c.team(identity, 3) {
		t.Fatalf("the team certificate beside the snapshot: %q, %v", doc, err)
	}
	take(c.snapped(identity, 1, nil, "w9"), false, nil)
	tr = c.trust(store)
	denied("after a restart", "w9")

	// The same number names the same bytes, and nothing goes back.
	take(c.snapped(identity, 1, func(s *admissionv1.Snapshot) { s.Cursor = cursorB }, "w9"), false, ErrConflict)
	take(c.snapped(identity, 2, nil, "w1", "w9"), true, nil)
	take(c.snapped(identity, 1, nil, "w9"), false, ErrStale)
	denied("after the second snapshot", "w1", "w9")

	// A snapshot that leaves w1 out is refused, also asked again, and what
	// it adds is kept beside what was held.
	take(c.snapped(identity, 3, nil, "w5", "w9"), true, ErrOmitted)
	denied("after a snapshot that omits a denial", "w1", "w5", "w9")
	take(c.snapped(identity, 3, nil, "w5", "w9"), false, ErrOmitted)
	tr = c.trust(store)
	take(c.snapped(identity, 3, nil, "w5", "w9"), false, ErrOmitted)
	take(c.snapped(identity, 4, nil, "w1", "w5", "w9"), false, nil)
	denied("after the whole set again", "w1", "w5", "w9")

	// A superseded snapshot holds no view and restricts all the same; a
	// denial of the team is never cleared.
	take(c.snapped(identity, 5, func(s *admissionv1.Snapshot) { superseded(s); s.TeamDenied = true }, "w1", "w5", "w9"), true, nil)
	if !tr.Denied("w2") {
		t.Fatal("a denied team is still given a worker")
	}
	take(c.snapped(identity, 6, nil, "w1", "w5", "w9"), false, ErrOmitted)
	if !tr.Denied("w2") {
		t.Fatal("a later snapshot lifted the team's denial")
	}

	// An issuer's generation never goes back either.
	take(c.snapped(identity, 7, func(s *admissionv1.Snapshot) { s.Generation, s.TeamDenied = 2, true }, "w1", "w5", "w9"), false, nil)
	take(c.snapped(identity, 8, func(s *admissionv1.Snapshot) { s.TeamDenied = true }, "w1", "w5", "w9"), false, ErrStale)
}

func TestASnapshotIsRefusedUnlessItIsThisControllersAndBound(t *testing.T) {
	c := newCell(t)
	identity := testKey(1)
	for name, tc := range map[string]struct {
		evidence func() SnapshotEvidence
		want     error
	}{
		"another epoch": {func() SnapshotEvidence {
			return c.snapped(identity, 1, func(s *admissionv1.Snapshot) { s.Scope.Epoch = 4 })
		}, ErrScope},
		"another team": {func() SnapshotEvidence {
			return c.snapped(identity, 1, func(s *admissionv1.Snapshot) { s.Scope.Team = "tbbbbbbbbbbbb" })
		}, ErrScope},
		"another key's signature": {func() SnapshotEvidence {
			e := c.snapped(identity, 1, nil)
			e.Snapshot = c.snapped(testKey(2), 1, nil).Snapshot
			return e
		}, ErrEvidence},
		"another team certificate beside it": {func() SnapshotEvidence {
			e := c.snapped(identity, 1, nil)
			c.at = c.at.Add(time.Second)
			e.TeamCertificate = c.team(identity, 3)
			c.at = c.at.Add(-time.Second)
			return e
		}, ErrEvidence},
		"a date ahead of the clock": {func() SnapshotEvidence {
			return c.snapped(identity, 1, func(s *admissionv1.Snapshot) {
				s.IssuedAt, s.NotAfter = signed.At(t0.Add(time.Minute)), signed.At(t0.Add(time.Hour))
			})
		}, ErrEvidence},
	} {
		tr := c.trust(&trustStore{})
		s, _, err := tr.ApplySnapshot(tc.evidence(), t0)
		wantErr(t, err, tc.want)
		if s.Seq != 0 || !tr.Denied("w1") {
			t.Errorf("%s: snapshot %d was returned, and w1 denied %v", name, s.Seq, tr.Denied("w1"))
		}
	}
}

// The view of a snapshot is read under the identity key in force, from a
// current snapshot alone.
func TestTheViewOfASnapshotIsItsRows(t *testing.T) {
	c := newCell(t)
	identity := testKey(1)
	tr := c.trust(&trustStore{})
	e := c.snapped(identity, 1, func(s *admissionv1.Snapshot) {
		s.Workers[1].Action, s.Workers[1].ResidentOnly = admissionv1.ActionWithdraw, true
	})
	_, err := tr.View(e.Snapshot, t0)
	wantErr(t, err, ErrEvidence)
	if _, _, err = tr.ApplySnapshot(e, t0); err != nil {
		t.Fatal(err)
	}
	v, err := tr.View(e.Snapshot, t0)
	if err != nil {
		t.Fatal(err)
	}
	k := &trusted{c: c}
	w9 := k.row("w9")
	w9.Action, w9.ResidentOnly = Withdraw, true
	want := &View{
		Scope: c.scope, Head: Head{Revision: 7, Issuance: 12}, IssuedAt: t0.Add(-time.Minute), ExpiresAt: t0.Add(12 * time.Hour),
		Complete: true, Workers: []Entry{k.row("w1"), w9},
	}
	if !v.equal(want) {
		t.Fatalf("the view is %+v", v)
	}
	_, err = tr.View(c.snapped(identity, 2, superseded).Snapshot, t0)
	wantErr(t, err, ErrInvalidView)
	_, err = tr.View(e.Snapshot, t0.Add(48*time.Hour))
	wantErr(t, err, ErrEvidence)
}
