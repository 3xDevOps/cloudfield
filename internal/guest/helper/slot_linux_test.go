package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// countedSlots stands in for the VM: it counts what the table asks of it.
type countedSlots struct {
	placed, cleared []string
	frozen          map[string]bool
	fail            error
}

func (c *countedSlots) system() slotSystem {
	c.frozen = map[string]bool{}
	return slotSystem{
		place: func(_ context.Context, _ *slots, s *slot) error {
			if c.fail != nil {
				return c.fail
			}
			c.placed = append(c.placed, s.rec.Run+"/"+s.rec.Incarnation)
			return nil
		},
		freeze: func(_ context.Context, s *slot, frozen bool) error {
			c.frozen[s.rec.Run] = frozen
			return nil
		},
		clear: func(_ context.Context, _ *slots, s *slot) error {
			c.cleared = append(c.cleared, s.rec.Run+"/"+s.rec.Incarnation)
			return nil
		},
	}
}

var slotCheckouts = guest.Config{Checkouts: []guest.CheckoutMount{{Key: "co", Target: "/workspace"}}}

func helperStart(run, incarnation string) *guestpb.StartHelperRequest {
	return &guestpb.StartHelperRequest{
		Helper: &guestpb.HelperRef{RunId: run, Generation: 3, Incarnation: incarnation},
		Trees:  []*guestpb.HelperTree{{Key: run + "-tree", ParentKey: "co", Commit: strings.Repeat("a", 40), Branch: "task/" + run}},
		Uid:    1000, Gid: 1000,
	}
}

func mark(t *testing.T, path string) {
	t.Helper()
	if err := replaceAtomically(path, []byte("x")); err != nil {
		t.Fatal(err)
	}
}

