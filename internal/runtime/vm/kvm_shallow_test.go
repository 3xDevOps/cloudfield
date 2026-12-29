//go:build kvm

package vm

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// A session VM whose HEAD reaches a shallow or filtered fetch of history
// the workspace repository holds snapshots, commits and publishes.
func TestKVMPublishesAShallowOrFilteredHistory(t *testing.T) {
	h := newCheckoutHost(t)
	for name, fetch := range map[string]string{"shallow": "--depth=1", "filtered": "--filter=blob:none"} {
		t.Run(name, func(t *testing.T) {
			ws := domain.WorkspaceID("wsfetch" + name)
			base := h.workspace(t, ws, 10)
			repo := filepath.Join(h.repos, string(ws)+".git")
			dir := t.TempDir()
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			up := filepath.Join(dir, "upstream")
			hostGit(t, dir, "clone", "--quiet", "--bare", repo, up)
			hostGit(t, up, "config", "uploadpack.allowFilter", "true")
			work := t.TempDir()
			hostGit(t, work, "clone", "--quiet", up, ".")
			for i := 1; i <= 3; i++ {
				if err := os.WriteFile(filepath.Join(work, "shared.txt"), fmt.Appendf(nil, "version %d\n", i), 0o644); err != nil {
					t.Fatal(err)
				}
				hostGit(t, work, "add", "shared.txt")
				hostGit(t, work, "commit", "--quiet", "-m", fmt.Sprintf("upstream %d", i))
			}
			hostGit(t, work, "push", "--quiet", "origin", "HEAD:main")
			key := fmt.Sprintf("run-fetch-%s-%x", name, time.Now().Unix())
			run := domain.RunID(key)
			h.session(t, ws, key, base, runtime.Mount{HostPath: up, ContainerPath: "/upstream", ReadOnly: true})
			// Pushed after the checkout exists, so only the fetch can bring it into the session.
			hostGit(t, work, "push", "--quiet", repo, "HEAD:refs/heads/upstream")
			const git = "git -c safe.directory='*' -c user.name=Test -c user.email=test@localhost"
			h.sh(t, key, "echo mine > mine.txt && "+git+" add mine.txt && "+git+" commit --quiet -m mine && "+
				git+" fetch --quiet "+fetch+" file:///upstream main && "+
				git+" merge --quiet --no-edit --allow-unrelated-histories FETCH_HEAD && "+
				"echo work > work.txt && "+git+" add work.txt && "+git+" commit --quiet -m work && echo uncommitted > dirty.txt")
			head := h.sh(t, key, "git rev-parse HEAD")
			waitDiff(t, h.diffs, "dirty.txt", 3*time.Minute)
			commit, err := h.git.CommitAll(t.Context(), run, "cloudfield: a task", domain.GitIdentity{Name: "Member", Email: "member@localhost"}, nil)
			if err != nil || commit == "" {
				t.Fatalf("CommitAll on %s = %q, %v", head, commit, err)
			}
			if err = h.git.PublishKept(t.Context(), run); err != nil {
				t.Fatalf("PublishKept: %v", err)
			}
			if got := hostGit(t, repo, "rev-parse", "refs/heads/"+h.sh(t, key, "git symbolic-ref --short HEAD")); got != commit {
				t.Fatalf("the session's branch is at %s, want %s", got, commit)
			}
			if shallow := hostGit(t, repo, "rev-parse", "--is-shallow-repository"); shallow != "false" {
				t.Fatalf("the workspace repository became shallow: %s", shallow)
			}
			hostGit(t, repo, "rev-list", "--objects", "--quiet", commit)
		})
	}
}
