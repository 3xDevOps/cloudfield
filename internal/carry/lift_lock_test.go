package carry_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	if err := f.svc.Lift(ctx, r.ID, person(f.owner), nil); err != nil {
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
	go func() { undone <- f.svc.Undo(ctx, r.ID, person(f.owner), nil) }()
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
	keep, other := raise(7), raise(8)
	second := &store.CarryRequest{RunID: r.ID, WorkspaceID: f.ws.ID, Kind: string(carry.RequestMerge), Repository: "acme/app", PRNumber: 7,
		Base: "main", CreatedAt: f.now}
	if err := f.db.CreateCarryRequest(ctx, second); err != nil {
		t.Fatal(err)
	}
	gone := second.ID
	if err := f.svc.WithdrawMerges(ctx, r.ID, "acme/app", 7, keep, carry.MergesMerged); err != nil {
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

// TestMergeRequestReplacesTheWaitingOne: a new merge request for a pull
// request withdraws the waiting one as replaced and shows in its place,
// and is raised even when hiding the older one fails.
func TestMergeRequestReplacesTheWaitingOne(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	m := carry.Request{PRNumber: 7, Repository: "acme/app", Base: "main"}
	first, err := f.svc.RequestMerge(ctx, *r, f.ws.ID, m)
	if err != nil {
		t.Fatal(err)
	}
	m.Base = "dev"
	f.sessions.HideErr = errors.New("the event bus is closed")
	next, err := f.svc.RequestMerge(ctx, *r, f.ws.ID, m)
	if err != nil {
		t.Fatalf("a merge request whose older one could not be hidden = %v; want it raised", err)
	}
	if got, gerr := f.svc.Get(ctx, first); gerr != nil || got.State != carry.RequestWithdrawn || got.Result != carry.MergesReplaced {
		t.Fatalf("first request = %+v, %v; want withdrawn as replaced", got, gerr)
	}
	if waiting, werr := f.svc.Waiting(ctx, r.ID); werr != nil || len(waiting) != 1 || waiting[0].ID != next {
		t.Fatalf("waiting = %+v, %v; want only %s", waiting, werr, next)
	}
	shown := f.sessions.Shown()
	if _, ok := shown[first]; ok {
		t.Fatalf("replaced request %s still shown", first)
	}
	if _, ok := shown[next]; !ok {
		t.Fatalf("new request %s not shown", next)
	}
}

func TestWithdrawMergesRecordsAndSaysTheResult(t *testing.T) {
	for result, why := range map[string]string{
		carry.MergesMerged:   "#7 is merged.",
		carry.MergesReplaced: "a newer request for #7 replaces it.",
	} {
		t.Run(result, func(t *testing.T) {
			ctx := context.Background()
			f := newFixture(t)
			r := f.confined(t, f.owner.ID)
			gone, err := f.svc.RequestMerge(ctx, *r, f.ws.ID, carry.Request{PRNumber: 7, Repository: "acme/app", Base: "main"})
			if err != nil {
				t.Fatal(err)
			}
			if err = f.svc.WithdrawMerges(ctx, r.ID, "acme/app", 7, "", result); err != nil {
				t.Fatal(err)
			}
			got, err := f.svc.Get(ctx, gone)
			if err != nil || got.State != carry.RequestWithdrawn || got.Result != result {
				t.Fatalf("request: %+v %v, want withdrawn with result %s", got, err, result)
			}
			want := fmt.Sprintf("Merge request %s is withdrawn: %s", gone, why)
			for _, m := range f.sessions.Messages() {
				if m.Run == r.ID && m.Text == want {
					return
				}
			}
			t.Fatalf("messages %+v, want %q", f.sessions.Messages(), want)
		})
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

func TestAMergeInOneTreeDoesNotHoldAnotherTreesLift(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	a, b := f.confined(t, f.owner.ID), f.confined(t, f.owner.ID)
	if err := f.svc.Lift(ctx, a.ID, person(f.owner), nil); err != nil {
		t.Fatal(err)
	}
	entered, release, merged := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := f.svc.WhileLifted(ctx, a.ID, func(context.Context) error {
			close(entered)
			<-release
			return nil
		})
		merged <- err
	}()
	<-entered
	defer func() {
		close(release)
		if err := <-merged; err != nil {
			t.Error(err)
		}
	}()
	for _, c := range []struct {
		name string
		step func() error
	}{
		{"lift", func() error { return f.svc.Lift(ctx, b.ID, person(f.owner), nil) }},
		{"undo", func() error { return f.svc.Undo(ctx, b.ID, person(f.owner), nil) }},
	} {
		name, step := c.name, c.step
		done := make(chan error, 1)
		go func() { done <- step() }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s of another tree: %v", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("the %s of another tree waited for a merge in this one", name)
		}
	}
}
