package gitengine

import (
	"bytes"
	"compress/zlib"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// refusedPublish makes run1 a session whose publish of a big commit the
// workspace's bound refuses, and returns the refusal.
func refusedPublish(t *testing.T, e *Engine, repo string) domain.PublishRefusal {
	t.Helper()
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "big file", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	commitRandom(t, checkout, "big.bin", 100_000)
	_, err = e.PublishRunBranch(t.Context(), "run1")
	found := PublishRefusals(err)
	if len(found) != 1 || found[0].Key != "run1" || found[0].Outcome != domain.PublishRefused {
		t.Fatalf("PublishRunBranch = %v, refusals %+v; want run1's refusal", err, found)
	}
	return found[0]
}

// The command an ended session's page gives to raise the bound runs as
// written, without sudo, when the data directory's path holds an apostrophe
// and a space.
func TestARefusedPublishNoteNamesARunnableCommand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "team's data")
	e, err := New(Config{ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	repo, err := e.InitWorkspaceRepo(t.Context(), "ws1")
	if err != nil {
		t.Fatal(err)
	}
	refusal := domain.PublishRefusal{
		Workspace: "ws1", Branch: "cloudfield/run-x", Size: 612368384, Whole: true, Bound: defaultPublishBound, Outcome: domain.PublishRefused,
	}
	command := e.PublishRefusalCommand(refusal)
	want := "Cloudfield did not publish branch cloudfield/run-x: its new commits are 584 MiB (612368384 bytes), over this workspace's 512 MiB bound. " +
		"To publish them, an operator raises the bound on the server, setting it to at least 612368384 bytes:\n" + command + "\n" +
		"The commits are kept; the server publishes them within the hour after that, or when it next starts."
	if note := e.PublishRefusalNote(refusal); note != want || !strings.HasPrefix(command, "sudo git -C ") {
		t.Fatalf("note:\n%s\nwant:\n%s", note, want)
	}
	if out, runErr := exec.Command("sh", "-c", strings.TrimPrefix(command, "sudo ")).CombinedOutput(); runErr != nil {
		t.Fatalf("%s: %v\n%s", command, runErr, out)
	}
	if got := runCheckoutGit(t, repo, "config", boundKey); got != "612368384" {
		t.Fatalf("%s set %s to %q", command, boundKey, got)
	}
	refusal.Whole = false
	if cut := e.PublishRefusalCommand(refusal); !strings.HasSuffix(cut, " config "+boundKey+" <bytes>") ||
		!strings.Contains(e.PublishRefusalNote(refusal), "at least 584 MiB (612368384 bytes)") || !strings.Contains(e.PublishRefusalNote(refusal), "setting it above 612368384 bytes") {
		t.Fatalf("a size cut short reads %q with the command %q", e.PublishRefusalNote(refusal), cut)
	}
	kept := domain.PublishRefusal{Branch: "cloudfield/run-x", Outcome: domain.PublishCheckoutKept, Failure: "gitengine: keep the checkout of session run-x, which holds work its branch lacks: disk full"}
	if note, want := e.PublishRefusalNote(kept), "Cloudfield keeps this session's checkout of branch cloudfield/run-x:\n"+kept.Failure+"\nIt checks again within the hour. Resume starts a new sandbox with the checkout, and Discard deletes it."; note != want {
		t.Fatalf("a kept checkout's note:\n%s\nwant:\n%s", note, want)
	}
}

// A session that amended a commit it had published, and ended with the
// replacement refused at the bound, has the replacement published once the
// bound is raised: the branch is still at the tip the refusal was to move
// it from.
func TestARetryPublishesAnAmendAtTheRefusedTip(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "amend", "")
	if err != nil {
		t.Fatal(err)
	}
	published := commitRandom(t, checkout, "small.bin", 100)
	got, err := e.PublishRunBranch(ctx, "run1")
	if err != nil || got != published {
		t.Fatalf("PublishRunBranch = %q, %v; want %s", got, err, published)
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	data := make([]byte, 100_000)
	_, _ = rand.Read(data)
	if err = os.WriteFile(filepath.Join(checkout, "big.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "add", "big.bin")
	runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "--quiet", "--amend", "-m", "amended")...)
	amended := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	_, err = e.PublishRunBranch(ctx, "run1")
	found := PublishRefusals(err)
	if len(found) != 1 || found[0].Tip != published || found[0].Head != amended {
		t.Fatalf("PublishRunBranch of the amend = %v, refusals %+v; want one from %s to %s", err, found, published, amended)
	}
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	if err = e.RetryRefusedPublish(ctx, found[0], "ws1"); err != nil {
		t.Fatalf("RetryRefusedPublish of the amend = %v", err)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); tip != amended {
		t.Fatalf("%s = %s after the retry, want the amend %s", branch, tip, amended)
	}
}

// A retry writes nothing over a branch a member moved off the refused tip
// or deleted, and says which.
func TestARetryLeavesAMovedOrDeletedBranch(t *testing.T) {
	for _, tc := range []struct {
		name string
		move func(t *testing.T, repo, branch string)
		want domain.PublishOutcome
	}{
		{"deleted", func(t *testing.T, repo, branch string) {
			runCheckoutGit(t, repo, "update-ref", "-d", "refs/heads/"+branch)
		}, domain.PublishBranchDeleted},
		{"moved", func(t *testing.T, repo, branch string) {
			tree := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main^{tree}")
			other := runCheckoutGit(t, repo, append(strings.Fields(testAuthor), "commit-tree", tree, "-p", "refs/heads/main", "-m", "member")...)
			runCheckoutGit(t, repo, "update-ref", "refs/heads/"+branch, other)
		}, domain.PublishBranchMoved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, repo := boundEngine(t)
			refusal := refusedPublish(t, e, repo)
			tc.move(t, repo, refusal.Branch)
			before, _ := exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+refusal.Branch).Output()
			runCheckoutGit(t, repo, "config", boundKey, "10m")
			err := e.RetryRefusedPublish(t.Context(), refusal, "ws1")
			found := PublishRefusals(err)
			if len(found) != 1 || found[0].Outcome != tc.want || found[0].Key != "run1" {
				t.Fatalf("RetryRefusedPublish = %v, refusals %+v; want outcome %s", err, found, tc.want)
			}
			after, _ := exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+refusal.Branch).Output()
			if string(after) != string(before) {
				t.Fatalf("the retry moved %s from %q to %q", refusal.Branch, before, after)
			}
		})
	}
}

