package gitengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// packDance makes a run's checkout list maxReaderPacks pack names it never
// listed before during each reader update, after the update has pruned, and
// puts every name it listed before back once the update ends, so the next
// prune keeps what the reader took for them.
type packDance struct {
	t      *testing.T
	e      *Engine
	run    domain.RunID
	packs  string
	kept   []string
	listed []string
	round  int
}

func newPackDance(t *testing.T, e *Engine, run domain.RunID, checkout string) *packDance {
	t.Helper()
	runCheckoutGit(t, checkout, "repack", "-adq")
	if err := e.writeSnapshotTreeOnce(t, run, checkout); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(checkout, "loose.txt"), "loose\n")
	runCheckoutGit(t, checkout, "add", "loose.txt")
	d := &packDance{t: t, e: e, run: run, packs: filepath.Join(checkout, ".git", "objects", "pack")}
	held := t.TempDir()
	entries, err := os.ReadDir(d.packs)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "pack-") {
			continue
		}
		kept := filepath.Join(held, strings.TrimPrefix(filepath.Ext(name), "."))
		if err = os.Link(filepath.Join(d.packs, name), kept); err != nil {
			t.Fatal(err)
		}
		d.kept = append(d.kept, kept)
		if err = os.Remove(filepath.Join(d.packs, name)); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// refresh brings the run's reader up to date once with the dance.
func (d *packDance) refresh(checkout string) error {
	d.t.Helper()
	planted := false
	looseFolderOpened = func(string) {
		if planted {
			return
		}
		planted = true
		entries, err := os.ReadDir(d.packs)
		if err != nil {
			d.t.Error(err)
			return
		}
		for _, entry := range entries {
			_ = os.Remove(filepath.Join(d.packs, entry.Name()))
		}
		for i := range maxReaderPacks {
			base := fmt.Sprintf("pack-%040x", d.round*maxReaderPacks+i)
			d.link(base)
			d.listed = append(d.listed, base)
		}
	}
	defer func() { looseFolderOpened = nil }()
	locks := d.e.storeLocksOf(d.run)
	locks.alternates.Lock()
	_, err := d.e.checkoutReader(d.t.Context(), d.run, checkout)
	locks.alternates.Unlock()
	d.round++
	for _, base := range d.listed {
		if _, statErr := os.Lstat(filepath.Join(d.packs, base+".pack")); errors.Is(statErr, os.ErrNotExist) {
			d.link(base)
		}
	}
	return err
}

func (d *packDance) link(base string) {
	for _, kept := range d.kept {
		if err := os.Link(kept, filepath.Join(d.packs, base+"."+filepath.Base(kept))); err != nil {
			d.t.Error(err)
		}
	}
}

// readerFiles is how many files under run's checkout reader this process
// has open.
func readerFiles(t *testing.T, e *Engine, run domain.RunID) int {
	t.Helper()
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, fd := range fds {
		if path, readErr := os.Readlink("/proc/self/fd/" + fd.Name()); readErr == nil && strings.HasPrefix(path, filepath.Join(store, checkoutReaderDir)) {
			n++
		}
	}
	return n
}

// memberOperations runs a snapshot, a diff, an evidence capture and an
// ownership check of run, each within bound.
func memberOperations(t *testing.T, e *Engine, run domain.RunID, checkout string, bound time.Duration) {
	t.Helper()
	putFile(t, filepath.Join(checkout, "member.txt"), "member\n")
	for _, c := range []struct {
		name string
		run  func(ctx context.Context) error
	}{
		{"snapshot", func(ctx context.Context) error {
			lock := e.snapshotLock(run)
			lock.Lock()
			defer lock.Unlock()
			_, runErr := e.writeSnapshotTreeLocked(ctx, run, checkout)
			return runErr
		}},
		{"diff", func(ctx context.Context) error {
			_, runErr := e.RunPatch(ctx, run, PatchRequest{})
			return runErr
		}},
		{"evidence", func(ctx context.Context) error {
			_, runErr := e.CaptureEvidence(ctx, run, "packet-"+string(run))
			return runErr
		}},
		{"ownership check", func(ctx context.Context) error {
			store, runErr := e.snapshotStorePath(run)
			if runErr != nil {
				return runErr
			}
			head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
			held, runErr := e.sessionHolds(ctx, run, store, checkout, []string{head})
			if runErr == nil && !held[head] {
				runErr = fmt.Errorf("the session does not hold its HEAD %s", head)
			}
			return runErr
		}},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), bound)
		start := time.Now()
		err := c.run(ctx)
		cancel()
		if err != nil {
			t.Fatalf("%s of %s after %s: %v", c.name, run, time.Since(start).Round(time.Millisecond), err)
		}
	}
}

