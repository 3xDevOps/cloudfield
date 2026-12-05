package scheduler

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// writeBig puts 100 KB that do not compress into dir, for a publish the
// bound of 20000 bytes refuses.
func writeBig(t *testing.T, dir string) {
	t.Helper()
	data := make([]byte, 100_000)
	_, _ = rand.Read(data)
	if err := os.WriteFile(filepath.Join(dir, "big.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e *testEnv) refusals(t *testing.T, run domain.RunID) []domain.PublishRefusal {
	t.Helper()
	rows, err := e.db.ListPublishRefusals(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// note is what the page says of run's unpublished branches, a line each.
func (e *testEnv) note(t *testing.T, run *domain.Run) string {
	t.Helper()
	var notes []string
	for _, r := range e.sched.PublishRefusals(t.Context(), run) {
		notes = append(notes, r.Note)
	}
	return strings.Join(notes, "\n")
}

// retryNow retries run's refused publishes as the hourly pass does, and
// waits for the retry.
func (e *testEnv) retryNow(t *testing.T, run domain.RunID) {
	t.Helper()
	e.sched.retryRefusedPublish(t.Context(), run, e.refusals(t, run))
}

// A session whose final publish the bound refused ends with its reason as
// it was and a row for the branch, which the page's note is made from. Once
// the bound is raised, the retry publishes the kept commits, before the
// checkout is due for cleanup, and the row and its note go.
func TestARefusedFinalPublishIsRecordedThenPublishedByTheRetry(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	bare := seed(e.ws.ID)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "big file", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	base := runGit(t, bare, "rev-parse", run.Branch)
	writeBig(t, run.Worktree)
	runGit(t, bare, "config", "receive.maxInputSize", "20000")
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	ended := e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if strings.Contains(ended.Reason, "Cloudfield did not publish") {
		t.Fatalf("reason %q carries the refusal, which belongs to its row", ended.Reason)
	}
	rows := e.refusals(t, run.ID)
	if len(rows) != 1 || rows[0].Key != run.ID || rows[0].Branch != run.Branch || rows[0].Tip != base || rows[0].Outcome != domain.PublishRefused {
		t.Fatalf("rows %+v, want run's refusal from %s", rows, base)
	}
	shown := e.sched.PublishRefusals(t.Context(), ended)
	command := fmt.Sprintf("sudo git -C %s config receive.maxInputSize %d", bare, rows[0].Size)
	if len(shown) != 1 || shown[0].Command != command || !rows[0].Whole {
		t.Fatalf("the page shows %+v, want the command %q", shown, command)
	}
	for _, want := range []string{
		"Cloudfield did not publish branch " + run.Branch + ": its new commits are ",
		fmt.Sprintf(" KiB (%d bytes), over this workspace's 19.5 KiB bound. ", rows[0].Size),
		fmt.Sprintf("To publish them, an operator raises the bound on the server, setting it to at least %d bytes:\n%s\n", rows[0].Size, command),
		"The commits are kept; the server publishes them within the hour after that, or when it next starts.",
	} {
		if !strings.Contains(shown[0].Note, want) {
			t.Fatalf("the page's note reads %q, want it to say %q", shown[0].Note, want)
		}
	}
	if got := runGit(t, bare, "rev-parse", run.Branch); got != base {
		t.Fatalf("refused publish moved %s to %s", run.Branch, got)
	}

	if out, runErr := exec.Command("sh", "-c", strings.TrimPrefix(command, "sudo ")).CombinedOutput(); runErr != nil {
		t.Fatalf("%s: %v\n%s", command, runErr, out)
	}
	e.sched.goRetryRefusedPublishes(t.Context())
	waitFor(t, "the retry's publish", func() bool { return len(e.refusals(t, run.ID)) == 0 })
	if got := runGit(t, bare, "ls-tree", "--name-only", run.Branch, "big.bin"); got != "big.bin" {
		t.Fatalf("%s lacks the kept commits after the retry: %q", run.Branch, got)
	}
	after, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != domain.RunAbandoned || after.Reason != ended.Reason || e.note(t, after) != "" {
		t.Fatalf("after the publish the session reads %s %q, note %q; want it as it ended, without a note",
			after.Status, after.Reason, e.note(t, after))
	}
	if _, err = os.Stat(run.Worktree); err != nil {
		t.Fatalf("the retry removed the checkout before --checkout-ttl: %v", err)
	}
}

// When raising one repository's bound lets the retry publish it while
// another repository of the session is still refused, the note names only
// the one still refused and the command that raises its bound.
func TestARefusedPublishNoteFollowsTheRepositoryStillRefused(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	primary := seed(e.ws.ID)
	api := &domain.Workspace{Name: "my api", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(t.Context(), api); err != nil {
		t.Fatal(err)
	}
	extraBare := seed(api.ID)
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "two big files", "fake", domain.LaunchTUI,
		domain.LaunchOptions{ExtraWorkspaces: []domain.WorkspaceID{api.ID}})
	if err != nil {
		t.Fatal(err)
	}
	writeBig(t, run.Worktree)
	writeBig(t, run.Extras[0].Worktree)
	runGit(t, primary, "config", "receive.maxInputSize", "20000")
	runGit(t, extraBare, "config", "receive.maxInputSize", "20000")
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	ended := e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if rows := e.refusals(t, run.ID); len(rows) != 2 {
		t.Fatalf("rows %+v, want both repositories' refusals", rows)
	}
	runGit(t, primary, "config", "receive.maxInputSize", "10m")
	e.retryNow(t, run.ID)
	rows := e.refusals(t, run.ID)
	note := e.note(t, ended)
	if len(rows) != 1 || rows[0].Key != run.Extras[0].Key || !strings.Contains(note, run.Extras[0].Branch) ||
		!strings.Contains(note, "git -C "+extraBare+" ") || strings.Contains(note, primary) {
		t.Fatalf("after the primary published, rows %+v and the note reads %q; want only the extra repository's refusal", rows, note)
	}
}

// A retry neither brings back a branch a member deleted nor moves back one
// a member pushed elsewhere: each gets its own outcome, which the note says,
// and a timeline note when first found, not at every retry.
func TestARefusedPublishRetryLeavesAMembersBranchMoves(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	bare := seed(e.ws.ID)
	runGit(t, bare, "config", "receive.maxInputSize", "20000")
	refused := func(task string) *domain.Run {
		t.Helper()
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, "fake", domain.LaunchTUI)
		if err != nil {
			t.Fatal(err)
		}
		writeBig(t, run.Worktree)
		if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
			t.Fatalf("CloseRun: %v", err)
		}
		e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
		if rows := e.refusals(t, run.ID); len(rows) != 1 {
			t.Fatalf("rows %+v, want the refusal", rows)
		}
		return run
	}
	deleted := refused("deleted branch")
	runGit(t, bare, "update-ref", "-d", "refs/heads/"+deleted.Branch)
	pushed := refused("pushed elsewhere")
	tree := runGit(t, bare, "rev-parse", "refs/heads/main^{tree}")
	elsewhere := runGit(t, bare, "commit-tree", tree, "-p", "refs/heads/main", "-m", "member")
	runGit(t, bare, "update-ref", "refs/heads/"+pushed.Branch, elsewhere)
	runGit(t, bare, "config", "receive.maxInputSize", "10m")

	sub := e.subscribe(t)
	for range 2 {
		e.retryNow(t, deleted.ID)
		e.retryNow(t, pushed.ID)
	}
	if exec.Command("git", "-C", bare, "rev-parse", "--verify", "--quiet", "refs/heads/"+deleted.Branch).Run() == nil {
		t.Errorf("the retry brought back %s, which a member deleted", deleted.Branch)
	}
	if got := runGit(t, bare, "rev-parse", "refs/heads/"+pushed.Branch); got != elsewhere {
		t.Errorf("the retry moved %s from the member's %s to %s", pushed.Branch, elsewhere, got)
	}
	for _, tc := range []struct {
		run     *domain.Run
		outcome domain.PublishOutcome
		says    string
	}{{deleted, domain.PublishBranchDeleted, "a member deleted it"}, {pushed, domain.PublishBranchMoved, "a member moved it"}} {
		rows := e.refusals(t, tc.run.ID)
		r, err := e.db.GetRun(t.Context(), tc.run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].Outcome != tc.outcome || !strings.Contains(e.note(t, r), tc.says) {
			t.Errorf("%s: rows %+v, note %q; want outcome %s saying %q", tc.run.Branch, rows, e.note(t, r), tc.outcome, tc.says)
		}
	}
	notes := 0
	for done := false; !done; {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.TimelinePayload); ok && strings.Contains(p.Message, "a member ") {
				notes++
			}
		case <-time.After(200 * time.Millisecond):
			done = true
		}
	}
	if notes != 2 {
		t.Errorf("%d timeline notes of a member's move over two retries, want one per branch", notes)
	}
}

