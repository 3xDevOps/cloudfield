package helper

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const parkedSub domain.RunID = "run-sub"

// countedGit is the real git service, counting the refreshes of its copy of
// a checkout's objects and the reads of HEAD it is asked for. With before
// set it answers a refresh as a guest from before RefreshObjects does.
type countedGit struct {
	*gitService
	before           bool
	refreshes, heads *atomic.Int32
}

func (g countedGit) RefreshObjects(ctx context.Context, req *guestpb.RefreshObjectsRequest) (*guestpb.RefreshObjectsReply, error) {
	g.refreshes.Add(1)
	if g.before {
		return nil, status.Error(codes.Unimplemented, "method RefreshObjects not implemented")
	}
	return g.gitService.RefreshObjects(ctx, req)
}

func (g countedGit) Head(ctx context.Context, req *guestpb.HeadRequest) (*guestpb.HeadReply, error) {
	g.heads.Add(1)
	return g.gitService.Head(ctx, req)
}

// newParked is a pair whose git service is g's, with the session's checkout
// as the park of a subsession's tree leaves it: the tree's commit, head, is
// fetched into the checkout and on the subsession's branch there. The
// checkout's HEAD and files do not change, so no snapshot of them follows.
func newParked(t *testing.T, g countedGit) (p *gitPair, branch, head string) {
	t.Helper()
	p = newGitPair(t, func(real *gitService) guestpb.GitServer { g.gitService = real; return g })
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "own.txt"), []byte("the session's own\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.nextDiff(t, hasFile("own.txt"))
	_, branch, err := p.host.CreateRunCheckoutAt(ctx, testWorkspace, parkedSub, p.base, "main", domain.DefaultBranchPrefix, "a subtask", "", false)
	if err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(t.TempDir(), "tree")
	runGit(t, filepath.Dir(tree), "clone", "--quiet", p.checkout, tree)
	if err = os.WriteFile(filepath.Join(tree, "sub.txt"), []byte("the subsession's work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, tree, "add", "sub.txt")
	runGit(t, tree, "commit", "--quiet", "-m", "the subsession's work")
	head = runGit(t, tree, "rev-parse", "HEAD")
	runGit(t, p.checkout, "fetch", "--quiet", tree, "HEAD")
	runGit(t, p.checkout, "update-ref", "refs/heads/"+branch, head)
	return p, branch, head
}

func (p *gitPair) subsessionBranch(t *testing.T, branch string) string {
	t.Helper()
	return runGit(t, p.repo, "rev-parse", "refs/heads/"+branch)
}

// The publish of a parked commit finds its objects whatever the session's
// HEAD names, and reads no HEAD for it.
func TestAParkedCommitIsPublishedFromTheSessionsCheckout(t *testing.T) {
	for name, unborn := range map[string]bool{"HEAD at a commit": false, "HEAD names no commit": true} {
		t.Run(name, func(t *testing.T) {
			g := countedGit{refreshes: new(atomic.Int32), heads: new(atomic.Int32)}
			p, branch, head := newParked(t, g)
			if unborn {
				runGit(t, p.checkout, "symbolic-ref", "HEAD", "refs/heads/unborn")
			}
			got, err := p.host.PublishHelperBranch(testContext(t), parkedSub, testRun, head)
			if err != nil || got != head {
				t.Fatalf("publish = %s, %v; want %s", got, err, head)
			}
			if at := p.subsessionBranch(t, branch); at != head {
				t.Fatalf("the workspace's repository has the subsession's branch at %s, want %s", at, head)
			}
			if refreshes, heads := g.refreshes.Load(), g.heads.Load(); refreshes != 1 || heads != 0 {
				t.Fatalf("the publish made %d refreshes and %d reads of HEAD, want 1 and 0", refreshes, heads)
			}
		})
	}
}

// A guest from before RefreshObjects publishes a parked commit as it did:
// through one read of the session's HEAD, which needs a HEAD that names a
// commit.
func TestAnOlderGuestPublishesAParkedCommitThroughItsHeadRead(t *testing.T) {
	for name, unborn := range map[string]bool{"HEAD at a commit": false, "HEAD names no commit": true} {
		t.Run(name, func(t *testing.T) {
			g := countedGit{before: true, refreshes: new(atomic.Int32), heads: new(atomic.Int32)}
			p, branch, head := newParked(t, g)
			want := head
			if unborn {
				runGit(t, p.checkout, "symbolic-ref", "HEAD", "refs/heads/unborn")
				want = p.base
			}
			_, err := p.host.PublishHelperBranch(testContext(t), parkedSub, testRun, head)
			if unborn && (err == nil || !strings.Contains(err.Error(), "refs/heads/unborn")) {
				t.Fatalf("publish = %v, want the read of HEAD to fail on refs/heads/unborn", err)
			}
			if !unborn && err != nil {
				t.Fatal(err)
			}
			if at := p.subsessionBranch(t, branch); at != want {
				t.Fatalf("the workspace's repository has the subsession's branch at %s, want %s", at, want)
			}
			if refreshes, heads := g.refreshes.Load(), g.heads.Load(); refreshes != 1 || heads != 1 {
				t.Fatalf("the publish made %d refreshes and %d reads of HEAD, want 1 and 1", refreshes, heads)
			}
		})
	}
}

// A refresh that fails is the publish's failure: the publish does not go on
// to a read of HEAD, and the subsession's branch stays where it was.
func TestAParkedCommitIsNotPublishedOverAnObjectFileTheCheckRefuses(t *testing.T) {
	g := countedGit{refreshes: new(atomic.Int32), heads: new(atomic.Int32)}
	p, branch, head := newParked(t, g)
	folder := filepath.Join(p.checkout, ".git", "objects", "ab")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, strings.Repeat("c", 38)), []byte("not an object\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	_, err := p.host.PublishHelperBranch(testContext(t), parkedSub, testRun, head)
	if err == nil || !strings.Contains(err.Error(), gitengine.ErrObjectsRefused.Error()) {
		t.Fatalf("publish = %v, want the refusal of the object file", err)
	}
	if at := p.subsessionBranch(t, branch); at != p.base {
		t.Fatalf("the workspace's repository has the subsession's branch at %s, want it left at %s", at, p.base)
	}
	if refreshes, heads := g.refreshes.Load(), g.heads.Load(); refreshes != 1 || heads != 0 {
		t.Fatalf("the publish made %d refreshes and %d reads of HEAD, want 1 and 0", refreshes, heads)
	}
}
