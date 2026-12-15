package carry_test

import (
	"context"
	"errors"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

type ciFake struct {
	reason   carry.Reason
	fallback bool
	err      error
}

func (c ciFake) Fallback(context.Context, domain.RunID) (carry.Reason, bool, error) {
	return c.reason, c.fallback, c.err
}

func TestCarryModeGateWalk(t *testing.T) {
	ctx := context.Background()
	type want struct {
		mode             carry.Mode
		reason           carry.Reason
		liftable, lifted bool
	}
	check := func(t *testing.T, f *fixture, run domain.RunID, carried bool, w want) {
		t.Helper()
		mode, reason, liftable, lifted, err := f.svc.ModeOf(ctx, run, carried)
		if err != nil {
			t.Fatal(err)
		}
		if got := (want{mode, reason, liftable, lifted}); got != w {
			t.Fatalf("mode = %+v, want %+v", got, w)
		}
	}

	t.Run("not carried", func(t *testing.T) {
		f := newFixture(t)
		r := f.run(t, f.owner.ID)
		f.start(t, r.ID, "sb-1", false, "")
		check(t, f, r.ID, false, want{mode: carry.ModeOff})
	})
	t.Run("taken over", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		check(t, f, r.ID, false, want{mode: carry.ModeOff})
	})
	t.Run("confined", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		check(t, f, r.ID, true, want{mode: carry.ModeConfined, liftable: true})
	})
	for _, reason := range []carry.Reason{carry.ReasonMachine, carry.ReasonNoProxy, carry.ReasonLFS,
		carry.ReasonDefaultBranch, carry.ReasonAccountDirLogin} {
		t.Run("fallback "+string(reason), func(t *testing.T) {
			f := newFixture(t)
			r := f.run(t, f.owner.ID)
			f.marks.Mark(r.ID, true)
			f.start(t, r.ID, "sb-1", false, reason)
			check(t, f, r.ID, true, want{mode: carry.ModeFallback, reason: reason})
		})
	}
	t.Run("fallback by the repository's workflow permission", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		f.svc.SetCI(ciFake{reason: "ci_write", fallback: true})
		check(t, f, r.ID, true, want{mode: carry.ModeFallback, reason: "ci_write"})
		f.svc.SetCI(ciFake{})
		check(t, f, r.ID, true, want{mode: carry.ModeConfined, liftable: true})
	})
	t.Run("running with no sandbox", func(t *testing.T) {
		f := newFixture(t)
		r := f.run(t, f.owner.ID)
		check(t, f, r.ID, true, want{mode: carry.ModeFallback, reason: carry.ReasonRunning})
	})
	t.Run("running in a sandbox from before the mark", func(t *testing.T) {
		f := newFixture(t)
		r := f.run(t, f.owner.ID)
		f.start(t, r.ID, "sb-1", false, "")
		check(t, f, r.ID, true, want{mode: carry.ModeFallback, reason: carry.ReasonRunning})
	})
	t.Run("lifted and undone", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		if err := f.svc.Lift(ctx, r.ID, person(f.owner)); err != nil {
			t.Fatal(err)
		}
		check(t, f, r.ID, true, want{mode: carry.ModeConfined, lifted: true})
		if err := f.svc.Undo(ctx, r.ID, person(f.owner)); err != nil {
			t.Fatal(err)
		}
		check(t, f, r.ID, true, want{mode: carry.ModeConfined, liftable: true})
	})
	t.Run("workflow permission unreadable", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		f.svc.SetCI(ciFake{err: errors.New("read failed")})
		if mode, _, _, _, err := f.svc.ModeOf(ctx, r.ID, true); err == nil || mode != carry.ModeOff {
			t.Fatalf("mode %s err %v, want off and an error", mode, err)
		}
	})
	t.Run("store unreadable", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		if err := f.db.Close(); err != nil {
			t.Fatal(err)
		}
		if mode, _, _, _, err := f.svc.ModeOf(ctx, r.ID, true); err == nil || mode != carry.ModeOff {
			t.Fatalf("mode %s err %v, want off and an error", mode, err)
		}
	})
}