// A checkout that cannot be read, for a reason other than being gone, is
// an error: what it keeps may still need publishing.
func TestARetryFailsWhenTheCheckoutCannotBeRead(t *testing.T) {
	e, _, repo := boundEngine(t)
	refusal := refusedPublish(t, e, repo)
	file := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.cfg.CheckoutsDir = filepath.Join(file, "checkouts")
	if err := e.RetryRefusedPublish(t.Context(), refusal, "ws1"); err == nil {
		t.Fatal("RetryRefusedPublish of a checkout that cannot be read = nil, want its error")
	}
}

// A retry after checkout cleanup published the refused HEAD and removed the
// checkout finds it published; one after the checkout went unpublished
// finds nothing to publish.
func TestARetryAfterTheCheckoutIsGone(t *testing.T) {
	t.Run("published by cleanup", func(t *testing.T) {
		e, _, repo := boundEngine(t)
		refusal := refusedPublish(t, e, repo)
		runCheckoutGit(t, repo, "config", boundKey, "10m")
		if err := e.RemoveRunCheckout(t.Context(), "run1"); err != nil {
			t.Fatalf("RemoveRunCheckout = %v", err)
		}
		if tip := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+refusal.Branch); tip != refusal.Head {
			t.Fatalf("%s = %s after cleanup, want %s", refusal.Branch, tip, refusal.Head)
		}
		if err := e.RetryRefusedPublish(t.Context(), refusal, "ws1"); err != nil {
			t.Fatalf("RetryRefusedPublish = %v, want nil: the branch holds the refused HEAD", err)
		}
	})
	t.Run("removed unpublished", func(t *testing.T) {
		e, _, repo := boundEngine(t)
		refusal := refusedPublish(t, e, repo)
		checkout, err := e.checkoutPath("run1")
		if err != nil {
			t.Fatal(err)
		}
		if err = os.RemoveAll(checkout); err != nil {
			t.Fatal(err)
		}
		if err = e.RetryRefusedPublish(t.Context(), refusal, "ws1"); !errors.Is(err, ErrNothingToPublish) {
			t.Fatalf("RetryRefusedPublish = %v, want ErrNothingToPublish", err)
		}
	})
}

