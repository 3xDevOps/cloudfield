package fleetsession

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// stagedFor is the binding of the create that lot.stated signs for team.
func stagedFor(team string) hostvm.Binding {
	return hostvm.Binding{Team: teamkey.Key(team), Run: "run-1", Generation: 1, Create: orderCreate}
}

// kept counts how often a stage's keep step ran.
type kept struct{ runs int }

func (k *kept) keep() error {
	k.runs++
	return nil
}

// A controller stages only for a create of its own team that nothing else
// on the machine stands in the way of, while the machine takes a new VM
// for the team. The keep step runs with the session's turn held: no create
// of the session is carried out meanwhile.
func TestAStageIsKeptOnlyForACreateTheSessionHasNothingElseOf(t *testing.T) {
	h := newLot(t, true)
	ctx, l := h.on(teamA, firstOfA)
	other, otherLink := h.on(teamB, onlyOfB)
	statement := h.stated(teamA, firstOfA, nil)

	k := &kept{}
	if err := h.service.Staging(t.Context(), l, stagedFor(teamA), k.keep); err != nil || k.runs != 1 {
		t.Fatalf("a stage for a session with nothing here = %v, kept %d times", err, k.runs)
	}
	failed := errors.New("the disks were not kept")
	if err := h.service.Staging(t.Context(), l, stagedFor(teamA), func() error { return failed }); !errors.Is(err, failed) {
		t.Errorf("a keep step that failed was answered %v", err)
	}

	for _, c := range []struct {
		name string
		link *workercheck.Link
		edit func(*hostvm.Binding)
	}{
		{"another team's create", l, func(b *hostvm.Binding) { b.Team = teamkey.Key(teamB) }},
		{"this team's create on another team's link", otherLink, nil},
		{"no create", l, func(b *hostvm.Binding) { b.Create = "" }},
		{"no generation", l, func(b *hostvm.Binding) { b.Generation = 0 }},
		{"no session", l, func(b *hostvm.Binding) { b.Run = "" }},
	} {
		b := stagedFor(teamA)
		if c.edit != nil {
			c.edit(&b)
		}
		refused := &kept{}
		if err := h.service.Staging(t.Context(), c.link, b, refused.keep); !errors.Is(err, ErrStageRefused) || refused.runs != 0 {
			t.Errorf("a stage with %s = %v, kept %d times", c.name, err, refused.runs)
		}
	}

	// The turn: a create of the session waits for the stage's keep step.
	waited := false
	err := h.service.Staging(t.Context(), l, stagedFor(teamA), func() error {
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

	if reply := h.create(ctx, statement, createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	again := &kept{}
	if err = h.service.Staging(t.Context(), l, stagedFor(teamA), again.keep); err != nil || again.runs != 1 {
		t.Errorf("a stage for the create that made the session's VM = %v, kept %d times", err, again.runs)
	}
	for _, c := range []struct {
		name string
		link *workercheck.Link
		edit func(*hostvm.Binding)
	}{
		{"another create of the generation", l, func(b *hostvm.Binding) { b.Create = "create0000000002" }},
		{"another generation", l, func(b *hostvm.Binding) { b.Generation = 2 }},
	} {
		b := stagedFor(teamA)
		c.edit(&b)
		refused := &kept{}
		if err = h.service.Staging(t.Context(), c.link, b, refused.keep); !errors.Is(err, ErrStageRefused) || refused.runs != 0 {
			t.Errorf("a stage for %s of a session with a VM here = %v, kept %d times", c.name, err, refused.runs)
		}
	}
	_, beside := h.on(teamA, testKey(21))
	refused := &kept{}
	if err = h.service.Staging(t.Context(), beside, stagedFor(teamA), refused.keep); !errors.Is(err, ErrStageRefused) || refused.runs != 0 {
		t.Errorf("the team's other controller staged for a session with a VM here: %v, kept %d times", err, refused.runs)
	}
	// Team B's own session of the same name is its own.
	theirs := &kept{}
	if err = h.service.Staging(other, otherLink, stagedFor(teamB), theirs.keep); err != nil || theirs.runs != 1 {
		t.Errorf("another team's stage for its own session of the same name = %v, kept %d times", err, theirs.runs)
	}

	h.s.LocalReady(false)
	closed := &kept{}
	if err = h.service.Staging(t.Context(), l, stagedFor(teamA), closed.keep); !errors.Is(err, ErrStageRefused) || closed.runs != 0 {
		t.Errorf("a stage on a machine that takes no new VM = %v, kept %d times", err, closed.runs)
	}
	h.s.LocalReady(true)
	h.s.CloseLink(l)
	if err = h.service.Staging(t.Context(), l, stagedFor(teamA), closed.keep); status.Code(err) != codes.PermissionDenied || closed.runs != 0 {
		t.Errorf("a stage on a link that ended = %v, kept %d times", err, closed.runs)
	}
}

// A discard removes the VM its create made while that VM never started,
// retires the generation and then runs its keep step, also on a machine
// that takes no new VM. Asked again it removes nothing more. A VM that
// started is not discarded.
func TestADiscardRemovesOnlyAVMThatNeverStarted(t *testing.T) {
	h := newLot(t, true)
	ctx, l := h.on(teamA, firstOfA)
	_, beside := h.on(teamA, testKey(21))
	statement := h.stated(teamA, firstOfA, nil)
	if reply := h.create(ctx, statement, createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}

	for name, c := range map[string]struct {
		link *workercheck.Link
		edit func(*hostvm.Binding)
	}{
		"another create":              {l, func(b *hostvm.Binding) { b.Create = "create0000000002" }},
		"another generation":          {l, func(b *hostvm.Binding) { b.Generation = 2 }},
		"the team's other controller": {beside, func(*hostvm.Binding) {}},
	} {
		b := stagedFor(teamA)
		c.edit(&b)
		refused := &kept{}
		if err := h.service.Discarding(t.Context(), c.link, b, refused.keep); !errors.Is(err, ErrStageRefused) || refused.runs != 0 {
			t.Errorf("a discard for %s = %v, kept %d times", name, err, refused.runs)
		}
	}
	if made, err := h.teams.Made(ctx, "run-1"); err != nil || made != 1 || h.recorded() != 1 {
		t.Fatalf("after the refused discards the machine holds generation %d, %v, and the checks %d", made, err, h.recorded())
	}

	h.s.LocalReady(false)
	k := &kept{}
	if err := h.service.Discarding(t.Context(), l, stagedFor(teamA), k.keep); err != nil || k.runs != 1 {
		t.Fatalf("the discard of a VM that never started = %v, kept %d times", err, k.runs)
	}
	if made, err := h.teams.Made(ctx, "run-1"); err != nil || made != 0 || h.recorded() != 0 {
		t.Errorf("after the discard the machine holds generation %d, %v, and the checks %d", made, err, h.recorded())
	}
	if err := h.service.Discarding(t.Context(), l, stagedFor(teamA), k.keep); err != nil || k.runs != 2 {
		t.Errorf("the same discard again = %v, kept %d times", err, k.runs)
	}
	h.s.LocalReady(true)
	// The generation is used: nothing is staged for it again.
	if err := h.service.Staging(t.Context(), l, stagedFor(teamA), k.keep); !errors.Is(err, ErrStageRefused) || k.runs != 2 {
		t.Errorf("a stage for a generation that was discarded = %v, kept %d times", err, k.runs)
	}

	// Team B's VM started: it is not discarded.
	theirs, theirLink := h.on(teamB, onlyOfB)
	if reply := h.create(theirs, h.stated(teamB, onlyOfB, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("team B's create = %v", reply)
	}
	if reply := h.boot(theirs, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("team B's first boot = %v", reply)
	}
	started := &kept{}
	if err := h.service.Discarding(t.Context(), theirLink, stagedFor(teamB), started.keep); !errors.Is(err, ErrStageRefused) || started.runs != 0 {
		t.Errorf("the discard of a VM that started = %v, kept %d times", err, started.runs)
	}
	if made, err := h.teams.Made(theirs, "run-1"); err != nil || made != 1 {
		t.Errorf("after the refused discard team B's VM is of generation %d, %v", made, err)
	}
}
