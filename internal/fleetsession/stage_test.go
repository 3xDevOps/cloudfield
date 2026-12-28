package fleetsession

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// stagedFor is the binding of the create that lot.stated signs for team.
func stagedFor(team string) hostvm.Binding {
	return hostvm.Binding{Team: teamkey.Key(team), Run: "run-1", Generation: 1, Create: orderCreate}
}

// step asks for one step and reports its error and whether keep ran.
func (h *lot) step(l *workercheck.Link, b hostvm.Binding, step string) (ran bool, err error) {
	err = h.service.Staged(h.t.Context(), l, b, step, func() error {
		ran = true
		return nil
	})
	return ran, err
}

// A controller stages only for a session of its own team that has nothing
// on the machine, while the machine takes a new VM for the team. Each
// step's keep runs with the session's turn held: no create of the session
// is carried out meanwhile.
func TestAStepIsKeptOnlyForASessionWithNothingHere(t *testing.T) {
	h := newLot(t, true)
	ctx, l := h.on(teamA, firstOfA)
	_, otherLink := h.on(teamB, onlyOfB)
	statement := h.stated(teamA, firstOfA, nil)

	for _, step := range []string{StageStep, FreshStep, DiscardStep} {
		if ran, err := h.step(l, stagedFor(teamA), step); err != nil || !ran {
			t.Fatalf("a %s for a session with nothing here = %v, kept: %v", step, err, ran)
		}
	}
	failed := errors.New("the disks were not kept")
	if err := h.service.Staged(t.Context(), l, stagedFor(teamA), StageStep, func() error { return failed }); !errors.Is(err, failed) {
		t.Errorf("a keep that failed was answered %v", err)
	}

	for _, c := range []struct {
		name string
		link *workercheck.Link
		step string
		edit func(*hostvm.Binding)
	}{
		{"another team's create", l, StageStep, func(b *hostvm.Binding) { b.Team = teamkey.Key(teamB) }},
		{"this team's create on another team's link", otherLink, DiscardStep, func(*hostvm.Binding) {}},
		{"no create", l, StageStep, func(b *hostvm.Binding) { b.Create = "" }},
		{"no generation", l, DiscardStep, func(b *hostvm.Binding) { b.Generation = 0 }},
		{"no session", l, FreshStep, func(b *hostvm.Binding) { b.Run = "" }},
		{"a step nobody knows", l, "unmake", func(*hostvm.Binding) {}},
	} {
		b := stagedFor(teamA)
		c.edit(&b)
		if ran, err := h.step(c.link, b, c.step); !errors.Is(err, ErrStageRefused) || ran {
			t.Errorf("a %s with %s = %v, kept: %v", c.step, c.name, err, ran)
		}
	}

	// The turn: a create of the session waits for the step's keep.
	waited := false
	err := h.service.Staged(t.Context(), l, stagedFor(teamA), StageStep, func() error {
		brief, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		_, createErr := h.service.Create(brief, statement, createCall("op-create", 2))
		waited = status.Code(createErr) == codes.DeadlineExceeded
		return nil
	})
	if err != nil || !waited {
		t.Fatalf("a create during a stage of its session was carried out, or the stage failed: %v", err)
	}
	if h.recorded() != 0 {
		t.Fatal("the create that waited for the stage was written down")
	}

	// A machine that takes no new VM stages nothing, and still discards.
	h.s.LocalReady(false)
	for _, step := range []string{StageStep, FreshStep} {
		if ran, stepErr := h.step(l, stagedFor(teamA), step); !errors.Is(stepErr, ErrStageRefused) || ran {
			t.Errorf("a %s on a machine that takes no new VM = %v, kept: %v", step, stepErr, ran)
		}
	}
	if ran, stepErr := h.step(l, stagedFor(teamA), DiscardStep); stepErr != nil || !ran {
		t.Errorf("a discard on a machine that takes no new VM = %v, kept: %v", stepErr, ran)
	}
	h.s.LocalReady(true)

	h.s.CloseLink(l)
	if ran, stepErr := h.step(l, stagedFor(teamA), DiscardStep); status.Code(stepErr) != codes.PermissionDenied || ran {
		t.Errorf("a discard on a link that ended = %v, kept: %v", stepErr, ran)
	}
}

