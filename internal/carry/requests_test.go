package carry_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestRequestDecisions(t *testing.T) {
	ctx := context.Background()
	const ref = "refs/heads/fix-login-form"
	raise := func(t *testing.T, f *fixture, r *domain.Run, kind carry.RequestKind) carry.Request {
		t.Helper()
		req := carry.Request{RunID: r.ID, WorkspaceID: f.ws.ID, Kind: kind, Ref: ref, Old: "o1", New: "n1", PRNumber: 7}
		got, err := f.svc.Raise(ctx, req, carry.RequestTitle(req, "fix-login-form", 2, "main"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(got.ID, carry.RequestPrefix) || got.State != carry.RequestWaiting {
			t.Fatalf("raised %+v", got)
		}
		if _, ok := f.sessions.Shown()[got.ID]; !ok {
			t.Fatalf("raised %s shows no Needs you item", got.ID)
		}
		return got
	}

	t.Run("one item per waiting force push", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		a, b := raise(t, f, r, carry.RequestForcePush), raise(t, f, r, carry.RequestForcePush)
		if a.ID != b.ID || len(f.sessions.Pushes()) != 1 {
			t.Fatalf("second raise made another request: %s %s pushes %v", a.ID, b.ID, f.sessions.Pushes())
		}
		if title := f.sessions.Shown()[a.ID]; title != "Force-push fix-login-form to GitHub (2 commits rewritten)" {
			t.Fatalf("title %q", title)
		}
	})

	t.Run("force push allowed once within the hour", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		req := raise(t, f, r, carry.RequestForcePush)
		if _, err := f.svc.Decide(ctx, req.ID, true, person(f.other)); !errors.Is(err, carry.ErrNotOwner) ||
			err.Error() != "run.input.respond: permission denied: allowing this needs Ada, whose GitHub login it uses" {
			t.Fatalf("another member allowed: %v", err)
		}
		if _, err := f.svc.Decide(ctx, req.ID, true, carry.Caller{Member: f.owner.ID}); !errors.Is(err, carry.ErrNotPerson) {
			t.Fatalf("a connector or the Assistant allowed: %v", err)
		}
		if _, err := f.svc.Decide(ctx, req.ID, true, person(f.owner)); err != nil {
			t.Fatal(err)
		}
		if _, ok := f.sessions.Shown()[req.ID]; ok {
			t.Fatal("decided item still open")
		}
		msgs := f.sessions.Messages()
		if len(msgs) != 1 || !strings.Contains(msgs[0].Text, "git push --force-with-lease origin HEAD:fix-login-form within the hour") {
			t.Fatalf("messages %+v", msgs)
		}
		if notes := f.sessions.Notes(); len(notes) != 1 || notes[0].Text != "Ada allowed the force push of fix-login-form (o1..n1)." {
			t.Fatalf("notes %+v", notes)
		}
		if ok, _ := f.svc.ConsumeRewrite(ctx, r.ID, f.ws.ID, ref, "o1", "other"); ok {
			t.Fatal("a rewrite to another commit passed")
		}
		if ok, err := f.svc.ConsumeRewrite(ctx, r.ID, f.ws.ID, ref, "o1", "n1"); err != nil || !ok {
			t.Fatalf("allowed rewrite: %v %v", ok, err)
		}
		if ok, _ := f.svc.ConsumeRewrite(ctx, r.ID, f.ws.ID, ref, "o1", "n1"); ok {
			t.Fatal("one allowance passed twice")
		}
		late := raise(t, f, r, carry.RequestForcePush)
		if _, err := f.svc.Decide(ctx, late.ID, true, person(f.owner)); err != nil {
			t.Fatal(err)
		}
		f.now = f.now.Add(time.Hour + time.Second)
		if ok, _ := f.svc.ConsumeRewrite(ctx, r.ID, f.ws.ID, ref, "o1", "n1"); ok {
			t.Fatal("an allowance passed after the hour")
		}
	})

	t.Run("force push denied by someone who may steer", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		req := raise(t, f, r, carry.RequestForcePush)
		got, err := f.svc.Decide(ctx, req.ID, false, person(f.other))
		if err != nil || got.State != carry.RequestDenied {
			t.Fatalf("deny: %+v %v", got, err)
		}
		if msgs := f.sessions.Messages(); len(msgs) != 1 || msgs[0].Text != "Bob kept the history of fix-login-form; add commits on top instead." {
			t.Fatalf("messages %+v", msgs)
		}
		if _, err := f.svc.Decide(ctx, req.ID, true, person(f.owner)); !errors.Is(err, carry.ErrNotWaiting) {
			t.Fatalf("second decision: %v", err)
		}
	})

	t.Run("force push stale after another accepted push", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		req := raise(t, f, r, carry.RequestForcePush)
		if err := f.svc.Accepted(ctx, r.ID, f.ws.ID, ref); err != nil {
			t.Fatal(err)
		}
		if _, ok := f.sessions.Shown()[req.ID]; ok {
			t.Fatal("stale item still open")
		}
		if msgs := f.sessions.Messages(); len(msgs) != 1 {
			t.Fatalf("stale messages %+v", msgs)
		}
		if _, err := f.svc.Decide(ctx, req.ID, true, person(f.owner)); !errors.Is(err, carry.ErrNotWaiting) {
			t.Fatalf("decided a stale request: %v", err)
		}
	})

	t.Run("merge allowed merges as the person", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		req := raise(t, f, r, carry.RequestMerge)
		got, err := f.svc.Decide(ctx, req.ID, true, person(f.owner))
		if err != nil || got.State != carry.RequestDone || got.Result != "merged" {
			t.Fatalf("merge: %+v %v", got, err)
		}
		if merged := f.merger.Merged(); len(merged) != 1 || merged[0] != 7 {
			t.Fatalf("merged %v", merged)
		}
		if notes := f.sessions.Notes(); len(notes) != 1 || notes[0].Text != "Ada merged #7 for this session." {
			t.Fatalf("notes %+v", notes)
		}
	})

	t.Run("merge failure is the session's message", func(t *testing.T) {
		f := newFixture(t)
		f.merger.Err = errors.New("GitHub refused: required checks failing")
		r := f.confined(t, f.owner.ID)
		req := raise(t, f, r, carry.RequestMerge)
		got, err := f.svc.Decide(ctx, req.ID, true, person(f.owner))
		if err != nil || got.State != carry.RequestFailed {
			t.Fatalf("merge: %+v %v", got, err)
		}
		if msgs := f.sessions.Messages(); len(msgs) != 1 || !strings.Contains(msgs[0].Text, "required checks failing") {
			t.Fatalf("messages %+v", msgs)
		}
	})

	t.Run("GitHub login closes when a push works", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		req := raise(t, f, r, carry.RequestGitHubLogin)
		if _, err := f.svc.Decide(ctx, req.ID, true, person(f.owner)); !errors.Is(err, carry.ErrConnectFirst) {
			t.Fatalf("allow a login request: %v", err)
		}
		if err := f.svc.LoginWorked(ctx, f.other.ID); err != nil || len(f.sessions.Messages()) != 0 {
			t.Fatalf("another member's login closed it: %v", err)
		}
		if err := f.svc.LoginWorked(ctx, f.owner.ID); err != nil {
			t.Fatal(err)
		}
		if msgs := f.sessions.Messages(); len(msgs) != 1 || msgs[0].Text != "GitHub is connected again; push again." {
			t.Fatalf("messages %+v", msgs)
		}
		if _, ok := f.sessions.Shown()[req.ID]; ok {
			t.Fatal("login item still open")
		}
	})

	t.Run("withdrawn when the session closed", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		req := raise(t, f, r, carry.RequestMerge)
		if _, err := f.db.UpdateRunStatus(ctx, r.ID, domain.RunCompleted, "closed", "", nil, nil); err != nil {
			t.Fatal(err)
		}
		_, err := f.svc.Decide(ctx, req.ID, true, person(f.owner))
		if !errors.Is(err, carry.ErrClosed) || err.Error() != "session "+string(r.ID)+" is closed, so its request was withdrawn" {
			t.Fatalf("decide after close: %v", err)
		}
		if len(f.merger.Merged()) != 0 {
			t.Fatal("merged for a closed session")
		}
	})
}

