package workeradmission

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"time"

	admissionv1 "github.com/cloudfield-ai/cloudfield/wire/admission/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// ErrOmitted means a newer snapshot omitted a prior denial. The controller
// rejects the snapshot and keeps both prior and newly supplied denials.
var ErrOmitted = errors.New("the snapshot omits a denial this controller holds")

// SnapshotEvidence is a controller snapshot and the three documents it
// names by their digests, each exactly as it arrived.
type SnapshotEvidence struct {
	KeyCertificate  string
	Floor           string
	TeamCertificate string
	Snapshot        string
}

// Restrictions is what the controller snapshots a Trust took deny its
// controller. Nothing in it is ever lifted: a later snapshot adds to it.
type Restrictions struct {
	// Generation is the highest generation of an issuer seen, and Seq and
	// SHA256 the number and the envelope's digest of the last snapshot
	// taken.
	Generation       int64    `json:"generation"`
	Seq              int64    `json:"seq"`
	SHA256           string   `json:"sha256"`
	TeamDenied       bool     `json:"team_denied"`
	ControllerDenied bool     `json:"controller_denied"`
	Workers          []string `json:"workers"`
	// Omitted is set while the last snapshot taken left out something
	// held here. That snapshot is refused again, whatever else it says.
	Omitted bool `json:"omitted"`
}

func (r *Restrictions) denies(worker string) bool {
	return r.TeamDenied || r.ControllerDenied || slices.Contains(r.Workers, worker)
}

// ApplySnapshot takes a controller snapshot with the documents beside it,
// and returns the snapshot only when all four were taken whole. What
// restricts is taken first and stays, as with Apply: the floor, then the
// snapshot's restrictions, also when the team certificate is refused and
// when the snapshot omits a denial held here. restricted reports a floor
// or a restriction that changed: the caller reviews its links then, also
// when err is not nil. It checks no date of the snapshot against the
// clock but that it is not dated ahead of it: View does, and Admit.
func (t *Trust) ApplySnapshot(e SnapshotEvidence, now time.Time) (snapshot admissionv1.Snapshot, restricted bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	floor, err := t.floor(e.Floor)
	switch {
	case err != nil:
		return admissionv1.Snapshot{}, false, err
	case floor < t.st.FloorSeq:
		return admissionv1.Snapshot{}, false, fmt.Errorf("%w: floor %d, holding %d", ErrStale, floor, t.st.FloorSeq)
	}
	next, held := t.st, t.key
	next.FloorSeq = floor
	restricted = floor != t.st.FloorSeq

	c, key, keyErr := t.identity(e.KeyCertificate, floor, now)
	var snapErr, teamErr error
	if keyErr == nil {
		next.KeyCertificate, held = e.KeyCertificate, c
		var r *Restrictions
		var changed bool
		if snapshot, r, changed, snapErr = t.restrictions(e, key, now); r != nil {
			next.Restrictions = r
			restricted = restricted || changed
		}
		if _, _, teamErr = t.team(e.TeamCertificate, []ed25519.PublicKey{key}); teamErr == nil {
			next.TeamCertificate = e.TeamCertificate
		}
	}

	t.st, t.key = next, held
	if err = t.cfg.Store.Save(next); err != nil {
		t.unsaved = true
		return admissionv1.Snapshot{}, true, fmt.Errorf("save trust state: %w", err)
	}
	t.unsaved = false
	if err = errors.Join(keyErr, snapErr, teamErr); err != nil {
		return admissionv1.Snapshot{}, restricted, err
	}
	return snapshot, restricted, nil
}

