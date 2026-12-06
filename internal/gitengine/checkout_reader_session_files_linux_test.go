package gitengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// packDance makes the run's checkout list maxReaderPacks pack names it never
// listed before during each reader update, after the update has pruned, and
// puts every name it listed before back once the update ends, so the next
// prune keeps what the reader took for them.
type packDance struct {
	t      *testing.T
	e      *Engine
	packs  string
	kept   []string
	listed []string
	round  int
}

func newPackDance(t *testing.T, e *Engine, checkout string) *packDance {
	t.Helper()
	runCheckoutGit(t, checkout, "repack", "-adq")
	putFile(t, filepath.Join(checkout, "loose.txt"), "loose\n")
	runCheckoutGit(t, checkout, "add", "loose.txt")
	d := &packDance{t: t, e: e, packs: filepath.Join(checkout, ".git", "objects", "pack")}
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

// refresh brings the reader up to date once with the dance.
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
	_, err := refreshReader(d.t.Context(), d.e, checkout)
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

// readerFiles is how many files under the run's checkout reader this
// process has open.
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

// sessionAtLimit is the error of a session whose pins hold its limit.
var sessionAtLimit = "session " + string(readerRun) + " already holds " + strconv.Itoa(maxSessionFiles) + " files of its checkout's objects open, its limit"

// danceToLimit dances until the session's update is refused, or rounds
// updates, and checks the files the reader holds after each.
func danceToLimit(t *testing.T, e *Engine, checkout string, rounds int) {
	t.Helper()
	readerSnapshot(t, e, checkout)
	d := newPackDance(t, e, checkout)
	for range rounds {
		err := d.refresh(checkout)
		if n := readerFiles(t, e, readerRun); n > maxSessionFiles {
			t.Fatalf("after update %d the session holds %d files of its reader open, past its limit of %d (update: %v)", d.round, n, maxSessionFiles, err)
		}
		if err != nil {
			if !strings.Contains(err.Error(), sessionAtLimit) {
				t.Fatalf("update %d = %v, want %q", d.round, err, sessionAtLimit)
			}
			return
		}
	}
	t.Fatalf("%d updates of the dance were never refused at the session's limit", rounds)
}

func TestCheckoutReaderHoldsNoMoreThanItsSessionsLimit(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	danceToLimit(t, e, checkout, 12)
}

func TestSessionAtItsLimitLeavesOtherSessionsAlone(t *testing.T) {
	const bound = 20 * time.Second
	e, checkout := writeCheckout(t, readerWS, readerRun)
	other := domain.RunID("run-reader-other")
	otherCheckout, _, err := e.CreateRunCheckout(t.Context(), readerWS, other, "main", "other", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, otherCheckout, "repack", "-adq")
	putFile(t, filepath.Join(otherCheckout, "other.txt"), "other\n")
	readerSnapshot(t, e, checkout)
	d := newPackDance(t, e, checkout)
	var danced error
	for range maxHeldFiles / maxReaderPacks {
		if danced = d.refresh(checkout); danced != nil {
			break
		}
	}
	for _, c := range []struct {
		name string
		run  func(ctx context.Context) error
	}{
		{"snapshot", func(ctx context.Context) error {
			lock := e.snapshotLock(other)
			lock.Lock()
			defer lock.Unlock()
			_, runErr := e.writeSnapshotTreeLocked(ctx, other, otherCheckout)
			return runErr
		}},
		{"diff", func(ctx context.Context) error {
			_, runErr := e.RunPatch(ctx, other, PatchRequest{})
			return runErr
		}},
		{"evidence", func(ctx context.Context) error {
			_, runErr := e.CaptureEvidence(ctx, other, "packet-other")
			return runErr
		}},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), bound)
		err = c.run(ctx)
		cancel()
		if err != nil {
			t.Fatalf("the other session's %s: %v", c.name, err)
		}
	}
	if readerFiles(t, e, other) == 0 {
		t.Fatal("the other session's reader holds no file open")
	}
	if danced == nil || !strings.Contains(danced.Error(), sessionAtLimit) {
		t.Fatalf("the dancing session's update %d = %v, want %q", d.round, danced, sessionAtLimit)
	}
}

// TestSessionFilesGoBackWhenItsReaderGoes counts an ownership check's
// scratch against its session, then fills the session's limit and drops its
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
	if held.Load() <= reader {
		t.Errorf("the session counts %d held files with an ownership check open, its reader alone holds %d", held.Load(), reader)
	}
	release()
	_ = os.RemoveAll(scratch)
	if held.Load() != reader {
		t.Fatalf("the session counts %d held files after the ownership check, its reader holds %d", held.Load(), reader)
	}
	held.Add(maxSessionFiles - reader)
	_, _, err = e.ownObjectsScratch(t.Context(), readerRun, store, checkout, len(head))
	held.Add(reader - maxSessionFiles)
	if err == nil || !strings.Contains(err.Error(), sessionAtLimit) {
		t.Fatalf("an ownership check of the session at its limit = %v, want %q", err, sessionAtLimit)
	}
	danceToLimit(t, e, checkout, 12)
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
