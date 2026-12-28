package gitengine

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const (
	readerRun      domain.RunID       = "run-reader"
	readerWS       domain.WorkspaceID = "ws-reader"
	readerDeadline                    = 20 * time.Second
	readerHostSize                    = 7919
)

// readerHost is a made-up file outside every checkout of readerHostSize
// bytes, text, and one that starts as a pack of an unknown version, pack.
type readerHost struct{ dir, text, pack string }

// readerMarks are what the host files hold.
var readerMarks = []string{"made-up-host-bytes", "7919", "12345", "version 99"}

func newReaderHost(t *testing.T) readerHost {
	t.Helper()
	dir := t.TempDir()
	text := []byte(strings.Repeat("made-up-host-bytes ", readerHostSize/19+1))[:readerHostSize]
	pack := make([]byte, readerHostSize)
	copy(pack, "PACK")
	binary.BigEndian.PutUint32(pack[4:], 99)
	binary.BigEndian.PutUint32(pack[8:], 12345)
	copy(pack[12:], text)
	h := readerHost{dir: dir, text: filepath.Join(dir, "text"), pack: filepath.Join(dir, "pack")}
	for path, data := range map[string][]byte{h.text: text, h.pack: pack} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		readerFuture(t, path, 2*time.Hour)
	}
	return h
}

// readerFuture moves path's times ahead, so git looks at it before the
// checkout's own pack.
func readerFuture(t *testing.T, path string, by time.Duration) {
	t.Helper()
	later := time.Now().Add(by)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
}

// readerPlant puts files beside the checkout's one pack, or arranges to,
// and returns what an operation must not open. A refusable plant may make
// the checkout's checks refuse it (ErrInvalidPath).
type readerPlant struct {
	name      string
	refusable bool
	plant     func(t *testing.T, e *Engine, checkout, pattern string, h readerHost) (watched string)
}

func readerPack(t *testing.T, checkout string) (pack, idx, dir string) {
	t.Helper()
	dir = filepath.Join(checkout, ".git", "objects", "pack")
	idxs, err := filepath.Glob(filepath.Join(dir, "pack-*.idx"))
	if err != nil || len(idxs) == 0 {
		t.Fatalf("no pack in the checkout: %v", err)
	}
	return strings.TrimSuffix(idxs[0], ".idx") + ".pack", idxs[0], dir
}

