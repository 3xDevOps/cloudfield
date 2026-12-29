package scheduler

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A resumed session that loses its sandbox before it ends keeps its
// checkout through the hourly pass and a Discard, though a row of its
// earlier end names that checkout: what its agent wrote since is in no
// commit yet.
func TestTheHourlyPassKeepsTheCheckoutOfASessionThatHasNotEnded(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	seed(e.ws.ID)
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "parked, then resumed", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(run.Worktree, "parked.txt"), []byte("parked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, run.Worktree, "add", "parked.txt")
	runGit(t, run.Worktree, "stash")
	closeEnded(t, e, run)
	e.sched.sweepKept(t, ctx)
	if rows := e.refusals(t, run.ID); len(rows) != 1 || rows[0].Outcome != domain.PublishCheckoutKept {
		t.Fatalf("rows after the end %+v, want the checkout kept for its stash", rows)
	}
	waits := e.waitCalls()
	if _, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	waitAwake(t, e.sched, run.ID)
	runGit(t, run.Worktree, "stash", "pop")
	if err = os.WriteFile(filepath.Join(run.Worktree, "new.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loseSandbox(t, e, run.ID, waits, errors.New("container removed"))

	e.sched.sweepKept(t, ctx)
	for _, name := range []string{"parked.txt", "new.txt"} {
		if _, err = os.Stat(filepath.Join(run.Worktree, name)); err != nil {
			t.Fatalf("the open session's uncommitted %s is gone after the pass: %v", name, err)
		}
	}
	after, err := e.db.GetRun(ctx, run.ID)
	if err != nil || after.Status.Terminal() || after.Worktree != run.Worktree {
		t.Fatalf("session after the pass = %+v, %v; want it open with checkout %q", after, err, run.Worktree)
	}
	if rows := e.refusals(t, run.ID); len(rows) != 1 || rows[0].Outcome != domain.PublishCheckoutKept {
		t.Fatalf("rows after the pass %+v, want the earlier end's row as it was", rows)
	}
	if err = e.sched.DiscardKept(ctx, run.ID, e.member.ID); !errors.Is(err, ErrInvalidTransition) || errors.Is(err, errKeptBusy) {
		t.Fatalf("Discard of the open session = %v; want it refused for the work since its resume", err)
	}
	if _, err = os.Stat(filepath.Join(run.Worktree, "new.txt")); err != nil {
		t.Fatalf("the open session's uncommitted work is gone after a Discard: %v", err)
	}
}

// Closing an open session whose sandbox is gone commits and publishes what
// its checkout holds, as for one with a sandbox, so the hourly pass that
// follows removes a checkout whose work is on the branch.
func TestClosingASessionWithNoSandboxSavesItsWork(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	bare := seed(e.ws.ID)
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "sandbox removed while asleep", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(run.Worktree, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loseSandbox(t, e, run.ID, 0, nil)
	closeEnded(t, e, run)
	e.sched.sweepKept(t, ctx)
	if got := runGit(t, bare, "ls-tree", "--name-only", run.Branch, "work.txt"); got != "work.txt" {
		t.Fatalf("%s lacks the closed session's work: %q", run.Branch, got)
	}
}

func (e *testEnv) waitCalls() int {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	return e.rt.waitCalls
}

// loseSandbox leaves run's open session with no sandbox, as a wake that
// finds its container removed does, once its supervision waits on the
// sandbox: more than waits waits have begun. A wait that began after would
// end the session on its own.
func loseSandbox(t *testing.T, e *testEnv, run domain.RunID, waits int, why error) {
	t.Helper()
	waitFor(t, "the session's supervision", func() bool { return e.waitCalls() > waits })
	e.sched.sandboxGone(e.entryOf(run), why)
}

// A publish the bound refuses while a session works stays off its page, as
// before. What the publish its end makes leaves, a refusal or another
// failure, is stored at once and shown while the session is still open and
// ending, and a refusal held for the end is not stored over it later.
func TestAnOpenSessionsFailedPublishIsStoredAndSent(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "over its bound")
	entry := e.entryOf(run.ID)
	publish := func(err error, ending bool) *domain.Run {
		t.Helper()
		e.sched.mu.Lock()
		entry.end = nil
		if ending {
			entry.end = &endIntent{Kind: endKindEnding, Outcome: domain.RunAbandoned, Prefix: "wip: ", Step: protocol.SandboxStepSave}
		}
		e.sched.mu.Unlock()
		e.git.mu.Lock()
		e.git.publishErr = err
		e.git.mu.Unlock()
		e.sched.finalCommitPublish(ctx, run.ID, "wip: over its bound")
		open, getErr := e.db.GetRun(ctx, run.ID)
		if getErr != nil || open.Status.Terminal() {
			t.Fatalf("session %+v, %v; want it still open", open, getErr)
		}
		return open
	}
	defer func() {
		e.sched.mu.Lock()
		entry.end = nil
		e.sched.mu.Unlock()
	}()
	stored := func(outcome domain.PublishOutcome, open *domain.Run) {
		t.Helper()
		if rows := e.refusals(t, run.ID); len(rows) != 1 || rows[0].Outcome != outcome {
			t.Fatalf("rows after the end's publish %+v, want its %s", rows, outcome)
		}
		if shown := e.sched.PublishRefusals(ctx, open); len(shown) != 1 || shown[0].Outcome != string(outcome) || shown[0].Kept {
			t.Fatalf("an ending session shows %+v; want its %s, not yet kept", shown, outcome)
		}
		e.sched.publishRefusedMu.Lock()
		held, ok := e.sched.publishRefused[run.ID]
		e.sched.publishRefusedMu.Unlock()
		if ok {
			t.Fatalf("an earlier publish's refusal is still held for the end: %+v", held)
		}
	}

	open := publish(refusalOf(run), false)
	if rows, shown := e.refusals(t, run.ID), e.sched.PublishRefusals(ctx, open); len(rows) != 0 || len(shown) != 0 {
		t.Fatalf("a working session's refused publish left rows %+v and shows %+v; want neither", rows, shown)
	}
	stored(domain.PublishRefused, publish(refusalOf(run), true))
	publish(refusalOf(run), false)
	stored(domain.PublishFailed, publish(errors.New(gitFailure), true))
}

// Discard is refused while the session has a sandbox. Once removal kept the
// checkout of an ended session, Discard deletes it with what it holds, says
// on the session what was lost, and leaves nothing kept to discard again.
func TestDiscardDeletesAKeptCheckoutAndSaysWhatItHeld(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	seed(e.ws.ID)
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "parked work", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(run.Worktree, "parked.txt"), []byte("parked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, run.Worktree, "add", "parked.txt")
	runGit(t, run.Worktree, "stash")
	if err = e.sched.DiscardKept(ctx, run.ID, e.member.ID); !errors.Is(err, errKeptBusy) || !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("Discard while the session runs = %v; want it refused", err)
	}

	run = closeEnded(t, e, run)
	e.sched.sweepKept(t, t.Context())
	rows := e.refusals(t, run.ID)
	if len(rows) != 1 || rows[0].Outcome != domain.PublishCheckoutKept || !strings.Contains(rows[0].Failure, "a stash") {
		t.Fatalf("rows after the end %+v, want the checkout kept for its stash", rows)
	}
	sub := e.subscribe(t)
	if err = e.sched.DiscardKept(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("DiscardKept: %v", err)
	}
	if _, err = os.Stat(run.Worktree); !os.IsNotExist(err) {
		t.Fatalf("the discarded checkout is still there: %v", err)
	}
	if rows = e.refusals(t, run.ID); len(rows) != 0 {
		t.Fatalf("rows after the discard %+v, want none", rows)
	}
	if note := agentNote(t, sub, run.ID, "Discarded the checkout"); !strings.Contains(note, run.Branch) || !strings.Contains(note, "a stash") {
		t.Fatalf("the discard noted %q, want it to name branch %s and the stash", note, run.Branch)
	}
	after, err := e.db.GetRun(ctx, run.ID)
	if err != nil || after.Worktree != "" || after.Status != domain.RunAbandoned {
		t.Fatalf("session after the discard = %+v, %v; want it abandoned as before, with no checkout", after, err)
	}
	var perr *protocol.Error
	if err = e.sched.DiscardKept(ctx, run.ID, e.member.ID); !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidState {
		t.Fatalf("a second Discard = %v; want it refused, nothing being kept", err)
	}
}

// An ended session whose checkout an earlier removal left, with no row, is
// removed by the pass once it holds nothing its branch lacks.
func TestThePassRemovesAnEndedSessionsLeftCheckout(t *testing.T) {
	t.Parallel()
	e, row, _ := endedKeeping(t, func(domain.RunID) error { return errors.New("gitengine: remove checkout: device busy") })
	if _, err := os.Stat(row.Worktree); err != nil || len(e.refusals(t, row.ID)) != 0 {
		t.Fatalf("checkout %v and rows %+v after the end; want the checkout and no row", err, e.refusals(t, row.ID))
	}
	e.failRemoval(nil)
	e.sched.sweepKept(t, t.Context())
	if _, err := os.Stat(row.Worktree); !os.IsNotExist(err) {
		t.Fatalf("the checkout is still there: %v", err)
	}
	if after, err := e.db.GetRun(t.Context(), row.ID); err != nil || after.Worktree != "" {
		t.Fatalf("session after the pass = %+v, %v; want no checkout recorded", after, err)
	}
}

// While a pass or a Discard works on the checkout of an ended session, a
// resume is answered at once that the session is still ending, so no
// sandbox is built on that checkout; once the work is done, it resumes.
func TestAResumeDuringWorkOnAKeptCheckoutIsRefusedAtOnce(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	_, release, err := e.sched.holdKept(ctx, ended.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{})
	release()
	if !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("ResumeSession while the kept checkout is held = %v; want it refused", err)
	}
	if _, err = e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("ResumeSession once the work ended: %v", err)
	}
}