// Setup output that ends in a refused publish's words, branch included, is
// redacted and capped as the reason it is, and the page shows no note for
// it: notes come only from the server's own rows.
func TestAFailureReasonCannotPassForARefusedPublishNote(t *testing.T) {
	t.Parallel()
	forged := "setup script exited 1: leaked-output; Cloudfield did not publish branch SECRET-TOKEN" + strings.Repeat("z", 200) +
		": its new commits are 600 bytes, over 20000 bytes, this workspace's bound. " +
		"The commits are kept with the session's checkout and are published at the next cleanup retry after the bound is raised. " +
		"To raise it, an operator runs on the server: sudo git -C /srv/cloudfield/repos/ws1.git config receive.maxInputSize <bytes>"
	got := publicRunStatusReason(forged)
	if strings.Contains(got, "SECRET-TOKEN") || strings.Contains(got, "leaked-output") || strings.Contains(got, "Cloudfield did not publish") ||
		len([]rune(got)) > maxPublicRunStatusReason {
		t.Fatalf("public reason %q shows setup output past redaction or the cap", got)
	}
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "x")
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatal(err)
	}
	r := e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	r.Reason = forged
	if note := e.note(t, r); note != "" {
		t.Fatalf("a session with no refused publish shows the note %q", note)
	}
}

