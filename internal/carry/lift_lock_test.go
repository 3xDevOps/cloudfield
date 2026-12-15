package carry_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
)

func TestWhileLiftedRunsOnlyWhileLiftedAndHoldsTheUndo(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	run := func() bool {
		t.Helper()
		ran, err := f.svc.WhileLifted(ctx, r.ID, func(context.Context) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		return ran
	}
	if run() {
		t.Fatal("ran before a lift")
	}
	if err := f.svc.Lift(ctx, r.ID, person(f.owner)); err != nil {
		t.Fatal(err)
	}
	if !run() {
		t.Fatal("did not run while lifted")
	}
	wantErr := errors.New("GitHub refused the merge")
	if ran, err := f.svc.WhileLifted(ctx, r.ID, func(context.Context) error { return wantErr }); !ran || !errors.Is(err, wantErr) {
		t.Fatalf("fn's error: ran %v err %v", ran, err)
	}

	entered, release, undone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, _ = f.svc.WhileLifted(ctx, r.ID, func(context.Context) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	go func() { undone <- f.svc.Undo(ctx, r.ID, person(f.owner)) }()
	select {
	case err := <-undone:
		t.Fatalf("the undo returned while a merge ran: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-undone; err != nil {
		t.Fatal(err)
	}
	if run() {
		t.Fatal("ran after the undo returned")
	}

	unconfined := f.run(t, f.owner.ID)
	if ran, err := f.svc.WhileLifted(ctx, unconfined.ID, func(context.Context) error { return nil }); ran || err != nil {
		t.Fatalf("an unmarked session: ran %v err %v", ran, err)
	}
}

func TestWithdrawMergesLeavesTheKeptAndOtherPullRequests(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	raise := func(number int) string {
		t.Helper()
		id, err := f.svc.RequestMerge(ctx, *r, f.ws.ID, carry.Request{PRNumber: number, Repository: "acme/app", Base: "main"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	keep, gone, other := raise(7), raise(7), raise(8)
	if err := f.svc.WithdrawMerges(ctx, r.ID, "acme/app", 7, keep); err != nil {
		t.Fatal(err)
	}
	shown := f.sessions.Shown()
	for id, want := range map[string]carry.RequestState{keep: carry.RequestWaiting, gone: carry.RequestWithdrawn, other: carry.RequestWaiting} {
		got, err := f.svc.Get(ctx, id)
		if err != nil || got.State != want {
			t.Fatalf("request %s: %+v %v, want %s", id, got, err, want)
		}
		if _, ok := shown[id]; ok != (want == carry.RequestWaiting) {
			t.Fatalf("request %s shown %v in state %s", id, ok, want)
		}
	}
}

func TestMergeOfAMergedOrGonePullRequestIsWithdrawn(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		err     error
		message string
	}{
		{reason.ErrAlreadyMerged, "#7 is already merged."},
		{reason.ErrTargetGone, "#7 was not merged: merge #7: " + reason.ErrTargetGone.Error()},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			f := newFixture(t)
			f.merger.Err = fmt.Errorf("merge #7: %w", tc.err)
			r := f.confined(t, f.owner.ID)
			id, err := f.svc.RequestMerge(ctx, *r, f.ws.ID, carry.Request{PRNumber: 7, Repository: "acme/app", Base: "main"})
			if err != nil {
				t.Fatal(err)
			}
			got, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner))
			if err != nil || got.State != carry.RequestWithdrawn {
				t.Fatalf("decide: %+v %v", got, err)
			}
			if _, ok := f.sessions.Shown()[id]; ok {
				t.Fatal("the withdrawn request still shows")
			}
			if waiting, err := f.svc.Waiting(ctx, r.ID); err != nil || len(waiting) != 0 {
				t.Fatalf("waiting: %+v %v", waiting, err)
			}
			if msgs := f.sessions.Messages(); len(msgs) != 1 || msgs[0].Text != tc.message {
				t.Fatalf("messages %+v, want %q", msgs, tc.message)
			}
		})
	}
}

func TestAnAllowedMergeIsCarriedOutWhenItsItemFailsToClose(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	id, err := f.svc.RequestMerge(ctx, *r, f.ws.ID, carry.Request{PRNumber: 7, Repository: "acme/app", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	f.sessions.HideErr = errors.New("the scheduler is closing")
	got, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner))
	if err == nil || got.State != carry.RequestDone {
		t.Fatalf("decide: %+v %v, want done and the close error", got, err)
	}
	if merged := f.merger.Merged(); len(merged) != 1 || merged[0] != 7 {
		t.Fatalf("merged %v", merged)
	}
	if stored, getErr := f.svc.Get(ctx, id); getErr != nil || stored.State != carry.RequestDone {
		t.Fatalf("stored: %+v %v", stored, getErr)
	}
}
