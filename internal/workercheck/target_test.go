package workercheck

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const dialA, dialB = "taaaaaaaaaaaa", "tbbbbbbbbbbbb"

// dialer is a worker that dials its teams' controllers. Each team's
// controller has its own host key.
type dialer struct {
	t     *testing.T
	s     signers
	store Store
	w     *Worker
}

func newDialer(t *testing.T, store Store) *dialer {
	t.Helper()
	s := keys(t)
	return &dialer{t: t, s: s, store: store, w: reopen(t, store, s)}
}

func (d *dialer) restart() {
	d.t.Helper()
	d.w = reopen(d.t, d.store, d.s)
}

func (d *dialer) identity() []ed25519.PublicKey {
	return []ed25519.PublicKey{d.s.identity.Public().(ed25519.PublicKey)}
}

func (d *dialer) order(team, action, address string, epoch, seq int64) string {
	return checktest.Sign(d.s.identity, signed.ServeOrder, ServeOrder{
		Version: 1, Operator: "o", CellID: "c", WorkerID: "w", TeamID: team, Epoch: epoch, Action: action, Address: address, Seq: seq, IssuedAt: signed.At(t0),
	})
}

func (d *dialer) take(envelope string) error {
	return d.w.ApplyAssignment(context.Background(), "o", "c", string(signed.ServeOrder), envelope, d.identity(), t0)
}

// assign takes an assignment and returns the target it makes.
func (d *dialer) assign(team, address string, epoch, seq int64) DialTarget {
	d.t.Helper()
	envelope := d.order(team, ActionAssign, address, epoch, seq)
	if err := d.take(envelope); err != nil {
		d.t.Fatal(err)
	}
	return DialTarget{Team: teamkey.Key(team), Address: address, Epoch: epoch, Seq: seq, Ref: Reference(envelope)}
}

func (d *dialer) withdraw(team string, epoch, seq int64) {
	d.t.Helper()
	if err := d.take(d.order(team, ActionWithdraw, "", epoch, seq)); err != nil {
		d.t.Fatal(err)
	}
}

// removal hands over the order that removes team and returns the answer.
func (d *dialer) removal(team string, epoch, withdrawal int64) error {
	order := checktest.Sign(d.s.placement, signed.MachineOrder, RemoveTeamOrder{
		Version: 1, Operator: "o", CellID: "c", WorkerID: "w", OrderID: "remove-" + team, Action: ActionRemoveTeam, TeamID: team, Epoch: epoch,
		WithdrawalSeq: withdrawal, IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
	})
	return d.w.RemoveTeam(context.Background(), "o", "c", string(signed.MachineOrder), order,
		[]ed25519.PublicKey{d.s.placement.Public().(ed25519.PublicKey)}, t0)
}

func (d *dialer) remove(team string, epoch, withdrawal int64) {
	d.t.Helper()
	if err := d.removal(team, epoch, withdrawal); err != nil {
		d.t.Fatal(err)
	}
}

func (d *dialer) deny(seq uint64, list DenyList) {
	d.t.Helper()
	list.Version, list.Operator, list.CellID, list.Seq, list.IssuedAt = 1, "o", "c", seq, signed.At(t0)
	if err := d.w.ApplyDenyList(context.Background(), "o", "c", string(signed.DenyList), checktest.Sign(d.s.identity, signed.DenyList, list),
		d.identity(), t0); err != nil {
		d.t.Fatal(err)
	}
}

// host is the host key of team's controller.
func host(team string) ed25519.PublicKey {
	return seeded(team[1]).Public().(ed25519.PublicKey)
}

// cert is the certificate of team's controller at epoch.
func (d *dialer) cert(team string, epoch int64) string {
	return checktest.Sign(d.s.identity, signed.TeamCertificate, TeamCertificate{
		Version: 1, Operator: "o", CellID: "c", TeamID: team, Epoch: epoch, PublicKey: placementv1.ControllerName(host(team)),
		IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
	})
}

// dial opens a link for target with what team's controller presents at
// epoch.
func (d *dialer) dial(target DialTarget, team string, epoch int64) (*Link, []*Link, error) {
	return d.w.OpenLinkFor(target, d.cert(team, epoch), host(team), t0)
}

func (d *dialer) open(target DialTarget) *Link {
	d.t.Helper()
	l, cut, err := d.dial(target, target.Team.String(), target.Epoch)
	if err != nil || len(cut) != 0 || l.Team != target.Team || l.Epoch != target.Epoch ||
		l.Controller != placementv1.ControllerName(host(target.Team.String())) || !d.w.Current(l) {
		d.t.Fatalf("a link for %+v: %+v, cut %v, %v", target, l, cut, err)
	}
	return l
}