// refusalOf is the refusal a bound gives run's publish.
func refusalOf(run *domain.Run) *gitengine.RefusedPublish {
	return &gitengine.RefusedPublish{PublishRefusal: domain.PublishRefusal{
		Run: run.ID, Key: run.ID, Workspace: run.WorkspaceID, Branch: run.Branch, Tip: "base", Head: "head",
		Size: 600, Whole: true, Bound: 500, Outcome: domain.PublishRefused, UpdatedAt: time.Now().UTC(),
	}}
}

// A background session that reported success and whose final publish the
// bound refused still ends as a reported success: its reason is exactly
// that, for every reader that compares it, and the refusal is its row.
func TestAReportedSuccessWithARefusedPublishStaysAReportedSuccess(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	bare := seed(e.ws.ID)
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "write docs", "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	writeBig(t, run.Worktree)
	runGit(t, bare, "config", "receive.maxInputSize", "20000")
	if err = e.sched.FinishReported(ctx, run.ID, "report-1", domain.RunCompleted, time.Now()); err != nil {
		t.Fatalf("FinishReported: %v", err)
	}
	e.rt.byName(string(run.ID)).exitNow(0)
	row := e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	if row.Reason != domain.ReportedSuccessReason || protocol.RunFromDomain(row).Reason != domain.ReportedSuccessReason {
		t.Fatalf("reason %q, want exactly %q", row.Reason, domain.ReportedSuccessReason)
	}
	waitFor(t, "the refusal's row", func() bool { return len(e.refusals(t, run.ID)) == 1 })
}

// Closing a running background session records its outcome before the
// session stops and makes its last publish; that publish's refusal is
// still recorded, and the outcome stays the close's.
func TestClosingARunningBackgroundSessionKeepsItsRefusedPublish(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "big", "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	e.git.mu.Lock()
	e.git.publishErr = refusalOf(run)
	e.git.mu.Unlock()
	if err = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	waitFor(t, "the refusal's row", func() bool { return len(e.refusals(t, run.ID)) == 1 })
	if r, err := e.db.GetRun(ctx, run.ID); err != nil || r.Status != domain.RunAbandoned {
		t.Fatalf("session = %+v, %v; want it abandoned", r, err)
	}
}

// The retry runs at the server's start even when --checkout-ttl is
// negative, which turns off only checkout removal.
func TestRefusedPublishesAreRetriedWithANegativeCheckoutTTL(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.CheckoutTTL = -1 })
	run, _ := e.launchFake(t, "x")
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if err := e.db.SetPublishRefusal(t.Context(), refusalOf(run).PublishRefusal); err != nil {
		t.Fatal(err)
	}
	e.startStalls(t)
	waitFor(t, "the retry", func() bool { return len(e.refusals(t, run.ID)) == 0 })
}

// blockingRetryGit holds each retry until its context ends.
type blockingRetryGit struct {
	GitEngine
	calls    atomic.Int32
	deadline atomic.Bool
	started  chan struct{}
}