// After a restart, a retry of an extra repository's refused publish sends
// the branch's event to the stream of the workspace the session runs in.
func TestARetryOfAnExtraRepositoryTellsTheOwnerWorkspace(t *testing.T) {
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	first, _, _ := boundEngine(t)
	if _, err = first.InitWorkspaceRepo(t.Context(), "ws2"); err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, first, "ws2")
	extra, err := first.repoPath("ws2")
	if err != nil {
		t.Fatal(err)
	}
	key := domain.RepoKey("run-1", 1)
	checkout, _, err := first.CreateRunCheckout(t.Context(), "ws2", key, "main", "api", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, extra, "config", boundKey, "20000")
	commitRandom(t, checkout, "big.bin", 100_000)
	_, err = first.publishRunBranch(t.Context(), key, "")
	found := PublishRefusals(err)
	if len(found) != 1 || found[0].Run != "run-1" {
		t.Fatalf("publish = %v, refusals %+v; want the extra repository's", err, found)
	}
	restarted, err := New(Config{ReposDir: first.cfg.ReposDir, CheckoutsDir: first.cfg.CheckoutsDir, Bus: bus})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeGitBranch}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	runCheckoutGit(t, extra, "config", boundKey, "10m")
	if err = restarted.RetryRefusedPublish(t.Context(), found[0], "ws1"); err != nil {
		t.Fatalf("RetryRefusedPublish = %v", err)
	}
	select {
	case ev := <-sub.Events():
		if ev.WorkspaceID != "ws1" || ev.RunID != "run-1" {
			t.Fatalf("branch event in workspace %s for session %s, want ws1 and run-1", ev.WorkspaceID, ev.RunID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no branch event")
	}
}

// A retry moves a branch a member pushed to only when the session's HEAD is
// a fast-forward of it in the workspace repository: what the checkout's
// object directory says of the two commits does not decide it.
func TestARetryChecksTheFastForwardInTheWorkspaceRepository(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	refusal := refusedPublish(t, e, repo)
	checkout, err := e.checkoutPath("run1")
	if err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + refusal.Branch
	member := runCheckoutGit(t, repo, append(strings.Fields(testAuthor), "commit-tree", "-p", ref, "-m", "a member's push", ref+"^{tree}")...)
	runCheckoutGit(t, repo, "update-ref", ref, member)
	runCheckoutGit(t, checkout, "reset", "--quiet", "--hard", "HEAD~1")
	next := commitRandom(t, checkout, "next.bin", 100)
	head := commitRandom(t, checkout, "last.bin", 100)
	runCheckoutGit(t, checkout, "push", "--quiet", repo, next+":refs/heads/kept")
	runCheckoutGit(t, checkout, "fetch", "--quiet", repo, ref)
	writeLooseParent(t, checkout, next, member)
	if _, err = exec.Command("git", "-C", checkout, "merge-base", "--is-ancestor", member, head).Output(); err != nil {
		t.Fatalf("the checkout's object directory does not give %s %s as an ancestor: %v", head, member, err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	if err = e.RetryRefusedPublish(ctx, refusal, "ws1"); err == nil {
		t.Fatal("RetryRefusedPublish = nil, want the member's push left in place")
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != member {
		t.Fatalf("%s = %s after the retry, want the member's push %s", refusal.Branch, tip, member)
	}
}

// A retry after a server restart with the HEAD, the bound and the branch
// tip unchanged since the refusal packs nothing.
func TestARetryWithNothingChangedPacksNothing(t *testing.T) {
	dir := t.TempDir()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	packs := filepath.Join(dir, "packs")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" pack-objects \"*) echo >> '" + packs + "' ;; esac\nexec '" + realGit + "' \"$@\"\n"
	if err = os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, _, repo := boundEngineWith(t, wrapper)
	refusal := refusedPublish(t, e, repo)
	restarted, err := New(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if err = os.Remove(packs); err != nil {
		t.Fatal(err)
	}
	found := PublishRefusals(restarted.RetryRefusedPublish(t.Context(), refusal, "ws1"))
	if len(found) != 1 || found[0].Outcome != domain.PublishRefused {
		t.Fatalf("retry with nothing changed = %+v, want the refusal", found)
	}
	if _, statErr := os.Stat(packs); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("a retry with nothing changed ran pack-objects (%v)", statErr)
	}
}

// writeLooseParent rewrites commit id's loose object in checkout to name
// parent as its only parent, under the same id: the workspace repository
// keeps the commit as it was.
func writeLooseParent(t *testing.T, checkout, id, parent string) {
	t.Helper()
	body := runCheckoutGit(t, checkout, "cat-file", "commit", id)
	var kept []string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "parent ") {
			kept = append(kept, line)
		}
	}
	kept = append(kept[:1], append([]string{"parent " + parent}, kept[1:]...)...)
	content := strings.Join(kept, "\n") + "\n"
	var file bytes.Buffer
	w := zlib.NewWriter(&file)
	_, _ = fmt.Fprintf(w, "commit %d\x00%s", len(content), content)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(checkout, ".git", "objects", id[:2], id[2:])
	if err := os.Remove(path); err != nil {
		t.Fatalf("commit %s is not a loose object: %v", id, err)
	}
	if err := os.WriteFile(path, file.Bytes(), 0o444); err != nil {
		t.Fatal(err)
	}
}

// A retry moves the branch from the tip the refused publish was to move it
// from only by a fast-forward when that tip is not the session's own: a
// HEAD that does not contain it leaves the branch there, as moved.
func TestARetryMovesTheBranchOnlyFromTheSessionsOwnTipOrForward(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "elsewhere", "")
	if err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + branch
	other := runCheckoutGit(t, repo, append(strings.Fields(testAuthor), "commit-tree", "-p", ref, "-m", "not the session's", ref+"^{tree}")...)
	runCheckoutGit(t, repo, "update-ref", ref, other)
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	commitRandom(t, checkout, "big.bin", 100_000)
	_, err = e.PublishRunBranch(ctx, "run1")
	found := PublishRefusals(err)
	if len(found) != 1 || found[0].Tip != other || found[0].Outcome != domain.PublishRefused {
		t.Fatalf("PublishRunBranch = %v, refusals %+v; want one refused from %s", err, found, other)
	}
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	moved := PublishRefusals(e.RetryRefusedPublish(ctx, found[0], "ws1"))
	if len(moved) != 1 || moved[0].Outcome != domain.PublishBranchMoved {
		t.Fatalf("RetryRefusedPublish = %+v, want the branch moved", moved)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != other {
		t.Fatalf("%s = %s after the retry, want it left at %s", branch, tip, other)
	}
}
