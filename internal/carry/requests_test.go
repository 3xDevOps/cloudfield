package carry_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestRequestDecisions(t *testing.T) {
	ctx := context.Background()
	const ref, repo = "refs/heads/fix-login-form", "acme/app"
	raise := func(t *testing.T, f *fixture, r *domain.Run, kind carry.RequestKind) string {
		t.Helper()
		req := carry.Request{RunID: r.ID, WorkspaceID: f.ws.ID, Kind: kind, Ref: ref, Old: "o1", New: "n1",
			PRNumber: 7, Base: "main", Repository: repo, Head: "n1", Login: "ada-gh", MergeMethod: "squash", Rewritten: 2}
		id, err := f.svc.Raise(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(id, carry.RequestPrefix) {
			t.Fatalf("raised %q", id)
		}
		if _, ok := f.sessions.Shown()[id]; !ok {
			t.Fatalf("raised %s shows no Needs you item", id)
		}
		return id
	}

	t.Run("one item per waiting force push", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		a, b := raise(t, f, r, carry.RequestForcePush), raise(t, f, r, carry.RequestForcePush)
		if a != b || len(f.sessions.Pushes()) != 1 {
			t.Fatalf("second raise made another request: %s %s pushes %v", a, b, f.sessions.Pushes())
		}
		if title := f.sessions.Shown()[a]; title != "Force-push fix-login-form to acme/app on GitHub (o1..n1, 2 commits rewritten)" {
			t.Fatalf("title %q", title)
		}
	})

	t.Run("force push allowed once within the hour", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		id := raise(t, f, r, carry.RequestForcePush)
		if _, err := f.svc.Decide(ctx, r.ID, id, true, person(f.other)); !errors.Is(err, carry.ErrNotOwner) ||
			err.Error() != "run.input.respond: permission denied: allowing this needs Ada, whose GitHub login it uses" {
			t.Fatalf("another member allowed: %v", err)
		}
		if _, err := f.svc.Decide(ctx, r.ID, id, true, carry.Caller{Member: f.owner.ID}); !errors.Is(err, carry.ErrNotPerson) {
			t.Fatalf("a connector or the Assistant allowed: %v", err)
		}
		if _, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner)); err != nil {
			t.Fatal(err)
		}
		if _, ok := f.sessions.Shown()[id]; ok {
			t.Fatal("decided item still open")
		}
		msgs := f.sessions.Messages()
		if len(msgs) != 1 || !strings.Contains(msgs[0].Text, "git push --force-with-lease origin HEAD:fix-login-form within the hour") {
			t.Fatalf("messages %+v", msgs)
		}
		if notes := f.sessions.Notes(); len(notes) != 1 || notes[0].Text != "Ada allowed the force push of fix-login-form (o1..n1)." || !notes[0].AgentNamed {
			t.Fatalf("notes %+v", notes)
		}
		if ok, _ := f.svc.ForcePushAllowed(ctx, r.ID, f.ws.ID, repo, ref, "o1", "other"); ok {
			t.Fatal("a rewrite to another commit passed")
		}
		for range 2 {
			if ok, err := f.svc.ForcePushAllowed(ctx, r.ID, f.ws.ID, repo, ref, "o1", "n1"); err != nil || !ok {
				t.Fatalf("allowed rewrite before it was pushed: %v %v", ok, err)
			}
		}
		if err := f.svc.ForcePushed(ctx, r.ID, f.ws.ID, repo, ref, "o1", "n1"); err != nil {
			t.Fatal(err)
		}
		if stored, gerr := f.svc.Get(ctx, id); gerr != nil || stored.State != carry.RequestDone || stored.Result != "pushed" {
			t.Fatalf("pushed request: %+v %v", stored, gerr)
		}
		if ok, _ := f.svc.ForcePushAllowed(ctx, r.ID, f.ws.ID, repo, ref, "o1", "n1"); ok {
			t.Fatal("one allowance passed after it was pushed")
		}
		if err := f.svc.ForcePushed(ctx, r.ID, f.ws.ID, repo, ref, "o1", "n1"); err == nil {
			t.Fatal("one allowance was pushed twice")
		}
		late := raise(t, f, r, carry.RequestForcePush)
		if _, err := f.svc.Decide(ctx, r.ID, late, true, person(f.owner)); err != nil {
			t.Fatal(err)
		}
		f.now = f.now.Add(time.Hour + time.Second)
		if ok, _ := f.svc.ForcePushAllowed(ctx, r.ID, f.ws.ID, repo, ref, "o1", "n1"); ok {
			t.Fatal("an allowance passed after the hour")
		}
	})

	t.Run("force push denied by someone who may steer", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		id := raise(t, f, r, carry.RequestForcePush)
		got, err := f.svc.Decide(ctx, r.ID, id, false, person(f.other))
		if err != nil || got.State != carry.RequestDenied {
			t.Fatalf("deny: %+v %v", got, err)
		}
		if msgs := f.sessions.Messages(); len(msgs) != 1 || msgs[0].Text != "Bob kept the history of fix-login-form; add commits on top instead." {
			t.Fatalf("messages %+v", msgs)
		}
		if _, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner)); !errors.Is(err, carry.ErrNotWaiting) {
			t.Fatalf("second decision: %v", err)
		}
	})

	t.Run("force push stale after another accepted push", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		id := raise(t, f, r, carry.RequestForcePush)
		if err := f.svc.Accepted(ctx, r.ID, f.ws.ID, ref); err != nil {
			t.Fatal(err)
		}
		if _, ok := f.sessions.Shown()[id]; ok {
			t.Fatal("stale item still open")
		}
		if msgs := f.sessions.Messages(); len(msgs) != 1 {
			t.Fatalf("stale messages %+v", msgs)
		}
		if _, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner)); !errors.Is(err, carry.ErrNotWaiting) {
			t.Fatalf("decided a stale request: %v", err)
		}
	})

	t.Run("merge allowed merges the pull request it names", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		id := raise(t, f, r, carry.RequestMerge)
		if title := f.sessions.Shown()[id]; title != "Merge acme/app#7 at n1 into main (squash, as ada-gh)" {
			t.Fatalf("title %q", title)
		}
		got, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner))
		if err != nil || got.State != carry.RequestDone || got.Result != "merged" {
			t.Fatalf("merge: %+v %v", got, err)
		}
		if got.Repository != "acme/app" || got.Head != "n1" || got.Login != "ada-gh" || got.MergeMethod != "squash" {
			t.Fatalf("merge facts lost: %+v", got)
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
		id := raise(t, f, r, carry.RequestMerge)
		got, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner))
		if err != nil || got.State != carry.RequestFailed {
			t.Fatalf("merge: %+v %v", got, err)
		}
		if msgs := f.sessions.Messages(); len(msgs) != 1 || !strings.Contains(msgs[0].Text, "required checks failing") {
			t.Fatalf("messages %+v", msgs)
		}
	})

	t.Run("merge of a pull request changed since it was shown asks again", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		changed := &changedMerger{svc: f.svc, run: *r}
		f.svc.SetMerger(changed)
		id := raise(t, f, r, carry.RequestMerge)
		got, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner))
		if err != nil || got.State != carry.RequestWithdrawn {
			t.Fatalf("merge: %+v %v", got, err)
		}
		if stored, getErr := f.svc.Get(ctx, id); getErr != nil || stored.State != carry.RequestWithdrawn {
			t.Fatalf("stored: %+v %v", stored, getErr)
		}
		waiting, err := f.svc.Waiting(ctx, r.ID)
		if err != nil || len(waiting) != 1 || waiting[0].ID == id || waiting[0].Head != "n2" {
			t.Fatalf("waiting: %+v %v", waiting, err)
		}
		if _, ok := f.sessions.Shown()[waiting[0].ID]; !ok {
			t.Fatal("the new request shows no Needs you item")
		}
		if _, ok := f.sessions.Shown()[id]; ok {
			t.Fatal("the withdrawn request still shows")
		}
	})

	t.Run("protected destination asks the person to publish", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		id := raise(t, f, r, carry.RequestProtected)
		if title := f.sessions.Shown()[id]; title != "Publish fix-login-form: GitHub protects it from "+string(r.ID)+"'s push" {
			t.Fatalf("title %q", title)
		}
		got, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner))
		if err != nil || got.State != carry.RequestDone {
			t.Fatalf("publish myself: %+v %v", got, err)
		}
	})

	t.Run("publish myself or not now", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		id := raise(t, f, r, carry.RequestPublish)
		if again := raise(t, f, r, carry.RequestPublish); again != id {
			t.Fatal("a second publish request for the same branch")
		}
		got, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner))
		if err != nil || got.State != carry.RequestDone {
			t.Fatalf("publish: %+v %v", got, err)
		}
		next := raise(t, f, r, carry.RequestPublish)
		if got, err := f.svc.Decide(ctx, r.ID, next, false, person(f.owner)); err != nil || got.State != carry.RequestDenied {
			t.Fatalf("not now: %+v %v", got, err)
		}
	})

	t.Run("GitHub login closes when a push works", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		id, err := f.svc.RequestLogin(ctx, *r, errors.New("no GitHub login in the home"))
		if err != nil {
			t.Fatal(err)
		}
		if title := f.sessions.Shown()[id]; title != "Connect GitHub so "+string(r.ID)+" can push fix-login-form" {
			t.Fatalf("title %q", title)
		}
		if _, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner)); !errors.Is(err, carry.ErrConnectFirst) {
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
		if _, ok := f.sessions.Shown()[id]; ok {
			t.Fatal("login item still open")
		}
	})

	t.Run("withdrawn when the session closed", func(t *testing.T) {
		f := newFixture(t)
		r := f.confined(t, f.owner.ID)
		id := raise(t, f, r, carry.RequestMerge)
		if _, err := f.db.UpdateRunStatus(ctx, r.ID, domain.RunCompleted, "closed", "", nil, nil); err != nil {
			t.Fatal(err)
		}
		_, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner))
		if !errors.Is(err, carry.ErrClosed) || err.Error() != "session "+string(r.ID)+" is closed, so its request was withdrawn" {
			t.Fatalf("decide after close: %v", err)
		}
		if len(f.merger.Merged()) != 0 {
			t.Fatal("merged for a closed session")
		}
	})
}