// TestSessionsAtTheirShareLeaveOtherMembersAlone has eight sessions, each
// with an extra repository, dance until each holds all it may, then runs
// another member's operations.
func TestSessionsAtTheirShareLeaveOtherMembersAlone(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	checkouts := map[domain.RunID]string{readerRun: checkout}
	sessions := []domain.RunID{readerRun}
	for i := 1; i <= 7; i++ {
		sessions = append(sessions, domain.RunID(fmt.Sprintf("run-reader-sub%d", i)))
	}
	for _, session := range sessions {
		for _, run := range []domain.RunID{session, domain.RepoKey(session, 1)} {
			if checkouts[run] != "" {
				continue
			}
			dir, _, err := e.CreateRunCheckout(t.Context(), readerWS, run, "main", string(run), "")
			if err != nil {
				t.Fatal(err)
			}
			checkouts[run] = dir
		}
	}
	for run, dir := range checkouts {
		d := newPackDance(t, e, run, dir)
		for range 3 {
			if err := d.refresh(dir); err != nil {
				t.Logf("update %d of %s: %v", d.round, run, err)
			}
		}
	}
	if n := e.heldFiles.Load(); n > int64(len(sessions)*maxSessionFiles) {
		t.Errorf("the server holds %d files for %d sessions, past their %d each", n, len(sessions), maxSessionFiles)
	}
	member := domain.RunID("run-member")
	memberCheckout, _, err := e.CreateRunCheckout(t.Context(), readerWS, member, "main", "member", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, memberCheckout, "repack", "-adq")
	memberOperations(t, e, member, memberCheckout, 20*time.Second)
	for _, session := range sessions {
		if n := readerFiles(t, e, session) + readerFiles(t, e, domain.RepoKey(session, 1)); n > maxSessionFiles {
			t.Errorf("%s and its extra repository hold %d files open, past their %d", session, n, maxSessionFiles)
		}
	}
}

// TestCheckoutReaderCopiesWhenTheServerHoldsItsLimit fills the server's
// count of held files before a session's first operations.
func TestCheckoutReaderCopiesWhenTheServerHoldsItsLimit(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	e.heldFiles.Store(maxHeldFiles)
	memberOperations(t, e, readerRun, checkout, 20*time.Second)
	if n := readerFiles(t, e, readerRun); n != 0 {
		t.Fatalf("the reader holds %d files open past the server's limit", n)
	}
	pack, _, _ := readerPack(t, checkout)
	mine, err := os.Stat(pack)
	if err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	copies, err := filepath.Glob(filepath.Join(store, checkoutReaderDir, "objects", "pack", "*.pack"))
	if err != nil || len(copies) == 0 {
		t.Fatalf("the reader has no pack: %v", err)
	}
	for _, path := range copies {
		if info, statErr := os.Stat(path); statErr != nil || os.SameFile(info, mine) {
			t.Fatalf("the reader's %s is the checkout's own pack: %v", path, statErr)
		}
	}
}

// TestACopiedPackLeavesALeaseNothingToHoldUp copies a session's pack, as a
// first update or as one after the reader's files were closed, takes a
// write lease on the checkout's pack and measures how long a diff and a
// snapshot take.
func TestACopiedPackLeavesALeaseNothingToHoldUp(t *testing.T) {
	for _, closed := range []bool{false, true} {
		t.Run(map[bool]string{false: "first update", true: "files closed"}[closed], func(t *testing.T) {
			copiedPackUnderLease(t, closed)
		})
	}
}

