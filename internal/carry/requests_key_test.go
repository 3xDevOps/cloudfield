package carry_test

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestEveryMergeRequestIsRaised(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	merge := func(head string) string {
		t.Helper()
		id, err := f.svc.RequestMerge(ctx, *r, f.ws.ID, carry.Request{PRNumber: 7, Repository: "acme/app", Head: head, Base: "main"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	if first, moved := merge("a1"), merge("b2"); first == moved {
		t.Fatal("a merge request for a moved head reused the first")
	}
}

func TestPublishTracksEachWorkspaceHead(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	second := &domain.Workspace{Name: "docs", BaseBranch: "main"}
	if err := f.db.CreateWorkspace(ctx, second); err != nil {
		t.Fatal(err)
	}
	publish := func(ws domain.WorkspaceID, head string) string {
		t.Helper()
		id, err := f.svc.Raise(ctx, carry.Request{RunID: r.ID, WorkspaceID: ws, Kind: carry.RequestPublish, Ref: "refs/heads/fix-login-form", New: head})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := publish(f.ws.ID, "a1")
	before, err := f.svc.Get(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(10 * time.Minute)
	if again := publish(f.ws.ID, "b2"); again != first {
		t.Fatalf("a later push of the branch raised %s, want %s", again, first)
	}
	after, err := f.svc.Get(ctx, first)
	if err != nil || after.New != "b2" || !after.CreatedAt.Equal(before.CreatedAt) {
		t.Fatalf("after a later push: %+v %v, want head b2 raised at %s", after, err, before.CreatedAt)
	}
	if other := publish(second.ID, "c3"); other == first {
		t.Fatal("the same branch of another workspace reused the first workspace's request")
	}
}

func TestRaiseShowsAWaitingRequestAgain(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	req := carry.Request{RunID: r.ID, WorkspaceID: f.ws.ID, Kind: carry.RequestForcePush, Ref: "refs/heads/fix-login-form", Old: "o1", New: "n1"}
	id, err := f.svc.Raise(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.sessions.HideRequest(ctx, r.ID, id); err != nil {
		t.Fatal(err)
	}
	again, err := f.svc.Raise(ctx, req)
	if err != nil || again != id {
		t.Fatalf("raised again: %s %v, want %s", again, err, id)
	}
	if _, ok := f.sessions.Shown()[id]; !ok {
		t.Fatal("the waiting request raised again is not shown")
	}
	if _, err = f.svc.Raise(ctx, req); err != nil {
		t.Fatal(err)
	}
	if pushes := f.sessions.Pushes(); len(pushes) != 2 {
		t.Fatalf("pushes %v, want one per time the item was not showing", pushes)
	}
}

func TestALoginRequestComesBackWhenTheSessionNeedsTheLoginAgain(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	first, err := f.svc.RequestLogin(ctx, *r, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.svc.Decide(ctx, r.ID, first, false, person(f.owner)); err != nil {
		t.Fatal(err)
	}
	if msgs := f.sessions.Messages(); len(msgs) != 1 || msgs[0].Text != "Ada did not connect GitHub now; your push waits until they do." {
		t.Fatalf("messages %+v", msgs)
	}
	again, err := f.svc.RequestLogin(ctx, *r, nil)
	if err != nil || again == first {
		t.Fatalf("the next need of the login: %s %v", again, err)
	}
	if _, ok := f.sessions.Shown()[again]; !ok {
		t.Fatal("the login request raised again is not shown")
	}
	if pushes := f.sessions.Pushes(); len(pushes) != 2 || pushes[1].ID != again || pushes[1].To != f.owner.ID {
		t.Fatalf("pushes %+v", pushes)
	}
}
