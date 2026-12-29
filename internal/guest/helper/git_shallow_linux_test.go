package helper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// upstreamPair is a gitPair whose checkout's HEAD reaches three commits of
// another repository through a fetch the arguments shape, with a commit and
// an uncommitted file after it. held puts those commits in the workspace
// repository too.
func upstreamPair(t *testing.T, held bool, fetch ...string) (p *gitPair, head string) {
	t.Helper()
	p = newGitPair(t, nil)
	up := filepath.Join(t.TempDir(), "upstream")
	runGit(t, filepath.Dir(up), "clone", "--quiet", p.repo, up)
	runGit(t, up, "config", "uploadpack.allowFilter", "true")
	for i := 1; i <= 3; i++ {
		if err := os.WriteFile(filepath.Join(up, "shared.txt"), fmt.Appendf(nil, "version %d\n", i), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, up, "add", "shared.txt")
		runGit(t, up, "commit", "--quiet", "-m", fmt.Sprintf("upstream %d", i))
	}
	if held {
		runGit(t, up, "push", "--quiet", "origin", "HEAD:refs/heads/upstream")
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "mine.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, p.checkout, "add", "mine.txt")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "mine")
	runGit(t, p.checkout, append(append([]string{"fetch", "--quiet"}, fetch...), "file://"+up, "HEAD")...)
	runGit(t, p.checkout, "merge", "--quiet", "--no-edit", "--allow-unrelated-histories", "FETCH_HEAD")
	if err := os.WriteFile(filepath.Join(p.checkout, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, p.checkout, "add", "work.txt")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "work")
	if err := os.WriteFile(filepath.Join(p.checkout, "dirty.txt"), []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p, runGit(t, p.checkout, "rev-parse", "HEAD")
}

// fetches are the fetches whose history a checkout then holds only in
// part.
var fetches = map[string][]string{"shallow": {"--depth=1"}, "filtered": {"--filter=blob:none"}}

// reported waits until the server has recorded the HEAD the VM reported.
func (p *gitPair) reported(t *testing.T, head string) {
	t.Helper()
	file := filepath.Join(filepath.Dir(filepath.Dir(p.repo)), "checkouts", string(testRun)+".diffsnap", "reported-head")
	deadline := time.Now().Add(15 * time.Second)
	for {
		if data, _ := os.ReadFile(file); strings.TrimSpace(string(data)) == head {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server never recorded the reported HEAD %s", head)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A session whose HEAD reaches history neither the VM nor the workspace
// repository holds whole keeps its checkout through every removal: with
// the VM running, stopped, and after a server restart.
func TestVMRemovalKeepsHistoryItCannotPublish(t *testing.T) {
	for name, fetch := range fetches {
		for _, how := range []string{"watch", "publish"} {
			t.Run(name+"/"+how, func(t *testing.T) {
				p, head := upstreamPair(t, false, fetch...)
				ctx := testContext(t)
				if how == "watch" {
					if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
						t.Fatal(err)
					}
					p.reported(t, head)
					p.host.StopDiffWatch(testRun)
				} else if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil {
					t.Fatal("PublishRunBranch succeeded without the history HEAD reaches")
				}
				root := filepath.Dir(filepath.Dir(p.repo))
				disk := filepath.Join(root, "checkouts", string(testRun))
				kept := func(when, reason string, err error) {
					t.Helper()
					if !errors.Is(err, gitengine.ErrCheckoutKept) || !strings.Contains(err.Error(), reason) {
						t.Fatalf("RemoveRunCheckout %s = %v, want the checkout kept, naming %q", when, err, reason)
					}
					if _, statErr := os.Stat(disk); statErr != nil {
						t.Fatalf("the checkout's disk is gone %s: %v", when, statErr)
					}
					if got := runGit(t, p.checkout, "rev-parse", "HEAD"); got != head {
						t.Fatalf("HEAD %s = %s, want %s", when, got, head)
					}
					if data, readErr := os.ReadFile(filepath.Join(p.checkout, "dirty.txt")); readErr != nil || string(data) != "uncommitted\n" {
						t.Fatalf("the uncommitted file %s = %q, %v", when, data, readErr)
					}
				}
				kept("with the VM running", "refuse objects of session", p.host.RemoveRunCheckout(ctx, testRun))
				p.down.Store(true)
				kept("with the VM stopped", "which was never copied to the server", p.host.RemoveRunCheckout(ctx, testRun))
				restarted, err := gitengine.New(gitengine.Config{
					ReposDir: filepath.Join(root, "repos"), CheckoutsDir: filepath.Join(root, "checkouts"),
					VM: &gitengine.VM{Guest: func(context.Context, domain.RunID) (*guest.Git, error) { return nil, guest.ErrVMNotRunning }},
				})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = restarted.Close() })
				kept("after a restart", "which was never copied to the server", restarted.RemoveRunCheckout(ctx, testRun))
			})
		}
	}
}

// A VM whose HEAD reaches a shallow or filtered fetch of history the
// workspace repository holds snapshots, commits and publishes. While the
// workspace's bound holds the branch back, the session's store keeps
// reading that history after the ref that held it goes and the repository
// is pruned.
func TestVMPublishesHistoryTheWorkspaceHolds(t *testing.T) {
	for name, fetch := range fetches {
		for _, how := range []string{"snapshot", "publish"} {
			t.Run(name+"/"+how, func(t *testing.T) {
				vmPublishesHistoryTheWorkspaceHolds(t, how, fetch)
			})
		}
	}
}

// vmPublishesHistoryTheWorkspaceHolds brings the session's HEAD to the
// server first in a snapshot, or in a publish the workspace's bound refuses.
func vmPublishesHistoryTheWorkspaceHolds(t *testing.T, how string, fetch []string) {
	p, head := upstreamPair(t, true, fetch...)
	ctx := testContext(t)
	runGit(t, p.repo, "config", "receive.maxInputSize", "1")
	if how == "snapshot" {
		if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
			t.Fatal(err)
		}
		// The guest's watch saw upstreamPair build the checkout, so its first
		// recorded snapshot can name an earlier HEAD, and a HEAD that moves
		// under an unchanged tree records no new one. A file written after
		// that snapshot is recorded is taken with the final HEAD.
		p.nextDiff(t, hasFile("dirty.txt"))
		if err := os.WriteFile(filepath.Join(p.checkout, "late.txt"), []byte("late\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p.nextDiff(t, func(d events.RunDiffPayload) bool { return d.Head == head && hasFile("late.txt")(d) })
		p.host.StopDiffWatch(testRun)
	} else if _, err := p.host.PublishRunBranch(ctx, testRun); err == nil || !strings.Contains(err.Error(), "over 1 bytes") {
		t.Fatalf("PublishRunBranch = %v, want a refusal at the bound", err)
	}
	runGit(t, p.repo, "update-ref", "-d", "refs/heads/upstream")
	runGit(t, p.repo, "reflog", "expire", "--expire=now", "--all")
	runGit(t, p.repo, "gc", "--quiet", "--prune=now")
	store := filepath.Join(filepath.Dir(filepath.Dir(p.repo)), "checkouts", string(testRun)+".diffsnap")
	runGit(t, store, "rev-list", "--objects", "--quiet", head)
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != p.base {
		t.Fatalf("%s moved to %s past the bound", p.branch, got)
	}
	runGit(t, p.repo, "config", "receive.maxInputSize", "0")
	commit, err := p.host.CommitAll(ctx, testRun, "final", domain.GitIdentity{Name: "Test", Email: "test@localhost"}, nil)
	if err != nil || commit == "" {
		t.Fatalf("CommitAll = %q, %v", commit, err)
	}
	if err = p.host.PublishKept(ctx, testRun); err != nil {
		t.Fatalf("PublishKept: %v", err)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != commit {
		t.Fatalf("%s = %s, want %s", p.branch, got, commit)
	}
	if shallow := runGit(t, p.repo, "rev-parse", "--is-shallow-repository"); shallow != "false" {
		t.Fatalf("the workspace repository became shallow: %s", shallow)
	}
	runGit(t, p.repo, "rev-list", "--objects", "--quiet", commit)
}

// A fetch with --depth into a checkout that already holds the fetched
// commit's history lists that commit as shallow; the VM still sends the
// history behind it, which the server has not received yet.
func TestVMSendsHistoryBehindACompleteShallowEntry(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	other := filepath.Join(t.TempDir(), "other.git")
	runGit(t, filepath.Dir(other), "init", "--quiet", "--bare", other)
	for _, name := range []string{"c1", "c2"} {
		if err := os.WriteFile(filepath.Join(p.checkout, name+".txt"), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, p.checkout, "add", name+".txt")
		runGit(t, p.checkout, "commit", "--quiet", "-m", name)
	}
	runGit(t, p.checkout, "push", "--quiet", other, "HEAD:refs/heads/main")
	c2 := runGit(t, p.checkout, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(p.checkout, "c3.txt"), []byte("c3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, p.checkout, "add", "c3.txt")
	runGit(t, p.checkout, "commit", "--quiet", "-m", "c3")
	runGit(t, p.checkout, "fetch", "--quiet", "--depth=1", "file://"+other, "main")
	if data, err := os.ReadFile(filepath.Join(p.checkout, ".git", "shallow")); err != nil || strings.TrimSpace(string(data)) != c2 {
		t.Fatalf(".git/shallow = %q, %v; want %s", data, err, c2)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "c4.txt"), []byte("c4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit, err := p.host.CommitAll(ctx, testRun, "final", domain.GitIdentity{Name: "Test", Email: "test@localhost"}, nil)
	if err != nil || commit == "" {
		t.Fatalf("CommitAll = %q, %v", commit, err)
	}
	if err = p.host.PublishKept(ctx, testRun); err != nil {
		t.Fatalf("PublishKept: %v", err)
	}
	if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != commit {
		t.Fatalf("%s = %s, want %s", p.branch, got, commit)
	}
	runGit(t, p.repo, "rev-list", "--objects", "--quiet", commit)
}

// Without the history a shallow or filtered fetch left out, the server
// refuses the VM's commit and publish with git's own error.
func TestVMRefusesHistoryTheWorkspaceLacks(t *testing.T) {
	for name, fetch := range fetches {
		t.Run(name, func(t *testing.T) {
			p, _ := upstreamPair(t, false, fetch...)
			ctx := testContext(t)
			const want = "fatal: did not receive expected object"
			if _, err := p.host.CommitAll(ctx, testRun, "final", domain.GitIdentity{Name: "Test", Email: "test@localhost"}, nil); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("CommitAll = %v, want %q", err, want)
			}
			if err := p.host.PublishKept(ctx, testRun); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("PublishKept = %v, want %q", err, want)
			}
			if got := runGitQuiet(p.repo, "rev-parse", "refs/heads/"+p.branch); got != p.base {
				t.Fatalf("%s moved to %s", p.branch, got)
			}
		})
	}
}