// stored is the state as the store holds it.
func (d *dialer) stored() string {
	d.t.Helper()
	b, err := os.ReadFile(d.store.(FileStore).Path)
	if err != nil {
		d.t.Fatal(err)
	}
	return string(b)
}

func (d *dialer) links() int {
	d.w.mu.Lock()
	defer d.w.mu.Unlock()
	return len(d.w.links)
}

// refused runs dial, which must be refused with want, and checks it left
// the stored state, the targets, the assigned teams and every live link as
// they were.
func (d *dialer) refused(what string, want error, live []*Link, dial func() (*Link, []*Link, error)) {
	d.t.Helper()
	stored, targets, teams, links := d.stored(), d.w.DialTargets(), d.w.AssignedTeams(), d.links()
	l, cut, err := dial()
	if !errors.Is(err, want) || l != nil || len(cut) != 0 {
		d.t.Errorf("%s: link %+v, cut %v, error %v, want %v", what, l, cut, err, want)
	}
	if got := d.stored(); got != stored {
		d.t.Errorf("%s: stored state changed from\n%s\nto\n%s", what, stored, got)
	}
	if got := d.w.DialTargets(); !slices.Equal(got, targets) {
		d.t.Errorf("%s: targets changed from %+v to %+v", what, targets, got)
	}
	if got := d.w.AssignedTeams(); !slices.Equal(got, teams) {
		d.t.Errorf("%s: assigned teams changed from %v to %v", what, teams, got)
	}
	if got := d.links(); got != links {
		d.t.Errorf("%s: %d live links, had %d", what, got, links)
	}
	for _, l := range live {
		if !d.w.Current(l) {
			d.t.Errorf("%s: the link of %s at epoch %d was closed", what, l.Team, l.Epoch)
		}
	}
}

func wantTargets(t *testing.T, w *Worker, what string, want ...DialTarget) {
	t.Helper()
	if got := w.DialTargets(); got == nil || !slices.Equal(got, want) {
		t.Errorf("%s: targets %#v, want %+v", what, got, want)
	}
}

func TestDialTargets(t *testing.T) {
	d := newDialer(t, FileStore{Path: filepath.Join(t.TempDir(), "worker.json")})
	wantTargets(t, d.w, "with no order taken")

	b := d.assign(dialB, "b.example.test:443", 3, 5)
	a := d.assign(dialA, "a.example.test:443", 1, 1)
	wantTargets(t, d.w, "two orders taken out of order", a, b)

	got := d.w.DialTargets()
	got[0].Address, got[1].Team = "elsewhere.example.test:443", dialA
	_ = append(got[:1], DialTarget{Team: "tzzzzzzzzzzzz"})
	wantTargets(t, d.w, "after the caller wrote to its copy", a, b)

	d.restart()
	wantTargets(t, d.w, "after a restart", a, b)

	// A certificate at a higher epoch than a's order leaves the order
	// behind: it is no target until an order at that epoch comes.
	if _, _, err := d.w.OpenLink(d.cert(dialA, 2), host(dialA), t0); err != nil {
		t.Fatal(err)
	}
	wantTargets(t, d.w, "a's epoch raised past its order", b)
	assigned(t, d.w, "a's epoch raised past its order", dialA, dialB)
	a = d.assign(dialA, "a.example.test:443", 2, 2)
	wantTargets(t, d.w, "a's order at the raised epoch", a, b)

	d.withdraw(dialA, 2, 3)
	wantTargets(t, d.w, "a withdrawn", b)
	d.remove(dialA, 2, 3)
	wantTargets(t, d.w, "a removed", b)
	if err := d.take(d.order(dialA, ActionAssign, a.Address, 2, 2)); !errors.Is(err, ErrStale) {
		t.Fatalf("a's older assignment: %v", err)
	}
	wantTargets(t, d.w, "a's older assignment refused", b)
	again := d.assign(dialA, a.Address, 2, 4)
	if again == a {
		t.Fatal("a new order made the old target")
	}
	wantTargets(t, d.w, "a assigned anew", again, b)

	d.deny(1, DenyList{Teams: []string{dialA}})
	wantTargets(t, d.w, "a denied", b)
	d.restart()
	wantTargets(t, d.w, "a denied, after a restart", b)
	d.deny(2, DenyList{Workers: []string{"w"}})
	wantTargets(t, d.w, "this machine denied")
	d.deny(3, DenyList{Controllers: []string{placementv1.ControllerName(host(dialB))}})
	wantTargets(t, d.w, "only a controller denied", again, b)
}