func copiedPackUnderLease(t *testing.T, closed bool) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	if closed {
		readerSnapshot(t, e, checkout)
		e.storeLocksOf(readerRun).readerPins.release()
	}
	e.heldFiles.Store(maxHeldFiles)
	putFile(t, filepath.Join(checkout, "first.txt"), "first\n")
	readerSnapshot(t, e, checkout)
	pack, _, _ := readerPack(t, checkout)
	if !takeLease(t, pack) {
		t.Fatal("no lease on the checkout's pack")
	}
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	ctx, cancel := context.WithTimeout(t.Context(), 2*leaseBound)
	defer cancel()
	start := time.Now()
	_, err := e.RunPatch(ctx, readerRun, PatchRequest{})
	if err == nil {
		err = e.writeSnapshotTreeOnce(t, readerRun, checkout)
	}
	if took := time.Since(start); took > leaseBound {
		t.Fatalf("a diff and a snapshot took %s with a lease on the checkout's pack: %v", took.Round(time.Millisecond), err)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// TestSessionFilesGoBackWhenItsReaderGoes has an ownership check share its
// reader's files, runs one with the session at its limit, and drops the
// reader.
func TestSessionFilesGoBackWhenItsReaderGoes(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	readerSnapshot(t, e, checkout)
	held := &e.storeLocksOf(readerRun).heldFiles
	reader := int64(readerFiles(t, e, readerRun))
	if reader == 0 || held.Load() != reader {
		t.Fatalf("the session counts %d held files, its reader holds %d", held.Load(), reader)
	}
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	scratch, release, err := e.ownObjectsScratch(t.Context(), readerRun, store, checkout, len(head))
	if err != nil {
		t.Fatal(err)
	}
	if held.Load() != reader || int64(readerFiles(t, e, readerRun)) != reader {
		t.Errorf("with an ownership check open the session counts %d held files and holds %d open, its reader alone %d", held.Load(), readerFiles(t, e, readerRun), reader)
	}
	release()
	_ = os.RemoveAll(scratch)
	if held.Load() != reader {
		t.Fatalf("the session counts %d held files after the ownership check, its reader holds %d", held.Load(), reader)
	}
	held.Add(maxSessionFiles - reader)
	holds, err := e.sessionHolds(t.Context(), readerRun, store, checkout, []string{head})
	if err != nil || !holds[head] {
		t.Fatalf("an ownership check of the session at its limit = %v, %v; want %s held", holds, err, head)
	}
	held.Add(reader - maxSessionFiles)
	if err = e.dropCheckoutReader(t.Context(), readerRun, store); err != nil {
		t.Fatal(err)
	}
	if n := readerFiles(t, e, readerRun); n != 0 {
		t.Fatalf("%d files of the dropped reader are still open", n)
	}
	if held.Load() != 0 || e.heldFiles.Load() != 0 {
		t.Fatalf("after the drop the session counts %d held files and the server %d", held.Load(), e.heldFiles.Load())
	}
}

// plantPacks gives checkout's one pack n names in all.
func plantPacks(t *testing.T, checkout string, n int) {
	t.Helper()
	runCheckoutGit(t, checkout, "repack", "-adq")
	pack, _, dir := readerPack(t, checkout)
	base := strings.TrimSuffix(filepath.Base(pack), ".pack")
	files, err := filepath.Glob(filepath.Join(dir, base+".*"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < n; i++ {
		for _, file := range files {
			if err = os.Link(file, filepath.Join(dir, fmt.Sprintf("pack-%040x", i)+filepath.Ext(file))); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// ownershipCopies runs an ownership check's setup for run within bound and
// returns how many files its scratch copied.
func ownershipCopies(t *testing.T, e *Engine, run domain.RunID, checkout string, bound time.Duration) int {
	t.Helper()
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	ctx, cancel := context.WithTimeout(t.Context(), bound)
	defer cancel()
	start := time.Now()
	scratch, release, err := e.ownObjectsScratch(ctx, run, store, checkout, len(head))
	if err != nil {
		t.Fatalf("an ownership check after %s: %v", time.Since(start).Round(time.Millisecond), err)
	}
	defer func() { release(); _ = os.RemoveAll(scratch) }()
	copies, err := os.ReadDir(filepath.Join(scratch, "copies"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return len(copies)
}

func TestOwnershipChecksOfASessionWithManyPacksCopyNothing(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	plantPacks(t, checkout, 30)
	readerSnapshot(t, e, checkout)
	for i := range 2 {
		if n := ownershipCopies(t, e, readerRun, checkout, 20*time.Second); n != 0 {
			t.Fatalf("ownership check %d copied %d files", i+1, n)
		}
	}
}

func TestOwnershipChecksWithTheServerFullCopyNothing(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	runCheckoutGit(t, checkout, "repack", "-adq")
	readerSnapshot(t, e, checkout)
	if readerFiles(t, e, readerRun) == 0 {
		t.Fatal("the reader holds no file open")
	}
	full := maxHeldFiles - e.heldFiles.Load()
	e.heldFiles.Add(full)
	defer e.heldFiles.Add(-full)
	for i := range 2 {
		if n := ownershipCopies(t, e, readerRun, checkout, 20*time.Second); n != 0 {
			t.Fatalf("ownership check %d copied %d files", i+1, n)
		}
	}
}