func TestRunningSessionMarkedStaysUnconfinedUntilNextStart(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.run(t, f.owner.ID)
	f.start(t, r.ID, "sb-before", false, "")

	f.marks.Mark(r.ID, true)
	mode, reason, liftable, _, err := f.svc.ModeOf(ctx, r.ID, true)
	if err != nil || mode != carry.ModeFallback || reason != carry.ReasonRunning || liftable {
		t.Fatalf("marked while running: %s %s liftable %v err %v", mode, reason, liftable, err)
	}
	sb, err := f.db.NewestCarrySandbox(ctx, r.ID)
	if err != nil || sb.Sandbox != "sb-before" || sb.Confined {
		t.Fatalf("the running sandbox the proxy reads changed: %+v err %v", sb, err)
	}
	if err := f.svc.Lift(ctx, r.ID, person(f.owner)); !errors.Is(err, carry.ErrNotConfined) {
		t.Fatalf("lift of a running unconfined session: %v", err)
	}

	f.start(t, r.ID, "sb-after-wake", true, "")
	mode, reason, liftable, _, err = f.svc.ModeOf(ctx, r.ID, true)
	if err != nil || mode != carry.ModeConfined || reason != "" || !liftable {
		t.Fatalf("after the next start: %s %q liftable %v err %v", mode, reason, liftable, err)
	}
}

func TestLiftNeverChangesASandbox(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	before, err := f.db.NewestCarrySandbox(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	same := func(step string) {
		t.Helper()
		after, err := f.db.NewestCarrySandbox(ctx, r.ID)
		if err != nil || after != before {
			t.Fatalf("%s changed the sandbox: %+v, was %+v (err %v)", step, after, before, err)
		}
		if mode, _, _, _, err := f.svc.ModeOf(ctx, r.ID, true); err != nil || mode != carry.ModeConfined {
			t.Fatalf("%s: mode %s err %v", step, mode, err)
		}
		if carried, _ := f.marks.Marked(ctx, r.ID); !carried {
			t.Fatalf("%s removed the mark", step)
		}
	}
	if err := f.svc.Lift(ctx, r.ID, person(f.owner)); err != nil {
		t.Fatal(err)
	}
	same("lift")
	if err := f.svc.Undo(ctx, r.ID, person(f.owner)); err != nil {
		t.Fatal(err)
	}
	same("undo")
}

func TestLiftSurvivesRebuildWithoutOpeningSandbox(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	if err := f.svc.Lift(ctx, r.ID, person(f.owner)); err != nil {
		t.Fatal(err)
	}
	f.start(t, r.ID, "sb-rebuilt", true, "")
	mode, _, liftable, lifted, err := f.svc.ModeOf(ctx, r.ID, true)
	if err != nil || mode != carry.ModeConfined || !lifted || liftable {
		t.Fatalf("rebuilt while lifted: %s lifted %v liftable %v err %v", mode, lifted, liftable, err)
	}

	f.start(t, r.ID, "sb-unconfinable", false, carry.ReasonNoProxy)
	mode, _, _, lifted, err = f.svc.ModeOf(ctx, r.ID, true)
	if err != nil || mode != carry.ModeFallback || !lifted {
		t.Fatalf("fallback while lifted: %s lifted %v err %v", mode, lifted, err)
	}
	if err := f.svc.Undo(ctx, r.ID, person(f.owner)); err != nil {
		t.Fatalf("undo in fallback: %v", err)
	}
	if _, _, _, lifted, _ = f.svc.ModeOf(ctx, r.ID, true); lifted {
		t.Fatal("undo in fallback left the tree lifted")
	}
	if err := f.svc.Undo(ctx, r.ID, person(f.owner)); !errors.Is(err, carry.ErrNotLifted) {
		t.Fatalf("undo of a tree not lifted: %v", err)
	}
}
