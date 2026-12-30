package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// raised assigns team A at epoch 4, which closes its links at 3, and is a
// call on a new link there of the controller that holds host. Nothing is
// created again: the VMs and their records are the ones made at epoch 3.
func (r *releasing) raised(host ed25519.PrivateKey) (context.Context, *workercheck.Link) {
	r.t.Helper()
	if err := r.assign(r.s, teamA, 4, 2); err != nil {
		r.t.Fatal(err)
	}
	l, _, err := r.connect(r.s, teamA, 4, host)
	if err != nil {
		r.t.Fatal(err)
	}
	return WithLink(r.t.Context(), l), l
}

// residentStill fails the test unless the fleet's order to remove team A,
// withdrawn at epoch 4, is refused for the VMs the team still has here.
func (r *releasing) residentStill(what string) {
	r.t.Helper()
	if err := r.order(r.s, teamA, workercheck.ActionWithdraw, 4, 3); err != nil {
		r.t.Fatalf("%s: withdraw team A: %v", what, err)
	}
	if err := r.remove(r.s, teamA, 4, 3); !errors.Is(err, workercheck.ErrResident) {
		r.t.Errorf("%s: the order to remove team A, which has VMs here: %v, want ErrResident", what, err)
	}
}

// A controller that comes back with the key its VMs are recorded under,
// at a higher epoch of its team, releases a VM made at the earlier one:
// the operation is of the new link's epoch and names the admission of the
// create as it was. The same operation again is answered the same and
// removes nothing more.
func TestAVMMadeAtAnEarlierEpochIsReleasedOnALinkOfTheSameKey(t *testing.T) {
	r := newReleasing(t)
	ctx, l := r.raised(firstOfA)

	if got, err := r.service.Release(r.ctx, r.op); err == nil {
		t.Fatalf("Release on the link at epoch 3, which the epoch closed: %+v", got)
	}
	if got, err := r.service.Release(ctx, r.op); !errors.Is(err, workerrelease.ErrRefused) {
		t.Fatalf("Release of an operation of epoch 3 on the link at 4: %+v, %v", got, err)
	}
	r.untouched("before an operation of the link's epoch")

	op := r.operation("operation-2", l, firstOfA)
	if op.Epoch != 4 || op.Request.Admission.Epoch != 3 {
		t.Fatalf("the operation is of epoch %d and its create's admission of %d", op.Epoch, op.Request.Admission.Epoch)
	}
	want := confirmationOf(t, op)
	if got, err := r.service.Release(ctx, op); err != nil || got != want {
		t.Fatalf("Release: %+v, %v; want %+v", got, err, want)
	}
	if r.holds(teamA) || r.records(teamA, 2) {
		t.Error("team A's VM or its record is still here")
	}
	if !r.holds(teamB) || !r.records(teamB, 2) {
		t.Error("team B's VM of the same session and generation, or its record, is gone")
	}
	if got, err := r.service.Release(ctx, op); err != nil || got != want {
		t.Fatalf("Release again: %+v, %v; want %+v", got, err, want)
	}
	if calls := r.machine.called(); !slices.Equal(calls, []string{"release " + teamA + "-" + releaseRun}) {
		t.Errorf("the machine was asked %v", calls)
	}
}

// A controller of the same team with another key, at a higher epoch, is
// answered as one that has no such session: it reads and releases nothing
// of the VMs recorded under the first key, whichever key its operation
// names. They and their records stand, and the fleet's order to remove
// the team is still refused for them.
func TestAControllerWithAnotherKeyReleasesNothingOfTheTeamsEarlierVMs(t *testing.T) {
	r := newReleasing(t)
	other := testKey(14)
	ctx, l := r.raised(other)

	if record, err := r.s.worker.VM(l, releaseRun); !errors.Is(err, workercheck.ErrNoSuchSession) {
		t.Errorf("the record read on a link of another key: %+v, %v", record, err)
	}
	if own, err := r.s.worker.List(l); err != nil || len(own) != 0 {
		t.Errorf("the VMs listed on a link of another key: %+v, %v", own, err)
	}
	for name, host := range map[string]ed25519.PrivateKey{"its own key": other, "the first key": firstOfA} {
		op := r.operation("operation-2", l, host)
		for range 2 {
			if got, err := r.service.Release(ctx, op); !errors.Is(err, workerrelease.ErrRefused) || got != (workerrelease.Confirmation{}) {
				t.Errorf("Release of an operation that names %s: %+v, %v", name, got, err)
			}
		}
	}
	r.untouched("another key")
	r.residentStill("another key")
	r.untouched("another key, after the order to remove the team")
}

