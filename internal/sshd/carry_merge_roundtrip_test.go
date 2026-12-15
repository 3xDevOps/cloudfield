package sshd

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type mergerFunc func(context.Context, carry.Request) (string, error)

func (f mergerFunc) MergePR(ctx context.Context, r carry.Request) (string, error) { return f(ctx, r) }

// TestCarryMergeRequestRoundTrip: the merge request a carried session raises
// stores the repository, number, head, base, login and method it showed. A
// tap after the pull request changed merges nothing, withdraws that request
// and pushes a new one that shows the change.
func TestCarryMergeRequestRoundTrip(t *testing.T) {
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
		State: "open", HeadBranch: "aether/run-x-do-things", BaseBranch: "main", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	asked, perr := c.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{Method: "merge"})
	if perr != nil || asked.Requested == "" {
		t.Fatalf("merge request: %+v, %+v", asked, perr)
	}
	stored, err := svc.Get(ctx, asked.Requested)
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
	if pushes := sessions.Pushes(); len(pushes) != 1 || pushes[0].ID != asked.Requested || pushes[0].To != c.member.ID {
		t.Fatalf("pushes = %+v", pushes)
	}

	c.github.snap.BaseRef = "dev"
	person := context.WithValue(ctx, connIdentityKey{}, connIdentity{member: c.member.ID, device: "dev-laptop"})
	if _, err = svc.Decide(person, c.run.ID, asked.Requested, true, carry.Caller{Member: c.member.ID, Device: "dev-laptop", Person: true}); err != nil {
		t.Fatalf("tap: %v", err)
	}
	if made := c.forge.made(); len(made) != 0 {
		t.Fatalf("a changed pull request was merged: %v", made)
	}
	old, err := svc.Get(ctx, asked.Requested)
	if err != nil || old.State != carry.RequestWithdrawn {
		t.Fatalf("the tapped request is %+v, %v; want withdrawn", old, err)
	}
	waiting, err := svc.Waiting(ctx, c.run.ID)
	if err != nil || len(waiting) != 1 || waiting[0].ID == asked.Requested {
		t.Fatalf("waiting = %+v, %v", waiting, err)
	}
	want.Base = "dev"
	if got := shown(waiting[0]); got != want {
		t.Fatalf("the new request shows %+v, want %+v", got, want)
	}
	if pushes := sessions.Pushes(); len(pushes) != 2 || pushes[1].ID != waiting[0].ID || pushes[1].To != c.member.ID {
		t.Fatalf("pushes = %+v; want the new request pushed", pushes)
	}
}
