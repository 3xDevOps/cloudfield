package children

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestFetchReleasedSubsession(t *testing.T) {
	t.Run("workspace branch", func(t *testing.T) { testFetchReleased(t, false) })
	t.Run("deleted branch after capture", func(t *testing.T) { testFetchReleased(t, true) })
}

func testFetchReleased(t *testing.T, captured bool) {
	h := newHarnessUsing(t, store.OpenDurable)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "review"})
	h.settle()
	id := domain.RunID(child.RunID)
	engine, err := gitengine.New(gitengine.Config{ReposDir: t.TempDir(), CheckoutsDir: t.TempDir(), CarryGitWork: captured})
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
	var want string
	if captured {
		if err = os.WriteFile(filepath.Join(src, "result"), []byte("recorded"), 0600); err != nil {
			t.Fatal(err)
		}
		run, readErr := h.db.GetRun(h.ctx, id)
		if readErr != nil {
			t.Fatal(readErr)
		}
		c := artifact.Capture{Run: id, Generation: run.VMGeneration, Wake: 1, At: h.now, Clean: true}
		receipts, captureErr := engine.CaptureWork(h.ctx, run, c)
		if captureErr != nil {
			t.Fatal(captureErr)
		}
		keys := []domain.RunID{id}
		if err = h.db.RecordCapture(h.ctx, id, c.Generation, c.Wake, keys, artifact.Digest{}, receipts); err != nil {
			t.Fatal(err)
		}
		want, err = engine.PublishCaptured(h.ctx, run, receipts, "wip: review", h.ada.GitIdentity(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err = h.db.ReleaseCapture(h.ctx, id, c.Generation, c.Wake, keys); err != nil {
			t.Fatal(err)
		}
		if err = engine.DiscardRunCheckout(h.ctx, id); err != nil {
			t.Fatal(err)
		}
		git(repo, "update-ref", "-d", "refs/heads/"+branch, want)
		git(repo, "reflog", "expire", "--expire=now", "--all")
		git(repo, "gc", "--prune=now")
	} else {
		want, err = engine.PublishRunBranch(h.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if err = engine.RemoveRunCheckout(h.ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if err = h.db.SetRunSandboxReleased(h.ctx, id, h.now); err != nil {
		t.Fatal(err)
	}
	result, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildFetch, json.RawMessage(`{"run_id":"`+child.RunID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	ref := "refs/remotes/children/" + child.RunID
	if captured && git(dst, "show", ref+":result") != "recorded" {
		t.Fatal("fetched commit lacks the captured file")
	}
	if got := git(dst, "rev-parse", ref); got != want || result != (protocol.ChildFetchResult{Ref: ref, Commit: want}) {
		t.Fatalf("fetch = %+v, %s at %s, want %s", result, ref, got, want)
	}
}

type releasedChildStore struct {
	Store
	read func(domain.RunID) (artifact.Receipt, bool, error)
}

func (s releasedChildStore) ReleasedTree(_ context.Context, id domain.RunID) (artifact.Receipt, bool, error) {
	return s.read(id)
}

func TestFetchCapturedSubsession(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "review"})
	h.settle()
	id := domain.RunID(child.RunID)
	if err := h.db.SetRunSandboxReleased(h.ctx, id, h.now); err != nil {
		t.Fatal(err)
	}
	tree := artifact.Receipt{Run: id, Checkout: id, Kind: "tree", Wake: 2, Manifest: artifact.Digest{1}, At: h.now}
	ref := "refs/remotes/children/" + child.RunID
	fetch := func() (any, error) {
		return h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildFetch, json.RawMessage(`{"run_id":"`+child.RunID+`"}`))
	}
	var readErr, fetchErr error
	handoff := false
	h.svc.cfg.Store = releasedChildStore{h.db, func(got domain.RunID) (artifact.Receipt, bool, error) {
		if got != id {
			t.Fatalf("read receipt for %s, want %s", got, id)
		}
		if handoff {
			if err := h.db.TransferRun(h.ctx, id, h.bob.ID); err != nil {
				t.Fatal(err)
			}
		}
		return tree, readErr == nil, readErr
	}}
	h.git.keptErr = errors.New("the checkout no longer exists")
	calls := 0
	h.git.fetchCaptured = func(ws domain.WorkspaceID, got artifact.Receipt, into domain.RunID, dst string) (string, error) {
		calls++
		if ws != h.ws.ID || got != tree || into != parent.ID || dst != ref {
			t.Fatalf("fetch %s %+v into %s at %s", ws, got, into, dst)
		}
		return "saved", fetchErr
	}
	if result, err := fetch(); err != nil || result != (protocol.ChildFetchResult{Ref: ref, Commit: "saved"}) {
		t.Fatalf("fetch = %+v, %v", result, err)
	}
	fetchErr = errors.New("saved commit missing")
	if _, err := fetch(); err == nil || !strings.Contains(err.Error(), fetchErr.Error()) {
		t.Fatalf("missing commit: %v", err)
	}
	readErr = errors.New("cannot read receipt")
	if _, err := fetch(); err == nil || !strings.Contains(err.Error(), readErr.Error()) {
		t.Fatalf("read failure: %v", err)
	}
	readErr, fetchErr = nil, nil
	tree.Generation++
	if _, err := fetch(); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("different generation: %v", err)
	}
	tree.Generation--
	handoff = true
	_, err := fetch()
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeDenied || calls != 2 || h.git.fetches != 0 {
		t.Fatalf("handoff = %v, %d receipt fetches, %d branch fetches", err, calls, h.git.fetches)
	}
}
