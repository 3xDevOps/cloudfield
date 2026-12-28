package carry_test

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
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

func TestAPublishRequestTakesEachNewHead(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []carry.RequestKind{carry.RequestPublish, carry.RequestProtected} {
		t.Run(string(kind), func(t *testing.T) {
			f := newFixture(t)
			r := f.confined(t, f.owner.ID)
			second := &domain.Workspace{Name: "docs", BaseBranch: "main"}
			if err := f.db.CreateWorkspace(ctx, second); err != nil {
				t.Fatal(err)
			}
			publish := func(ws domain.WorkspaceID, head string) string {
				t.Helper()
				id, err := f.svc.Raise(ctx, carry.Request{RunID: r.ID, WorkspaceID: ws, Kind: kind, Ref: "refs/heads/fix-login-form", New: head})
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
			if again := publish(f.ws.ID, "a1"); again != first {
				t.Fatalf("the same head raised %s, want %s", again, first)
			}
			f.now = f.now.Add(10 * time.Minute)
			moved := publish(f.ws.ID, "b2")
			if moved == first {
				t.Fatal("a new head reused the request its item showed")
			}
			old, err := f.svc.Get(ctx, first)
			if err != nil || old.State != carry.RequestWithdrawn || old.Result != carry.ResultReplaced {
				t.Fatalf("the first request after a new head: %+v %v", old, err)
			}
			after, err := f.svc.Get(ctx, moved)
			if err != nil || after.New != "b2" || !after.CreatedAt.Equal(before.CreatedAt) {
				t.Fatalf("the new request: %+v %v, want head b2 waiting since %s", after, err, before.CreatedAt)
			}
			if _, shown := f.sessions.Shown()[first]; shown {
				t.Fatal("the replaced request is still shown")
			}
			if since := f.sessions.Since(moved); !since.Equal(before.CreatedAt) {
				t.Fatalf("the new request shows waiting since %s, want %s", since, before.CreatedAt)
			}
			if other := publish(second.ID, "c3"); other == moved {
				t.Fatal("the same branch of another workspace reused the first workspace's request")
			}
		})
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

func TestAmendedRewriteRequiresFreshDecisionID(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	rewrite := func(old, head string, rewritten int) string {
		t.Helper()
		id, err := f.svc.Raise(ctx, carry.Request{RunID: r.ID, WorkspaceID: f.ws.ID, Kind: carry.RequestForcePush,
			Ref: "refs/heads/fix-login-form", Repository: "acme/app", Old: old, New: head, Rewritten: rewritten})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := rewrite("o1", "n1", 2)
	since, err := f.svc.Get(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(10 * time.Minute)
	ids := []string{first}
	for i, c := range []struct {
		old, head string
		rewritten int
		same      bool
	}{
		{"o1", "n2", 3, false},
		{"o2", "n2", 4, false},
		{"o2", "n2", 4, true},
	} {
		id := rewrite(c.old, c.head, c.rewritten)
		if prev := ids[len(ids)-1]; (id == prev) != c.same {
			t.Fatalf("step %d raised %s after %s, same request %v", i, id, prev, c.same)
		}
		if !c.same {
			replaced, getErr := f.svc.Get(ctx, ids[len(ids)-1])
			if getErr != nil || replaced.State != carry.RequestWithdrawn || replaced.Result != carry.ResultReplaced {
				t.Fatalf("step %d: the request before %+v %v, want withdrawn as replaced", i, replaced, getErr)
			}
			ids = append(ids, id)
		}
		got, getErr := f.svc.Get(ctx, id)
		if getErr != nil || got.Old != c.old || got.New != c.head || got.State != carry.RequestWaiting || !got.CreatedAt.Equal(since.CreatedAt) {
			t.Fatalf("step %d: %+v %v, want waiting %s..%s since %s", i, got, getErr, c.old, c.head, since.CreatedAt)
		}
	}
	if pushes := f.sessions.Pushes(); len(pushes) != len(ids) {
		t.Fatalf("pushes %v, want one per request %v", pushes, ids)
	}
	shown, newest := f.sessions.Shown(), ids[len(ids)-1]
	if len(shown) != 1 || shown[newest] != "Force-push fix-login-form to acme/app on GitHub (o2..n2, 4 commits rewritten)" {
		t.Fatalf("shown %v, want only the newest request", shown)
	}
	if got := f.sessions.Since(newest); !got.Equal(since.CreatedAt) {
		t.Fatalf("the newest item waits since %s, want the first request's %s", got, since.CreatedAt)
	}
}

func TestKeptRewriteTitleNamesCloudfield(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	notes := &domain.Workspace{Name: "notes"}
	if err := f.db.CreateWorkspace(ctx, notes); err != nil {
		t.Fatal(err)
	}
	r := f.confined(t, f.owner.ID)
	id, err := f.svc.Raise(ctx, carry.Request{RunID: r.ID, WorkspaceID: notes.ID, Kind: carry.RequestForcePush,
		Ref: "refs/heads/fix-login-form", Repository: "notes", Old: "o1", New: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	const want = "Force-push fix-login-form to notes in Cloudfield (o1..n1, history rewritten)"
	if title := f.sessions.Shown()[id]; title != want {
		t.Fatalf("title %q, want %q", title, want)
	}
	// After a restart the item is shown again from the stored request.
	if err = f.sessions.HideRequest(ctx, r.ID, id); err != nil {
		t.Fatal(err)
	}
	if err = f.svc.ShowWaiting(ctx); err != nil {
		t.Fatal(err)
	}
	if title := f.sessions.Shown()[id]; title != want {
		t.Fatalf("title after a restart %q, want %q", title, want)
	}
}