// An order stored before references were is assigned and is no target,
// whatever reference a caller offers for it.
func TestDialTargetNeedsTheStoredReference(t *testing.T) {
	d := newDialer(t, FileStore{Path: filepath.Join(t.TempDir(), "worker.json")})
	a := d.assign(dialA, "a.example.test:443", 1, 1)
	d.w.mu.Lock()
	err := d.w.update(func(s *State) { delete(s.ServeRefs, dialA) })
	d.w.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	d.restart()
	assigned(t, d.w, "stored with no reference", dialA)
	wantTargets(t, d.w, "stored with no reference")
	bare := a
	bare.Ref = ""
	for what, target := range map[string]DialTarget{"the order's own reference": a, "no reference": bare} {
		d.refused(what, ErrTarget, nil, func() (*Link, []*Link, error) { return d.dial(target, dialA, 1) })
	}
}

func TestOpenLinkForOpensTheCurrentTarget(t *testing.T) {
	d := newDialer(t, FileStore{Path: filepath.Join(t.TempDir(), "worker.json")})
	a := d.assign(dialA, "a.example.test:443", 2, 1)
	b := d.assign(dialB, "b.example.test:443", 1, 4)
	stored := d.stored()
	la, lb := d.open(a), d.open(b)
	if second := d.open(a); second == la || !d.w.Current(la) {
		t.Error("a second link of a at the same epoch replaced the first")
	}
	if got := d.stored(); got != stored {
		t.Errorf("opening links changed the stored state from\n%s\nto\n%s", stored, got)
	}

	// The link a controller opens itself is checked as before.
	if _, cut, err := d.w.OpenLink(d.cert(dialB, 1), host(dialB), t0); err != nil || len(cut) != 0 || !d.w.Current(lb) {
		t.Errorf("a link b's controller opened: cut %v, %v", cut, err)
	}

	d.restart()
	wantTargets(t, d.w, "after a restart", a, b)
	d.open(a)
	d.open(b)
	if got := d.stored(); got != stored {
		t.Errorf("opening links after a restart changed the stored state from\n%s\nto\n%s", stored, got)
	}
}