func TestWithinWordsTheWindow(t *testing.T) {
	for d, want := range map[time.Duration]string{time.Hour: "within the hour", 30 * time.Minute: "within 30 minutes"} {
		if got := carry.Within(d); got != want {
			t.Errorf("Within(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestMergeWhileLiftedMergesAndAfterUndoRequests(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	lifted := func(want bool) {
		t.Helper()
		if got, err := f.svc.Lifted(ctx, r.ID); err != nil || got != want {
			t.Fatalf("lifted %v err %v, want %v", got, err, want)
		}
	}
	lifted(false)
	if err := f.svc.Lift(ctx, r.ID, person(f.owner), nil); err != nil {
		t.Fatal(err)
	}
	lifted(true)
	if notes := f.sessions.Notes(); len(notes) != 1 || notes[0].Text != "Ada let this session tree merge with their GitHub login." {
		t.Fatalf("lift timeline %+v", notes)
	}
	if msgs := f.sessions.Messages(); len(msgs) != 1 || msgs[0].Text != "Ada let this session tree merge with their GitHub login; cloudfield-internal pr merge now merges." {
		t.Fatalf("lift messages %+v", msgs)
	}
	if err := f.svc.Undo(ctx, r.ID, person(f.owner), nil); err != nil {
		t.Fatal(err)
	}
	lifted(false)
	id, err := f.svc.RequestMerge(ctx, *r, f.ws.ID, carry.Request{PRNumber: 9, Base: "main"})
	if err != nil || f.sessions.Shown()[id] != "Merge #9 into main" {
		t.Fatalf("after undo: %q %v", id, err)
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
	for name, c := range map[string]struct{ from, to domain.RunID }{
		"to a confined session":  {confined.ID, peer.ID},
		"to the person":          {confined.ID, ""},
		"from an uncarried one":  {plain.ID, confined.ID},
		"between uncarried ones": {plain.ID, plain.ID},
	} {
		if refused, err := f.svc.RefuseMail(ctx, c.from, c.to, method); err != nil || refused != "" {
			t.Fatalf("%s: refused %q err %v", name, refused, err)
		}
	}
	refused, err := f.svc.RefuseMail(ctx, confined.ID, plain.ID, method)
	if err != nil || refused != "coord.send: a carried session messages only carried sessions; ask the person with cloudfield-internal ask" {
		t.Fatalf("to an uncarried session: %q %v", refused, err)
	}
	if sunk := f.sink.Refusals(); len(sunk) != 1 || sunk[0].Kind != carry.RefuseMail {
		t.Fatalf("mail refusal not recorded: %+v", sunk)
	}
	// A takeover clears the mark; the sandbox that started confined still
	// runs, so its mail stays within confined sessions.
	f.marks.Mark(confined.ID, false)
	if refused, err = f.svc.RefuseMail(ctx, confined.ID, plain.ID, method); err != nil || refused == "" {
		t.Fatalf("after a takeover: refused %q err %v", refused, err)
	}
	// A session that wrote from a confined sandbox, and one in fallback
	// whose tree is carried, write no team memory.
	if err = f.db.SetRunTitle(ctx, confined.ID, "confined title"); err != nil {
		t.Fatal(err)
	}
	fallback := f.run(t, f.owner.ID)
	f.start(t, fallback.ID, "sb-fallback", false, "")
	if _, err = f.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{fallback.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]domain.RunID{"a confined sandbox": confined.ID, "a fallback sandbox": fallback.ID} {
		memory, merr := f.svc.RefuseMemory(ctx, run, "memory.add")
		if merr != nil || memory != "memory.add: a carried session writes no team memory; ask the person with cloudfield-internal ask" {
			t.Fatalf("team memory from %s: %q %v", name, memory, merr)
		}
	}
	if sunk := f.sink.Refusals(); sunk[len(sunk)-1].Kind != carry.RefuseMemory || sunk[len(sunk)-1].Ref != "memory.add" {
		t.Fatalf("memory refusal not recorded: %+v", sunk)
	}
	if memory, merr := f.svc.RefuseMemory(ctx, plain.ID, "memory.add"); merr != nil || memory != "" {
		t.Fatalf("team memory from an uncarried session: %q %v", memory, merr)
	}
	// Both ends of a taken-over tree still run in sandboxes that started
	// confined: mail between them passes either way.
	f.marks.Mark(peer.ID, false)
	for _, c := range [][2]domain.RunID{{confined.ID, peer.ID}, {peer.ID, confined.ID}} {
		if refused, err := f.svc.RefuseMail(ctx, c[0], c[1], method); err != nil || refused != "" {
			t.Fatalf("between confined sandboxes after a takeover: refused %q err %v", refused, err)
		}
	}
}

// changedMerger merges nothing: like the merger of a pull request whose head
// moved since the person was shown it, it raises a new request for the new
// head and returns reason.ErrShownChanged.
type changedMerger struct {
	svc *carry.Service
	run domain.Run
}

func (m *changedMerger) MergePR(ctx context.Context, r carry.Request) (string, error) {
	r.Head = "n2"
	if _, err := m.svc.RequestMerge(ctx, m.run, r.WorkspaceID, r); err != nil {
		return "", err
	}
	return "", fmt.Errorf("merge #%d: %w", r.PRNumber, reason.ErrShownChanged)
}

// TestAnAnswerAllowsOnlyThePairItWasShown holds that a force push asked
// for again with other commits while the first waits is a new request: a
// tap on the first item allows nothing and says it was replaced, and
// allowing the new one allows only the new commits.
func TestAnAnswerAllowsOnlyThePairItWasShown(t *testing.T) {
	ctx := context.Background()
	const ref = "refs/heads/fix-login-form"
	f := newFixture(t)
	r := f.confined(t, f.owner.ID)
	ask := func(new string) string {
		t.Helper()
		id, err := f.svc.Raise(ctx, carry.Request{RunID: r.ID, WorkspaceID: f.ws.ID, Kind: carry.RequestForcePush,
			Repository: "acme/app", Ref: ref, Old: "o1", New: new})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	allowed := func(new string) bool {
		t.Helper()
		ok, err := f.svc.ForcePushAllowed(ctx, r.ID, f.ws.ID, "acme/app", ref, "o1", new)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	first := ask("n1")
	second := ask("n2")
	if second == first {
		t.Fatalf("other commits reused request %s", first)
	}
	if title := f.sessions.Shown()[second]; title != "Force-push fix-login-form to acme/app on GitHub (o1..n2, history rewritten)" {
		t.Fatalf("title %q", title)
	}
	_, err := f.svc.Decide(ctx, r.ID, first, true, person(f.owner))
	if !errors.Is(err, carry.ErrNotWaiting) || err.Error() != "run.input.respond: request "+first+" was replaced by a newer request; answer that one" {
		t.Fatalf("a tap on the replaced item: %v", err)
	}
	if allowed("n1") || allowed("n2") {
		t.Fatal("a tap on the replaced item allowed a force push")
	}
	if _, err = f.svc.Decide(ctx, r.ID, second, true, person(f.owner)); err != nil {
		t.Fatal(err)
	}
	if !allowed("n2") || allowed("n1") {
		t.Fatal("allowing the new item did not allow exactly its commits")
	}
}
