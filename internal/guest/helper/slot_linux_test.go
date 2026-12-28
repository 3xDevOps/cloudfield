package helper

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// countedSlots stands in for the VM: it counts what the table asks of it.
type countedSlots struct {
	placed, cleared []string
	// wrote names the helper of each write of its session directory.
	wrote  []string
	frozen map[string]bool
	fail   error
	// refuse is what the VM says of a new helper's record.
	refuse error
	// layers holds each helper's upper layers, roots the directories
	// Connect dials in, by their path in its view.
	layers, roots string
	// unfreezable fails every freeze, as one that does not end in time,
	// and unthawable every thaw, once the helper runs again.
	unfreezable, unthawable error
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
			if frozen && c.unfreezable != nil {
				c.frozen[s.rec.Run] = false
				return c.unfreezable
			}
			c.frozen[s.rec.Run] = frozen
			if !frozen {
				return c.unthawable
			}
			return nil
		},
		clear: func(_ context.Context, _ *slots, s *slot) error {
			c.cleared = append(c.cleared, s.rec.Run+"/"+s.rec.Incarnation)
			return nil
		},
		check:   func(slotRecord) error { return c.refuse },
		upper:   func(s *slot, i int) string { return filepath.Join(c.layers, s.rec.Run, strconv.Itoa(i)) },
		dialDir: func(s *slot, dir string) string { return filepath.Join(c.roots, s.rec.Run, dir) },
		files: func(_ *slots, s *slot) error {
			c.wrote = append(c.wrote, s.rec.Run)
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

// markParked leaves what a park of run's tree leaves in the quiesce the
// helper is in.
func markParked(t *testing.T, table *slots, run string) {
	t.Helper()
	table.mu.Lock()
	s := table.byRun[run]
	table.mu.Unlock()
	s.op.RLock()
	defer s.op.RUnlock()
	if err := writeParked(parkedPath(table.records, run, run+"-tree"), parkedMark{Incarnation: s.rec.Incarnation, Quiesces: s.quiesces}); err != nil {
		t.Fatal(err)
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
	if _, _, err = table.admit(first.GetHelper()); !errors.Is(err, errPaused) {
		t.Fatalf("a process before the tree is cut: %v", err)
	}
	mark(t, cutPath(records, "a", "a-tree"))
	_, release, err := table.admit(first.GetHelper())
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
	if _, _, err = table.admit(first.GetHelper()); !errors.Is(err, errPaused) {
		t.Fatalf("a process of a quiesced helper: %v", err)
	}
	if err = table.remove(ctx, ref); !errors.Is(err, errPaused) || len(vm.cleared) != 0 {
		t.Fatalf("removing an unparked tree: %v, cleared %v", err, vm.cleared)
	}
	markParked(t, table, "a")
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
	markParked(t, table, "a")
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
	markParked(t, table, "a")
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
			r.Sockets = []*guestpb.HelperSocket{{Port: 1025, Path: "/run/cloudfield/coord.sock"}}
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
		Sockets:   []guest.Socket{{Port: 1025, Path: "/run/cloudfield/coord.sock"}, {Port: 1026, Path: "/run/cloudfield-signing/agent.sock"}},
	}
	table, err := newSlots(t.TempDir(), nil, cfg, (&countedSlots{}).system())
	if err != nil {
		t.Fatal(err)
	}
	views := map[string]slotView{}
	for _, run := range []string{"a", "b"} {
		req := helperStart(run, "one")
		req.Sockets = []*guestpb.HelperSocket{{Port: guest.HelperPortBase, Path: "/run/cloudfield/coord.sock"}}
		req.Private = []string{"/home/dev/.agent"}
		if err = table.start(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		s := table.byRun[run]
		s.cgroup = filepath.Join(slotCgroups, run)
		views[run] = table.viewOf(s, 7, func(string) bool { return true }, nil, nil)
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
		for _, own := range []string{"/workspace", "/tmp", "/dev/shm", "/home/dev/.agent", "/run/cloudfield", "/run/cloudfield", "/run/cloudfield-signing", "/sys/fs/cgroup/session"} {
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
		h.recs[run] = slotRecord{Run: run, Generation: 3, Incarnation: "one", State: slotActive, UID: os.Getuid(), GID: os.Getgid(), Trees: []slotTree{tree}}
		h.state(t, run, slotActive)
	}
	return h
}

func (h *treeHost) state(t *testing.T, run string, state slotState) {
	t.Helper()
	rec := h.recs[run]
	if state == slotQuiesced && rec.State == slotActive {
		rec.Quiesces++
	}
	rec.State = state
	h.recs[run] = rec
	if err := writeSlotRecord(h.svc.slots.records, rec); err != nil {
		t.Fatal(err)
	}
}

func (h *treeHost) ref(run string) *guestpb.HelperRef {
	rec := h.recs[run]
	return &guestpb.HelperRef{RunId: rec.Run, Generation: rec.Generation, Incarnation: rec.Incarnation}
}

func (h *treeHost) cut(run string) *guestpb.CutRequest {
	return &guestpb.CutRequest{Key: run + "-tree", Helper: h.ref(run)}
}

func (h *treeHost) park(run string, discard bool) *guestpb.ParkRequest {
	return &guestpb.ParkRequest{Key: run + "-tree", Helper: h.ref(run), Discard: discard}
}

// apartFromTheReaper reports whether the calling test may run git here. In
// the test binary it may not: once another test started the reaper, that
// takes the exits git's callers wait for. So it runs the test again in a
// child of the helper, which has no reaper, fails the test as the child
// did and returns false.
func apartFromTheReaper(t *testing.T) bool {
	t.Helper()
	const apart = "CLOUDFIELD_HELPER_TEST_APART"
	if os.Getenv(apart) != "" {
		return true
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	_, client := startHelper(t)
	p := spawn(t, client, guest.ProcessSpec{
		ID:   rand.Text(),
		Argv: []string{exe, "-test.run", "^" + t.Name() + "$", "-test.v"},
		Env:  []string{apart + "=1", "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir()},
	})
	a := p.Attach(true)
	defer func() { _ = a.Close() }()
	out, _ := io.ReadAll(a.Stdout())
	stderr, _ := io.ReadAll(a.Stderr())
	if code, waitErr := p.Wait(testContext(t)); waitErr != nil || code != 0 || !strings.Contains(string(out), "--- PASS: "+t.Name()) {
		t.Fatalf("the test apart: exit %d, %v\n%s%s", code, waitErr, out, stderr)
	}
	return false
}

func (h *treeHost) files(run string) string {
	return filepath.Join(h.recs[run].Trees[0].shown(h.svc.slots.trees), treeFiles)
}

func TestTwoHelpersCommitApartAndParkIntoTheirCheckout(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	for _, run := range []string{"a", "b", "a"} {
		if _, err := h.svc.Cut(ctx, h.cut(run)); err != nil {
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
	_, err = h.svc.Park(ctx, h.park("a", false))
	refused("parking a helper that runs", err)
	h.state(t, "a", slotQuiesced)
	h.state(t, "b", slotQuiesced)
	if err = os.WriteFile(filepath.Join(h.files("a"), "left.txt"), []byte("not committed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = h.svc.Park(ctx, h.park("a", false))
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
	_, err = h.svc.Park(ctx, h.park("a", false))
	refused("parking with a commit only another branch holds", err)
	runGit(t, h.files("a"), "branch", "-D", "aside")

	want := runGit(t, h.files("a"), "rev-parse", "HEAD")
	for range 2 {
		reply, parkErr := h.svc.Park(ctx, h.park("a", false))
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

	if err = os.WriteFile(filepath.Join(h.files("b"), "left.txt"), []byte("dropped by name\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = h.svc.Park(ctx, h.park("b", true)); err != nil {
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
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	runGit(t, h.parent, "commit", "--quiet", "--allow-empty", "-m", "later")
	runGit(t, h.parent, "branch", "task/a")
	if _, err := h.svc.Cut(ctx, h.cut("a")); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("cut onto a branch of the session: %v", err)
	}
	if at := runGit(t, h.parent, "rev-parse", "task/a"); at == h.base {
		t.Fatal("the session's branch moved")
	}
	if _, err := h.svc.Park(ctx, &guestpb.ParkRequest{Key: "missing", Helper: h.ref("a")}); status.Code(err) != codes.NotFound {
		t.Fatalf("park of a tree nobody recorded: %v", err)
	}
}

// pausedClear makes a table whose removals stop in clear until resume
// closes, and say so on entered.
func pausedClear(t *testing.T, records string) (table *slots, entered chan string, resume chan struct{}) {
	t.Helper()
	entered, resume = make(chan string, 8), make(chan struct{})
	nothing := func(context.Context, *slots, *slot) error { return nil }
	table, err := newSlots(records, nil, slotCheckouts, slotSystem{
		place:  nothing,
		freeze: func(context.Context, *slot, bool) error { return nil },
		clear: func(_ context.Context, _ *slots, s *slot) error {
			entered <- s.rec.Run + "/" + s.rec.Incarnation
			<-resume
			return nil
		},
		check: func(slotRecord) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return table, entered, resume
}

func soon[T any](t *testing.T, what string, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not happen", what)
		panic("unreachable")
	}
}

// parkedHelper starts run in table and leaves it quiesced with its tree
// parked, as a removal needs it.
func parkedHelper(t *testing.T, table *slots, run, incarnation string) *guestpb.HelperRef {
	t.Helper()
	req := helperStart(run, incarnation)
	if err := table.start(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if err := table.quiesce(t.Context(), req.GetHelper()); err != nil {
		t.Fatal(err)
	}
	markParked(t, table, run)
	return req.GetHelper()
}

func TestAStartDuringARemovalHoldsUpNoOtherHelper(t *testing.T) {
	ctx := t.Context()
	table, entered, resume := pausedClear(t, t.TempDir())
	if err := table.start(ctx, helperStart("b", "one")); err != nil {
		t.Fatal(err)
	}
	ref := parkedHelper(t, table, "a", "one")
	removed, repeated, sibling := make(chan error, 1), make(chan error, 1), make(chan error, 1)
	go func() { removed <- table.remove(ctx, ref) }()
	soon(t, "the removal's clear", entered)
	go func() { repeated <- table.start(ctx, helperStart("a", "one")) }()
	// The repeat now waits for the removal.
	time.Sleep(100 * time.Millisecond)
	go func() { sibling <- table.quiesce(ctx, helperStart("b", "one").GetHelper()) }()
	if err := soon(t, "a call for the sibling while the removal and the repeat wait", sibling); err != nil {
		t.Fatal(err)
	}
	close(resume)
	if err := soon(t, "the removal's return", removed); err != nil {
		t.Fatal(err)
	}
	if err := soon(t, "the repeated start's return", repeated); !errors.Is(err, errStale) {
		t.Fatalf("a start repeated across the removal: %v", err)
	}
	sampled := make(chan int, 1)
	go func() { sampled <- len(table.samples()) }()
	if n := soon(t, "the sibling's stats", sampled); n != 1 {
		t.Fatalf("stats hold %d helpers, want the sibling", n)
	}
}

func TestOverlappingRemovalsClearOnceAndSpareTheReplacement(t *testing.T) {
	ctx, records := t.Context(), t.TempDir()
	table, entered, resume := pausedClear(t, records)
	ref := parkedHelper(t, table, "a", "one")
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { first <- table.remove(ctx, ref) }()
	soon(t, "the removal's clear", entered)
	go func() { second <- table.remove(ctx, ref) }()
	// The second now holds the helper the first is removing.
	time.Sleep(100 * time.Millisecond)
	resume <- struct{}{}
	if err := soon(t, "the first removal's return", first); err != nil {
		t.Fatal(err)
	}
	select {
	case again := <-entered:
		t.Errorf("the second removal cleared %s again", again)
	case err := <-second:
		if err != nil {
			t.Fatalf("the second removal: %v", err)
		}
		second <- nil
	case <-time.After(10 * time.Second):
		t.Fatal("the second removal neither returned nor cleared")
	}
	// The run's next life starts while a stale removal may still stand
	// in clear.
	if err := table.start(ctx, helperStart("a", "two")); err != nil {
		t.Fatal(err)
	}
	close(resume)
	if err := soon(t, "the second removal's return", second); err != nil {
		t.Fatal(err)
	}
	table.mu.Lock()
	held := table.byRun["a"]
	table.mu.Unlock()
	rec, err := readSlotRecord(slotRecordPath(records, "a"))
	if held == nil || err != nil || rec.Incarnation != "two" {
		t.Fatalf("the replacement after the overlapping removals: held %v, record %+v, %v", held != nil, rec, err)
	}
}

// Under the race detector: a helper's identity is read while its state
// changes.
func TestAHelpersIdentityHoldsStillWhileItsStateChanges(t *testing.T) {
	ctx := t.Context()
	table, _, _ := pausedClear(t, t.TempDir())
	req := helperStart("a", "one")
	if err := table.start(ctx, req); err != nil {
		t.Fatal(err)
	}
	mark(t, cutPath(table.records, "a", "a-tree"))
	measuring, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	held := table.byRun["a"]
	wg.Go(func() { held.measureTrees(measuring) })
	done := make(chan struct{})
	for _, read := range []func(){
		func() { _ = table.quiesce(ctx, &guestpb.HelperRef{RunId: "a", Generation: 9, Incarnation: "one"}) },
		func() { _ = table.start(ctx, req) },
		func() { _ = table.start(ctx, helperStart("b", "one")) },
		func() { _ = table.samples() },
		func() {
			if _, release, err := table.admit(req.GetHelper()); err == nil {
				release()
			}
		},
	} {
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
					read()
				}
			}
		})
	}
	for range 200 {
		if err := table.quiesce(ctx, req.GetHelper()); err != nil {
			t.Fatal(err)
		}
		if err := table.setFrozen(ctx, req.GetHelper(), false); err != nil {
			t.Fatal(err)
		}
	}
	close(done)
	stop()
	wg.Wait()
}

func TestAProcessForARemovedLifeStaysOutOfItsReplacement(t *testing.T) {
	ctx := t.Context()
	table, _, resume := pausedClear(t, t.TempDir())
	close(resume)
	old := parkedHelper(t, table, "a", "one")
	if err := table.remove(ctx, old); err != nil {
		t.Fatal(err)
	}
	next := helperStart("a", "two")
	if err := table.start(ctx, next); err != nil {
		t.Fatal(err)
	}
	mark(t, cutPath(table.records, "a", "a-tree"))
	if _, _, err := table.admit(old); !errors.Is(err, errStale) {
		t.Fatalf("a process for the removed life: %v", err)
	}
	_, release, err := table.admit(next.GetHelper())
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestCutAndParkForAnotherLifeLeaveATreeAlone(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	old := h.ref("a")
	// The run's next life has a tree of the same key.
	rec := h.recs["a"]
	rec.Incarnation = "two"
	h.recs["a"] = rec
	h.state(t, "a", slotActive)
	if _, err := h.svc.Cut(ctx, &guestpb.CutRequest{Key: "a-tree", Helper: old}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a cut for the removed life: %v", err)
	}
	if _, err := os.Stat(cutPath(h.svc.slots.records, "a", "a-tree")); err == nil {
		t.Fatal("a cut for the removed life cut its replacement's tree")
	}
	if _, err := h.svc.Cut(ctx, h.cut("a")); err != nil {
		t.Fatal(err)
	}
	h.state(t, "a", slotQuiesced)
	if _, err := h.svc.Park(ctx, &guestpb.ParkRequest{Key: "a-tree", Helper: old, Discard: true}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a park for the removed life: %v", err)
	}
	if _, err := os.Stat(parkedPath(h.svc.slots.records, "a", "a-tree")); err == nil {
		t.Fatal("a park for the removed life parked its replacement's tree")
	}
}

func TestParkEndsWhatAnEarlierParkLeftHalfDone(t *testing.T) {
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
	if _, err := h.svc.Park(ctx, h.park("a", false)); err != nil {
		t.Fatal(err)
	}
	// As after a park that moved the checkout's branch and stopped before
	// it recorded anything.
	records := h.svc.slots.records
	if err := os.Remove(parkedPath(records, "a", "a-tree")); err != nil {
		t.Fatal(err)
	}
	for path, commit := range map[string]string{branchPath(records, "a", "a-tree"): h.base, landingPath(records, "a", "a-tree"): want} {
		if err := os.WriteFile(path, []byte(commit), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reply, err := h.svc.Park(ctx, h.park("a", false))
	if err != nil || reply.GetHead() != want {
		t.Fatalf("the repeated park: %v, head %s, want %s", err, reply.GetHead(), want)
	}

	// The same stop again, and this time the helper works on before the
	// next park.
	if err = os.Remove(parkedPath(records, "a", "a-tree")); err != nil {
		t.Fatal(err)
	}
	for path, commit := range map[string]string{branchPath(records, "a", "a-tree"): h.base, landingPath(records, "a", "a-tree"): want} {
		if err = os.WriteFile(path, []byte(commit), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h.state(t, "a", slotActive)
	runGit(t, h.files("a"), "commit", "--quiet", "--allow-empty", "-m", "more work")
	want = runGit(t, h.files("a"), "rev-parse", "HEAD")
	h.state(t, "a", slotQuiesced)
	// A try that cannot reach the checkout fails and changes no record.
	h.svc.targets["co"] = filepath.Join(h.parent, "not-mounted")
	if _, err = h.svc.Park(ctx, h.park("a", false)); err == nil {
		t.Fatal("a park into a checkout that is not there reported success")
	}
	h.svc.targets["co"] = h.parent
	// The next try finds the branch locked for a moment and fails; the
	// one after still knows where the stopped park left the branch.
	lock := filepath.Join(h.parent, ".git", "refs", "heads", "task", "a.lock")
	if err = os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = h.svc.Park(ctx, h.park("a", false)); err == nil {
		t.Fatal("a park onto a locked branch reported success")
	}
	if err = os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if reply, err = h.svc.Park(ctx, h.park("a", false)); err != nil || reply.GetHead() != want {
		t.Fatalf("the park after a stopped one and more work: %v, head %s, want %s", err, reply.GetHead(), want)
	}
	if at := runGit(t, h.parent, "rev-parse", "task/a"); at != want {
		t.Fatalf("the checkout holds task/a at %s, want %s", at, want)
	}

	// What a stopped park left lets no other move of the branch pass: the
	// session's own commit on it stays.
	h.state(t, "a", slotActive)
	runGit(t, h.files("a"), "commit", "--quiet", "--allow-empty", "-m", "still more")
	h.state(t, "a", slotQuiesced)
	if err = os.WriteFile(landingPath(records, "a", "a-tree"), []byte(h.base), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, h.parent, "commit", "--quiet", "--allow-empty", "-m", "the session's own")
	theirs := runGit(t, h.parent, "rev-parse", "HEAD")
	runGit(t, h.parent, "branch", "--force", "task/a", theirs)
	if reply, err = h.svc.Park(ctx, h.park("a", false)); err != nil || reply.GetKept() == "" {
		t.Fatalf("a park beside a branch the session moved: %v, kept %q", err, reply.GetKept())
	}
	if at := runGit(t, h.parent, "rev-parse", "task/a"); at != theirs {
		t.Fatalf("the checkout's branch is at %s, want its own commit %s", at, theirs)
	}
}

func TestParkKeepsACommitTheCheckoutMadeMeanwhile(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	if _, err := h.svc.Cut(ctx, h.cut("a")); err != nil {
		t.Fatal(err)
	}
	runGit(t, h.files("a"), "commit", "--quiet", "--allow-empty", "-m", "work")
	head := runGit(t, h.files("a"), "rev-parse", "HEAD")
	// The park found the branch where the tree was cut; then the session
	// committed to it.
	runGit(t, h.parent, "commit", "--quiet", "--allow-empty", "-m", "the session's own")
	theirs := runGit(t, h.parent, "rev-parse", "HEAD")
	runGit(t, h.parent, "branch", "--force", "task/a", theirs)
	git := filepath.Join(h.recs["a"].Trees[0].shown(h.svc.slots.trees), treeGit)
	if err := landBranch(ctx, h.parent, git, "refs/heads/task/a", head, h.base); err == nil {
		t.Fatal("the branch moved though the checkout had moved it")
	}
	if at := runGit(t, h.parent, "rev-parse", "task/a"); at != theirs {
		t.Fatalf("the checkout's branch is at %s, want its own commit %s", at, theirs)
	}
}

func TestAHelpersTreeBytesLeaveOutWhatItBorrows(t *testing.T) {
	disks := t.TempDir()
	pack := filepath.Join(disks, "co", "pack")
	if err := os.MkdirAll(filepath.Dir(pack), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pack, make([]byte, 4<<20), 0o444); err != nil {
		t.Fatal(err)
	}
	var trees []slotTree
	var own uint64
	for _, run := range []string{"a", "b"} {
		tree := slotTree{Key: run + "-tree", ParentKey: "co"}
		for sub, size := range map[string]int{treeFiles: 64 << 10, treeGit: 16 << 10, treeObjects: 0} {
			dir := filepath.Join(tree.disk(disks), sub)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if sub == treeObjects {
				if err := os.Link(pack, filepath.Join(dir, "pack")); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.WriteFile(filepath.Join(dir, "file"), make([]byte, size), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{dir, filepath.Join(dir, "file")} {
				var st syscall.Stat_t
				if err := syscall.Stat(name, &st); err != nil {
					t.Fatal(err)
				}
				own += uint64(st.Blocks) * 512
			}
		}
		trees = append(trees, tree)
	}
	if got := slotTreeBytes(t.Context(), disks, trees); got != own {
		t.Fatalf("two helpers' trees take %d bytes, want the %d of their own files", got, own)
	}
}

func TestTheProcessLimitLeavesTheAgentRoomBesideFullHelpers(t *testing.T) {
	read := func(dir, name string) string {
		data, _ := os.ReadFile(filepath.Join(dir, name))
		return string(data)
	}
	for _, helpers := range []bool{true, false} {
		dir := t.TempDir()
		for _, sub := range []string{"procs", "helpers"} {
			if err := os.Mkdir(filepath.Join(dir, sub), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// As in a cgroup, the files are there to write.
		for _, name := range []string{"pids.max", "procs/pids.max", "helpers/pids.max", "procs/pids.current"} {
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cgroup := &sessionCgroup{dir: dir, helpers: helpers}
		// The limit, a lower one as an update sets it, and none.
		for _, limit := range []int64{128, 64, 0} {
			if err := cgroup.setLimit(limit); err != nil {
				t.Fatal(err)
			}
			work, all, session := read(dir, "procs/pids.max"), read(dir, "helpers/pids.max"), read(dir, "pids.max")
			want := []string{strconv.FormatInt(limit, 10), "", strconv.FormatInt(limit+commandPids+agentPids, 10)}
			if helpers {
				want[1], want[2] = want[0], strconv.FormatInt(2*limit+commandPids+agentPids, 10)
			}
			if limit == 0 {
				want[0], want[2] = "max", "max"
				if helpers {
					want[1] = "max"
				}
			}
			if got := []string{work, all, session}; !slices.Equal(got, want) {
				t.Errorf("helpers %v, limit %d: work, helpers and session are capped at %q, want %q", helpers, limit, got, want)
			}
			// A command's processes the helper moved to a full procs do not
			// take the agent's room, and it is no larger once they ended.
			for _, over := range []int64{1280, -1} {
				if err := os.WriteFile(filepath.Join(dir, "procs/pids.current"), []byte(strconv.FormatInt(limit+over, 10)+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := cgroup.makeAgentRoom(); err != nil {
					t.Fatal(err)
				}
				room := want[2]
				if limit > 0 {
					total, _ := strconv.ParseInt(want[2], 10, 64)
					room = strconv.FormatInt(total+max(over, 0), 10)
				}
				if got := read(dir, "pids.max"); got != room {
					t.Errorf("helpers %v, limit %d, procs %d above it: the session is capped at %s, want %s", helpers, limit, over, got, room)
				}
			}
		}
	}
}

func TestAParkOfAnEarlierQuiesceRemovesNothing(t *testing.T) {
	ctx := t.Context()
	table, _, resume := pausedClear(t, t.TempDir())
	close(resume)
	ref := helperStart("a", "one").GetHelper()
	if err := table.start(ctx, helperStart("a", "one")); err != nil {
		t.Fatal(err)
	}
	if err := table.quiesce(ctx, ref); err != nil {
		t.Fatal(err)
	}
	// A park begins, and its caller gives up on it.
	late := parkedMark{Incarnation: "one", Quiesces: table.byRun["a"].quiesces}
	// The helper runs on and is quiesced again; a repeat of that changes
	// nothing.
	if err := table.setFrozen(ctx, ref, false); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := table.quiesce(ctx, ref); err != nil {
			t.Fatal(err)
		}
	}
	// Only now the park ends.
	if err := writeParked(parkedPath(table.records, "a", "a-tree"), late); err != nil {
		t.Fatal(err)
	}
	if err := table.remove(ctx, ref); !errors.Is(err, errPaused) {
		t.Fatalf("a removal on a park from before the helper ran on: %v", err)
	}
	markParked(t, table, "a")
	if err := table.remove(ctx, ref); err != nil {
		t.Fatal(err)
	}
}

func TestParkAfterTheHelperRanOnParksAgain(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	if _, err := h.svc.Cut(ctx, h.cut("a")); err != nil {
		t.Fatal(err)
	}
	h.state(t, "a", slotQuiesced)
	first, err := h.svc.Park(ctx, h.park("a", false))
	if err != nil || first.GetHead() != h.base {
		t.Fatalf("the first park: %v, head %s", err, first.GetHead())
	}
	// The marker stays, as when the thaw came before the park ended.
	h.state(t, "a", slotActive)
	runGit(t, h.files("a"), "commit", "--quiet", "--allow-empty", "-m", "later work")
	want := runGit(t, h.files("a"), "rev-parse", "HEAD")
	h.state(t, "a", slotQuiesced)
	reply, err := h.svc.Park(ctx, h.park("a", false))
	if err != nil || reply.GetHead() != want {
		t.Fatalf("the park after the helper ran on: %v, head %s, want %s", err, reply.GetHead(), want)
	}
	mark, err := readParked(parkedPath(h.svc.slots.records, "a", "a-tree"))
	if err != nil || mark.Quiesces != h.recs["a"].Quiesces || mark.Head != want {
		t.Fatalf("the marker names quiesce %d and %s, %v; want %d and %s", mark.Quiesces, mark.Head, err, h.recs["a"].Quiesces, want)
	}
}