func TestOpenLinkForRefusalsChangeNothing(t *testing.T) {
	d := newDialer(t, FileStore{Path: filepath.Join(t.TempDir(), "worker.json")})
	a := d.assign(dialA, "a.example.test:443", 2, 1)
	b := d.assign(dialB, "b.example.test:443", 1, 1)
	live := []*Link{d.open(a), d.open(b)}

	with := func(change func(*DialTarget)) DialTarget {
		target := a
		change(&target)
		return target
	}
	for what, target := range map[string]DialTarget{
		"no target":                       {},
		"a's target under b's name":       with(func(x *DialTarget) { x.Team = dialB }),
		"a's target at another address":   with(func(x *DialTarget) { x.Address = b.Address }),
		"a's target at an earlier epoch":  with(func(x *DialTarget) { x.Epoch = 1 }),
		"a's target at a later epoch":     with(func(x *DialTarget) { x.Epoch = 3 }),
		"a's target under another number": with(func(x *DialTarget) { x.Seq = 2 }),
		"a's target under b's reference":  with(func(x *DialTarget) { x.Ref = b.Ref }),
	} {
		for _, team := range []string{dialA, dialB} {
			d.refused(what+", "+team+" answering", ErrTarget, live, func() (*Link, []*Link, error) { return d.dial(target, team, max(target.Epoch, 1)) })
		}
	}

	d.refused("b's controller on a's target", ErrTarget, live, func() (*Link, []*Link, error) { return d.dial(a, dialB, 2) })
	d.refused("a's controller on b's target", ErrTarget, live, func() (*Link, []*Link, error) { return d.dial(b, dialA, 1) })
	d.refused("a's certificate with b's host key", ErrHostKey, live, func() (*Link, []*Link, error) {
		return d.w.OpenLinkFor(a, d.cert(dialA, 2), host(dialB), t0)
	})
	d.refused("b's certificate with a's host key", ErrHostKey, live, func() (*Link, []*Link, error) {
		return d.w.OpenLinkFor(b, d.cert(dialB, 1), host(dialA), t0)
	})
	// OpenLink takes a certificate at a higher epoch and closes the
	// team's links. A link this machine dialed does neither.
	d.refused("a's certificate at a later epoch", ErrStaleEpoch, live, func() (*Link, []*Link, error) { return d.dial(a, dialA, 3) })
	d.refused("a's certificate at an earlier epoch", ErrStaleEpoch, live, func() (*Link, []*Link, error) { return d.dial(a, dialA, 1) })
	d.refused("b's certificate at a later epoch", ErrStaleEpoch, live, func() (*Link, []*Link, error) { return d.dial(b, dialB, 2) })
	d.refused("a certificate under another key", ErrDocument, live, func() (*Link, []*Link, error) {
		forged := checktest.Sign(d.s.placement, signed.TeamCertificate, TeamCertificate{
			Version: 1, Operator: "o", CellID: "c", TeamID: dialA, Epoch: 2, PublicKey: placementv1.ControllerName(host(dialA)),
			IssuedAt: signed.At(t0), NotAfter: signed.At(t0.Add(time.Hour)),
		})
		return d.w.OpenLinkFor(a, forged, host(dialA), t0)
	})
	d.refused("a's certificate after its end", ErrExpired, live, func() (*Link, []*Link, error) {
		return d.w.OpenLinkFor(a, d.cert(dialA, 2), host(dialA), t0.Add(2*time.Hour))
	})

	// The same address under a new number is another assignment.
	reissued := d.assign(dialA, a.Address, 2, 2)
	d.refused("a's target before its order came again", ErrTarget, live, func() (*Link, []*Link, error) { return d.dial(a, dialA, 2) })
	live = append(live, d.open(reissued))

	// A withdrawal at the same epoch keeps b's link and ends its target.
	d.withdraw(dialB, 1, 2)
	wantTargets(t, d.w, "b withdrawn", reissued)
	d.refused("b's target once b is withdrawn", ErrTarget, live, func() (*Link, []*Link, error) { return d.dial(b, dialB, 1) })
	d.restart()
	live = []*Link{d.open(reissued)}
	d.refused("b's target once b is withdrawn, after a restart", ErrTarget, live, func() (*Link, []*Link, error) { return d.dial(b, dialB, 1) })

	d.remove(dialB, 1, 2)
	d.refused("b's target once b is removed", ErrTarget, live, func() (*Link, []*Link, error) { return d.dial(b, dialB, 1) })

	c := d.assign("tcccccccccccc", "c.example.test:443", 1, 1)
	live = append(live, d.open(c))
	d.deny(1, DenyList{Controllers: []string{placementv1.ControllerName(host(dialA))}})
	if d.w.Current(live[0]) {
		t.Fatal("the link of a denied controller stayed open")
	}
	d.refused("a's target once its controller is denied", ErrDenied, live[1:], func() (*Link, []*Link, error) { return d.dial(reissued, dialA, 2) })
}

// A target read before its team's assignment changed opens nothing after,
// however the dial and the change interleave.
func TestOpenLinkForWhileTheAssignmentChanges(t *testing.T) {
	d := newDialer(t, &failingStore{})
	target := d.assign(dialA, "a.example.test:443", 1, 1)
	other := d.assign(dialB, "b.example.test:443", 1, 1)
	kept := d.open(other)
	for epoch := int64(2); epoch <= 20; epoch++ {
		certificate := d.cert(dialA, target.Epoch)
		opened := make(chan *Link, 16)
		var wg sync.WaitGroup
		for range cap(opened) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if l, _, err := d.w.OpenLinkFor(target, certificate, host(dialA), t0); err == nil {
					opened <- l
				} else if !errors.Is(err, ErrTarget) {
					t.Errorf("a dial to the earlier target: %v", err)
				}
			}()
		}
		next := d.assign(dialA, target.Address, epoch, epoch)
		wg.Wait()
		close(opened)
		for l := range opened {
			if d.w.Current(l) {
				t.Fatalf("a link at epoch %d is live with the team at %d", l.Epoch, epoch)
			}
		}
		if _, _, err := d.dial(target, dialA, target.Epoch); !errors.Is(err, ErrTarget) {
			t.Fatalf("the earlier target after the change: %v", err)
		}
		if _, _, err := d.dial(target, dialA, epoch); !errors.Is(err, ErrTarget) {
			t.Fatalf("the earlier target with the new certificate: %v", err)
		}
		d.w.mu.Lock()
		highest, links := d.w.state.Epochs[dialA], len(d.w.links)
		d.w.mu.Unlock()
		if highest != epoch || links != 1 || !d.w.Current(kept) {
			t.Fatalf("after the change to epoch %d: epoch %d, %d live links, b's link live %v", epoch, highest, links, d.w.Current(kept))
		}
		wantTargets(t, d.w, "after the change", next, other)
		target = next
	}
}