func TestHelperCallsAreFencedByIncarnation(t *testing.T) {
	ctx, records, vm := t.Context(), t.TempDir(), &countedSlots{}
	table, err := newSlots(records, nil, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	first := helperStart("a", "one")
	for range 2 {
		if err = table.start(ctx, first); err != nil {
			t.Fatal(err)
		}
	}
	if err = table.start(ctx, helperStart("b", "one")); err != nil {
		t.Fatal(err)
	}
	if want := []string{"a/one", "b/one"}; !slices.Equal(vm.placed, want) {
		t.Fatalf("placed %v, want %v: a repeated start places nothing again", vm.placed, want)
	}
	if a, b := table.byRun["a"].rec.Index, table.byRun["b"].rec.Index; a == b {
		t.Fatalf("both helpers got slot %d", a)
	}
	if err = table.start(ctx, helperStart("a", "two")); !errors.Is(err, errStale) {
		t.Fatalf("a second incarnation beside a live one: %v", err)
	}
	stale := &guestpb.HelperRef{RunId: "a", Generation: 2, Incarnation: "one"}
	if err = table.quiesce(ctx, stale); !errors.Is(err, errStale) {
		t.Fatalf("a call of another generation: %v", err)
	}
	if _, _, err = table.admit("a"); !errors.Is(err, errPaused) {
		t.Fatalf("a process before the tree is cut: %v", err)
	}
	mark(t, cutPath(records, "a", "a-tree"))
	_, release, err := table.admit("a")
	if err != nil {
		t.Fatal(err)
	}
	release()

	ref := first.GetHelper()
	if err = table.remove(ctx, ref); !errors.Is(err, errPaused) {
		t.Fatalf("removing a helper that still runs: %v", err)
	}
	if err = table.quiesce(ctx, ref); err != nil || !vm.frozen["a"] {
		t.Fatalf("quiesce: %v, frozen %v", err, vm.frozen["a"])
	}
	if _, _, err = table.admit("a"); !errors.Is(err, errPaused) {
		t.Fatalf("a process of a quiesced helper: %v", err)
	}
	if err = table.remove(ctx, ref); !errors.Is(err, errPaused) || len(vm.cleared) != 0 {
		t.Fatalf("removing an unparked tree: %v, cleared %v", err, vm.cleared)
	}
	mark(t, parkedPath(records, "a", "a-tree"))
	// A thaw gives the tree back to the helper, so what was parked no
	// longer stands for it.
	if err = table.setFrozen(ctx, ref, false); err != nil {
		t.Fatal(err)
	}
	if err = table.quiesce(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if err = table.remove(ctx, ref); !errors.Is(err, errPaused) {
		t.Fatalf("removing a tree parked before the helper ran on: %v", err)
	}
	mark(t, parkedPath(records, "a", "a-tree"))
	if err = table.remove(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(vm.cleared, []string{"a/one"}) || vm.frozen["b"] {
		t.Fatalf("cleared %v, b frozen %v: only the removed helper ends", vm.cleared, vm.frozen["b"])
	}
	if err = table.remove(ctx, ref); !errors.Is(err, errUnknown) {
		t.Fatalf("a repeated removal: %v", err)
	}
	if err = table.start(ctx, first); !errors.Is(err, errStale) {
		t.Fatalf("a start of the removed incarnation: %v", err)
	}
	left, _ := filepath.Glob(filepath.Join(records, "a.*"))
	if len(left) != 0 {
		t.Fatalf("the removed helper left %v", left)
	}

	// Another boot knows what the first one recorded.
	again := &countedSlots{}
	table, err = newSlots(records, nil, slotCheckouts, again.system())
	if err != nil {
		t.Fatal(err)
	}
	table.recover(ctx)
	if !slices.Equal(again.placed, []string{"b/one"}) {
		t.Fatalf("recovered %v", again.placed)
	}
	if err = table.start(ctx, first); !errors.Is(err, errStale) {
		t.Fatalf("a start of the removed incarnation after a boot: %v", err)
	}
	if err = table.start(ctx, helperStart("a", "two")); err != nil {
		t.Fatal(err)
	}
}

func TestRemovalCutShortEndsAfterABoot(t *testing.T) {
	ctx, records, vm := t.Context(), t.TempDir(), &countedSlots{}
	table, err := newSlots(records, nil, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	req := helperStart("a", "one")
	if err = table.start(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err = table.quiesce(ctx, req.GetHelper()); err != nil {
		t.Fatal(err)
	}
	mark(t, parkedPath(records, "a", "a-tree"))
	vm.fail = errors.New("the disk is busy")
	table.system.clear = func(context.Context, *slots, *slot) error { return vm.fail }
	if err = table.remove(ctx, req.GetHelper()); err == nil {
		t.Fatal("the removal reported success")
	}
	if err = table.setFrozen(ctx, req.GetHelper(), false); !errors.Is(err, errPaused) {
		t.Fatalf("a thaw of a helper being removed: %v", err)
	}

	next := &countedSlots{}
	table, err = newSlots(records, nil, slotCheckouts, next.system())
	if err != nil {
		t.Fatal(err)
	}
	table.recover(ctx)
	if !slices.Equal(next.cleared, []string{"a/one"}) || len(next.placed) != 0 || len(table.byRun) != 0 {
		t.Fatalf("after the boot: cleared %v, placed %v, held %d", next.cleared, next.placed, len(table.byRun))
	}
}

func TestStartHelperRefusesWhatTheVMDoesNotHold(t *testing.T) {
	table, err := newSlots(t.TempDir(), nil, slotCheckouts, (&countedSlots{}).system())
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*guestpb.StartHelperRequest){
		"an unknown checkout":     func(r *guestpb.StartHelperRequest) { r.Trees[0].ParentKey = "other" },
		"a checkout's own key":    func(r *guestpb.StartHelperRequest) { r.Trees[0].Key = "co" },
		"a short commit":          func(r *guestpb.StartHelperRequest) { r.Trees[0].Commit = "abc123" },
		"a branch that is a flag": func(r *guestpb.StartHelperRequest) { r.Trees[0].Branch = "-f" },
		"no tree":                 func(r *guestpb.StartHelperRequest) { r.Trees = nil },
		"a socket outside /run": func(r *guestpb.StartHelperRequest) {
			r.Sockets = []*guestpb.HelperSocket{{Port: guest.HelperPortBase, Path: "/etc/x.sock"}}
		},
		"a socket on a session port": func(r *guestpb.StartHelperRequest) {
			r.Sockets = []*guestpb.HelperSocket{{Port: 1025, Path: "/run/aether/coord.sock"}}
		},
		"a private directory of the guest's own": func(r *guestpb.StartHelperRequest) { r.Private = []string{privateDir + "/data"} },
		"the root as a private directory":        func(r *guestpb.StartHelperRequest) { r.Private = []string{"/"} },
		"a file in the guest's own":              func(r *guestpb.StartHelperRequest) { r.Files = []*guestpb.HelperFile{{Path: privateDir + "/x"}} },
	} {
		req := helperStart("a", "one")
		change(req)
		if err = table.start(t.Context(), req); !errors.Is(err, errInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestHelperViewsShareNoTreeOrSocket(t *testing.T) {
	cfg := guest.Config{
		Checkouts: []guest.CheckoutMount{{Key: "co", Target: "/workspace"}, {Key: "lib", Target: "/lib-src"}},
		Sockets:   []guest.Socket{{Port: 1025, Path: "/run/aether/coord.sock"}, {Port: 1026, Path: "/run/aether-signing/agent.sock"}},
	}
	table, err := newSlots(t.TempDir(), nil, cfg, (&countedSlots{}).system())
	if err != nil {
		t.Fatal(err)
	}
	views := map[string]slotView{}
	for _, run := range []string{"a", "b"} {
		req := helperStart(run, "one")
		req.Sockets = []*guestpb.HelperSocket{{Port: guest.HelperPortBase, Path: "/run/aether/coord.sock"}}
		req.Private = []string{"/home/dev/.agent"}
		if err = table.start(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		s := table.byRun[run]
		s.cgroup = filepath.Join(slotCgroups, run)
		views[run] = table.viewOf(s, 7, func(string) bool { return true })
	}
	sources := map[string]string{}
	for run, view := range views {
		targets := map[string]viewBind{}
		for _, b := range view.Binds {
			targets[b.Target] = b
			if other, shared := sources[b.Source]; shared && other != run && b.Source != "/lib-src" {
				t.Errorf("helpers %s and %s both mount %s", other, run, b.Source)
			}
			sources[b.Source] = run
		}
		for _, own := range []string{"/workspace", "/tmp", "/dev/shm", "/home/dev/.agent", "/run/aether", "/run/cloudfield", "/run/aether-signing", "/sys/fs/cgroup/session"} {
			if _, ok := targets[own]; !ok {
				t.Errorf("helper %s has no %s of its own", run, own)
			}
		}
		if lib := targets["/lib-src"]; lib.Source != "/lib-src" || !lib.ReadOnly {
			t.Errorf("helper %s mounts the checkout it has no tree of as %+v", run, lib)
		}
		if !slices.Contains(view.Masks, privateDir) || !slices.Contains(view.Masks, slotTreesDir) {
			t.Errorf("helper %s masks %v", run, view.Masks)
		}
	}
}

// treeHost is a checkout disk with two helpers' records, as PID 1 leaves
// them before the git service cuts their trees.
type treeHost struct {
	svc    *gitService
	parent string
	base   string
	recs   map[string]slotRecord
}

func newTreeHost(t *testing.T) *treeHost {
	t.Helper()
	root := t.TempDir()
	h := &treeHost{parent: filepath.Join(root, "disks", "co", gitengine.PreparedDir), recs: map[string]slotRecord{}}
	if err := os.MkdirAll(h.parent, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, h.parent, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(h.parent, "same.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, h.parent, "add", "-A")
	runGit(t, h.parent, "commit", "--quiet", "-m", "base")
	h.base = runGit(t, h.parent, "rev-parse", "HEAD")
	h.svc = &gitService{
		targets: map[string]string{"co": h.parent},
		slots:   slotPaths{records: filepath.Join(root, "records"), disks: filepath.Join(root, "disks"), trees: filepath.Join(root, "trees")},
	}
	if err := os.MkdirAll(h.svc.slots.trees, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{"a", "b"} {
		tree := slotTree{Key: run + "-tree", ParentKey: "co", Commit: h.base, Branch: "task/" + run, Target: "/workspace"}
		disk := tree.disk(h.svc.slots.disks)
		for _, sub := range []string{treeFiles, treeGit, treeObjects} {
			if err := os.MkdirAll(filepath.Join(disk, sub), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// PID 1 binds the directory there.
		if err := os.Symlink(disk, tree.shown(h.svc.slots.trees)); err != nil {
			t.Fatal(err)
		}
		h.recs[run] = slotRecord{Run: run, Incarnation: "one", State: slotActive, UID: os.Getuid(), GID: os.Getgid(), Trees: []slotTree{tree}}
		h.state(t, run, slotActive)
	}
	return h
}

func (h *treeHost) state(t *testing.T, run string, state slotState) {
	t.Helper()
	rec := h.recs[run]
	rec.State = state
	if err := writeSlotRecord(h.svc.slots.records, rec); err != nil {
		t.Fatal(err)
	}
}

func (h *treeHost) files(run string) string {
	return filepath.Join(h.recs[run].Trees[0].shown(h.svc.slots.trees), treeFiles)
}

func TestTwoHelpersCommitApartAndParkIntoTheirCheckout(t *testing.T) {
	ctx, h := t.Context(), newTreeHost(t)
	for _, run := range []string{"a", "b", "a"} {
		if _, err := h.svc.Cut(ctx, &guestpb.CutRequest{Key: run + "-tree"}); err != nil {
			t.Fatal(err)
		}
	}
	// The copy is the checkout's own object files under names only the
	// guest makes: nothing of them changed, and the copy takes no writes
	// from the helper's user where the guest runs as root.
	objects := filepath.Join(h.parent, ".git", "objects")
	copied := 0
	err := filepath.WalkDir(objects, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		rel, _ := filepath.Rel(objects, path)
		theirs, statErr := os.Stat(path)
		if statErr != nil {
			return statErr
		}
		for _, run := range []string{"a", "b"} {
			ours, copyErr := os.Stat(filepath.Join(h.recs[run].Trees[0].disk(h.svc.slots.disks), treeObjects, rel))
			if copyErr != nil || !os.SameFile(theirs, ours) {
				t.Errorf("object %s of the checkout is not in the copy of %s: %v", rel, run, copyErr)
			}
		}
		if theirs.Mode().Perm()&0o222 != 0 {
			t.Errorf("object %s of the checkout takes writes: %v", rel, theirs.Mode())
		}
		copied++
		return nil
	})
	if err != nil || copied == 0 {
		t.Fatalf("walked %d objects: %v", copied, err)
	}
	var wg sync.WaitGroup
	for _, run := range []string{"a", "b"} {
		if info, statErr := os.Lstat(filepath.Join(h.files(run), ".git")); statErr != nil || !info.Mode().IsRegular() {
			t.Fatalf("the tree of %s is no linked worktree: %v", run, statErr)
		}
		if branch := runGit(t, h.files(run), "symbolic-ref", "--short", "HEAD"); branch != "task/"+run {
			t.Fatalf("the tree of %s is on %s", run, branch)
		}
		if at := runGit(t, h.parent, "rev-parse", "refs/heads/task/"+run); at != h.base {
			t.Fatalf("the checkout holds task/%s at %s, want the commit it was cut at", run, at)
		}
		wg.Go(func() {
			for i := range 5 {
				if writeErr := os.WriteFile(filepath.Join(h.files(run), "same.txt"), []byte(run+strings.Repeat("!", i)+"\n"), 0o644); writeErr != nil {
					t.Error(writeErr)
				}
				runGit(t, h.files(run), "add", "-A")
				runGit(t, h.files(run), "commit", "--quiet", "-m", run)
			}
		})
	}
	wg.Wait()
	// The checkout repacks and drops what it does not reach; the trees
	// read their own copy.
	runGit(t, h.parent, "commit", "--quiet", "--allow-empty", "-m", "the session goes on")
	runGit(t, h.parent, "repack", "-a", "-d", "--quiet")
	runGit(t, h.parent, "gc", "--quiet", "--prune=now")
	for _, run := range []string{"a", "b"} {
		runGit(t, h.files(run), "fsck", "--no-dangling")
		if got := runGit(t, h.files(run), "show", "HEAD:same.txt"); got != run+"!!!!" {
			t.Fatalf("the tree of %s holds %q", run, got)
		}
	}
	if at := runGit(t, h.parent, "rev-parse", "refs/heads/task/a", "refs/heads/task/b"); at != h.base+"\n"+h.base {
		t.Fatalf("the checkout's branches moved before a park: %s", at)
	}

	refused := func(name string, err error) {
		t.Helper()
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("%s: %v", name, err)
		}
	}
	_, err = h.svc.Park(ctx, &guestpb.ParkRequest{Key: "a-tree"})
	refused("parking a helper that runs", err)
	h.state(t, "a", slotQuiesced)
	h.state(t, "b", slotQuiesced)
	if err = os.WriteFile(filepath.Join(h.files("a"), "left.txt"), []byte("not committed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = h.svc.Park(ctx, &guestpb.ParkRequest{Key: "a-tree"})
	refused("parking uncommitted files", err)
	if _, statErr := os.Stat(parkedPath(h.svc.slots.records, "a", "a-tree")); statErr == nil {
		t.Fatal("a refused park left its evidence")
	}
	if err = os.Remove(filepath.Join(h.files("a"), "left.txt")); err != nil {
		t.Fatal(err)
	}
	runGit(t, h.files("a"), "branch", "aside")
	runGit(t, h.files("a"), "commit", "--quiet", "--allow-empty", "-m", "tip")
	runGit(t, h.files("a"), "branch", "--force", "aside", "HEAD")
	runGit(t, h.files("a"), "reset", "--quiet", "--hard", "HEAD^")
	_, err = h.svc.Park(ctx, &guestpb.ParkRequest{Key: "a-tree"})
	refused("parking with a commit only another branch holds", err)
	runGit(t, h.files("a"), "branch", "-D", "aside")

	want := runGit(t, h.files("a"), "rev-parse", "HEAD")
	for range 2 {
		reply, parkErr := h.svc.Park(ctx, &guestpb.ParkRequest{Key: "a-tree"})
		if parkErr != nil || reply.GetHead() != want {
			t.Fatalf("park: %v, head %s, want %s", parkErr, reply.GetHead(), want)
		}
	}
	if at := runGit(t, h.parent, "rev-parse", "refs/heads/task/a"); at != want {
		t.Fatalf("the checkout holds task/a at %s, want %s", at, want)
	}
	if got := runGit(t, h.parent, "show", "task/a:same.txt"); got != "a!!!!" {
		t.Fatalf("the checkout reads %q from the parked branch", got)
	}

	// The session moved the other helper's branch: nothing is overwritten.
	runGit(t, h.parent, "branch", "--force", "task/b", "main")
	_, err = h.svc.Park(ctx, &guestpb.ParkRequest{Key: "b-tree"})
	refused("parking onto a branch the session moved", err)
	runGit(t, h.parent, "branch", "--force", "task/b", h.base)
	if err = os.WriteFile(filepath.Join(h.files("b"), "left.txt"), []byte("dropped by name\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = h.svc.Park(ctx, &guestpb.ParkRequest{Key: "b-tree", Discard: true}); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, h.parent, "show", "task/b:same.txt"); got != "b!!!!" {
		t.Fatalf("the checkout reads %q from the second parked branch", got)
	}
	if status := runGit(t, h.parent, "status", "--porcelain"); status != "" || runGit(t, h.parent, "symbolic-ref", "--short", "HEAD") != "main" {
		t.Fatalf("the session's own tree changed: %q", status)
	}
}

func TestCutRefusesABranchTheCheckoutHas(t *testing.T) {
	ctx, h := t.Context(), newTreeHost(t)
	runGit(t, h.parent, "commit", "--quiet", "--allow-empty", "-m", "later")
	runGit(t, h.parent, "branch", "task/a")
	if _, err := h.svc.Cut(ctx, &guestpb.CutRequest{Key: "a-tree"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("cut onto a branch of the session: %v", err)
	}
	if at := runGit(t, h.parent, "rev-parse", "task/a"); at == h.base {
		t.Fatal("the session's branch moved")
	}
	if _, err := h.svc.Park(ctx, &guestpb.ParkRequest{Key: "missing"}); status.Code(err) != codes.NotFound {
		t.Fatalf("park of a tree nobody recorded: %v", err)
	}
}