// restrictions reads e's snapshot under key and returns what to hold from
// now on, which is nil when the snapshot is not this controller's or not
// newer than the one held, and whether that changes what is denied. mu is
// held.
func (t *Trust) restrictions(e SnapshotEvidence, key ed25519.PublicKey, now time.Time) (s admissionv1.Snapshot, next *Restrictions, changed bool, err error) {
	if s, err = t.snapshot(e.Snapshot, []ed25519.PublicKey{key}); err != nil {
		return s, nil, false, err
	}
	sum := admissionv1.SHA256(e.Snapshot)
	has := t.st.Restrictions
	switch {
	case !s.Bound(e.KeyCertificate, e.Floor, e.TeamCertificate):
		return s, nil, false, fmt.Errorf("%w: the snapshot was issued beside other documents", ErrEvidence)
	case s.IssuedAt.After(now.Add(signed.ClockTolerance)):
		return s, nil, false, fmt.Errorf("%w: snapshot dated %s, after this controller's clock", ErrEvidence, s.IssuedAt.Format(time.RFC3339))
	case has == nil:
		return s, &Restrictions{Generation: s.Generation, Seq: s.Seq, SHA256: sum, TeamDenied: s.TeamDenied, ControllerDenied: s.ControllerDenied, Workers: s.DeniedWorkers}, true, nil
	case s.Generation < has.Generation || s.Seq < has.Seq:
		return s, nil, false, fmt.Errorf("%w: snapshot %d of generation %d, holding %d of generation %d", ErrStale, s.Seq, s.Generation, has.Seq, has.Generation)
	case s.Seq == has.Seq && sum != has.SHA256:
		return s, nil, false, fmt.Errorf("%w: snapshot %d is another signed snapshot", ErrConflict, s.Seq)
	case s.Seq == has.Seq && has.Omitted:
		return s, nil, false, fmt.Errorf("%w: snapshot %d", ErrOmitted, s.Seq)
	case s.Seq == has.Seq:
		if s.Generation == has.Generation {
			return s, nil, false, nil
		}
		same := *has
		same.Generation = s.Generation
		return s, &same, false, nil
	}
	// A higher number: everything held stays, with what it adds.
	u := &Restrictions{
		Generation: s.Generation, Seq: s.Seq, SHA256: sum,
		TeamDenied: has.TeamDenied || s.TeamDenied, ControllerDenied: has.ControllerDenied || s.ControllerDenied,
		Workers: slices.Clone(s.DeniedWorkers),
	}
	for _, w := range has.Workers {
		if !slices.Contains(u.Workers, w) {
			u.Workers, u.Omitted = append(u.Workers, w), true
		}
	}
	slices.Sort(u.Workers)
	u.Omitted = u.Omitted || has.TeamDenied && !s.TeamDenied || has.ControllerDenied && !s.ControllerDenied
	changed = u.TeamDenied != has.TeamDenied || u.ControllerDenied != has.ControllerDenied || !slices.Equal(u.Workers, has.Workers)
	if u.Omitted {
		err = fmt.Errorf("%w: snapshot %d, after snapshot %d", ErrOmitted, s.Seq, has.Seq)
	}
	return s, u, changed, err
}

// snapshot reads doc as a controller snapshot one of keys signed for
// exactly this controller's scope. It checks no date.
func (t *Trust) snapshot(doc string, keys []ed25519.PublicKey) (admissionv1.Snapshot, error) {
	err := errors.New("no identity key is in force")
	var s admissionv1.Snapshot
	for _, key := range keys {
		if s, err = admissionv1.Open(doc, key); err == nil {
			break
		}
	}
	scope := t.cfg.Scope
	switch {
	case err != nil:
		return admissionv1.Snapshot{}, fmt.Errorf("%w: %s: %w", ErrEvidence, signed.ControllerSnapshot, err)
	case s.Scope.Operator != scope.Operator || s.Scope.Cell != scope.Cell || s.Scope.Team != scope.Team ||
		s.Scope.ControllerKey != scope.ControllerKey || uint64(s.Scope.Epoch) != scope.Epoch:
		return admissionv1.Snapshot{}, fmt.Errorf("%w: snapshot for another team, key or epoch", ErrScope)
	}
	return s, nil
}

// View reads doc as a current controller snapshot under the identity key
// in force at now and returns the view it holds: RefresherConfig.Open. It
// sets no Digest.
func (t *Trust) View(doc string, now time.Time) (*View, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, err := t.snapshot(doc, t.usable(now))
	switch {
	case err != nil:
		return nil, err
	case s.Status != admissionv1.StatusCurrent:
		return nil, fmt.Errorf("%w: a %s snapshot holds no view", ErrInvalidView, s.Status)
	}
	v := &View{
		Scope: t.cfg.Scope, Head: Head{Revision: uint64(s.Revision), Issuance: uint64(s.Issuance)},
		IssuedAt: s.IssuedAt.Time, ExpiresAt: s.NotAfter.Time, Complete: true,
	}
	for _, w := range s.Workers {
		e := Entry{Worker: w.Worker, Action: Assign, OrderEpoch: uint64(w.Epoch), OrderSeq: uint64(w.Seq), OrderRef: w.Ref, ResidentOnly: w.ResidentOnly}
		if w.Action == admissionv1.ActionWithdraw {
			e.Action = Withdraw
		}
		v.Workers = append(v.Workers, e)
	}
	return v, nil
}
