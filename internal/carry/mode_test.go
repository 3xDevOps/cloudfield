package carry_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type ciFake struct {
	reason   reason.Reason
	fallback bool
	err      error
}

func (c ciFake) Fallback(context.Context, domain.RunID) (reason.Reason, bool, error) {
	return c.reason, c.fallback, c.err
}

func TestCarryModeGateWalk(t *testing.T) {
	ctx := context.Background()
	type want struct {
		mode             carry.Mode
		reason           reason.Reason
		liftable, lifted bool
	}
	check := func(t *testing.T, f *fixture, run domain.RunID, carried bool, w want) {
		t.Helper()
		mode, why, liftable, lifted, err := f.svc.ModeOf(ctx, run, carried)
		if err != nil {
			t.Fatal(err)
		}
		if got := (want{mode, why, liftable, lifted}); got != w {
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
	for _, code := range []reason.Reason{reason.Machine, reason.NoProxy, reason.LFS,
		reason.DefaultBranch, reason.AccountDirLogin, reason.HomeLinks} {
		t.Run("fallback "+string(code), func(t *testing.T) {
			f := newFixture(t)
			r := f.run(t, f.owner.ID)
			f.marks.Mark(r.ID, true)
			f.start(t, r.ID, "sb-1", false, code)
			check(t, f, r.ID, true, want{mode: carry.ModeFallback, reason: code})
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
		check(t, f, r.ID, true, want{mode: carry.ModeFallback, reason: reason.Running})
	})
	t.Run("running in a sandbox from before the mark", func(t *testing.T) {
		f := newFixture(t)
		r := f.run(t, f.owner.ID)
		f.start(t, r.ID, "sb-1", false, "")
		check(t, f, r.ID, true, want{mode: carry.ModeFallback, reason: reason.Running})
	})
	t.Run("lifted and undone", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		if err := f.svc.Lift(ctx, r.ID, person(f.owner), nil); err != nil {
			t.Fatal(err)
		}
		check(t, f, r.ID, true, want{mode: carry.ModeConfined, lifted: true})
		if err := f.svc.Undo(ctx, r.ID, person(f.owner), nil); err != nil {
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
	mode, why, liftable, _, err := f.svc.ModeOf(ctx, r.ID, true)
	if err != nil || mode != carry.ModeFallback || why != reason.Running || liftable {
		t.Fatalf("marked while running: %s %s liftable %v err %v", mode, why, liftable, err)
	}
	sb, err := f.db.NewestCarrySandbox(ctx, r.ID)
	if err != nil || sb.Sandbox != "sb-before" || sb.Confined {
		t.Fatalf("the running sandbox the proxy reads changed: %+v err %v", sb, err)
	}
	if err = f.svc.Lift(ctx, r.ID, person(f.owner), nil); !errors.Is(err, carry.ErrNotConfined) {
		t.Fatalf("lift of a running unconfined session: %v", err)
	}

	f.start(t, r.ID, "sb-after-wake", true, "")
	mode, why, liftable, _, err = f.svc.ModeOf(ctx, r.ID, true)
	if err != nil || mode != carry.ModeConfined || why != "" || !liftable {
		t.Fatalf("after the next start: %s %q liftable %v err %v", mode, why, liftable, err)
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
	if err := f.svc.Lift(ctx, r.ID, person(f.owner), nil); err != nil {
		t.Fatal(err)
	}
	same("lift")
	if err := f.svc.Undo(ctx, r.ID, person(f.owner), nil); err != nil {
		t.Fatal(err)
	}
	same("undo")
}

func TestLiftSurvivesRebuildWithoutOpeningSandbox(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	if err := f.svc.Lift(ctx, r.ID, person(f.owner), nil); err != nil {
		t.Fatal(err)
	}
	// The rebuilt sandbox's start is recorded as the scheduler records it.
	f.now = f.now.Add(time.Minute)
	confiner := carry.NewConfiner(f.svc, nil, nil, nil, nil)
	if err := confiner.Record(ctx, r.ID, carry.Confinement{Confined: true, Sandbox: "sb-rebuilt"}); err != nil {
		t.Fatal(err)
	}
	mode, _, liftable, lifted, err := f.svc.ModeOf(ctx, r.ID, true)
	if err != nil || mode != carry.ModeConfined || !lifted || liftable {
		t.Fatalf("rebuilt while lifted: %s lifted %v liftable %v err %v", mode, lifted, liftable, err)
	}

	f.now = f.now.Add(time.Minute)
	if err = confiner.Record(ctx, r.ID, carry.Confinement{Reason: reason.NoProxy, Sandbox: "sb-unconfinable"}); err != nil {
		t.Fatal(err)
	}
	mode, _, _, lifted, err = f.svc.ModeOf(ctx, r.ID, true)
	if err != nil || mode != carry.ModeFallback || !lifted {
		t.Fatalf("fallback while lifted: %s lifted %v err %v", mode, lifted, err)
	}
	if err := f.svc.Undo(ctx, r.ID, person(f.owner), nil); err != nil {
		t.Fatalf("undo in fallback: %v", err)
	}
	if _, _, _, lifted, _ = f.svc.ModeOf(ctx, r.ID, true); lifted {
		t.Fatal("undo in fallback left the tree lifted")
	}
	if err := f.svc.Undo(ctx, r.ID, person(f.owner), nil); !errors.Is(err, carry.ErrNotLifted) {
		t.Fatalf("undo of a tree not lifted: %v", err)
	}
}

func TestForwardedNamesTheHeadAndItsRepository(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	for _, c := range []struct{ branch, repository string }{{"fix-login-form", "acme/app"}, {"kept", ""}} {
		if err := f.db.PutCarryForward(ctx, store.CarryForward{RunID: r.ID, WorkspaceID: f.ws.ID, Branch: c.branch, Repository: c.repository, Head: "h-" + c.branch, ForwardedAt: f.now}); err != nil {
			t.Fatal(err)
		}
		head, repository, err := f.svc.Forwarded(ctx, r.ID, f.ws.ID, c.branch)
		if err != nil || head != "h-"+c.branch || repository != c.repository {
			t.Fatalf("%s: %q %q %v, want h-%s %q", c.branch, head, repository, err, c.branch, c.repository)
		}
	}
	if head, repository, err := f.svc.Forwarded(ctx, r.ID, f.ws.ID, "never"); err != nil || head != "" || repository != "" {
		t.Fatalf("never forwarded: %q %q %v", head, repository, err)
	}
}