func (g *blockingRetryGit) RetryRefusedPublish(ctx context.Context, _ domain.PublishRefusal, _ domain.WorkspaceID) error {
	_, has := ctx.Deadline()
	g.deadline.Store(has)
	if g.calls.Add(1) == 1 {
		close(g.started)
	}
	<-ctx.Done()
	return ctx.Err()
}

// A retry runs off the supervisor's loop with no deadline of its own, one
// at a time per session, and ends when the server shuts down.
func TestARefusedPublishRetryHasNoDeadlineAndEndsAtShutdown(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "x")
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if err := e.db.SetPublishRefusal(t.Context(), refusalOf(run).PublishRefusal); err != nil {
		t.Fatal(err)
	}
	g := &blockingRetryGit{GitEngine: e.sched.cfg.Git, started: make(chan struct{})}
	e.sched.cfg.Git = g
	e.sched.goRetryRefusedPublishes(t.Context())
	<-g.started
	e.sched.goRetryRefusedPublishes(t.Context())
	// A second retry, were one started, reaches the engine well within this.
	time.Sleep(500 * time.Millisecond)
	closed := make(chan error, 1)
	go func() { closed <- e.sched.Close() }()
	select {
	case <-closed:
	case <-time.After(waitTimeout):
		t.Fatal("the retry outlived the shutdown")
	}
	if g.deadline.Load() || g.calls.Load() != 1 {
		t.Fatalf("retry had a deadline %v, ran %d times; want no deadline, once", g.deadline.Load(), g.calls.Load())
	}
	if rows := e.refusals(t, run.ID); len(rows) != 1 {
		t.Fatalf("rows after a retry cut by shutdown = %+v, want the refusal kept", rows)
	}
}

// countingRetryGit counts the retries in flight, holding each a moment.
type countingRetryGit struct {
	GitEngine
	running, most atomic.Int32
}

func (g *countingRetryGit) RetryRefusedPublish(context.Context, domain.PublishRefusal, domain.WorkspaceID) error {
	now := g.running.Add(1)
	for {
		most := g.most.Load()
		if now <= most || g.most.CompareAndSwap(most, now) {
			break
		}
	}
	time.Sleep(200 * time.Millisecond)
	g.running.Add(-1)
	return nil
}

// The retries of several ended sessions' refused publishes run one at a
// time.
func TestRefusedPublishRetriesRunOneAtATime(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	var runs []*domain.Run
	for _, task := range []string{"x", "y", "z"} {
		run, _ := e.launchFake(t, task)
		if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
			t.Fatal(err)
		}
		e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
		if err := e.db.SetPublishRefusal(t.Context(), refusalOf(run).PublishRefusal); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, run)
	}
	g := &countingRetryGit{GitEngine: e.sched.cfg.Git}
	e.sched.cfg.Git = g
	e.sched.goRetryRefusedPublishes(t.Context())
	e.sched.goRetryRefusedPublishes(t.Context())
	for _, run := range runs {
		waitFor(t, "the retry of "+string(run.ID), func() bool { return len(e.refusals(t, run.ID)) == 0 })
	}
	if most := g.most.Load(); most != 1 {
		t.Fatalf("%d retries ran at once, want one at a time", most)
	}
}

// A retry that finds the session's checkout gone drops the row without
// saying the branch was published: nothing was.
func TestARetryOfAGoneCheckoutDoesNotSayItPublished(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	bare := seed(e.ws.ID)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "big file", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	base := runGit(t, bare, "rev-parse", run.Branch)
	writeBig(t, run.Worktree)
	runGit(t, bare, "config", "receive.maxInputSize", "20000")
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if rows := e.refusals(t, run.ID); len(rows) != 1 {
		t.Fatalf("rows %+v, want run's refusal", rows)
	}
	if err = os.RemoveAll(run.Worktree); err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	e.retryNow(t, run.ID)
	if rows := e.refusals(t, run.ID); len(rows) != 0 {
		t.Fatalf("rows after the checkout went = %+v, want none", rows)
	}
	if note := timelineNote(t, sub, run.ID, run.Branch); !strings.HasPrefix(note, "Cloudfield no longer tries to publish branch ") {
		t.Fatalf("the timeline says %q, want that the branch is no longer tried", note)
	}
	if got := runGit(t, bare, "rev-parse", run.Branch); got != base {
		t.Fatalf("%s moved to %s", run.Branch, got)
	}
}
