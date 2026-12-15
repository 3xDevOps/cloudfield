package carry_test

import (
	"cmp"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

type starts struct{ runs []domain.RunID }

func (s *starts) StartAgain(_ context.Context, run domain.RunID) error {
	s.runs = append(s.runs, run)
	return nil
}

func TestUnconfinedStartWaitsForTheOwner(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*fixture, *domain.Run, *starts, string) {
		t.Helper()
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		// The session is held, as a start of it that cannot be carried leaves it.
		held := domain.SandboxNotStartedReasonPrefix + (&carry.HeldError{Reason: reason.LFS}).Error()
		if _, err := f.db.UpdateRunStatus(ctx, r.ID, domain.RunNeedsAttention, held, domain.ActivityNeedsYou, nil, nil); err != nil {
			t.Fatal(err)
		}
		st := &starts{}
		f.svc.SetStarter(st)
		id, err := f.svc.RequestStart(ctx, *r, reason.LFS)
		if err != nil {
			t.Fatal(err)
		}
		title, shown := f.sessions.Shown()[id]
		if want := "Start " + cmp.Or(r.Title, string(r.ID)) + " as an ordinary session, with your GitHub login? It cannot start as a carried session: a repository uses Git LFS."; !shown || title != want {
			t.Fatalf("Needs you item %q shown %v, want %q", title, shown, want)
		}
		if pushes := f.sessions.Pushes(); len(pushes) != 1 || pushes[0].ID != id || pushes[0].To != f.owner.ID {
			t.Fatalf("pushes %+v, want one to the owner", pushes)
		}
		if since := f.sessions.Since(id); !since.Equal(f.now) {
			t.Fatalf("the item shows waiting since %s, want %s", since, f.now)
		}
		return f, r, st, id
	}
	taken := func(t *testing.T, f *fixture, r *domain.Run) bool {
		t.Helper()
		ok, err := f.svc.TakeStart(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	t.Run("no answer", func(t *testing.T) {
		f, r, st, id := setup(t)
		f.now = f.now.Add(2 * time.Hour)
		if taken(t, f, r) || len(st.runs) != 0 {
			t.Fatal("a start went ahead with no answer")
		}
		again, err := f.svc.RequestStart(ctx, *r, reason.LFS)
		if err != nil || again != id {
			t.Fatalf("the next held start raised %s %v, want the waiting %s", again, err, id)
		}
		if _, shown := f.sessions.Shown()[id]; !shown {
			t.Fatal("the waiting request is not on Needs you")
		}
	})

	t.Run("keep it stopped", func(t *testing.T) {
		f, r, st, id := setup(t)
		if _, err := f.svc.Decide(ctx, r.ID, id, false, person(f.owner)); err != nil {
			t.Fatal(err)
		}
		if taken(t, f, r) || len(st.runs) != 0 {
			t.Fatal("a start went ahead after Keep it stopped")
		}
		if notes := f.sessions.Notes(); len(notes) != 1 || notes[0].Text != "Ada kept this session stopped." {
			t.Fatalf("notes %+v", notes)
		}
		if msgs := f.sessions.Messages(); len(msgs) != 0 {
			t.Fatalf("the stopped session was sent %+v", msgs)
		}
		if _, shown := f.sessions.Shown()[id]; shown {
			t.Fatal("the answered request is still on Needs you")
		}
		next, err := f.svc.RequestStart(ctx, *r, reason.LFS)
		if err != nil || next == id {
			t.Fatalf("the next held start raised %s %v, want a new request", next, err)
		}
		if pushes := f.sessions.Pushes(); len(pushes) != 2 || pushes[1].ID != next {
			t.Fatalf("pushes %+v, want one for the new request", pushes)
		}
	})

	t.Run("only the owner starts it", func(t *testing.T) {
		f, r, st, id := setup(t)
		if _, err := f.svc.Decide(ctx, r.ID, id, true, person(f.other)); !errors.Is(err, carry.ErrNotOwner) {
			t.Fatalf("another member allowed it: %v", err)
		}
		if taken(t, f, r) || len(st.runs) != 0 {
			t.Fatal("a start went ahead on another member's answer")
		}
	})

	t.Run("start with my GitHub login", func(t *testing.T) {
		f, r, st, id := setup(t)
		if _, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner)); err != nil {
			t.Fatal(err)
		}
		if len(st.runs) != 1 || st.runs[0] != r.ID {
			t.Fatalf("started %v, want %s once", st.runs, r.ID)
		}
		if notes := f.sessions.Notes(); len(notes) != 1 || notes[0].Text != "Ada let this session start once as an ordinary session, with their GitHub login (a repository uses Git LFS)." {
			t.Fatalf("notes %+v", notes)
		}
		if msgs := f.sessions.Messages(); len(msgs) != 1 || msgs[0].Text != "Ada let this session start as an ordinary session, with their GitHub login. It could not start as a carried session: a repository uses Git LFS." {
			t.Fatalf("messages %+v", msgs)
		}
		if !taken(t, f, r) {
			t.Fatal("the allowed start was refused")
		}
		if taken(t, f, r) {
			t.Fatal("one answer let a second start through")
		}
	})

	t.Run("an answer the start never took lapses", func(t *testing.T) {
		f, r, _, id := setup(t)
		if _, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner)); err != nil {
			t.Fatal(err)
		}
		f.now = f.now.Add(61 * time.Minute)
		if taken(t, f, r) {
			t.Fatal("an allowed start was taken after the window")
		}
	})
}
