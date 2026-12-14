package children

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestFetchReleasedSubsession(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "review"})
	h.settle()
	id := domain.RunID(child.RunID)
	engine, err := gitengine.New(gitengine.Config{ReposDir: t.TempDir(), CheckoutsDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	h.svc.cfg.Git = engine
	repo, err := engine.InitWorkspaceRepo(h.ctx, h.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=Alice", "-c", "user.email=alice@example.org"}, args...)...)
		cmd.Dir = dir
		out, gitErr := cmd.CombinedOutput()
		if gitErr != nil {
			t.Fatalf("git %v: %v: %s", args, gitErr, out)
		}
		return strings.TrimSpace(string(out))
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	git(repo, "--work-tree="+t.TempDir(), "commit", "--allow-empty", "-m", "base")
	dst, _, err := engine.CreateRunCheckout(h.ctx, h.ws.ID, parent.ID, "main", "parent", "")
	if err != nil {
		t.Fatal(err)
	}
	src, branch, err := engine.CreateRunCheckout(h.ctx, h.ws.ID, id, "main", "review", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = h.db.SetRunCheckout(h.ctx, id, src, branch); err != nil {
		t.Fatal(err)
	}
	git(src, "commit", "--allow-empty", "-m", "result")
	want, err := engine.PublishRunBranch(h.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err = engine.RemoveRunCheckout(h.ctx, id); err != nil {
		t.Fatal(err)
	}
	if err = h.db.SetRunSandboxReleased(h.ctx, id, h.now); err != nil {
		t.Fatal(err)
	}
	result, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildFetch, json.RawMessage(`{"run_id":"`+child.RunID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	ref := "refs/remotes/children/" + child.RunID
	if got := git(dst, "rev-parse", ref); got != want || result != (protocol.ChildFetchResult{Ref: ref, Commit: want}) {
		t.Fatalf("fetch = %+v, %s at %s, want %s", result, ref, got, want)
	}
}