func readerCopy(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err == nil {
		err = os.WriteFile(dst, data, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func readerFifo(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readerLink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

var readerPlants = []readerPlant{
	{"pipe index", false, func(t *testing.T, _ *Engine, checkout, _ string, h readerHost) string {
		pack, _, dir := readerPack(t, checkout)
		readerCopy(t, pack, filepath.Join(dir, "pack-x.pack"))
		readerFuture(t, filepath.Join(dir, "pack-x.pack"), time.Hour)
		readerFifo(t, filepath.Join(dir, "pack-x.idx"))
		return h.dir
	}},
	{"pipe pack", false, func(t *testing.T, _ *Engine, checkout, _ string, h readerHost) string {
		_, idx, dir := readerPack(t, checkout)
		readerFifo(t, filepath.Join(dir, "pack-x.pack"))
		readerCopy(t, idx, filepath.Join(dir, "pack-x.idx"))
		return h.dir
	}},
	{"device links", false, func(t *testing.T, _ *Engine, checkout, _ string, h readerHost) string {
		_, _, dir := readerPack(t, checkout)
		readerLink(t, "/dev/zero", filepath.Join(dir, "pack-x.pack"))
		readerLink(t, "/dev/zero", filepath.Join(dir, "pack-x.idx"))
		return h.dir
	}},
	{"outside index", false, func(t *testing.T, _ *Engine, checkout, _ string, h readerHost) string {
		pack, _, dir := readerPack(t, checkout)
		readerCopy(t, pack, filepath.Join(dir, "pack-x.pack"))
		readerFuture(t, filepath.Join(dir, "pack-x.pack"), time.Hour)
		readerLink(t, h.text, filepath.Join(dir, "pack-x.idx"))
		return h.dir
	}},
	{"outside pack beside a pipe index", false, func(t *testing.T, _ *Engine, checkout, _ string, h readerHost) string {
		pack, idx, dir := readerPack(t, checkout)
		readerLink(t, h.pack, filepath.Join(dir, "pack-x.pack"))
		readerCopy(t, idx, filepath.Join(dir, "pack-x.idx"))
		readerCopy(t, pack, filepath.Join(dir, "pack-y.pack"))
		readerFuture(t, filepath.Join(dir, "pack-y.pack"), time.Hour)
		readerFifo(t, filepath.Join(dir, "pack-y.idx"))
		return h.dir
	}},
	{"late alternates", true, func(t *testing.T, e *Engine, checkout, pattern string, _ readerHost) string {
		outside := filepath.Join(t.TempDir(), "outside.git")
		if out, err := exec.Command("git", "init", "-q", "--bare", outside).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		alternates := filepath.Join(checkout, ".git", "objects", "info", "alternates")
		if err := os.MkdirAll(filepath.Dir(alternates), 0o755); err != nil {
			t.Fatal(err)
		}
		objects := filepath.Join(outside, "objects")
		gitBefore(t, e, pattern, fmt.Sprintf("printf '%%s\\n' %s > %s", q(objects), q(alternates)))
		return objects
	}},
}

// readerPath is an operation that reads the checkout's objects, the pattern
// of a git it runs after its checks, and what it needs first.
type readerPath struct {
	name, pattern string
	prep          func(t *testing.T, e *Engine, checkout string)
	run           func(ctx context.Context, e *Engine, checkout string) error
}

func readerSnapshot(t *testing.T, e *Engine, checkout string) {
	t.Helper()
	if err := e.writeSnapshotTreeOnce(t, readerRun, checkout); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
}

var readerPaths = []readerPath{
	{name: "snapshot", pattern: "*' add -A'*", run: func(ctx context.Context, e *Engine, checkout string) error {
		lock := e.snapshotLock(readerRun)
		lock.Lock()
		defer lock.Unlock()
		_, err := e.writeSnapshotTreeLocked(ctx, readerRun, checkout)
		return err
	}},
	{name: "file diff", pattern: "*' add -A'*", run: func(ctx context.Context, e *Engine, _ string) error {
		_, err := e.FileDiff(ctx, readerRun, "file.txt")
		return err
	}},
	{name: "live patch", pattern: "*' add -A'*", run: func(ctx context.Context, e *Engine, _ string) error {
		_, err := e.RunPatch(ctx, readerRun, PatchRequest{})
		return err
	}},
	{name: "evidence", pattern: "*' add -A'*", run: func(ctx context.Context, e *Engine, _ string) error {
		_, err := e.CaptureEvidence(ctx, readerRun, "packet-a")
		return err
	}},
	{name: "removal", pattern: "*' cat-file -t '*", prep: readerSnapshot, run: func(ctx context.Context, e *Engine, _ string) error {
		return e.RemoveRunCheckout(ctx, readerRun)
	}},
	{name: "publish", pattern: "*' cat-file -t '*", prep: func(t *testing.T, _ *Engine, checkout string) {
		runCheckoutGit(t, checkout, "add", "-A")
		runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "agent")
	}, run: func(ctx context.Context, e *Engine, _ string) error {
		_, err := e.PublishRunBranch(ctx, readerRun)
		return err
	}},
}

// readerOperation runs p on a fresh checkout with plant in place and checks
// that it works within readerDeadline, leaves the engine's locks free and
// opens nothing plant names.
func readerOperation(t *testing.T, p readerPath, plant readerPlant, pattern string) {
	t.Helper()
	h := newReaderHost(t)
	e, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	putFile(t, filepath.Join(checkout, "file.txt"), "one\ntwo\nthree\n")
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	if p.prep != nil {
		p.prep(t, e, checkout)
	}
	watched := plant.plant(t, e, checkout, pattern, h)
	opens := watchOpens(t, watched)
	ctx, cancel := context.WithTimeout(t.Context(), readerDeadline)
	defer cancel()
	start := time.Now()
	err := p.run(ctx, e, checkout)
	took := time.Since(start)
	if err != nil && (!plant.refusable || !errors.Is(err, ErrInvalidPath)) {
		for _, mark := range readerMarks {
			if strings.Contains(err.Error(), mark) {
				t.Errorf("the error names %q from a host file: %v", mark, err)
			}
		}
		t.Fatalf("%s after %s: %v", p.name, took.Round(time.Millisecond), err)
	}
	if took >= readerDeadline {
		t.Fatalf("%s took %s", p.name, took)
	}
	for name, free := range map[string]func() bool{
		"repository maintenance": e.repoMaintenanceMu.TryLock,
		"file write":             e.fileWriteMu.TryLock,
		"snapshot":               e.snapshotLock(readerRun).TryLock,
	} {
		if !free() {
			t.Fatalf("the %s lock is still held", name)
		}
	}
	e.repoMaintenanceMu.Unlock()
	e.fileWriteMu.Unlock()
	e.snapshotLock(readerRun).Unlock()
	// A listing of the watched folder itself reads none of the host's bytes,
	// and other processes on the machine list temporary folders.
	if got := slices.DeleteFunc(opens(), func(name string) bool { return name == filepath.Clean(watched) }); len(got) > 0 {
		t.Fatalf("%s opened %s", p.name, strings.Join(got, ", "))
	}
}

func TestOperationsReadTheCheckoutsObjectsThroughItsReader(t *testing.T) {
	for _, p := range readerPaths {
		for _, plant := range readerPlants {
			t.Run(p.name+"/"+plant.name, func(t *testing.T) {
				readerOperation(t, p, plant, p.pattern)
			})
		}
	}
}

// TestLateFilesBesideTheCheckoutsPackLeaveOperationsAlone puts a pack whose
// index is a pipe beside the checkout's own once each operation has read
// the checkout's objects: before publish packs the session's commits, and
// before evidence capture writes its commit under the engine's locks.
func TestLateFilesBesideTheCheckoutsPackLeaveOperationsAlone(t *testing.T) {
	late := readerPlant{"late pipe index", false, func(t *testing.T, e *Engine, checkout, pattern string, h readerHost) string {
		pack, _, dir := readerPack(t, checkout)
		x := filepath.Join(dir, "pack-x")
		gitBefore(t, e, pattern, fmt.Sprintf("cp %s %s && touch -d '+1 hour' %s && mkfifo %s", q(pack), q(x+".pack"), q(x+".pack"), q(x+".idx")))
		return h.dir
	}}
	for _, c := range []struct {
		path    string
		pattern string
	}{
		{"publish", "*' pack-objects '*"},
		{"evidence", "*' commit-tree '*"},
	} {
		for _, p := range readerPaths {
			if p.name == c.path {
				t.Run(c.path, func(t *testing.T) { readerOperation(t, p, late, c.pattern) })
			}
		}
	}
}

// refuseObjectLinks makes every object link fail, as when the server's user
// may not hard-link a file it does not own, and lowers the cap on copies
// that take no free disk to one byte, until the test ends.
func refuseObjectLinks(t *testing.T) {
	t.Helper()
	linkObject = func(*os.File, string) error { return fs.ErrPermission }
	maxObjectCopyBytes = 1
	t.Cleanup(func() { linkObject, maxObjectCopyBytes = linkOpenFile, MaxSnapshotInputBytes })
}

// TestCheckoutReaderSharesNoFileWithTheCheckout reads a checkout with a
// pack and loose objects, and compares the reader's files with the
// checkout's.
func TestCheckoutReaderSharesNoFileWithTheCheckout(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	runCheckoutGit(t, checkout, "add", "new.txt")
	if err := e.writeSnapshotTreeOnce(t, readerRun, checkout); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	files := func(dir string) []os.FileInfo {
		var infos []os.FileInfo
		walkErr := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			info, infoErr := d.Info()
			infos = append(infos, info)
			return infoErr
		})
		if walkErr != nil {
			t.Fatal(walkErr)
		}
		return infos
	}
	reader := files(filepath.Join(store, checkoutReaderDir))
	if len(reader) == 0 {
		t.Fatal("the reader holds no file")
	}
	for _, own := range files(filepath.Join(checkout, ".git", "objects")) {
		for _, read := range reader {
			if os.SameFile(own, read) {
				t.Fatalf("the reader's %s is the checkout's %s", read.Name(), own.Name())
			}
		}
	}
	patch, err := e.RunPatch(t.Context(), readerRun, PatchRequest{})
	if err != nil || !strings.Contains(patch.Text, "+new") {
		t.Fatalf("RunPatch = %q, %v", patch.Text, err)
	}
}

func TestCheckoutReaderNamesTheFreeDiskWhenShort(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	refuseObjectLinks(t)
	free, err := disk.Free(checkout)
	if err != nil {
		t.Fatal(err)
	}
	e.vmReceiveReserved = int64(free)
	err = e.writeSnapshotTreeOnce(t, readerRun, checkout)
	if !errors.Is(err, ErrSnapshotStorageLimit) || !strings.Contains(err.Error(), "bytes free") {
		t.Fatalf("snapshot with no free disk = %v, want %v naming the free disk", err, ErrSnapshotStorageLimit)
	}
	e.vmReceiveReserved = 0
	if err = e.writeSnapshotTreeOnce(t, readerRun, checkout); err != nil {
		t.Fatalf("snapshot once the disk is free: %v", err)
	}
}

func TestCheckoutReaderFollowsARepack(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	readerSnapshot(t, e, checkout)
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	runCheckoutGit(t, checkout, "add", "new.txt")
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "new")
	runCheckoutGit(t, checkout, "repack", "-adq")
	readerSnapshot(t, e, checkout)
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	packs, err := filepath.Glob(filepath.Join(store, checkoutReaderDir, "objects", "pack", "*.pack"))
	if err != nil || len(packs) != 1 {
		t.Fatalf("the reader holds packs %v, %v, want the checkout's one", packs, err)
	}
	if _, err = e.RunPatch(t.Context(), readerRun, PatchRequest{}); err != nil {
		t.Fatalf("RunPatch: %v", err)
	}
}

func TestRemovalDropsTheCheckoutReader(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	readerSnapshot(t, e, checkout)
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.RemoveRunCheckout(t.Context(), readerRun); err != nil {
		t.Fatalf("RemoveRunCheckout: %v", err)
	}
	if _, err = os.Stat(filepath.Join(store, checkoutReaderDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the checkout reader outlived the checkout: %v", err)
	}
	if patch, patchErr := e.RunPatch(t.Context(), readerRun, PatchRequest{}); patchErr != nil || !patch.Recorded || !strings.Contains(patch.Text, "+new") {
		t.Fatalf("the recorded history after the removal = %q, recorded %v, %v", patch.Text, patch.Recorded, patchErr)
	}
}
