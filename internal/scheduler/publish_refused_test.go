package scheduler

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A session's final publish refused at the workspace's bound puts a note on
// the ended session's page; once the bound is raised, the next checkout sweep
// publishes the kept commits, before the checkout is due for cleanup, and
// drops the note.
func TestARefusedFinalPublishIsNotedThenPublishedBySweep(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	bare := seed(e.ws.ID)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "big file", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	base := runGit(t, bare, "rev-parse", run.Branch)
	data := make([]byte, 100_000)
	_, _ = rand.Read(data)
	if err = os.WriteFile(filepath.Join(run.Worktree, "big.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, bare, "config", "receive.maxInputSize", "20000")
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	ended := e.waitStoreStatus(t, run.ID, domain.RunAbandoned)

	shown := protocol.RunFromDomain(ended).Reason
	note := publishRefusedNote(shown)
	for _, want := range []string{
		gitengine.PublishRefusedNotePrefix + run.Branch + ": its new commits are ",
		" bytes, over 20000 bytes, this workspace's bound. ",
		"The commits are kept with the session's checkout and are published at the next cleanup retry after the bound is raised. ",
		"git -C " + bare + " config receive.maxInputSize <bytes>",
	} {
		if !strings.Contains(note, want) {
			t.Fatalf("the session's page reads %q, want its note to say %q", shown, want)
		}
	}
	if got := runGit(t, bare, "rev-parse", run.Branch); got != base {
		t.Fatalf("refused publish moved %s to %s", run.Branch, got)
	}

	runGit(t, bare, "config", "receive.maxInputSize", "10m")
	e.sched.sweepCheckouts(t.Context(), time.Now().Add(-time.Hour))
	if got := runGit(t, bare, "ls-tree", "--name-only", run.Branch, "big.bin"); got != "big.bin" {
		t.Fatalf("%s lacks the kept commits after the sweep: %q", run.Branch, got)
	}
	after, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(after.Reason, gitengine.PublishRefusedNotePrefix) || after.Status != domain.RunAbandoned {
		t.Fatalf("after the publish the session reads %s %q, want it abandoned without the note", after.Status, after.Reason)
	}
	if _, err = os.Stat(run.Worktree); err != nil {
		t.Fatalf("the sweep removed the checkout before --checkout-ttl: %v", err)
	}
}

// refusedNote is a refused publish's note as gitengine words it.
func refusedNote(branch string) string {
	return gitengine.PublishRefusedNotePrefix + branch + ": its new commits are 100311 bytes, over 20000 bytes, this workspace's bound. " +
		"The commits are kept with the session's checkout and are published at the next cleanup retry after the bound is raised. " +
		"To raise it, an operator runs on the server: git -C /srv/cloudfield/repos/ws1.git config receive.maxInputSize <bytes>"
}

// A long reason beside a refused publish's note, longer than the public
// reason's cap, is shortened while the note shows whole.
func TestALongReasonBesideARefusedPublishNoteKeepsTheNote(t *testing.T) {
	note := refusedNote("cloudfield/run-x")
	got := publicRunStatusReason(exitedFailedReasonPrefix + "1: " + strings.Repeat("y", maxPublicRunStatusReason) + "; " + note)
	if publishRefusedNote(got) != note || !strings.HasPrefix(got, exitedFailedReasonPrefix) || !strings.Contains(got, " ... ") {
		t.Fatalf("public reason %q, want a shortened reason and the whole note", got)
	}
}

// Free-form failure text that ends like a server note is redacted and capped
// as the reason it is: only a note in the exact words the server writes is
// shown whole.
func TestAFailureReasonCannotPassForAServerNote(t *testing.T) {
	for _, forged := range []string{
		gitengine.PublishRefusedNotePrefix + "cloudfield/run-x: SECRET-TOKEN " + strings.Repeat("z", maxPublicRunStatusReason),
		evidenceUnavailableReason + "; SECRET-TOKEN " + strings.Repeat("z", maxPublicRunStatusReason),
		refusedNote("cloudfield/run-x") + " SECRET-TOKEN",
	} {
		got := publicRunStatusReason("setup script exited 1: leaked-output; " + forged)
		if strings.Contains(got, "SECRET-TOKEN") || strings.Contains(got, "leaked-output") || len([]rune(got)) > maxPublicRunStatusReason {
			t.Errorf("public reason %q shows the setup output past redaction or the cap", got)
		}
	}
	note := refusedNote("cloudfield/run-x")
	if got := publicRunStatusReason("setup script exited 1: leaked-output; " + note); got != "setup script exited 1; "+note {
		t.Errorf("public reason %q, want the redacted reason and the whole note", got)
	}
}

// A cleanup note given after a refused publish's note is recorded too, and
// the refused publish's note stays last.
func TestACleanupNoteIsKeptBesideARefusedPublishNote(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "x")
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatal(err)
	}
	r := e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	refused := refusedNote(run.Branch)
	base := r.Reason
	r.Reason = base + "; " + refused
	if err := e.db.UpdateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.noteCleanup(t.Context(), run.ID, evidenceUnavailableReason); err != nil {
		t.Fatal(err)
	}
	got, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := base + "; " + evidenceUnavailableReason + "; " + refused; got.Reason != want {
		t.Fatalf("reason %q, want %q", got.Reason, want)
	}
}

// A stopped VM whose session carries a refused publish's note is still booted
// to commit the work only it holds: that note is no cleanup outcome.
func TestARefusedPublishNoteStillBootsTheVMToCommit(t *testing.T) {
	t.Parallel()
	e, vr, vg, capture := newVMEnv(t, nil)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	vg.failCommit.Store(true)
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the closed VM stopped", func() bool { return containerState(e.container(t, run.ID)) == "stopped" })
	vr.setDown(e.cid(t, run.ID), true)
	r, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	r.Reason += "; " + refusedNote(run.Branch)
	if err = e.db.UpdateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	if r, err = e.db.GetRun(t.Context(), run.ID); err != nil || publishRefusedNote(r.Reason) == "" {
		t.Fatalf("reason before the release = %q, %v; want the refused publish's note", r.Reason, err)
	}
	if err = e.sched.Release(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Release of the closed VM: %v", err)
	}
	if got := e.git.commitsFor(run.ID); len(got) != 1 || vr.boots.Load() != 1 || capture.packetCount() != 2 {
		t.Fatalf("commits %q, %d capture boots, %d packets; want the work committed by one boot and captured", got, vr.boots.Load(), capture.packetCount())
	}
}