// Once a create of the session was written down here, nothing staged for
// the session is discarded and nothing is staged for it again: not for
// that create, not for another, not by the team's other controller, and
// not after the generation ended. Another team's session of the same name
// is its own.
func TestNothingIsDiscardedForASessionThatHasACreateHere(t *testing.T) {
	h := newLot(t, true)
	ctx, l := h.on(teamA, firstOfA)
	_, beside := h.on(teamA, testKey(21))
	_, otherLink := h.on(teamB, onlyOfB)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}

	held := func(when string) {
		t.Helper()
		for name, c := range map[string]struct {
			link *workercheck.Link
			edit func(*hostvm.Binding)
		}{
			"the create that was written down": {l, func(*hostvm.Binding) {}},
			"another create":                   {l, func(b *hostvm.Binding) { b.Create = "create0000000002" }},
			"another generation":               {l, func(b *hostvm.Binding) { b.Generation = 2 }},
			"the team's other controller":      {beside, func(*hostvm.Binding) {}},
		} {
			b := stagedFor(teamA)
			c.edit(&b)
			if ran, err := h.step(c.link, b, DiscardStep); !errors.Is(err, ErrStageHeld) || ran {
				t.Errorf("%s, a discard for %s = %v, kept: %v", when, name, err, ran)
			}
			if ran, err := h.step(c.link, b, StageStep); !errors.Is(err, ErrStageRefused) || errors.Is(err, ErrStageHeld) || ran {
				t.Errorf("%s, a stage for %s = %v, kept: %v", when, name, err, ran)
			}
		}
	}
	held("with a VM made and never started")
	if made, err := h.teams.Made(ctx, "run-1"); err != nil || made != 1 || h.recorded() != 1 {
		t.Fatalf("the refused steps left the machine with generation %d, %v, and the checks with %d", made, err, h.recorded())
	}
	if ran, err := h.step(otherLink, stagedFor(teamB), DiscardStep); err != nil || !ran {
		t.Errorf("another team's discard for its own session of the same name = %v, kept: %v", err, ran)
	}

	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the first boot = %v", reply)
	}
	held("with a VM that started")
}

// A generation that ended on this machine has nothing staged or discarded
// for it again by the controller that made it.
func TestNothingIsDiscardedForAGenerationThatEndedHere(t *testing.T) {
	h := newLot(t, true)
	ctx, l := h.on(teamA, firstOfA)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	// As a release leaves them: the machine holds no VM of the session,
	// and the checks retired the generation.
	gone, err := h.teams.Call(ctx, &hostpb.CallRequest{OpId: "op-destroy", RunId: "run-1", Generation: 1, Seq: 3, Op: "destroy"})
	if err != nil || gone.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the machine's removal = %v, %v", gone, err)
	}
	h.yard.mu.Lock()
	delete(h.yard.vms, teamA+"-run-1")
	h.yard.mu.Unlock()
	if made, madeErr := h.teams.Made(ctx, "run-1"); madeErr != nil || made != 0 {
		t.Fatalf("after the removal the machine holds generation %d, %v", made, madeErr)
	}
	if err = h.s.worker.Destroy(l, "run-1", 1); err != nil {
		t.Fatal(err)
	}
	if ran, err := h.step(l, stagedFor(teamA), DiscardStep); !errors.Is(err, ErrStageHeld) || ran {
		t.Errorf("a discard for a generation that ended here = %v, kept: %v", err, ran)
	}
}

