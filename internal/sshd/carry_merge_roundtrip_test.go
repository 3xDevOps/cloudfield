package sshd

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type mergerFunc func(context.Context, carry.Request) (string, error)

func (f mergerFunc) MergePR(ctx context.Context, r carry.Request) (string, error) { return f(ctx, r) }

// realCarryEnv is carryPREnv with the real carry service on the test store
// in place of the fake: the run is marked carried, its sandbox started
// confined, and it has pull request #12 in acme/app on record.
type realCarryEnv struct {
	carryPREnv
	svc      *carry.Service
	sessions *carrytest.Sessions
}

func newRealCarryEnv(t *testing.T) realCarryEnv {
	t.Helper()
	c := newCarryPREnv(t, true)
	ctx := t.Context()
	marks := &carrytest.Marks{}
	svc := carry.NewService(c.db, marks, &carrytest.Sink{})
	sessions := &carrytest.Sessions{Read: c.db.GetRun, Names: map[domain.MemberID]string{c.member.ID: "Ada"}}
	svc.SetSessions(sessions)
	svc.SetMerger(mergerFunc(c.srv.MergeCarriedPR))
	c.srv.cfg.Services.Carry = svc
	marks.Mark(c.run.ID, true)
	if err := c.db.RecordCarrySandbox(ctx, store.CarrySandbox{RunID: c.run.ID, Sandbox: "sb-1", Confined: true, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := c.db.RecordRunPullRequest(ctx, &store.RunPullRequest{RunID: c.run.ID, Repository: "acme/app", Number: 12, URL: "https://github.com/acme/app/pull/12",
		State: "open", HeadBranch: "cloudfield/run-x-do-things", BaseBranch: "main", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	return realCarryEnv{carryPREnv: c, svc: svc, sessions: sessions}
}

// ask has the session ask to merge #12 and returns the request's id.
func (e realCarryEnv) ask(t *testing.T) string {
	t.Helper()
	asked, perr := e.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{Method: "merge"})
	if perr != nil || asked.Requested == "" {
		t.Fatalf("merge request: %+v, %+v", asked, perr)
	}
	return asked.Requested
}

// tap is the owner allowing request id from their own connection.
func (e realCarryEnv) tap(t *testing.T, id string) (carry.Request, error) {
	t.Helper()
	return e.svc.Decide(e.person(t), e.run.ID, id, true, carry.Caller{Member: e.member.ID, Device: "dev-laptop", Person: true})
}

// waiting is the run's waiting requests of kind.
func (e realCarryEnv) waiting(t *testing.T, kind carry.RequestKind) []carry.Request {
	t.Helper()
	all, err := e.svc.Waiting(t.Context(), e.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []carry.Request
	for _, r := range all {
		if r.Kind == kind {
			out = append(out, r)
		}
	}
	return out
}

// TestCarryMergeRequestRoundTrip: the merge request a carried session raises
// stores the repository, number, head, base, login and method it showed. A
// tap after the pull request changed merges nothing, withdraws that request
// and pushes a new one that shows the change.
func TestCarryMergeRequestRoundTrip(t *testing.T) {
	e := newRealCarryEnv(t)
	ctx := t.Context()
	id := e.ask(t)
	stored, err := e.svc.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	shown := func(r carry.Request) carry.Request {
		return carry.Request{Repository: r.Repository, PRNumber: r.PRNumber, Head: r.Head, Base: r.Base, Login: r.Login, MergeMethod: r.MergeMethod}
	}
	want := carry.Request{Repository: "acme/app", PRNumber: 12, Head: carryHead, Base: "main", Login: "octocat", MergeMethod: "merge"}
	if got := shown(stored); got != want {
		t.Fatalf("stored %+v, want %+v", got, want)
	}
	if pushes := e.sessions.Pushes(); len(pushes) != 1 || pushes[0].ID != id || pushes[0].To != e.member.ID {
		t.Fatalf("pushes = %+v", pushes)
	}

	e.github.snap.BaseRef = "dev"
	if _, err = e.tap(t, id); err != nil {
		t.Fatalf("tap: %v", err)
	}
	if made := e.forge.made(); len(made) != 0 {
		t.Fatalf("a changed pull request was merged: %v", made)
	}
	old, err := e.svc.Get(ctx, id)
	if err != nil || old.State != carry.RequestWithdrawn {
		t.Fatalf("the tapped request is %+v, %v; want withdrawn", old, err)
	}
	waiting := e.waiting(t, carry.RequestMerge)
	if len(waiting) != 1 || waiting[0].ID == id {
		t.Fatalf("waiting = %+v", waiting)
	}
	want.Base = "dev"
	if got := shown(waiting[0]); got != want {
		t.Fatalf("the new request shows %+v, want %+v", got, want)
	}
	if pushes := e.sessions.Pushes(); len(pushes) != 2 || pushes[1].ID != waiting[0].ID || pushes[1].To != e.member.ID {
		t.Fatalf("pushes = %+v; want the new request pushed", pushes)
	}
}