// A VM that was made and never booted has nothing a release's receipts
// cover. Its own controller's operation, whole in every member, names a
// wake and an inventory the machine does not hold of it, and is refused
// at a higher epoch as at the first, however often it is sent. The VM and
// its record are left as they were, and stay counted against the team's
// removal.
func TestAVMThatNeverBootedIsNotReleasedAtAHigherEpoch(t *testing.T) {
	r := newReleasing(t)
	key := teamA + "-" + releaseRun
	held := r.machine.vms[key]
	held.Booted, held.Wake = false, 0
	r.machine.vms[key] = held
	ctx, l := r.raised(firstOfA)

	op := r.operation("operation-2", l, firstOfA)
	for range 2 {
		if got, err := r.service.Release(ctx, op); !errors.Is(err, workerrelease.ErrRefused) || got != (workerrelease.Confirmation{}) {
			t.Errorf("Release of a VM that never booted: %+v, %v", got, err)
		}
	}
	if now := r.machine.vms[key]; now.Booted || now.Wake != 0 || !slices.Equal(now.Checkouts, []string{releaseRun}) {
		t.Errorf("the VM that never booted is now booted: %v, at wake %d, with checkouts %v", now.Booted, now.Wake, now.Checkouts)
	}
	r.untouched("never booted")
	r.residentStill("never booted")
	r.untouched("never booted, after the order to remove the team")
}

func TestReleaseConfirmationAfterEpochChange(t *testing.T) {
	r := newReleasing(t)
	want := confirmationOf(t, r.op)
	if _, err := r.service.Release(r.ctx, r.op); err != nil {
		t.Fatal(err)
	}
	r.bind()
	ctx, _ := r.raised(firstOfA)
	if got, err := r.service.Release(ctx, r.op); !errors.Is(err, workerrelease.ErrRefused) || got != (workerrelease.Confirmation{}) {
		t.Fatalf("Release: %+v, %v", got, err)
	}
	changed := r.op
	changed.Wake++
	future := r.op
	future.Epoch = 5
	for _, op := range []workerrelease.Operation{changed, future} {
		if got, err := r.service.LookupRelease(ctx, op); !errors.Is(err, workerrelease.ErrRefused) || got != (workerrelease.Confirmation{}) {
			t.Fatalf("changed operation: %+v, %v", got, err)
		}
	}
	for range 2 {
		if got, err := r.service.LookupRelease(ctx, r.op); err != nil || got != want {
			t.Fatalf("confirmation: %+v, %v, want %+v", got, err, want)
		}
	}
	if calls := r.machine.called(); !slices.Equal(calls, []string{"release " + teamA + "-" + releaseRun}) {
		t.Errorf("machine calls: %v", calls)
	}
}

func TestReleaseConfirmationBeforeRetirement(t *testing.T) {
	r := newReleasing(t)
	if err := r.kept.Decide(r.op, "vm-of-"+teamA); err != nil {
		t.Fatal(err)
	}
	if err := r.machine.remove(teamA+"-"+releaseRun, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := r.kept.Removed(r.op); err != nil {
		t.Fatal(err)
	}
	ctx, _ := r.raised(firstOfA)
	if got, err := r.service.LookupRelease(ctx, r.op); !errors.Is(err, workerrelease.ErrRefused) || got != (workerrelease.Confirmation{}) {
		t.Fatalf("confirmation: %+v, %v", got, err)
	}
	if !r.records(teamA, 2) || len(r.machine.called()) != 0 {
		t.Fatal("expected the original record and no machine calls")
	}
}

func TestReleaseConfirmationAfterAnotherGeneration(t *testing.T) {
	r := newReleasing(t)
	if _, err := r.service.Release(r.ctx, r.op); err != nil {
		t.Fatal(err)
	}
	r.s.Close()
	if err := r.teams.Close(); err != nil {
		t.Fatal(err)
	}
	state := r.checks()
	state.Generations[teamA+"/"+releaseRun] = 3
	store := workercheck.FileStore{Path: filepath.Join(r.dir, "host", "checks.json")}
	if err := store.Save(state); err != nil {
		t.Fatal(err)
	}
	r.open()
	r.bind()
	ctx, _ := r.raised(firstOfA)
	if got, err := r.service.LookupRelease(ctx, r.op); !errors.Is(err, workerrelease.ErrRefused) || got != (workerrelease.Confirmation{}) {
		t.Fatalf("confirmation: %+v, %v", got, err)
	}
}

func TestReleaseLookupOnAnotherController(t *testing.T) {
	r := newReleasing(t)
	if _, err := r.service.Release(r.ctx, r.op); err != nil {
		t.Fatal(err)
	}
	ctx, _ := r.raised(testKey(14))
	if got, err := r.service.LookupRelease(ctx, r.op); !errors.Is(err, workerrelease.ErrRefused) || got != (workerrelease.Confirmation{}) {
		t.Fatalf("confirmation: %+v, %v", got, err)
	}
}
