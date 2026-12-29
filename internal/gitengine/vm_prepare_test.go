//go:build integration

package gitengine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// keptDisks records which prepared disk each slot keeps and the bytes it
// was told the disk takes, and fills every disk it is asked to keep.
type keptDisks struct {
	dir    string
	mu     sync.Mutex
	kept   map[string]string
	need   map[string]uint64
	forgot []string
	pause  func()
}

func (d *keptDisks) NewCheckoutDisk(_ context.Context, key string, _ int64, _ func(context.Context) (uint64, error), fill func(context.Context, string) error, path string) (string, error) {
	d.mu.Lock()
	_, ready := d.need[key]
	d.mu.Unlock()
	if !ready && fill == nil {
		return "", nil
	}
	return "prepared:" + key, os.WriteFile(path, nil, 0o600)
}

func (d *keptDisks) KeepCheckoutDisk(ctx context.Context, group, slot, key string, _ int64, need func(context.Context) (uint64, error), fill func(context.Context, string) error) error {
	d.mu.Lock()
	pause := d.pause
	d.pause = nil
	d.mu.Unlock()
	if pause != nil {
		pause()
	}
	stage := filepath.Join(d.dir, key)
	if _, err := os.Stat(stage); err != nil {
		bytes, err := need(ctx)
		if err != nil {
			return err
		}
		if err = os.Mkdir(stage, 0o755); err != nil {
			return err
		}
		if err = fill(ctx, stage); err != nil {
			return err
		}
		d.mu.Lock()
		d.need[key] = bytes
		d.mu.Unlock()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.kept[group+"/"+slot] = key
	return nil
}

func (d *keptDisks) KeptCheckoutDisks(group string) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var slots []string
	for name := range d.kept {
		if filepath.Dir(name) == group {
			slots = append(slots, filepath.Base(name))
		}
	}
	return slots, nil
}

func (d *keptDisks) ForgetCheckoutDisks(group string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.forgot = append(d.forgot, group)
	return nil
}

type heldDisks struct {
	keptDisks
	asked   chan string
	release chan struct{}
	blocked atomic.Bool
}

func (d *heldDisks) KeepCheckoutDisk(_ context.Context, _, _, key string, _ int64, _ func(context.Context) (uint64, error), _ func(context.Context, string) error) error {
	// Only the background build waits. A foreground build is a test
	// failure, not a reason to wait for the launch to release itself.
	first := d.blocked.CompareAndSwap(false, true)
	d.asked <- key
	if first {
		<-d.release
	}
	return nil
}

func TestABaseLeftWhileAnotherBuildsIsNotPrepared(t *testing.T) {
	e := newTestEngine(t, nil)
	disks := &heldDisks{keptDisks: keptDisks{kept: map[string]string{"ws/1-1": ""}}, asked: make(chan string, 3), release: make(chan struct{})}
	e.cfg.VM = &VM{Disks: disks}
	e.prepareCheckouts("ws", "", checkoutPreparation{base: "a"})
	first := <-disks.asked
	e.prepareCheckouts("ws", "", checkoutPreparation{base: "b"})
	e.prepareCheckouts("ws", "", checkoutPreparation{base: "c"})
	close(disks.release)
	e.preparing.Wait()
	close(disks.asked)
	var later []string
	for key := range disks.asked {
		later = append(later, key)
	}
	if first != "checkout-ws-a-1-1" || !slices.Equal(later, []string{"checkout-ws-c-1-1"}) {
		t.Fatalf("built %s then %v, want a then only c", first, later)
	}
}

func TestMirrorAdvanceLeavesLargeWritesOnTheSharedDisk(t *testing.T) {
	e := newTestEngine(t, nil)
	e.cfg.VM = &VM{}
	dir := t.TempDir()
	gitc(t, dir, "init", "-b", "main")
	commit := func(file string, data []byte) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), data, 0o644); err != nil {
			t.Fatal(err)
		}
		gitc(t, dir, "add", "-A")
		gitc(t, dir, "commit", "-qm", file)
		return gitc(t, dir, "rev-parse", "HEAD")
	}
	first := commit("file", []byte("before"))
	second := commit("file", []byte("after"))
	e.cfg.VM.RunDiskBytes = 32 << 20
	if e.smallCheckoutAdvance(t.Context(), dir, first, second) {
		t.Fatal("a tight session disk would take the update")
	}
	e.cfg.VM.RunDiskBytes = 0
	attrs := commit(".gitattributes", []byte("file text eol=crlf\n"))
	if e.smallCheckoutAdvance(t.Context(), dir, second, attrs) {
		t.Fatal("a conversion of unchanged files would run in each session")
	}
	big := commit("big", make([]byte, 9<<20))
	if e.smallCheckoutAdvance(t.Context(), dir, attrs, big) {
		t.Fatal("the combined pack and checkout exceed the private write bound")
	}
}