// A stage or a fresh checkout that was kept and is asked again with the
// same request, as when its answer was lost, is answered as kept and not
// carried out again, also after a restart, but only while the disks of
// that create read as ready. Another request, another step, another
// create and a session that has a create by then are not answered so.
func TestAKeptStepAskedAgainIsAnsweredAsKeptOnlyWhileItsDisksAreReady(t *testing.T) {
	h := newLot(t, true)
	dir := filepath.Join(h.dir, "host", "staged")
	var ready error
	asked := 0
	bind := func() {
		h.service.BindStages(dir, func(_ context.Context, b hostvm.Binding) error {
			if b != stagedFor(teamA) {
				t.Errorf("the disks of %+v were read", b)
			}
			asked++
			return ready
		})
	}
	bind()
	_, l := h.on(teamA, firstOfA)
	runs := 0
	var failing error
	keep := func() error {
		runs++
		return failing
	}
	step := func(on *workercheck.Link, b hostvm.Binding, name, request string) error {
		t.Helper()
		return h.service.Staged(StageRequest(t.Context(), request), on, b, name, keep)
	}

	if err := step(l, stagedFor(teamA), FreshStep, "request-1"); err != nil || runs != 1 || asked != 0 {
		t.Fatalf("the first fresh checkout = %v, carried out %d times, disks read %d times", err, runs, asked)
	}
	if err := step(l, stagedFor(teamA), FreshStep, "request-1"); err != nil || runs != 1 || asked != 1 {
		t.Fatalf("the same request again = %v, carried out %d times, disks read %d times", err, runs, asked)
	}

	other := stagedFor(teamA)
	other.Create = "create0000000002"
	for _, c := range []struct {
		name  string
		again func() error
	}{
		{"no request", func() error { return h.service.Staged(t.Context(), l, stagedFor(teamA), FreshStep, keep) }},
		{"another step", func() error { return step(l, stagedFor(teamA), StageStep, "request-1") }},
		{"disks that are not ready", func() error {
			ready = errors.New("the checkout disk is not ready")
			defer func() { ready = nil }()
			read := asked
			err := step(l, stagedFor(teamA), FreshStep, "request-1")
			if asked != read+1 {
				t.Errorf("the disks were read %d times for a request that was kept before", asked-read)
			}
			return err
		}},
		{"another request", func() error { return step(l, stagedFor(teamA), FreshStep, "request-2") }},
	} {
		before := runs
		if err := c.again(); err != nil || runs != before+1 {
			t.Errorf("a step with %s = %v, carried out %d more times", c.name, err, runs-before)
		}
	}
	// The last of those wrote its own request down in place of the first.
	if err := step(l, stagedFor(teamA), FreshStep, "request-1"); err != nil {
		t.Fatal(err)
	}
	before := runs
	if err := step(l, other, FreshStep, "request-1"); err != nil || runs != before+1 {
		t.Errorf("the same request for another create = %v, carried out %d more times", err, runs-before)
	}
	if err := step(l, stagedFor(teamA), FreshStep, "request-1"); err != nil || runs != before+2 {
		t.Errorf("the first create's request after another create's was kept = %v, carried out %d more times", err, runs-before)
	}

	// A restart of the machine's service keeps what was written down.
	h.restart()
	bind()
	ctx, l := h.on(teamA, firstOfA)
	before = runs
	if err := step(l, stagedFor(teamA), FreshStep, "request-1"); err != nil || runs != before {
		t.Errorf("after a restart the same request = %v, carried out %d more times", err, runs-before)
	}
	_, otherLink := h.on(teamB, onlyOfB)
	if err := step(otherLink, stagedFor(teamB), FreshStep, "request-1"); err != nil || runs != before+1 {
		t.Errorf("another team's first request with the same digest = %v, carried out %d more times", err, runs-before)
	}

	// A step that failed is not written down as kept.
	failing = errors.New("the disks were not kept")
	if err := step(otherLink, stagedFor(teamB), FreshStep, "request-9"); !errors.Is(err, failing) {
		t.Errorf("a step whose keep failed = %v", err)
	}
	failing = nil
	before = runs
	if err := step(otherLink, stagedFor(teamB), FreshStep, "request-9"); err != nil || runs != before+1 {
		t.Errorf("the request of a step that failed, asked again = %v, carried out %d more times", err, runs-before)
	}

	// A discard forgets the request, and a session with a create is
	// refused whatever was written down.
	if err := step(l, stagedFor(teamA), DiscardStep, "request-3"); err != nil {
		t.Fatal(err)
	}
	before = runs
	if err := step(l, stagedFor(teamA), FreshStep, "request-1"); err != nil || runs != before+1 {
		t.Errorf("the request after its discard = %v, carried out %d more times", err, runs-before)
	}
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	before = runs
	if err := step(l, stagedFor(teamA), FreshStep, "request-1"); !errors.Is(err, ErrStageRefused) || runs != before {
		t.Errorf("a kept request for a session that has a create by now = %v, carried out %d more times", err, runs-before)
	}
}
