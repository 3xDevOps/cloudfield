package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

var removalAuthor = domain.GitIdentity{Name: "Test", Email: "test@localhost"}

// hostDisk is the checkout disk the server keeps for the session's VM.
func (p *gitPair) hostDisk() string {
	return filepath.Join(filepath.Dir(filepath.Dir(p.repo)), "checkouts", string(testRun))
}

// commitWork commits a new file in the VM as the server's session-end
// commit does, publishing nothing.
func (p *gitPair) commitWork(t *testing.T, ctx context.Context) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(p.checkout, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit, err := p.host.CommitAll(ctx, testRun, "wip", removalAuthor, nil)
	if err != nil || commit == "" {
		t.Fatalf("CommitAll = %q, %v", commit, err)
	}
	return commit
}

// assertKept fails unless removal kept the disk and the store records
// head as the VM's HEAD.
func (p *gitPair) assertKept(t *testing.T, err error, head string) {
	t.Helper()
	if !errors.Is(err, gitengine.ErrCheckoutKept) {
		t.Fatalf("RemoveRunCheckout = %v, want the disk kept for HEAD %s", err, head)
	}
	if _, statErr := os.Stat(p.hostDisk()); statErr != nil {
		t.Fatalf("the checkout disk is gone: %v", statErr)
	}
	if data, readErr := os.ReadFile(filepath.Join(p.sessionStore(), "reported-head")); readErr != nil || strings.TrimSpace(string(data)) != head {
		t.Fatalf("the store records %q, %v as the VM's HEAD, want %s", data, readErr, head)
	}
}

func (p *gitPair) assertPublished(t *testing.T, err error, head string) {
	t.Helper()
	if err != nil {
		t.Fatalf("RemoveRunCheckout: %v", err)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != head {
		t.Fatalf("%s = %s after removal, want the VM's HEAD %s", p.branch, got, head)
	}
}

func TestARemovalKeepsAStoppedVMsDiskWhoseFinalCommitNeverReachedTheServer(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	commit := p.commitWork(t, ctx)
	p.down.Store(true)
	p.assertKept(t, p.host.RemoveRunCheckout(ctx, testRun), commit)
}

func TestARemovalKeepsAStoppedVMsDiskWhoseHeadItsFinalCommitFoundNeverReachedTheServer(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	head := commitRandomIn(t, p.checkout, "agent.bin", 100)
	if commit, err := p.host.CommitAll(ctx, testRun, "wip", removalAuthor, nil); err != nil || commit != "" {
		t.Fatalf("CommitAll with nothing to commit = %q, %v", commit, err)
	}
	p.down.Store(true)
	p.assertKept(t, p.host.RemoveRunCheckout(ctx, testRun), head)
}

func TestARemovalKeepsAStoppedVMsDiskWhosePublishRanOutOfTime(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	commit := p.commitWork(t, ctx)
	spent, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := p.host.PublishRunBranch(spent, testRun); err == nil {
		t.Fatal("PublishRunBranch with a spent context = nil, want its error")
	}
	p.down.Store(true)
	p.assertKept(t, p.host.RemoveRunCheckout(ctx, testRun), commit)
}

func TestARestartedServerKeepsAStoppedVMsDiskWhoseFinalCommitNeverReachedTheServer(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	commit := p.commitWork(t, ctx)
	repos := filepath.Dir(p.repo)
	restarted, err := gitengine.New(gitengine.Config{ReposDir: repos, CheckoutsDir: filepath.Join(filepath.Dir(repos), "checkouts")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	p.assertKept(t, restarted.RemoveRunCheckout(ctx, testRun), commit)
}

func TestARemovalPublishesARunningVMsFinalCommitFirst(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	commit := p.commitWork(t, ctx)
	p.assertPublished(t, p.host.RemoveRunCheckout(ctx, testRun), commit)
}

func TestARemovalPublishesARunningVMsHeadItNeverReported(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	first := commitRandomIn(t, p.checkout, "first.bin", 100)
	if got, err := p.host.PublishRunBranch(ctx, testRun); err != nil || got != first {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, err, first)
	}
	second := commitRandomIn(t, p.checkout, "second.bin", 100)
	p.assertPublished(t, p.host.RemoveRunCheckout(ctx, testRun), second)
}

func TestARemovalKeepsARunningVMsDiskWhoseHeadItCannotCopy(t *testing.T) {
	liar := &lyingGit{objects: func(func([]byte) error) error { return errors.New("the copy failed") }}
	p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
	ctx := testContext(t)
	head := commitRandomIn(t, p.checkout, "agent.bin", 100)
	p.assertKept(t, p.host.RemoveRunCheckout(ctx, testRun), head)
}

func TestARemovalFlushesTheDiffWatchBeforeItDecides(t *testing.T) {
	liar := &lyingGit{heldHeads: make(chan struct{}), headErr: errors.New("no HEAD answer")}
	p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	head := commitRandomIn(t, p.checkout, "agent.bin", 100)
	p.assertKept(t, p.host.RemoveRunCheckout(ctx, testRun), head)
	if liar.headBeforeFlush.Load() {
		t.Fatal("removal asked the VM for its HEAD before it flushed the diff watch")
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != head {
		t.Fatalf("%s = %s after removal, want the HEAD the flush reported, %s", p.branch, got, head)
	}
}

func TestARemovalKeepsTheDiskOfAGoneVMWhoseFinalCommitFailed(t *testing.T) {
	liar := &lyingGit{objects: func(func([]byte) error) error { return errors.New("the copy failed") }}
	p := newGitPair(t, func(real *gitService) guestpb.GitServer { liar.gitService = real; return liar })
	ctx := testContext(t)
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if commit, err := p.host.CommitAll(ctx, testRun, "wip", removalAuthor, nil); err == nil || !strings.Contains(err.Error(), "the copy failed") {
		t.Fatalf("CommitAll with a failing copy = %q, %v; want its error", commit, err)
	}
	p.gone.Store(true)
	err := p.host.RemoveRunCheckout(ctx, testRun)
	if !errors.Is(err, gitengine.ErrCheckoutKept) || !strings.Contains(err.Error(), "the copy failed") {
		t.Fatalf("RemoveRunCheckout = %v, want the disk kept with the commit's error", err)
	}
	if _, statErr := os.Stat(p.hostDisk()); statErr != nil {
		t.Fatalf("the checkout disk is gone: %v", statErr)
	}
}