func TestMergeWhileLiftedMergesAndAfterUndoRequests(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	merged, req, err := f.svc.Merge(ctx, r.ID, f.ws.ID, 7, "main")
	if err != nil || merged != "" || req.Kind != carry.RequestMerge || f.sessions.Shown()[req.ID] != "Merge #7 into main" {
		t.Fatalf("before the lift: %q %+v %v", merged, req, err)
	}
	if err := f.svc.Lift(ctx, r.ID, person(f.owner)); err != nil {
		t.Fatal(err)
	}
	merged, req, err = f.svc.Merge(ctx, r.ID, f.ws.ID, 8, "main")
	if err != nil || merged != "merged" || req.ID != "" {
		t.Fatalf("while lifted: %q %+v %v", merged, req, err)
	}
	if err := f.svc.Undo(ctx, r.ID, person(f.owner)); err != nil {
		t.Fatal(err)
	}
	if _, req, err = f.svc.Merge(ctx, r.ID, f.ws.ID, 9, "main"); err != nil || req.ID == "" {
		t.Fatalf("after undo: %+v %v", req, err)
	}
	if got := f.merger.Merged(); len(got) != 1 || got[0] != 8 {
		t.Fatalf("merged %v", got)
	}
}

func TestRefusalRecordedAndSunk(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	got, err := f.svc.Refuse(ctx, carry.Refusal{RunID: r.ID, WorkspaceID: f.ws.ID, Kind: carry.RefuseTag, Ref: "refs/tags/v1.2.0", Message: "no tags"})
	if err != nil || !strings.HasPrefix(got.ID, carry.RefusalPrefix) || got.TreeRoot != r.ID {
		t.Fatalf("refusal %+v %v", got, err)
	}
	if sunk := f.sink.Refusals(); len(sunk) != 1 || sunk[0].ID != got.ID {
		t.Fatalf("sink %+v", sunk)
	}
}

func TestCarriedMailRule(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	confined := f.confined(t, f.owner.ID)
	peer := f.confined(t, f.owner.ID)
	plain := f.run(t, f.owner.ID)
	const method = "coord.send"
	if err := f.svc.RefuseMail(ctx, confined.ID, peer.ID, method); err != nil {
		t.Fatalf("to a confined session: %v", err)
	}
	if err := f.svc.RefuseMail(ctx, confined.ID, "", method); err != nil {
		t.Fatalf("to the person: %v", err)
	}
	if err := f.svc.RefuseMail(ctx, plain.ID, confined.ID, method); err != nil {
		t.Fatalf("from an uncarried session: %v", err)
	}
	err := f.svc.RefuseMail(ctx, confined.ID, plain.ID, method)
	if err == nil || err.Error() != "coord.send: a carried session messages only carried sessions; ask the person with cloudfield-internal ask" {
		t.Fatalf("to an uncarried session: %v", err)
	}
	if sunk := f.sink.Refusals(); len(sunk) != 1 || sunk[0].Kind != carry.RefuseMail {
		t.Fatalf("mail refusal not recorded: %+v", sunk)
	}
}
