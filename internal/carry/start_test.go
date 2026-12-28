package carry_test

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
		if want := "Start \"" + cmp.Or(r.Title, string(r.ID)) + "\" as an ordinary session, with your GitHub login? It cannot start as a carried session: a repository uses Git LFS."; !shown || title != want {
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
		if notes := f.sessions.Notes(); len(notes) != 1 || notes[0].Text != "Ada kept this session stopped." || notes[0].AgentNamed {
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

	t.Run("kept stopped with no device, started only from one", func(t *testing.T) {
		f, r, st, id := setup(t)
		unsigned := person(f.owner)
		unsigned.Device = ""
		var refusal *carry.RefusedError
		const want = "run.input.respond: only you can start this session with your GitHub login, from the Cloudfield app or the cloudfield CLI on a signed-in device"
		if _, err := f.svc.Decide(ctx, r.ID, id, true, unsigned); !errors.As(err, &refusal) || !errors.Is(err, carry.ErrNotPerson) || refusal.Message != want {
			t.Fatalf("the owner starts it with no device = %v, want %q", err, want)
		}
		if got, err := f.svc.Decide(ctx, r.ID, id, false, unsigned); err != nil || got.State != carry.RequestDenied {
			t.Fatalf("the owner keeps it stopped with no device = %+v, %v; want it kept stopped", got, err)
		}
		if taken(t, f, r) || len(st.runs) != 0 {
			t.Fatal("a start went ahead after Keep it stopped")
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

// TestAStartHeldAgainAfterKeepItStoppedIsAskedAgain: the owner keeps a
// held start stopped, a resume holds it again with the same status and
// reason, and the server stops before it asks; recovery asks the owner
// again, and the new request, like the session's row, waits since the
// first hold.
// TestAFailedStartShowsItsErrorScreenedAndCut holds that the next request
// to start a session whose allowed start failed ends with that start's
// error, secret-shaped text replaced and cut to 300 runes.
func TestAFailedStartShowsItsErrorScreenedAndCut(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	held := domain.SandboxNotStartedReasonPrefix + (&carry.HeldError{Reason: reason.LFS}).Error()
	if _, err := f.db.UpdateRunStatus(ctx, r.ID, domain.RunNeedsAttention, held, domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	first, err := f.svc.RequestStart(ctx, *r, reason.LFS)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.DecideCarryRequest(ctx, first, string(carry.RequestAllowed), f.owner.ID, "", f.now); err != nil {
		t.Fatal(err)
	}
	ok, err := f.svc.TakeStart(ctx, r.ID)
	if err != nil || !ok {
		t.Fatalf("take the allowed start = %v, %v", ok, err)
	}
	token := "ghp_" + strings.Repeat("Zq7w", 9)
	if err = f.svc.FailStart(ctx, r.ID, errors.New("push with "+token+" failed: "+strings.Repeat("x", 400))); err != nil {
		t.Fatal(err)
	}
	next, err := f.svc.RequestStart(ctx, *r, reason.LFS)
	if err != nil {
		t.Fatal(err)
	}
	_, failed, found := strings.Cut(f.sessions.Shown()[next], " The start you allowed before failed: ")
	failed = strings.TrimSuffix(failed, ".")
	switch {
	case !found:
		t.Fatalf("the next request reads %q, want the failed start's error", f.sessions.Shown()[next])
	case strings.Contains(failed, token):
		t.Errorf("the next request shows the token: %q", failed)
	case utf8.RuneCountInString(failed) != 300 || !strings.HasSuffix(failed, "…"):
		t.Errorf("the failed start's error is %d runes, want 300 ending in …: %q", utf8.RuneCountInString(failed), failed)
	}
}

func TestAStartHeldAgainAfterKeepItStoppedIsAskedAgain(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.svc.SetStarter(&starts{})
	r := f.confined(t, f.owner.ID)
	held := domain.SandboxNotStartedReasonPrefix + (&carry.HeldError{Reason: reason.LFS}).Error()
	hold := func() *domain.Run {
		t.Helper()
		if _, err := f.db.HoldRunForOwner(ctx, r.ID, domain.RunNeedsAttention, held, domain.ActivityNeedsYou, nil, nil, string(reason.LFS)); err != nil {
			t.Fatal(err)
		}
		row, err := f.db.GetRun(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		f.now = time.Now()
		return row
	}
	first := hold()
	denied, err := f.svc.RequestStart(ctx, *first, reason.LFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.svc.Decide(ctx, r.ID, denied, false, person(f.owner)); err != nil {
		t.Fatal(err)
	}
	again := hold()
	if err = f.svc.RequestHeldStart(ctx, *again); err != nil {
		t.Fatal(err)
	}
	waiting, err := f.svc.Waiting(ctx, r.ID)
	if err != nil || len(waiting) != 1 || waiting[0].ID == denied || waiting[0].Kind != carry.RequestStart {
		t.Fatalf("waiting requests after recovery %+v, %v; want a new request to start the session", waiting, err)
	}
	if since := f.sessions.Since(waiting[0].ID); !since.Equal(*first.HeldForOwnerAt) {
		t.Fatalf("the new request waits since %s, want the first hold %s", since, first.HeldForOwnerAt)
	}
	if again.HeldForOwnerAt == nil || !again.HeldForOwnerAt.Equal(*first.HeldForOwnerAt) {
		t.Fatalf("the session's row waits since %v, want the first hold %s", again.HeldForOwnerAt, first.HeldForOwnerAt)
	}
}

// TestAStartRequestWaitsFromTheHoldInForce: a start request waits from
// the hold of its run still in force, and from when it was raised once
// that hold ended: after a stop, or after a start since.
func TestAStartRequestWaitsFromTheHoldInForce(t *testing.T) {
	t.Parallel()
	hold := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	raised := hold.Add(2 * time.Hour)
	ran := hold.Add(time.Hour)
	for name, c := range map[string]struct {
		run  domain.Run
		want time.Time
	}{
		"held":          {domain.Run{Status: domain.RunNeedsAttention, HeldForOwnerAt: &hold}, hold},
		"stopped":       {domain.Run{Status: domain.RunAbandoned, HeldForOwnerAt: &hold}, raised},
		"started since": {domain.Run{Status: domain.RunNeedsAttention, HeldForOwnerAt: &hold, StartedAt: &ran}, raised},
		"never held":    {domain.Run{Status: domain.RunNeedsAttention}, raised},
	} {
		if got := carry.ShownSince(&c.run, carry.RequestStart, raised); !got.Equal(c.want) {
			t.Errorf("%s: waits since %s, want %s", name, got, c.want)
		}
	}
}
