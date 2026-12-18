//go:build linux

package helper

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// removes takes the helpers of h's records into a table, as a boot does,
// and returns its removal of run.
func (h *treeHost) removes(t *testing.T) func(run string) error {
	t.Helper()
	table, _, resume := pausedClear(t, h.svc.slots.records)
	close(resume)
	return func(run string) error { return table.remove(t.Context(), h.ref(run)) }
}

func TestParkKeepsABranchBesideTheOneItsCheckoutMoved(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	heads := map[string]string{}
	for _, run := range []string{"a", "b"} {
		if _, err := h.svc.Cut(ctx, h.cut(run)); err != nil {
			t.Fatal(err)
		}
		runGit(t, h.files(run), "commit", "--quiet", "--allow-empty", "-m", "work of "+run)
		heads[run] = runGit(t, h.files(run), "rev-parse", "HEAD")
	}
	// The session commits to one helper's branch and deletes the other's.
	runGit(t, h.parent, "commit", "--quiet", "--allow-empty", "-m", "the session's own")
	theirs := runGit(t, h.parent, "rev-parse", "HEAD")
	runGit(t, h.parent, "branch", "--force", "task/a", theirs)
	runGit(t, h.parent, "branch", "-D", "task/b")
	branches := func() string {
		return runGitQuiet(h.parent, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/")
	}
	before := branches()

	h.state(t, "a", slotQuiesced)
	h.state(t, "b", slotQuiesced)
	parked := func(run string) {
		t.Helper()
		kept := "refs/cloudfield/helpers/" + run + "/one/task/" + run
		for range 2 {
			reply, err := h.svc.Park(ctx, h.park(run, false))
			if err != nil || reply.GetHead() != heads[run] || reply.GetKept() != kept || reply.GetDropped() {
				t.Fatalf("park of %s: %v, head %s kept %q dropped %v; want head %s kept %s", run, err, reply.GetHead(), reply.GetKept(), reply.GetDropped(), heads[run], kept)
			}
		}
		if at := runGit(t, h.parent, "rev-parse", kept); at != heads[run] {
			t.Fatalf("the checkout holds %s at %s, want %s", kept, at, heads[run])
		}
		if after := branches(); after != before {
			t.Fatalf("the checkout's branches changed:\n%s\nwant\n%s", after, before)
		}
	}
	parked("a")
	parked("b")

	// The helper works on: its next park keeps the later commit.
	h.state(t, "a", slotActive)
	runGit(t, h.files("a"), "commit", "--quiet", "--allow-empty", "-m", "later work")
	heads["a"] = runGit(t, h.files("a"), "rev-parse", "HEAD")
	h.state(t, "a", slotQuiesced)
	parked("a")

	remove := h.removes(t)
	for _, run := range []string{"a", "b"} {
		if err := remove(run); err != nil {
			t.Fatalf("removing %s after its park: %v", run, err)
		}
		if _, err := os.Stat(slotRecordPath(h.svc.slots.records, run)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("the record of %s is still there: %v", run, err)
		}
	}
}

func TestParkWithDiscardEndsAHelperWhoseCheckoutTakesNoObjects(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	if _, err := h.svc.Cut(ctx, h.cut("a")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.files("a"), "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, h.files("a"), "add", "-A")
	runGit(t, h.files("a"), "commit", "--quiet", "-m", "work")
	// The checkout can store no pack, as on a disk with no room: a fetch
	// into it fails.
	runGit(t, h.parent, "config", "fetch.unpackLimit", "1")
	packs := filepath.Join(h.parent, ".git", "objects", "pack")
	if err := os.RemoveAll(packs); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(packs, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	h.state(t, "a", slotQuiesced)

	if _, err := h.svc.Park(ctx, h.park("a", false)); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a park into a checkout that takes no objects: %v", err)
	}
	if err := h.removes(t)("a"); !errors.Is(err, errPaused) {
		t.Fatalf("a removal after a park that failed: %v", err)
	}
	if got := runGit(t, h.files("a"), "show", "HEAD:work.txt"); got != "work" {
		t.Fatalf("the tree holds %q after a park that failed", got)
	}
	for range 2 {
		reply, err := h.svc.Park(ctx, h.park("a", true))
		if err != nil || !reply.GetDropped() || reply.GetHead() != "" || reply.GetKept() != "" {
			t.Fatalf("a park with discard: %v, dropped %v head %q kept %q", err, reply.GetDropped(), reply.GetHead(), reply.GetKept())
		}
	}
	if at := runGit(t, h.parent, "rev-parse", "refs/heads/task/a"); at != h.base {
		t.Fatalf("the checkout holds task/a at %s, want the commit it was cut at", at)
	}
	if err := h.removes(t)("a"); err != nil {
		t.Fatalf("a removal after a park with discard: %v", err)
	}
}

func TestParkWithDiscardKeepsABranchItCannotMove(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	if _, err := h.svc.Cut(ctx, h.cut("a")); err != nil {
		t.Fatal(err)
	}
	runGit(t, h.files("a"), "commit", "--quiet", "--allow-empty", "-m", "work")
	want := runGit(t, h.files("a"), "rev-parse", "HEAD")
	h.state(t, "a", slotQuiesced)
	// The checkout holds its copy of the branch locked while the park runs.
	if err := os.WriteFile(filepath.Join(h.parent, ".git", "refs", "heads", "task", "a.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	const kept = "refs/cloudfield/helpers/a/one/task/a"
	reply, err := h.svc.Park(ctx, h.park("a", true))
	if err != nil || reply.GetHead() != want || reply.GetKept() != kept || reply.GetDropped() {
		t.Fatalf("a park with discard beside a locked branch: %v, head %s kept %q dropped %v; want head %s kept %s", err, reply.GetHead(), reply.GetKept(), reply.GetDropped(), want, kept)
	}
	if at := runGit(t, h.parent, "rev-parse", kept, "refs/heads/task/a"); at != want+"\n"+h.base {
		t.Fatalf("the checkout holds the kept ref and its branch at %q, want %s and %s", at, want, h.base)
	}
	if err = h.removes(t)("a"); err != nil {
		t.Fatalf("the removal after the park: %v", err)
	}
}

func TestALaterLifeOfAHelperKeepsItsBranchBesideAnEarlierLifes(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	heads := map[string]string{}
	for _, life := range []string{"one", "two"} {
		rec := h.recs["a"]
		rec.Incarnation, rec.State, rec.Quiesces = life, slotActive, 0
		h.recs["a"] = rec
		h.state(t, "a", slotActive)
		if _, err := h.svc.Cut(ctx, h.cut("a")); err != nil {
			t.Fatal(err)
		}
		runGit(t, h.files("a"), "commit", "--quiet", "--allow-empty", "-m", "work of life "+life)
		heads[life] = runGit(t, h.files("a"), "rev-parse", "HEAD")
		runGit(t, h.parent, "branch", "-D", "task/a")
		h.state(t, "a", slotQuiesced)
		reply, err := h.svc.Park(ctx, h.park("a", false))
		if want := "refs/cloudfield/helpers/a/" + life + "/task/a"; err != nil || reply.GetKept() != want {
			t.Fatalf("the park of life %s: %v, kept %q, want %s", life, err, reply.GetKept(), want)
		}
		if err = h.removes(t)("a"); err != nil {
			t.Fatalf("the removal of life %s: %v", life, err)
		}
	}
	at := runGit(t, h.parent, "rev-parse", "refs/cloudfield/helpers/a/one/task/a", "refs/cloudfield/helpers/a/two/task/a")
	if at != heads["one"]+"\n"+heads["two"] || heads["one"] == heads["two"] {
		t.Fatalf("the checkout keeps %q, want %s and %s", at, heads["one"], heads["two"])
	}
}