func TestMirrorLaunchUsesTheNewestAvailablePredecessor(t *testing.T) {
	e := newTestEngine(t, nil)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws")
	a := runCheckoutGit(t, repo, "rev-parse", "main")
	b := commitOn(t, repo, a, "main", "b")
	c := commitOn(t, repo, b, "main", "c")
	disks := &heldDisks{keptDisks: keptDisks{kept: map[string]string{"ws/1-1": "", "ws/2-2": ""}, need: map[string]uint64{
		preparedKey("ws", b, 1, 1): 1, preparedKey("ws", a, 2, 2): 1,
	}}, asked: make(chan string, 4), release: make(chan struct{})}
	e.cfg.VM = &VM{Disks: disks}
	defer close(disks.release)
	e.prepareCheckouts("ws", repo, checkoutPreparation{base: b, branch: "main", from: a})
	<-disks.asked
	e.prepareCheckouts("ws", repo, checkoutPreparation{base: c, branch: "main", from: b})
	for owner, want := range map[int]string{1: b, 2: a} {
		run := domain.RunID("run-owner-" + strconv.Itoa(owner))
		dir, _, createErr := e.CreateRunCheckoutAt(ctx, "ws", run, c, "main", domain.DefaultBranchPrefix, "work", "", false)
		if createErr != nil {
			t.Fatal(createErr)
		}
		if _, id, ok, diskErr := e.VMCheckoutDisk(ctx, dir, "/workspace", owner, owner); diskErr != nil || !ok || !id.Advance || id.Head != c {
			t.Fatalf("owner %d: %+v, %v", owner, id, diskErr)
		}
		if meta, readErr := e.readRunMeta(run); readErr != nil || meta.Cut != want || meta.DiskBase != "prepared:"+preparedKey("ws", want, owner, owner) {
			t.Fatalf("owner %d: got %+v, %v, want disk of %s", owner, meta, readErr, want)
		}
	}
}

