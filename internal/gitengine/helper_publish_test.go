package gitengine

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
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

// silentRefresh is a git service that answers no refresh of its copy of a
// checkout's objects.
type silentRefresh struct {
	guestpb.UnimplementedGitServer
}

func (silentRefresh) RefreshObjects(ctx context.Context, _ *guestpb.RefreshObjectsRequest) (*guestpb.RefreshObjectsReply, error) {
	<-ctx.Done()
	return nil, status.FromContextError(ctx.Err()).Err()
}

// silentHead is a git service from before RefreshObjects that answers no
// read of a checkout's HEAD.
type silentHead struct {
	guestpb.UnimplementedGitServer
}

func (silentHead) Head(ctx context.Context, _ *guestpb.HeadRequest) (*guestpb.HeadReply, error) {
	<-ctx.Done()
	return nil, status.FromContextError(ctx.Err()).Err()
}

// A publish whose caller has no deadline, as an end's, does not wait on a
// session's git service that does not answer: finding the service, the
// refresh of its copy of the checkout's objects and, on a guest from before
// that call, the read of the checkout's HEAD share one limit.
func TestASubsessionsPublishDoesNotWaitOnAGitServiceThatDoesNotAnswer(t *testing.T) {
	for name, server := range map[string]guestpb.GitServer{
		"the service is not found":          nil,
		"the copy is not refreshed":         silentRefresh{},
		"an older guest's HEAD is not read": silentHead{},
	} {
		t.Run(name, func(t *testing.T) {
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
			if server != nil {
				sockDir, err := os.MkdirTemp("", "vs")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
				socket := filepath.Join(sockDir, "vsock.sock")
				listener, err := net.Listen("unix", socket)
				if err != nil {
					t.Fatal(err)
				}
				srv := grpc.NewServer()
				guestpb.RegisterGitServer(srv, server)
				go func() { _ = srv.Serve(vsockListener{listener}) }()
				t.Cleanup(srv.Stop)
				client, err := guest.DialGit(socket)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = client.Close() })
				r.e.cfg.VM.Guest = func(context.Context, domain.RunID) (*guest.Git, error) { return client, nil }
			}
			done := make(chan error, 1)
			go func() {
				_, err := r.e.PublishHelperBranch(context.Background(), sub, baseRun, r.base)
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) && status.Code(err) != codes.DeadlineExceeded {
					t.Fatalf("publish = %v, want it to end at its limit", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the publish still waits on the git service")
			}
		})
	}
}
