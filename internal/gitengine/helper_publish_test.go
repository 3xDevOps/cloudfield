package gitengine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

func TestASubsessionsBranchIsPublishedFromItsSessionsCheckout(t *testing.T) {
	r := started(t)
	const sub domain.RunID = "sub1"
	meta := runMeta{Workspace: "ws", Base: r.base, BaseBranch: "main", Branch: "cloudfield/run-sub1", VM: true}
	if err := r.e.writeRunMeta(sub, meta); err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + meta.Branch
	gitOutput(t, r.repo, "update-ref", ref, r.base)
	// The park of the subsession's tree left its commit in the session's
	// checkout, on a branch that checkout does not have checked out.
	session := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	gitOutput(t, r.checkout, "checkout", "-q", "-b", "parked", r.base)
	r.write(t, "sub.txt", "the subsession's work\n")
	r.commit(t, "the subsession's work")
	head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	gitOutput(t, r.checkout, "checkout", "-q", "--detach", session)

	client := r.e.cfg.VM.Guest
	r.e.cfg.VM.Guest = func(ctx context.Context, run domain.RunID) (*guest.Git, error) {
		if run != baseRun {
			return nil, guest.ErrVMNotRunning
		}
		return client(ctx, run)
	}
	got, err := r.e.PublishHelperBranch(context.Background(), sub, baseRun, head)
	if err != nil || got != head {
		t.Fatalf("publish = %s, %v; want %s", got, err, head)
	}
	if at := gitOutput(t, r.repo, "rev-parse", ref); at != head {
		t.Fatalf("the subsession's branch is at %s, want %s", at, head)
	}
	if at := gitOutput(t, r.repo, "rev-parse", "refs/heads/main"); at != r.base {
		t.Fatalf("main moved to %s", at)
	}
}

// A publish whose caller has no deadline, as an end's, does not wait on a
// session's git service that does not answer.
func TestASubsessionsPublishDoesNotWaitOnAGitServiceThatDoesNotAnswer(t *testing.T) {
	r := started(t)
	const sub domain.RunID = "sub1"
	if err := r.e.writeRunMeta(sub, runMeta{Workspace: "ws", Base: r.base, BaseBranch: "main", Branch: "cloudfield/run-sub1", VM: true}); err != nil {
		t.Fatal(err)
	}
	r.e.vmRecordStep = 100 * time.Millisecond
	r.e.cfg.VM.Guest = func(ctx context.Context, _ domain.RunID) (*guest.Git, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.e.PublishHelperBranch(context.Background(), sub, baseRun, r.base)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("publish = %v, want %v", err, context.DeadlineExceeded)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the publish still waits on the git service")
	}
}