func TestMirrorAdvancePreparesTheCheckoutDiskOfTheNewBase(t *testing.T) {
	e := newTestEngine(t, nil)
	disks := &keptDisks{dir: t.TempDir(), kept: map[string]string{}, need: map[string]uint64{}}
	e.cfg.VM = &VM{Disks: disks}
	ctx := t.Context()
	source := filepath.Join(t.TempDir(), "source.git")
	gitc(t, filepath.Dir(source), "init", "--bare", source)
	work := filepath.Join(t.TempDir(), "work")
	gitc(t, filepath.Dir(work), "init", work)
	push := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		gitc(t, work, "add", "-A")
		gitc(t, work, "commit", "-m", name)
		gitc(t, work, "push", source, "HEAD:refs/heads/main")
	}
	push("one.txt")
	const ws = domain.WorkspaceID("mirror")
	if _, err := e.InitWorkspaceRepo(ctx, ws); err != nil {
		t.Fatal(err)
	}
	e.cfg.MirrorFetch = func(ctx context.Context, repo string, req MirrorRequest, incoming string) error {
		return exec.CommandContext(ctx, "git", "-C", repo, "fetch", "--no-tags", "--no-write-fetch-head", req.SourceURL, "+refs/heads/"+req.Branch+":"+incoming).Run()
	}
	req := MirrorRequest{SourceURL: source, Branch: "main", Generation: 1, Auth: domain.MirrorAuthPublic}
	if _, err := e.ConfigureWorkspaceMirror(ctx, ws, req); err != nil {
		t.Fatal(err)
	}
	observed, err := e.RefreshWorkspaceMirror(ctx, ws, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.AdoptWorkspaceMirror(ctx, ws, 1, observed.CandidateCommit); err != nil {
		t.Fatal(err)
	}
	first := observed.CandidateCommit
	uid, gid := os.Getuid(), os.Getgid()
	slot := "mirror/" + strconv.Itoa(uid) + "-" + strconv.Itoa(gid)
	key := func(base string) string {
		return "checkout-mirror-" + base + "-" + strconv.Itoa(uid) + "-" + strconv.Itoa(gid)
	}
	launch := func(run domain.RunID, base, from string) string {
		t.Helper()
		checkout, branch, createErr := e.CreateRunCheckoutAt(ctx, ws, run, base, from, domain.DefaultBranchPrefix, "a task", "", false)
		if createErr != nil {
			t.Fatal(createErr)
		}
		if _, _, ok, diskErr := e.VMCheckoutDisk(ctx, checkout, "/workspace", uid, gid); diskErr != nil || !ok {
			t.Fatalf("checkout disk = %v, %v", ok, diskErr)
		}
		return branch
	}
	kept := func() string {
		disks.mu.Lock()
		defer disks.mu.Unlock()
		return disks.kept[slot]
	}

	e.preparing.Wait()
	if kept() != "" {
		t.Fatalf("a workspace no session started in keeps %q", kept())
	}
	launch("run-first", first, "main")
	if kept() != key(first) {
		t.Fatalf("after a launch from the base, kept = %q, want %q", kept(), key(first))
	}

	push("two.txt")
	building, resume := make(chan struct{}), make(chan struct{})
	disks.pause = func() { close(building); <-resume }
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	advanced, err := e.RefreshWorkspaceMirror(ctx, ws, req)
	if err != nil || advanced.BaseCommit == first {
		t.Fatalf("refresh = %+v, %v", advanced, err)
	}
	<-building
	// The new disk cannot finish yet. Each launch gets the new commit on
	// its own overlay of the first disk, even after re-reading its record.
	for _, run := range []domain.RunID{"run-next", "run-beside"} {
		branch := launch(run, advanced.BaseCommit, "main")
		id, ok, readErr := e.VMCheckout(run, uid, gid)
		if readErr != nil || !ok || id.Branch != branch || !id.Advance || id.Head != advanced.BaseCommit || id.Base != advanced.BaseCommit {
			t.Fatalf("checkout during preparation = %+v, %v, %v", id, ok, readErr)
		}
		meta, readErr := e.readRunMeta(run)
		if readErr != nil || meta.Cut != first || meta.DiskBase != "prepared:"+key(first) {
			t.Fatalf("checkout cut from %s over %s, %v; want the previous disk", meta.Cut, meta.DiskBase, readErr)
		}
	}
	// Disk pressure can remove the old disk while the new one builds.
	disks.mu.Lock()
	delete(disks.need, key(first))
	disks.mu.Unlock()
	launch("run-miss", advanced.BaseCommit, "main")
	if meta, readErr := e.readRunMeta("run-miss"); readErr != nil || meta.Advance || meta.Head != "" || meta.Cut != "" || meta.DiskBase != "prepared:"+key(advanced.BaseCommit) {
		t.Fatalf("checkout without a previous disk = %+v, %v", meta, readErr)
	}
	release()
	e.preparing.Wait()
	if kept() != key(advanced.BaseCommit) {
		t.Fatalf("after the mirror advanced, kept = %q, want %q", kept(), key(advanced.BaseCommit))
	}
	// An overlay creation interrupted after recording its destination
	// must select the exact disk now, not rebuild the predecessor.
	interrupted, err := e.readRunMeta("run-next")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := e.checkoutPath("run-next")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(dir, vmCheckoutDisk)); err != nil {
		t.Fatal(err)
	}
	interrupted.DiskBase = ""
	if err = e.writeRunMeta("run-next", interrupted); err != nil {
		t.Fatal(err)
	}
	if _, id, ok, diskErr := e.VMCheckoutDisk(ctx, dir, "/workspace", uid, gid); diskErr != nil || !ok || id.Advance || id.Head != "" || id.Base != advanced.BaseCommit {
		t.Fatalf("retry without an overlay = %+v, %v", id, diskErr)
	}
	launch("run-ready", advanced.BaseCommit, "main")
	if id, ok, readErr := e.VMCheckout("run-ready", uid, gid); readErr != nil || !ok || id.Advance || id.Head != "" || id.Base != advanced.BaseCommit {
		t.Fatalf("checkout after preparation = %+v, %v, %v", id, ok, readErr)
	}
	prepared := filepath.Join(disks.dir, key(advanced.BaseCommit), PreparedDir)
	if head := gitc(t, prepared, "rev-parse", "HEAD"); head != advanced.BaseCommit {
		t.Fatalf("the disk prepared ahead is at %s, want %s", head, advanced.BaseCommit)
	}
	if _, err = os.Stat(filepath.Join(prepared, "two.txt")); err != nil {
		t.Fatal(err)
	}
	// The 14 bytes of one.txt and two.txt, and the objects in whole KiB.
	disks.mu.Lock()
	need := disks.need[key(advanced.BaseCommit)]
	disks.mu.Unlock()
	if need <= 14 || (need-14)%1024 != 0 {
		t.Fatalf("the disk was said to take %d bytes, want its 14 bytes of files and a copy of the repository's objects", need)
	}

	parent := launch("run-older", first, "main")
	if kept() != key(advanced.BaseCommit) {
		t.Fatalf("a launch from an older commit took the kept slot: %q", kept())
	}
	launch("run-child", first, parent)
	if kept() != key(advanced.BaseCommit) {
		t.Fatalf("a subsession from its parent's branch took the kept slot: %q", kept())
	}

	if err = e.RemoveWorkspaceRepo(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(disks.forgot, []string{"mirror"}) {
		t.Fatalf("forgot = %v, want the removed workspace", disks.forgot)
	}
}
