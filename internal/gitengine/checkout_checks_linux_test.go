package gitengine

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1" //nolint:gosec // git names sha1 objects by their SHA-1.
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

// checkedCheckout is readerRun's checkout of a base holding file.txt
// ("one\ntwo\n") and dir/inner.txt ("inner\n").
func checkedCheckout(t *testing.T) (*Engine, string) {
	t.Helper()
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, readerWS)
	repo, err := e.repoPath(readerWS)
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	gitFileTest(t, work, "clone", "-q", "--branch", "main", repo, ".")
	putFile(t, filepath.Join(work, "dir", "inner.txt"), "inner\n")
	gitFileTest(t, work, "add", "-A")
	gitFileTest(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-q", "-m", "dir")
	gitFileTest(t, work, "push", "-q", repo, "HEAD:main")
	checkout, _, err := e.CreateRunCheckout(t.Context(), readerWS, readerRun, "main", "write", "")
	if err != nil {
		t.Fatal(err)
	}
	return e, checkout
}

// madeUpObject writes into a new repository a blob of made-up lines, and
// for a tree, a tree naming it made-up.txt, and returns the repository, the
// object and the blob.
func madeUpObject(t *testing.T, kind string) (other, id, blob string) {
	t.Helper()
	other = t.TempDir()
	runCheckoutGit(t, other, "init", "-q")
	putFile(t, filepath.Join(other, "made-up.txt"), strings.Repeat("made-up line\n", 4))
	blob = runCheckoutGit(t, other, "hash-object", "-w", "made-up.txt")
	if kind == "blob" {
		return other, blob, blob
	}
	runCheckoutGit(t, other, "add", "made-up.txt")
	return other, runCheckoutGit(t, other, "write-tree"), blob
}

// looseOnly moves every object of the checkout out of its packs into loose
// files.
func looseOnly(t *testing.T, checkout string) {
	t.Helper()
	dir := filepath.Join(checkout, ".git", "objects", "pack")
	packs, err := filepath.Glob(filepath.Join(dir, "*.pack"))
	if err != nil {
		t.Fatal(err)
	}
	for _, pack := range packs {
		data, readErr := os.ReadFile(pack)
		if readErr != nil {
			t.Fatal(readErr)
		}
		for _, ext := range []string{".pack", ".idx", ".rev", ".bitmap"} {
			if err = os.Remove(strings.TrimSuffix(pack, ".pack") + ext); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("git", "-C", checkout, "unpack-objects", "-q")
		cmd.Stdin = bytes.NewReader(data)
		if out, runErr := cmd.CombinedOutput(); runErr != nil {
			t.Fatalf("unpack-objects: %v: %s", runErr, out)
		}
	}
}

// looseUnder puts object, a loose object of other, in the checkout's
// objects in place of id.
func looseUnder(t *testing.T, checkout, other, object, id string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(other, ".git", "objects", object[:2], object[2:]))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(checkout, ".git", "objects", id[:2], id[2:])
	if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0o444); err != nil {
		t.Fatal(err)
	}
}

// packUnder puts into the checkout, newest of its packs, a pack of the
// objects of other that names lists, whose index lists each under its
// value.
func packUnder(t *testing.T, checkout, other string, names map[string]string) {
	t.Helper()
	objects := slices.Sorted(func(yield func(string) bool) {
		for id := range names {
			if !yield(id) {
				return
			}
		}
	})
	cmd := exec.Command("git", "-C", other, "pack-objects", "-q", filepath.Join(other, "made-up"))
	cmd.Stdin = strings.NewReader(strings.Join(objects, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("pack-objects: %v", err)
	}
	base := filepath.Join(other, "made-up-"+strings.TrimSpace(string(out)))
	data, err := os.ReadFile(base + ".pack")
	if err != nil {
		t.Fatal(err)
	}
	index, err := os.ReadFile(base + ".idx")
	if err != nil {
		t.Fatal(err)
	}
	// A version 2 index: header, fan-out, ids, CRCs, offsets, checksums.
	n := len(objects)
	type entry struct{ id, crc, offset []byte }
	entries := make([]entry, n)
	for i := range n {
		id := hex.EncodeToString(index[1032+20*i : 1052+20*i])
		listed, decodeErr := hex.DecodeString(names[id])
		if decodeErr != nil {
			t.Fatal(decodeErr)
		}
		entries[i] = entry{listed, slices.Clone(index[1032+20*n+4*i:][:4]), slices.Clone(index[1032+24*n+4*i:][:4])}
	}
	slices.SortFunc(entries, func(a, b entry) int { return bytes.Compare(a.id, b.id) })
	for i := range 256 {
		count := 0
		for _, entry := range entries {
			if int(entry.id[0]) <= i {
				count++
			}
		}
		binary.BigEndian.PutUint32(index[8+4*i:], uint32(count)) //nolint:gosec // a handful of entries.
	}
	for i, entry := range entries {
		copy(index[1032+20*i:], entry.id)
		copy(index[1032+20*n+4*i:], entry.crc)
		copy(index[1032+24*n+4*i:], entry.offset)
	}
	sum := sha1.Sum(index[:len(index)-20]) //nolint:gosec // the index's own checksum.
	copy(index[len(index)-20:], sum[:])
	pack := filepath.Join(checkout, ".git", "objects", "pack", "pack-"+strings.Repeat("ab", 20))
	for ext, content := range map[string][]byte{".pack": data, ".idx": index} {
		if err = os.WriteFile(pack+ext, content, 0o444); err != nil {
			t.Fatal(err)
		}
		readerFuture(t, pack+ext, time.Hour)
	}
}

// historyViews are what a member sees of readerRun's change: the live
// diff, the stats and the range patch between two snapshots, taken before
// and after change edits the checkout. Each is "" with the read's error.
type historyViews struct {
	patch, stats, rangePatch string
	errs                     []error
}

func snapshotTree(t *testing.T, e *Engine, checkout string) (string, error) {
	t.Helper()
	lock := e.snapshotLock(readerRun)
	lock.Lock()
	defer lock.Unlock()
	return e.writeSnapshotTreeLocked(t.Context(), readerRun, checkout)
}

func readHistory(t *testing.T, e *Engine, checkout string, change func()) historyViews {
	t.Helper()
	var v historyViews
	before, beforeErr := snapshotTree(t, e, checkout)
	change()
	after, afterErr := snapshotTree(t, e, checkout)
	if err := errors.Join(beforeErr, afterErr); err != nil {
		v.errs = append(v.errs, err)
	} else if patch, err := e.RunPatch(t.Context(), readerRun, PatchRequest{From: before, To: after}); err != nil {
		v.errs = append(v.errs, err)
	} else {
		v.rangePatch = patch.Text
	}
	if patch, err := e.RunPatch(t.Context(), readerRun, PatchRequest{}); err != nil {
		v.errs = append(v.errs, err)
	} else {
		v.patch = patch.Text
	}
	meta, err := e.readRunMeta(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	if files, _, statsErr := e.diffStats(t.Context(), readerRun, checkout, meta.Base); statsErr != nil {
		v.errs = append(v.errs, statsErr)
	} else {
		v.stats = statsText(files)
	}
	return v
}

func statsText(files []events.FileDiffStat) string {
	var b strings.Builder
	for _, f := range files {
		fmt.Fprintf(&b, "%s +%d -%d\n", f.Path, f.Additions, f.Deletions)
	}
	return b.String()
}

// requireTrueChange fails unless each view a read returned shows the change
// as want has it: its stats, and lines its patches hold, none of them made
// up.
func requireTrueChange(t *testing.T, v historyViews, stats string, lines ...string) {
	t.Helper()
	for name, text := range map[string]string{"live diff": v.patch, "range patch": v.rangePatch, "stats": v.stats} {
		if text == "" {
			continue
		}
		if strings.Contains(text, "made-up") {
			t.Errorf("the %s shows made-up content:\n%s", name, text)
		}
		if name == "stats" {
			if text != stats {
				t.Errorf("the stats are\n%s, want\n%s", text, stats)
			}
			continue
		}
		for _, line := range lines {
			if !strings.Contains(text, "\n"+line+"\n") {
				t.Errorf("the %s lacks %q:\n%s", name, line, text)
			}
		}
	}
}

// TestHistoryReadsTheBaseByItsContent puts other content in the checkout
// under the id of a blob or a subtree of the session's base, as a loose
// object or in a pack, then changes the file there.
func TestHistoryReadsTheBaseByItsContent(t *testing.T) {
	for _, c := range []struct {
		kind, path, edit, stats string
		lines                   []string
	}{
		{"blob", "file.txt", "one\nthree\n", "file.txt +1 -1\n", []string{"-two", "+three"}},
		{"tree", "dir", "inner changed\n", "dir/inner.txt +1 -1\n", []string{"-inner", "+inner changed"}},
	} {
		for _, packed := range []bool{false, true} {
			t.Run(c.kind+map[bool]string{false: " loose", true: " packed"}[packed], func(t *testing.T) {
				e, checkout := checkedCheckout(t)
				id := runCheckoutGit(t, checkout, "rev-parse", "HEAD:"+c.path)
				other, object, blob := madeUpObject(t, c.kind)
				if packed {
					names := map[string]string{object: id}
					if object != blob {
						names[blob] = blob
					}
					packUnder(t, checkout, other, names)
				} else {
					looseOnly(t, checkout)
					if object != blob {
						looseUnder(t, checkout, other, blob, blob)
					}
					looseUnder(t, checkout, other, object, id)
				}
				edited := c.path
				if c.kind == "tree" {
					edited = filepath.Join(c.path, "inner.txt")
				}
				v := readHistory(t, e, checkout, func() { putFile(t, filepath.Join(checkout, edited), c.edit) })
				requireTrueChange(t, v, c.stats, c.lines...)
				if !packed && len(v.errs) == 0 {
					t.Fatal("every read succeeded with the base's object replaced")
				}
				t.Logf("reads that failed: %v", v.errs)
			})
		}
	}
}

// TestHistoryReadsTheSessionsNewFileByItsContent puts other content in the
// checkout under the id of a file the session writes and never adds.
func TestHistoryReadsTheSessionsNewFileByItsContent(t *testing.T) {
	e, checkout := checkedCheckout(t)
	content := "the session's own new line\n"
	hash := exec.Command("git", "hash-object", "--stdin")
	hash.Stdin = strings.NewReader(content)
	out, err := hash.Output()
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(string(out))
	other, object, _ := madeUpObject(t, "blob")
	looseUnder(t, checkout, other, object, id)
	v := readHistory(t, e, checkout, func() { putFile(t, filepath.Join(checkout, "new.txt"), content) })
	requireTrueChange(t, v, "new.txt +1 -0\n", "+the session's own new line")
	if len(v.errs) == 0 {
		t.Fatal("every read succeeded with the new file's object replaced")
	}
}

// TestHistoryTakesNoIndexFromTheCheckout puts in the checkout a pack that
// holds the session's own new file, which a read looks up first, and other
// content its index lists under the id of the base's file.txt.
func TestHistoryTakesNoIndexFromTheCheckout(t *testing.T) {
	e, checkout := checkedCheckout(t)
	base := runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt")
	other, object, _ := madeUpObject(t, "blob")
	putFile(t, filepath.Join(other, "own.txt"), "own\n")
	own := runCheckoutGit(t, other, "hash-object", "-w", "own.txt")
	v := readHistory(t, e, checkout, func() {
		putFile(t, filepath.Join(checkout, "own.txt"), "own\n")
		putFile(t, filepath.Join(checkout, "file.txt"), "one\nthree\n")
		runCheckoutGit(t, checkout, "add", "-A")
		runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "-q", "-m", "own")...)
		packUnder(t, checkout, other, map[string]string{own: own, object: base})
	})
	requireTrueChange(t, v, "file.txt +1 -1\nown.txt +1 -0\n", "-two", "+three", "+own")
	if len(v.errs) > 0 {
		t.Fatalf("reads failed: %v", v.errs)
	}
}

// countIndexPacks runs e's git through a wrapper that counts the index-pack
// runs of pack checks, and returns the count.
func countIndexPacks(t *testing.T, e *Engine) func() int {
	t.Helper()
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf("case \"$*\" in *index-pack*--max-input-size*) echo >> %s;; esac", q(runs)))
	return func() int {
		data, err := os.ReadFile(runs)
		if errors.Is(err, os.ErrNotExist) {
			return 0
		} else if err != nil {
			t.Fatal(err)
		}
		return bytes.Count(data, []byte("\n"))
	}
}

// newPack commits a made-up file of size random bytes and packs the
// checkout's loose objects into a new pack.
func newPack(t *testing.T, checkout string, size int) {
	t.Helper()
	randomFile(t, filepath.Join(checkout, "big.bin"), size)
	runCheckoutGit(t, checkout, "add", "big.bin")
	runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "-q", "-m", "big")...)
	runCheckoutGit(t, checkout, "repack", "-dq")
}

func copyWorkspacePack(t *testing.T, e *Engine, checkout string) string {
	t.Helper()
	repo, err := e.repoPath(readerWS)
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "repack", "-adq")
	packs, err := filepath.Glob(filepath.Join(repo, "objects", "pack", "pack-*.pack"))
	if err != nil || len(packs) != 1 {
		t.Fatalf("the workspace repository holds packs %v, %v", packs, err)
	}
	looseOnly(t, checkout)
	for _, ext := range []string{".pack", ".idx"} {
		readerCopy(t, strings.TrimSuffix(packs[0], ".pack")+ext, filepath.Join(checkout, ".git", "objects", "pack", strings.TrimSuffix(filepath.Base(packs[0]), ".pack")+ext))
	}
	return packs[0]
}

// TestCheckoutReaderTakesAPackTheWorkspaceHoldsFromTheWorkspace gives the
// checkout a copy of the workspace repository's pack.
func TestCheckoutReaderTakesAPackTheWorkspaceHoldsFromTheWorkspace(t *testing.T) {
	e, checkout := checkedCheckout(t)
	pack := copyWorkspacePack(t, e, checkout)
	runs := countIndexPacks(t, e)
	dst, err := refreshReader(t.Context(), e, checkout)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if n := runs(); n != 0 {
		t.Fatalf("index-pack ran %d times for a pack the workspace repository holds", n)
	}
	repoInfo, err := os.Stat(pack)
	if err != nil {
		t.Fatal(err)
	}
	readerInfo, err := os.Stat(filepath.Join(dst, "pack", filepath.Base(pack)))
	if err != nil || !os.SameFile(repoInfo, readerInfo) {
		t.Fatalf("the reader's pack is not the workspace repository's: %v", err)
	}
	if _, err = e.RunPatch(t.Context(), readerRun, PatchRequest{}); err != nil {
		t.Fatalf("RunPatch: %v", err)
	}
}

// holdCheckTurns takes every turn to check a pack until the test ends or
// release runs.
func holdCheckTurns(t *testing.T, e *Engine) (release func()) {
	t.Helper()
	holders := make([]*objectCheck, maxObjectChecks)
	for i := range holders {
		holders[i] = e.objectCheckOf(domain.RunID(fmt.Sprintf("run-holder-%d", i)))
		if err := e.checkTurns.take(t.Context(), holders[i]); err != nil {
			t.Fatal(err)
		}
	}
	released := false
	release = func() {
		if !released {
			released = true
			for _, c := range holders {
				e.checkTurns.release(c)
			}
		}
	}
	t.Cleanup(release)
	return release
}

// TestReadsWhileAPackIsCheckedSaySo reads a session whose new pack waits
// for its turn to be checked, then once it had it.
func TestReadsWhileAPackIsCheckedSaySo(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	newPack(t, checkout, 1<<10)
	release := holdCheckTurns(t, e)
	start := time.Now()
	_, err := e.RunPatch(t.Context(), readerRun, PatchRequest{})
	if !errors.Is(err, ErrObjectsChecking) {
		t.Fatalf("RunPatch while the pack waits = %v, want %v", err, ErrObjectsChecking)
	}
	if took := time.Since(start); took > checkWait+2*time.Second {
		t.Fatalf("RunPatch waited %s", took)
	}
	release()
	for range 100 {
		patch, patchErr := e.RunPatch(t.Context(), readerRun, PatchRequest{})
		if patchErr == nil {
			if !strings.Contains(patch.Text, "big.bin") {
				t.Fatalf("RunPatch once checked = %q", patch.Text)
			}
			return
		}
		if err = patchErr; !errors.Is(err, ErrObjectsChecking) {
			t.Fatalf("RunPatch once the check had its turn: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("RunPatch never saw the check end: %v", err)
}

// TestARefreshUnderTheEngineLocksChecksNothingItself refreshes the reader
// as evidence capture and checkout removal do, holding the engine locks,
// with a loose object nothing has checked, and then with a pack check
// waiting for its turn.
func TestARefreshUnderTheEngineLocksChecksNothingItself(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	store, storeErr := e.snapshotStorePath(readerRun)
	if storeErr != nil {
		t.Fatal(storeErr)
	}
	refresh := func(ctx context.Context) (time.Duration, error) {
		start := time.Now()
		_, scratchErr := e.scratchObjects(ctx, store, checkout, readerRun)
		return time.Since(start), scratchErr
	}
	locked := underEngineLocks(t.Context())
	putFile(t, filepath.Join(checkout, "loose.txt"), "loose\n")
	runCheckoutGit(t, checkout, "hash-object", "-w", "loose.txt")
	if took, err := refresh(locked); !errors.Is(err, ErrObjectsChecking) || took > time.Second {
		t.Fatalf("locked refresh with an unchecked loose object = %v after %s, want %v at once", err, took, ErrObjectsChecking)
	}
	if _, err := refresh(t.Context()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if _, err := refresh(locked); err != nil {
		t.Fatalf("locked refresh once checked: %v", err)
	}

	newPack(t, checkout, 1<<10)
	release := holdCheckTurns(t, e)
	if took, err := refresh(locked); !errors.Is(err, ErrObjectsChecking) || took > time.Second {
		t.Fatalf("locked refresh while the pack waits = %v after %s, want %v at once", err, took, ErrObjectsChecking)
	}
	release()
	var err error
	for range 100 {
		if _, err = refresh(t.Context()); !errors.Is(err, ErrObjectsChecking) {
			break
		}
	}
	if err != nil {
		t.Fatalf("refresh once the check had its turn: %v", err)
	}
	if _, err = refresh(locked); err != nil {
		t.Fatalf("locked refresh once the pack passed: %v", err)
	}
}

// watchDiffs starts readerRun's diff watch, publishing to a bus of its
// own, and returns until, which reads its run.diff events until done says
// the newest is the one wanted, failing on any that check refuses.
func watchDiffs(t *testing.T, e *Engine) (until func(what string, check, done func(events.RunDiffPayload) bool)) {
	t.Helper()
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e.cfg.Bus = bus
	e.cfg.QuietPeriod, e.cfg.MinInterval = 50*time.Millisecond, 100*time.Millisecond
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunDiff}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	if err = e.StartDiffWatch(t.Context(), readerWS, readerRun); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.StopDiffWatch(readerRun) })
	return func(what string, check, done func(events.RunDiffPayload) bool) {
		t.Helper()
		timeout := time.After(30 * time.Second)
		for {
			select {
			case ev := <-sub.Events():
				p := ev.Payload.(events.RunDiffPayload)
				if !check(p) {
					t.Fatalf("%s: run.diff %+v", what, p)
				}
				if done(p) {
					return
				}
			case <-timeout:
				t.Fatalf("%s: no such run.diff in 30s", what)
			}
		}
	}
}

func holds(p events.RunDiffPayload, path string) bool {
	return slices.ContainsFunc(p.Files, func(f events.FileDiffStat) bool { return f.Path == path })
}

// TestADiffWatchShowsNoDiffOlderThanTheLastCheck has a watched session
// repack again and again, with no grace for a check. While a check waits
// for its turn, the newest run.diff says the diff is not current; once it
// ends, the newest is a diff holding that round's file.
func TestADiffWatchShowsNoDiffOlderThanTheLastCheck(t *testing.T) {
	saved := checkGrace
	checkGrace = 0
	t.Cleanup(func() { checkGrace = saved })
	e, checkout := checkedCheckout(t)
	until := watchDiffs(t, e)
	any := func(events.RunDiffPayload) bool { return true }
	putFile(t, filepath.Join(checkout, "first.txt"), "first\n")
	until("first change", any, func(p events.RunDiffPayload) bool { return p.NotCurrent == nil && holds(p, "first.txt") })
	for round := range 3 {
		name := fmt.Sprintf("big-%d.bin", round)
		release := holdCheckTurns(t, e)
		randomFile(t, filepath.Join(checkout, name), 1<<10)
		runCheckoutGit(t, checkout, "add", name)
		runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "-q", "-m", name)...)
		runCheckoutGit(t, checkout, "repack", "-adq")
		until(name+" while its pack waits",
			func(p events.RunDiffPayload) bool { return p.NotCurrent != nil || !holds(p, name) },
			func(p events.RunDiffPayload) bool {
				return p.NotCurrent != nil && strings.Contains(p.NotCurrent.Error, ErrObjectsChecking.Error())
			})
		release()
		until(name+" once its pack passed",
			func(p events.RunDiffPayload) bool { return p.NotCurrent != nil || holds(p, name) },
			func(p events.RunDiffPayload) bool { return p.NotCurrent == nil && holds(p, name) })
	}
}

// A VM starts setup before the diff reader can check its first pack. A
// reconnect must not put the same wait back on the server's watch stream.
func TestVMWatchStartsBeforeTheFirstPackCheckFinishes(t *testing.T) {
	e, checkout := checkedCheckout(t)
	relay := &snapshotRelay{diffs: make(chan events.RunDiffPayload, 8)}
	e.cfg.Relay = relay
	e.cfg.QuietPeriod, e.cfg.MinInterval = 50*time.Millisecond, 100*time.Millisecond
	newPack(t, checkout, 1<<10)
	release := holdCheckTurns(t, e)
	defer e.stopDiffWatch(readerRun, false)
	defer release()
	start := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		began := time.Now()
		if err := e.WatchCheckout(ctx, readerWS, readerRun); err != nil {
			t.Fatal(err)
		}
		took := time.Since(began)
		t.Logf("guest watch ready with pack check held: %s", took)
		if took >= time.Second {
			t.Fatal("guest setup waited for the pack check")
		}
	}
	start()
	check := e.objectCheckOf(readerRun)
	waitFor(t, func() bool {
		e.checkTurns.mu.Lock()
		defer e.checkTurns.mu.Unlock()
		return check.place != nil
	})
	start()
	written := time.Now()
	putFile(t, filepath.Join(checkout, "dir", "inner.txt"), "written during setup\n")
	want := runCheckoutGit(t, checkout, "hash-object", "dir/inner.txt")
	select {
	case p := <-relay.diffs:
		t.Fatalf("published before checking the pack: %+v", p)
	default:
	}
	release()
	checkDiff := func(want string) {
		t.Helper()
		select {
		case p := <-relay.diffs:
			if p.NotCurrent != nil || p.Tree == "" || p.Head != runCheckoutGit(t, checkout, "rev-parse", "HEAD") {
				t.Fatalf("snapshot = %+v", p)
			}
			if got := runCheckoutGit(t, checkout+snapshotStoreSuffix, "rev-parse", p.Tree+":dir/inner.txt"); got != want {
				t.Fatalf("snapshot missed an edit: blob %s, want %s", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no diff for the edit")
		}
	}
	checkDiff(want)
	waitFor(t, func() bool {
		changed, ok := e.LastFileChange(readerRun)
		return ok && !changed.Before(written)
	})
	putFile(t, filepath.Join(checkout, "dir", "inner.txt"), "edited after setup\n")
	checkDiff(runCheckoutGit(t, checkout, "hash-object", "dir/inner.txt"))
}

// TestADiffWatchWaitsOutAShortCheck has a pack's check outlast the 5 seconds
// a read waits for it, on the server's disk and in a VM: the watch says
// nothing until the check ends, then sends the diff.
func TestADiffWatchWaitsOutAShortCheck(t *testing.T) {
	t.Run("server", func(t *testing.T) {
		e, checkout := checkedCheckout(t)
		until := watchDiffs(t, e)
		time.AfterFunc(checkWait+2*time.Second, holdCheckTurns(t, e))
		newPack(t, checkout, 1<<10)
		putFile(t, filepath.Join(checkout, "after.txt"), "after\n")
		until("a change behind a check of 7 seconds",
			func(p events.RunDiffPayload) bool { return p.NotCurrent == nil && p.SnapshotError == "" },
			func(p events.RunDiffPayload) bool { return holds(p, "after.txt") && p.Tree != "" })
	})
	t.Run("vm", func(t *testing.T) {
		e, checkout := checkedCheckout(t)
		relay := &snapshotRelay{diffs: make(chan events.RunDiffPayload, 8)}
		e.cfg.Relay = relay
		e.cfg.QuietPeriod, e.cfg.MinInterval = 50*time.Millisecond, 100*time.Millisecond
		time.AfterFunc(checkWait+2*time.Second, holdCheckTurns(t, e))
		newPack(t, checkout, 1<<10)
		putFile(t, filepath.Join(checkout, "after.txt"), "after\n")
		if err := e.WatchCheckout(t.Context(), readerWS, readerRun); err != nil {
			t.Fatal(err)
		}
		defer e.stopDiffWatch(readerRun, false)
		select {
		case p := <-relay.diffs:
			if p.NotCurrent != nil || p.Tree == "" {
				t.Fatalf("behind a check of 7 seconds the VM's watch sent %+v, want only a tree", p)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("no snapshot in 30s")
		}
	})
}

// TestAShallowFetchPackIsChecked fetches, one commit deep and as a pack,
// a main two commits ahead into the checkout: its diff reads and the
// checkout's removal finishes.
func TestAShallowFetchPackIsChecked(t *testing.T) {
	e, checkout := checkedCheckout(t)
	repo, err := e.repoPath(readerWS)
	if err != nil {
		t.Fatal(err)
	}
	ahead := t.TempDir()
	gitFileTest(t, ahead, "clone", "-q", "--branch", "main", repo, ".")
	for _, name := range []string{"ahead-1.txt", "ahead-2.txt"} {
		putFile(t, filepath.Join(ahead, name), name+"\n")
		gitFileTest(t, ahead, "add", name)
		gitFileTest(t, ahead, append(strings.Fields(testAuthor), "commit", "-q", "-m", name)...)
	}
	runCheckoutGit(t, checkout, "-c", "fetch.unpackLimit=1", "fetch", "-q", "--depth=1", "file://"+ahead, "main")
	if _, statErr := os.Stat(filepath.Join(checkout, ".git", "shallow")); statErr != nil {
		t.Fatalf("the fetch left no shallow list: %v", statErr)
	}
	runCheckoutGit(t, checkout, "checkout", "-q", "FETCH_HEAD", "--", "ahead-2.txt")
	var patch Patch
	for range 100 {
		if patch, err = e.RunPatch(t.Context(), readerRun, PatchRequest{}); !errors.Is(err, ErrObjectsChecking) {
			break
		}
	}
	if err != nil || !strings.Contains(patch.Text, "ahead-2.txt") {
		t.Fatalf("RunPatch = %q, %v", patch.Text, err)
	}
	if err = e.RemoveRunCheckout(t.Context(), readerRun); err != nil {
		t.Fatalf("RemoveRunCheckout: %v", err)
	}
}

// checkedGit runs git on readerRun's checkout once its objects are checked.
func checkedGit(t *testing.T, e *Engine, checkout string, args ...string) (string, error) {
	t.Helper()
	for {
		out, err := e.gitCheckout(t.Context(), readerRun, checkout, args...)
		if !errors.Is(err, ErrObjectsChecking) {
			return out, err
		}
	}
}

// aheadOfMain is a clone of readerWS's repository whose main is two
// commits ahead, served with object filters, and its main.
func aheadOfMain(t *testing.T, e *Engine) (dir, main string) {
	t.Helper()
	repo, err := e.repoPath(readerWS)
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	gitFileTest(t, dir, "clone", "-q", "--branch", "main", repo, ".")
	gitFileTest(t, dir, "config", "uploadpack.allowFilter", "true")
	for _, name := range []string{"ahead-1.txt", "ahead-2.txt"} {
		putFile(t, filepath.Join(dir, name), name+"\n")
		gitFileTest(t, dir, "add", name)
		gitFileTest(t, dir, append(strings.Fields(testAuthor), "commit", "-q", "-m", name)...)
	}
	return dir, runCheckoutGit(t, dir, "rev-parse", "HEAD")
}

// TestAFilteredFetchPackIsChecked fetches main without its blobs, as a
// pack, into the checkout: the pack's commits read through the checkout
// reader.
func TestAFilteredFetchPackIsChecked(t *testing.T) {
	e, checkout := checkedCheckout(t)
	ahead, main := aheadOfMain(t, e)
	runCheckoutGit(t, checkout, "remote", "add", "ahead", "file://"+ahead)
	runCheckoutGit(t, checkout, "-c", "fetch.unpackLimit=1", "fetch", "-q", "--filter=blob:none", "ahead", "main")
	if kind, err := checkedGit(t, e, checkout, "cat-file", "-t", main); err != nil || kind != "commit" {
		t.Fatalf("cat-file -t %s = %q, %v", main, kind, err)
	}
}

// TestAPartialClonePackIsChecked puts the pack of a clone made without
// blobs into the checkout: its commits read through the checkout reader.
func TestAPartialClonePackIsChecked(t *testing.T) {
	e, checkout := checkedCheckout(t)
	ahead, main := aheadOfMain(t, e)
	partial := filepath.Join(t.TempDir(), "partial")
	gitFileTest(t, filepath.Dir(partial), "clone", "-q", "--no-checkout", "--filter=blob:none", "file://"+ahead, partial)
	packs, err := filepath.Glob(filepath.Join(partial, ".git", "objects", "pack", "pack-*.pack"))
	if err != nil || len(packs) != 1 {
		t.Fatalf("the partial clone's packs: %v, %v", packs, err)
	}
	base := strings.TrimSuffix(packs[0], ".pack")
	for _, ext := range []string{".pack", ".idx"} {
		data, readErr := os.ReadFile(base + ext)
		if readErr != nil {
			t.Fatal(readErr)
		}
		putFile(t, filepath.Join(checkout, ".git", "objects", "pack", filepath.Base(base)+ext), string(data))
	}
	if kind, err := checkedGit(t, e, checkout, "cat-file", "-t", main); err != nil || kind != "commit" {
		t.Fatalf("cat-file -t %s = %q, %v", main, kind, err)
	}
}

// TestAPackLinkingToAnObjectNobodyHasIsTaken puts into the checkout a
// commit and its tree, as a pack, without the tree's blob, which no store
// holds, and has the checkout's index name that blob.
func TestAPackLinkingToAnObjectNobodyHasIsTaken(t *testing.T) {
	e, checkout := checkedCheckout(t)
	until := watchDiffs(t, e)
	any := func(events.RunDiffPayload) bool { return true }
	putFile(t, filepath.Join(checkout, "seen.txt"), "seen\n")
	until("first change", any, func(p events.RunDiffPayload) bool { return p.NotCurrent == nil && holds(p, "seen.txt") })

	other := t.TempDir()
	runCheckoutGit(t, other, "init", "-q")
	putFile(t, filepath.Join(other, "gone.txt"), "held by no store\n")
	runCheckoutGit(t, other, "add", "gone.txt")
	runCheckoutGit(t, other, append(strings.Fields(testAuthor), "commit", "-q", "-m", "gone")...)
	commit, tree := runCheckoutGit(t, other, "rev-parse", "HEAD"), runCheckoutGit(t, other, "rev-parse", "HEAD^{tree}")
	blob := runCheckoutGit(t, other, "rev-parse", "HEAD:gone.txt")
	pack := exec.Command("git", "-C", other, "pack-objects", "-q", filepath.Join(checkout, ".git", "objects", "pack", "pack"))
	pack.Stdin = strings.NewReader(commit + "\n" + tree + "\n")
	if out, err := pack.CombinedOutput(); err != nil {
		t.Fatalf("git pack-objects: %v: %s", err, out)
	}
	if listing, err := checkedGit(t, e, checkout, "cat-file", "-p", tree); err != nil || !strings.Contains(listing, blob) {
		t.Fatalf("cat-file -p %s = %q, %v", tree, listing, err)
	}
	if patch, err := e.RunPatch(t.Context(), readerRun, PatchRequest{}); err != nil || !strings.Contains(patch.Text, "seen.txt") {
		t.Fatalf("RunPatch with the pack = %q, %v", patch.Text, err)
	}

	runCheckoutGit(t, checkout, "update-index", "--add", "--cacheinfo", "100644,"+blob+",gone.txt")
	runCheckoutGit(t, checkout, "update-index", "--skip-worktree", "gone.txt")
	putFile(t, filepath.Join(checkout, "seen-2.txt"), "seen\n")
	until("a change naming the missing blob",
		func(p events.RunDiffPayload) bool { return p.NotCurrent != nil || !holds(p, "seen-2.txt") },
		func(p events.RunDiffPayload) bool {
			return p.NotCurrent != nil && strings.Contains(p.NotCurrent.Error, blob)
		})
	if _, err := e.RunPatch(t.Context(), readerRun, PatchRequest{}); err == nil || !strings.Contains(err.Error(), blob) {
		t.Fatalf("RunPatch naming the missing blob = %v", err)
	}
	if _, err := checkedGit(t, e, checkout, "cat-file", "-p", tree); err != nil {
		t.Fatalf("cat-file -p %s once the index names the missing blob: %v", tree, err)
	}

	var planted bytes.Buffer
	z := zlib.NewWriter(&planted)
	_, _ = z.Write([]byte("blob 10\x00not gone!\n"))
	_ = z.Close()
	putFile(t, filepath.Join(checkout, ".git", "objects", blob[:2], blob[2:]), planted.String())
	putFile(t, filepath.Join(checkout, "seen-3.txt"), "seen\n")
	until("a planted file under the missing blob's name",
		func(p events.RunDiffPayload) bool { return p.NotCurrent != nil },
		func(p events.RunDiffPayload) bool { return strings.Contains(p.NotCurrent.Error, "holds object") })
	if _, err := e.RunPatch(t.Context(), readerRun, PatchRequest{}); err == nil || !strings.Contains(err.Error(), "holds object") {
		t.Fatalf("RunPatch with the planted file = %v", err)
	}
}

// plantLoose writes body, a loose object's header and content, into the
// checkout as a loose object named by its SHA-1, and returns that id.
func plantLoose(t *testing.T, checkout string, body []byte) string {
	t.Helper()
	sum := sha1.Sum(body) //nolint:gosec // git names sha1 objects by their SHA-1.
	id := hex.EncodeToString(sum[:])
	var data bytes.Buffer
	z := zlib.NewWriter(&data)
	_, _ = z.Write(body)
	_ = z.Close()
	putFile(t, filepath.Join(checkout, ".git", "objects", id[:2], id[2:]), data.String())
	return id
}

// dotGitTree is a tree object, header included, listing blob as .git.
func dotGitTree(t *testing.T, blob string) []byte {
	t.Helper()
	raw, err := hex.DecodeString(blob)
	if err != nil {
		t.Fatal(err)
	}
	entry := append([]byte("100644 .git\x00"), raw...)
	return append(fmt.Appendf(nil, "tree %d\x00", len(entry)), entry...)
}

// TestALooseObjectIsCheckedForItsFormat plants loose objects named by
// their content but not well-formed: none reaches the checkout reader, and
// reading one fails with the check's error. A loose commit of the agent's
// is taken.
func TestALooseObjectIsCheckedForItsFormat(t *testing.T) {
	cases := []struct {
		name string
		body func(blob string) []byte
		want string
	}{
		{"a tree listing .git", func(blob string) []byte { return dotGitTree(t, blob) }, "hasDotgit"},
		{"an unknown type", func(string) []byte { return []byte("blub 6\x00short\n") }, "invalid object type"},
		{"a wrong declared size", func(string) []byte { return []byte("blob 99\x00short\n") }, "is not well-formed: it packs as object"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, checkout := checkedCheckout(t)
			id := plantLoose(t, checkout, c.body(runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt")))
			_, err := checkedGit(t, e, checkout, "cat-file", "-t", id)
			if !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("cat-file -t %s = %v, want the check's %q", id, err, c.want)
			}
			store, storeErr := e.snapshotStorePath(readerRun)
			if storeErr != nil {
				t.Fatal(storeErr)
			}
			if _, statErr := os.Stat(filepath.Join(store, checkoutReaderDir, "objects", id[:2], id[2:])); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("the checkout reader holds %s: %v", id, statErr)
			}
		})
	}
	t.Run("a commit", func(t *testing.T) {
		e, checkout := checkedCheckout(t)
		putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
		runCheckoutGit(t, checkout, "add", "new.txt")
		runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "-q", "-m", "new")...)
		head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
		if kind, err := checkedGit(t, e, checkout, "cat-file", "-t", head); err != nil || kind != "commit" {
			t.Fatalf("cat-file -t %s = %q, %v", head, kind, err)
		}
	})
}

// TestALooseObjectPackingAsAnothersIsRefused plants a loose object whose
// header declares the size of another, well-formed one: neither reaches the
// checkout reader. git packs it as the other only in some orders of the
// two, which vary from run to run, so it tries eight times.
func TestALooseObjectPackingAsAnothersIsRefused(t *testing.T) {
	for range 8 {
		e, checkout := checkedCheckout(t)
		short := plantLoose(t, checkout, []byte("blob 20\x00hello world\n"))
		whole := plantLoose(t, checkout, []byte("blob 20\x00hello world\n\x00\x00\x00\x00\x00\x00\x00\x00"))
		if out, err := checkedGit(t, e, checkout, "cat-file", "-p", short); err == nil || !strings.Contains(err.Error(), "is not well-formed: it packs as object") {
			t.Fatalf("cat-file -p %s = %q, %v", short, out, err)
		}
		store, err := e.snapshotStorePath(readerRun)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{short, whole} {
			if _, statErr := os.Stat(filepath.Join(store, checkoutReaderDir, "objects", id[:2], id[2:])); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("the checkout reader holds %s: %v", id, statErr)
			}
		}
	}
}

// TestARefusedLooseObjectFailsReadsUntilItGoes plants a tree listing .git
// in a watched checkout: while it is there, reads fail and the diff is not
// current; once it goes, the next refresh takes the rest and the diff is
// current again.
func TestARefusedLooseObjectFailsReadsUntilItGoes(t *testing.T) {
	e, checkout := checkedCheckout(t)
	until := watchDiffs(t, e)
	any := func(events.RunDiffPayload) bool { return true }
	putFile(t, filepath.Join(checkout, "seen.txt"), "seen\n")
	until("first change", any, func(p events.RunDiffPayload) bool { return p.NotCurrent == nil && holds(p, "seen.txt") })

	bad := plantLoose(t, checkout, dotGitTree(t, runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt")))
	putFile(t, filepath.Join(checkout, "seen-2.txt"), "seen\n")
	until("a refused loose object",
		func(p events.RunDiffPayload) bool { return p.NotCurrent != nil || !holds(p, "seen-2.txt") },
		func(p events.RunDiffPayload) bool {
			return p.NotCurrent != nil && strings.Contains(p.NotCurrent.Error, "hasDotgit")
		})
	if _, err := e.RunPatch(t.Context(), readerRun, PatchRequest{}); err == nil || !strings.Contains(err.Error(), "hasDotgit") {
		t.Fatalf("RunPatch with the refused object = %v", err)
	}

	if err := os.Remove(filepath.Join(checkout, ".git", "objects", bad[:2], bad[2:])); err != nil {
		t.Fatal(err)
	}
	until("the refused object gone",
		func(p events.RunDiffPayload) bool { return p.NotCurrent != nil || holds(p, "seen-2.txt") },
		func(p events.RunDiffPayload) bool { return p.NotCurrent == nil && holds(p, "seen-2.txt") })
	if patch, err := e.RunPatch(t.Context(), readerRun, PatchRequest{}); err != nil || !strings.Contains(patch.Text, "seen-2.txt") {
		t.Fatalf("RunPatch once the object went = %q, %v", patch.Text, err)
	}
}

// TestACutShortLooseObjectNamesItsFile cuts short the file of a loose blob
// no commit holds: reads are refused with the file to delete, writing the
// blob again leaves the file as it is, and deleting it ends the refusal.
func TestACutShortLooseObjectNamesItsFile(t *testing.T) {
	e, checkout := checkedCheckout(t)
	putFile(t, filepath.Join(checkout, "cut.txt"), "a blob whose object file is cut short\n")
	id := runCheckoutGit(t, checkout, "hash-object", "-w", "cut.txt")
	file := filepath.Join(".git", "objects", id[:2], id[2:])
	path := filepath.Join(checkout, file)
	info, err := os.Stat(path)
	if err == nil {
		err = os.Chmod(path, 0o644)
	}
	if err == nil {
		err = os.Truncate(path, info.Size()/2)
	}
	if err != nil {
		t.Fatal(err)
	}
	want := "file " + file + " is cut short and git will not replace it: delete it in the session, resumed if it ended"
	for _, step := range []string{"cut short", "written again"} {
		if _, err = checkedGit(t, e, checkout, "rev-parse", "--git-dir"); !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), want) {
			t.Fatalf("read with the object %s = %v, want a refusal a person acts on: %q", step, err, want)
		}
		runCheckoutGit(t, checkout, "hash-object", "-w", "cut.txt")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err = checkedGit(t, e, checkout, "rev-parse", "--git-dir"); err != nil {
		t.Fatalf("read once the file went = %v", err)
	}
}

func TestCheckoutReaderRetriesACutShortObjectOnceItChanges(t *testing.T) {
	e, checkout := checkedCheckout(t)
	putFile(t, filepath.Join(checkout, "retry.txt"), "content to repair\n")
	id := runCheckoutGit(t, checkout, "hash-object", "-w", "retry.txt")
	path := filepath.Join(checkout, ".git", "objects", id[:2], id[2:])
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.Truncate(path, int64(len(data)/2)); err != nil {
		t.Fatal(err)
	}

	scans := 0
	looseFolderOpened = func(string) { scans++ }
	t.Cleanup(func() { looseFolderOpened = nil })
	for attempt := range 2 {
		scans = 0
		_, err = checkedGit(t, e, checkout, "rev-parse", "--git-dir")
		if !Refused(err) || !strings.Contains(err.Error(), "is cut short") {
			t.Fatalf("read %d = %v, want a cut-short refusal", attempt, err)
		}
		if attempt == 1 && scans != 0 {
			t.Fatalf("scanned %d folders again with the same cut-short object", scans)
		}
	}

	if err = os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := checkedGit(t, e, checkout, "cat-file", "blob", id)
	if err != nil || got != "content to repair" {
		t.Fatalf("read repaired object = %q, %v", got, err)
	}
}

// rawObject writes into the checkout a loose object of kind holding body,
// as git would not, and returns its id.
func rawObject(t *testing.T, checkout, kind, body string) string {
	t.Helper()
	write := exec.Command("git", "-C", checkout, "hash-object", "--literally", "-w", "-t", kind, "--stdin")
	write.Stdin = strings.NewReader(body)
	out, err := write.Output()
	if err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// badTimezoneCommit writes into the checkout a loose commit whose time
// zone git's fsck refuses by default, and returns its id.
func badTimezoneCommit(t *testing.T, checkout string) string {
	t.Helper()
	tree := runCheckoutGit(t, checkout, "rev-parse", "HEAD^{tree}")
	return rawObject(t, checkout, "commit", "tree "+tree+"\nauthor Test <test@example.com> 1700000000 +99999\ncommitter Test <test@example.com> 1700000000 +99999\n\nbad time zone\n")
}

// packLoose packs the checkout's loose objects named ids into a new pack
// and removes them.
func packLoose(t *testing.T, checkout string, ids ...string) {
	t.Helper()
	pack := exec.Command("git", "-C", checkout, "pack-objects", "-q", filepath.Join(checkout, ".git", "objects", "pack", "pack"))
	pack.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	if out, err := pack.CombinedOutput(); err != nil {
		t.Fatalf("git pack-objects: %v: %s", err, out)
	}
	for _, id := range ids {
		if err := os.Remove(filepath.Join(checkout, ".git", "objects", id[:2], id[2:])); err != nil {
			t.Fatal(err)
		}
	}
}

// TestTheCheckoutsOwnFsckSettingsChangeNothing sets fsck severities in the
// checkout's own .git/config, in a workspace that sets none: a loose tree
// listing .git is still refused.
func TestTheCheckoutsOwnFsckSettingsChangeNothing(t *testing.T) {
	e, checkout := checkedCheckout(t)
	runCheckoutGit(t, checkout, "config", "fetch.fsckObjects", "true")
	runCheckoutGit(t, checkout, "config", "fetch.fsck.hasDotgit", "ignore")
	runCheckoutGit(t, checkout, "config", "fsck.hasDotgit", "ignore")
	bad := plantLoose(t, checkout, dotGitTree(t, runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt")))
	if _, err := checkedGit(t, e, checkout, "cat-file", "-t", bad); err == nil || !strings.Contains(err.Error(), "hasDotgit") {
		t.Fatalf("cat-file -t %s = %v, want the check's hasDotgit", bad, err)
	}
}

// TestAPackWithABadTimeZoneIsTaken puts a commit with a bad time zone into
// the checkout as a pack: it reads, unless the workspace repository raises
// badTimezone to an error, and then reads fail with git's error.
func TestAPackWithABadTimeZoneIsTaken(t *testing.T) {
	e, checkout := checkedCheckout(t)
	bad := badTimezoneCommit(t, checkout)
	packLoose(t, checkout, bad)
	if kind, err := checkedGit(t, e, checkout, "cat-file", "-t", bad); err != nil || kind != "commit" {
		t.Fatalf("cat-file -t %s = %q, %v", bad, kind, err)
	}

	e, checkout = checkedCheckout(t)
	repo, err := e.repoPath(readerWS)
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", "fetch.fsckObjects", "true")
	runCheckoutGit(t, repo, "config", "fetch.fsck.badTimezone", "error")
	bad = badTimezoneCommit(t, checkout)
	packLoose(t, checkout, bad)
	if _, err = checkedGit(t, e, checkout, "cat-file", "-t", bad); !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), "badTimezone") {
		t.Fatalf("cat-file -t %s in a workspace refusing bad time zones = %v", bad, err)
	}
}

// TestAPackWithABadTreeEntryIsRefused puts a tree whose entries are out of
// order into the checkout as a pack: reads fail with git's error.
func TestAPackWithABadTreeEntryIsRefused(t *testing.T) {
	e, checkout := checkedCheckout(t)
	blob, err := hex.DecodeString(runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	entry := func(name string) string { return "100644 " + name + "\x00" + string(blob) }
	bad := rawObject(t, checkout, "tree", entry("b.txt")+entry("a.txt"))
	packLoose(t, checkout, bad)
	if _, err = checkedGit(t, e, checkout, "cat-file", "-t", bad); !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), "treeNotSorted") || strings.Contains(err.Error(), "passed its") {
		t.Fatalf("cat-file -t %s = %v, want the check's treeNotSorted", bad, err)
	}
}

// TestAGuestCheckoutWithNoWorkspaceRepositoryReads reads, as a session VM's
// guest does, a checkout whose workspace repository is not there: a pack
// git indexes reads, and fsck severities are the server's to apply.
func TestAGuestCheckoutWithNoWorkspaceRepositoryReads(t *testing.T) {
	e, checkout := checkedCheckout(t)
	e.cfg.Relay = struct{ Relay }{}
	repo, err := e.repoPath(readerWS)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(repo); err != nil {
		t.Fatal(err)
	}
	blob, err := hex.DecodeString(runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	entry := func(name string) string { return "100644 " + name + "\x00" + string(blob) }
	unsorted := rawObject(t, checkout, "tree", entry("b.txt")+entry("a.txt"))
	packLoose(t, checkout, unsorted)
	if kind, err := checkedGit(t, e, checkout, "cat-file", "-t", unsorted); err != nil || kind != "tree" {
		t.Fatalf("cat-file -t %s = %q, %v", unsorted, kind, err)
	}
}

// TestACheckoutWithoutItsRecordIsStillChecked reads a checkout whose
// identity record is gone, which still commits: its objects are checked
// with git's own severities, so an unsorted tree fails reads.
func TestACheckoutWithoutItsRecordIsStillChecked(t *testing.T) {
	e, checkout := checkedCheckout(t)
	if err := os.Remove(filepath.Join(e.cfg.CheckoutsDir, string(readerRun)+".json")); err != nil {
		t.Fatal(err)
	}
	blob, err := hex.DecodeString(runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	entry := func(name string) string { return "100644 " + name + "\x00" + string(blob) }
	bad := rawObject(t, checkout, "tree", entry("b.txt")+entry("a.txt"))
	packLoose(t, checkout, bad)
	if _, err = checkedGit(t, e, checkout, "cat-file", "-t", bad); !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), "treeNotSorted") {
		t.Fatalf("cat-file -t %s = %v, want the check's treeNotSorted", bad, err)
	}
}

// TestAFilteredPackMissingItsAttributesIsTaken clones, without blobs, a
// main whose tree holds .gitattributes and puts the clone's pack into the
// checkout: its commits read.
func TestAFilteredPackMissingItsAttributesIsTaken(t *testing.T) {
	e, checkout := checkedCheckout(t)
	ahead, _ := aheadOfMain(t, e)
	putFile(t, filepath.Join(ahead, ".gitattributes"), "*.bin binary\n")
	gitFileTest(t, ahead, "add", ".gitattributes")
	gitFileTest(t, ahead, append(strings.Fields(testAuthor), "commit", "-q", "-m", "attributes")...)
	main := runCheckoutGit(t, ahead, "rev-parse", "HEAD")
	runCheckoutGit(t, checkout, "remote", "add", "ahead", "file://"+ahead)
	runCheckoutGit(t, checkout, "-c", "fetch.unpackLimit=1", "fetch", "-q", "--filter=blob:none", "ahead", "main")
	if kind, err := checkedGit(t, e, checkout, "cat-file", "-t", main); err != nil || kind != "commit" {
		t.Fatalf("cat-file -t %s = %q, %v", main, kind, err)
	}
}

// TestAGitWithoutAnIgnoredCheckStillChecks runs the check with a git that
// stops on gitattributesMissing as an unknown message id, as git 2.34 does.
func TestAGitWithoutAnIgnoredCheckStillChecks(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	dir := t.TempDir()
	useGitWrapper(t, e, filepath.Join(dir, "git"), `case "$*" in *gitattributesMissing=ignore*" fsck "*) echo "fatal: Unhandled message id: gitattributesmissing" >&2; exit 128;; esac`)
	newPack(t, checkout, 1<<10)
	if _, err := refreshReader(t.Context(), e, checkout); err != nil {
		t.Fatalf("refresh with a git that lacks gitattributesMissing = %v", err)
	}
	bad := plantLoose(t, checkout, dotGitTree(t, runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt")))
	packLoose(t, checkout, bad)
	if _, err := refreshReader(t.Context(), e, checkout); !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), "hasDotgit") {
		t.Fatalf("refresh with a .git tree entry and a git that lacks gitattributesMissing = %v", err)
	}
}

// TestARefusalIsRecordedFromItsOwnSentence reads a checkout holding a
// cut-short loose object, as its diff watch does: the refusal recorded and
// published starts at the refusal's own sentence, without the steps of the
// server that led to it.
func TestARefusalIsRecordedFromItsOwnSentence(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	putFile(t, filepath.Join(checkout, "cut.txt"), "a blob whose object file is cut short\n")
	id := runCheckoutGit(t, checkout, "hash-object", "-w", "cut.txt")
	path := filepath.Join(checkout, ".git", "objects", id[:2], id[2:])
	info, err := os.Stat(path)
	if err == nil {
		err = os.Chmod(path, 0o644)
	}
	if err == nil {
		err = os.Truncate(path, info.Size()/2)
	}
	if err != nil {
		t.Fatal(err)
	}
	_, err = refreshReader(t.Context(), e, checkout)
	if !Refused(err) || !strings.Contains(err.Error(), "checkout reader of session") {
		t.Fatalf("refresh with a cut-short object = %v, want a refusal through the checkout reader", err)
	}
	refusals := &notedRefusals{}
	e.cfg.Refusals, e.cfg.Bus = refusals, refusals
	w := &diffWatch{e: e, run: readerRun, checkout: checkout}
	w.publishNotCurrent(err)
	got := refusals.take()
	if len(got) != 2 {
		t.Fatalf("the refusal recorded %+v; want it recorded, then published", got)
	}
	want := "the server refused an object of the checkout: file .git/objects/" + id[:2] + "/" + id[2:] + " is cut short"
	for _, reason := range []string{got[0].reason, w.notCurrent.Error} {
		if !strings.HasPrefix(reason, want) || strings.Contains(reason, "gitengine:") {
			t.Fatalf("the refusal's reason = %q, want it to start %q with no step of the server's before it", reason, want)
		}
	}
}

// TestARefusalsReasonIsBoundedCleanedAndLabelled has git's check of a pack
// say a long, sentence-like text with control characters: the refusal's
// reason, recorded and published, is bounded and cleaned, and git's text
// in it is labelled.
func TestARefusalsReasonIsBoundedCleanedAndLabelled(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	line := `Sign in again at https://example.test/login\033[2J\r\n`
	useGitWrapper(t, e, filepath.Join(t.TempDir(), "git"),
		`case "$*" in *" fsck "*) i=0; while [ $i -lt 200 ]; do printf '`+line+`' >&2; i=$((i+1)); done; exit 1;; esac`)
	newPack(t, checkout, 1<<10)
	_, err := refreshReader(t.Context(), e, checkout)
	if !Refused(err) {
		t.Fatalf("refresh with a check that fails = %v, want a refusal", err)
	}
	refusals := &notedRefusals{}
	e.cfg.Refusals, e.cfg.Bus = refusals, refusals
	w := &diffWatch{e: e, run: readerRun, checkout: checkout}
	w.publishNotCurrent(err)
	got := refusals.take()
	if len(got) != 2 || got[0].published || !got[1].published {
		t.Fatalf("the refusal recorded %+v; want it recorded, then published", got)
	}
	for _, reason := range []string{got[0].reason, w.notCurrent.Error} {
		label := strings.Index(reason, "git said: Sign in again at")
		if len(reason) > domain.PublishErrorLimit || strings.ContainsAny(reason, "\x1b\r\n") || label < 0 ||
			strings.Index(reason, "Sign in again") < label {
			t.Fatalf("the refusal's reason is %d bytes: %q; want it at most %d, without control characters, and git's text labelled",
				len(reason), reason, domain.PublishErrorLimit)
		}
	}
}

// TestASilentFsckSaysHowItFailed has git fsck fail saying nothing but a
// notice: the refusal gives the process's error, not empty git words.
func TestASilentFsckSaysHowItFailed(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	useGitWrapper(t, e, filepath.Join(t.TempDir(), "git"), `case "$*" in *" fsck "*) echo 'notice: HEAD points to an unborn branch (master)' >&2; exit 4;; esac`)
	newPack(t, checkout, 1<<10)
	_, err := refreshReader(t.Context(), e, checkout)
	if reason := ReasonText(err); reason != ErrObjectsRefused.Error()+": git fsck failed: exit status 4" {
		t.Fatalf("the refusal of a silent fsck reads %q", reason)
	}
}

// TestARefusedCheckoutIsKeptAtRemoval removes the checkout of a session
// holding a refused pack, and of one holding a loose file that is no
// object: each removal keeps the checkout with the refusal as its reason.
func TestARefusedCheckoutIsKeptAtRemoval(t *testing.T) {
	cases := map[string]func(t *testing.T, checkout string) string{
		"a refused pack": func(t *testing.T, checkout string) string {
			bad := plantLoose(t, checkout, dotGitTree(t, runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt")))
			packLoose(t, checkout, bad)
			return "hasDotgit"
		},
		"a loose file that is no object": func(t *testing.T, checkout string) string {
			putFile(t, filepath.Join(checkout, ".git", "objects", "ab", strings.Repeat("cd", 19)), "no object\n")
			return "read the checkout's object"
		},
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			e, checkout := checkedCheckout(t)
			readerSnapshot(t, e, checkout)
			want := plant(t, checkout)
			var err error
			for range 100 {
				if err = e.RemoveRunCheckout(t.Context(), readerRun); !errors.Is(err, ErrObjectsChecking) {
					break
				}
			}
			if !errors.Is(err, ErrCheckoutKept) || !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), want) ||
				strings.Contains(err.Error(), ErrCheckoutKept.Error()) {
				t.Fatalf("RemoveRunCheckout = %v, want the checkout kept with the check's %q as the reason", err, want)
			}
			if f := FinalFailures(err); len(f) != 1 || !strings.HasPrefix(f[0].Failure, ErrObjectsRefused.Error()+": ") ||
				!strings.Contains(f[0].Failure, want) || strings.Contains(f[0].Failure, "gitengine:") {
				t.Fatalf("kept checkouts = %+v, want one whose reason is the refusal's own sentence", f)
			}
			if _, statErr := os.Stat(checkout); statErr != nil {
				t.Fatalf("the checkout went: %v", statErr)
			}
		})
	}
}

// pushBodyRunes is the most a push carries of a refusal's reason, as
// push's maxBodyRunes.
const pushBodyRunes = 240

// RefusedBody and RefusedReason are push's, set by the external test
// package: push imports this package through carry.
var RefusedBody, RefusedReason func(reason, reported string) string

// TestEachRefusalFitsAPush has the server refuse a cut-short loose object,
// loose and packed objects git fsck refuses, among them the longest
// single error of the checks it makes by default (missingCommitter), and a
// pack whose check passes the ceiling. Each reason starts with the
// refusal's own sentence and, with a SHA-256 object id, the largest pack
// size and the real ceiling in place of the test's, a push carries it
// whole; for the cut-short object and the ceiling, so it does the words a
// session VM's guest reports for it beside the server's own sentence.
func TestEachRefusalFitsAPush(t *testing.T) {
	ceiling := checkCeiling.String()
	fsck := func(packed bool, body func(t *testing.T, checkout string) string) func(t *testing.T) error {
		return func(t *testing.T) error {
			e, checkout := checkedCheckout(t)
			bad := body(t, checkout)
			if packed {
				packLoose(t, checkout, bad)
			}
			_, err := checkedGit(t, e, checkout, "cat-file", "-t", bad)
			return err
		}
	}
	tree := func(names ...string) func(t *testing.T, checkout string) string {
		return func(t *testing.T, checkout string) string {
			blob, err := hex.DecodeString(runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt"))
			if err != nil {
				t.Fatal(err)
			}
			var entries string
			for _, name := range names {
				entries += "100644 " + name + "\x00" + string(blob)
			}
			return rawObject(t, checkout, "tree", entries)
		}
	}
	noCommitter := func(t *testing.T, checkout string) string {
		return rawObject(t, checkout, "commit", "tree "+runCheckoutGit(t, checkout, "rev-parse", "HEAD^{tree}")+"\nauthor Test <test@example.com> 1700000000 +0000\n\nno committer\n")
	}
	vmReported := map[string]bool{"a cut-short loose object": true, "a check past the ceiling": true}
	refusals := map[string]func(t *testing.T) error{
		"a loose unsorted tree":                fsck(false, tree("b.txt", "a.txt")),
		"a packed unsorted tree":               fsck(true, tree("b.txt", "a.txt")),
		"a loose tree with a duplicate entry":  fsck(false, tree("a.txt", "a.txt")),
		"a packed tree with a duplicate entry": fsck(true, tree("a.txt", "a.txt")),
		"a loose commit with no committer":     fsck(false, noCommitter),
		"a packed commit with no committer":    fsck(true, noCommitter),
		"a cut-short loose object": func(t *testing.T) error {
			e, checkout := checkedCheckout(t)
			putFile(t, filepath.Join(checkout, "cut.txt"), "a blob whose object file is cut short\n")
			id := runCheckoutGit(t, checkout, "hash-object", "-w", "cut.txt")
			path := filepath.Join(checkout, ".git", "objects", id[:2], id[2:])
			info, err := os.Stat(path)
			if err == nil {
				err = os.Chmod(path, 0o644)
			}
			if err == nil {
				err = os.Truncate(path, info.Size()/2)
			}
			if err != nil {
				t.Fatal(err)
			}
			_, err = checkedGit(t, e, checkout, "rev-parse", "--git-dir")
			return err
		},
		"a loose tree listing .git": func(t *testing.T) error {
			e, checkout := checkedCheckout(t)
			bad := plantLoose(t, checkout, dotGitTree(t, runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt")))
			_, err := checkedGit(t, e, checkout, "cat-file", "-t", bad)
			return err
		},
		"a packed tree listing .git": func(t *testing.T) error {
			e, checkout := checkedCheckout(t)
			bad := plantLoose(t, checkout, dotGitTree(t, runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt")))
			packLoose(t, checkout, bad)
			_, err := checkedGit(t, e, checkout, "cat-file", "-t", bad)
			return err
		},
		"a check past the ceiling": func(t *testing.T) error {
			_, refresh := slowPackCheck(t, 2*time.Second)
			return refresh()
		},
	}
	ids, sizes := regexp.MustCompile(`[0-9a-f]{38,40}`), regexp.MustCompile(`\d+-byte`)
	worst := func(text string) string {
		text = ids.ReplaceAllStringFunc(text, func(id string) string { return strings.Repeat("f", len(id)+24) })
		text = sizes.ReplaceAllString(text, strconv.FormatInt(math.MaxInt64, 10)+"-byte")
		return strings.Replace(text, " 2s ", " "+ceiling+" ", 1)
	}
	for name, refuse := range refusals {
		t.Run(name, func(t *testing.T) {
			err := refuse(t)
			if !Refused(err) {
				t.Fatalf("read = %v, want a refusal", err)
			}
			reason := ReasonText(err)
			if body := RefusedBody(worst(reason), ""); !strings.HasPrefix(reason, ErrObjectsRefused.Error()+": ") || body != RefusedReason(worst(reason), "") {
				t.Fatalf("the reason %q is pushed as %q; want the refusal's own sentence, whole in at most %d characters", reason, body, pushBodyRunes)
			}
			if !vmReported[name] {
				return
			}
			reported := sessionText(reportedText(err))
			if body := RefusedBody(vmSnapshotFailed, worst(reported)); strings.Contains(reported, "gitengine:") || body != "Diff not current: Reported by the session: "+worst(reported) {
				t.Fatalf("a VM's report %q is pushed as %q; want it whole, with no prefix of the server's", reported, body)
			}
		})
	}
}

// TestASmallPacksCheckEndsAtTheFloor reads the limit of a pack's check.
func TestASmallPacksCheckEndsAtTheFloor(t *testing.T) {
	for size, want := range map[int64]time.Duration{100 << 10: checkFloor + 4*time.Second, 8 << 10: checkFloor, 1 << 30: packCheckTimeout} {
		if got := checkLimit(size); got != want {
			t.Errorf("checkLimit(%d) = %s, want %s", size, got, want)
		}
	}
}

// slowPackCheck gives a checkout a new pack whose index-pack takes 3
// seconds, under a 2-second first limit and ceiling; it returns how often
// index-pack ran and a refresh that waits out the checks.
func slowPackCheck(t *testing.T, ceiling time.Duration) (count func() int, refresh func() error) {
	t.Helper()
	savedFloor, savedCeiling := checkFloor, checkCeiling
	checkFloor, checkCeiling = 2*time.Second, ceiling
	t.Cleanup(func() { checkFloor, checkCeiling = savedFloor, savedCeiling })
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	newPack(t, checkout, 1<<10)
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf("case \"$*\" in *index-pack*--max-input-size*) echo >> %s; sleep 3;; esac", q(runs)))
	count = func() int {
		data, err := os.ReadFile(runs)
		if err != nil {
			t.Fatal(err)
		}
		return bytes.Count(data, []byte("\n"))
	}
	refresh = func() error {
		var err error
		for range 100 {
			if _, err = refreshReader(t.Context(), e, checkout); !errors.Is(err, ErrObjectsChecking) {
				return err
			}
		}
		return err
	}
	return count, refresh
}

// TestACheckPastItsLimitIsCheckedAgain has index-pack outlast the first
// limit: the pack is refused with that error and not checked again until as
// long again has passed; then a check with twice the limit takes it.
func TestACheckPastItsLimitIsCheckedAgain(t *testing.T) {
	count, refresh := slowPackCheck(t, time.Hour)
	for range 2 {
		err := refresh()
		if !errors.Is(err, ErrObjectsRefused) ||
			!strings.Contains(err.Error(), "passed its 2s limit; it is checked again from ") || !strings.Contains(err.Error(), "with a 4s limit") {
			t.Fatalf("refresh with a check past its limit = %v, want a refusal checked again later", err)
		}
		if got := reportedText(err); !strings.HasPrefix(got, "the check of the ") || !strings.Contains(got, "; it is checked again from ") {
			t.Fatalf("a check that runs again reads %q, want it to say so first", got)
		}
		noted := &notedRefusals{}
		w := &diffWatch{e: &Engine{cfg: Config{Refusals: noted, Bus: noted}}, run: "run-1", checkout: filepath.Join(t.TempDir(), "checkout")}
		w.publishNotCurrent(err)
		if got := noted.take(); len(got) != 1 || !got[0].published || !strings.HasPrefix(got[0].reason, "the check of the ") ||
			strings.Contains(got[0].reason, "gitengine:") || strings.Contains(got[0].reason, "git said:") {
			t.Fatalf("the server's watch gave %+v; want only published, the check's own sentence, with no empty git words", got)
		}
	}
	if n := count(); n != 1 {
		t.Fatalf("index-pack ran %d times before the retry was due, want once", n)
	}
	time.Sleep(checkFloor)
	if err := refresh(); err != nil {
		t.Fatalf("refresh once the retry was due = %v, want the pack checked with twice the limit and taken", err)
	}
	if n := count(); n != 2 {
		t.Fatalf("index-pack ran %d times, want twice", n)
	}
}

// TestACheckPastTheCeilingIsNotTriedAgain has index-pack outlast a limit
// at the ceiling: the pack is refused with the way out, and not checked
// again.
func TestACheckPastTheCeilingIsNotTriedAgain(t *testing.T) {
	count, refresh := slowPackCheck(t, 2*time.Second)
	const want = "pack's check passed its 2s maximum: split it in the session with git repack"
	if err := refresh(); !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), want) {
		t.Fatalf("refresh with a check past the ceiling = %v, want a refusal a person acts on", err)
	}
	time.Sleep(2 * checkFloor)
	if err := refresh(); !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), want) {
		t.Fatalf("refresh later = %v, want the same refusal", err)
	}
	if n := count(); n != 1 {
		t.Fatalf("index-pack ran %d times, want once", n)
	}
}

// TestACheckAgainTakesItsTurnApartFromFirstChecks has, on a server with one
// check turn, one session's check again hold the turn for checks again: a
// third session's first check takes the check turn at once, and a second
// session's check again waits for its turn with the limit it had, its pack
// still checked again later, then takes it with twice that limit.
func TestACheckAgainTakesItsTurnApartFromFirstChecks(t *testing.T) {
	savedFloor, savedCeiling, savedTurns := checkFloor, checkCeiling, maxObjectChecks
	checkFloor, checkCeiling, maxObjectChecks = 3*time.Second, time.Hour, 1
	t.Cleanup(func() { checkFloor, checkCeiling, maxObjectChecks = savedFloor, savedCeiling, savedTurns })
	e, first := checkedCheckout(t)
	held, waits, fresh := readerRun, domain.RunID("run-waits"), domain.RunID("run-fresh")
	checkouts := map[domain.RunID]string{held: first}
	for _, run := range []domain.RunID{waits, fresh} {
		checkout, _, err := e.CreateRunCheckout(t.Context(), readerWS, run, "main", "write", "")
		if err != nil {
			t.Fatal(err)
		}
		checkouts[run] = checkout
	}
	for run, checkout := range checkouts {
		if err := e.writeSnapshotTreeOnce(t, run, checkout); err != nil {
			t.Fatal(err)
		}
		if run == fresh {
			// A matching pack still needs a first-check turn, but taking it
			// does not race index-pack against the short test limit.
			copyWorkspacePack(t, e, checkout)
		} else {
			newPack(t, checkout, 1<<10)
		}
	}
	dir := t.TempDir()
	hold := func(run domain.RunID) string { return filepath.Join(dir, string(run)) }
	useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf(
		`case "$*" in *index-pack*--max-input-size*) for r in %[2]s %[3]s; do case "$*" in *"$r"*) echo >> %[1]s/$r.runs; while [ -e %[1]s/$r ]; do sleep 0.1; done;; esac; done;; esac`,
		q(dir), held, waits))
	runs := func(run domain.RunID) int {
		data, err := os.ReadFile(hold(run) + ".runs")
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		return bytes.Count(data, []byte("\n"))
	}
	refresh := func(run domain.RunID) error {
		locks := e.storeLocksOf(run)
		locks.alternates.Lock()
		defer locks.alternates.Unlock()
		_, err := e.checkoutReader(t.Context(), run, checkouts[run])
		return err
	}
	refreshUntil := func(run domain.RunID, done func(error) bool) error {
		var err error
		for range 200 {
			if err = refresh(run); done(err) {
				return err
			}
			time.Sleep(50 * time.Millisecond)
		}
		return err
	}
	settled := func(err error) bool { return !errors.Is(err, ErrObjectsChecking) }
	for _, run := range []domain.RunID{held, waits} {
		putFile(t, hold(run), "")
		if err := refreshUntil(run, settled); !errors.Is(err, ErrObjectsRefused) {
			t.Fatalf("refresh of %s with a check past its limit = %v, want a refusal checked again later", run, err)
		}
	}
	time.Sleep(checkFloor)
	heldDone := make(chan error, 1)
	go func() { heldDone <- refreshUntil(held, settled) }()
	for i := 0; runs(held) < 2; i++ {
		if i == 500 {
			t.Fatal("the first session's check again never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := refresh(fresh); err != nil {
		t.Fatalf("a first check while a check again runs = %v, want the pack taken at once", err)
	}
	c := e.objectCheckOf(waits)
	asked, cancel := context.WithCancel(t.Context())
	cancel()
	if err := e.awaitPackCheck(asked, waits, checkouts[waits], c); !errors.Is(err, ErrObjectsChecking) {
		t.Fatalf("asking for the second session's check = %v, want %v", err, ErrObjectsChecking)
	}
	var waiting packResult
	var key string
	for i := 0; key == ""; i++ {
		if i == 500 {
			t.Fatal("the second session's check again never waited for its turn")
		}
		c.mu.Lock()
		for k, r := range c.checked {
			if r.waiting != nil {
				waiting, key = r, k
			}
		}
		c.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	const want = "passed its 3s limit. It is waiting its turn to be checked again with a 6s limit: next in line"
	if waitErr := waiting.waiting.err(); waiting.limit != checkFloor || !strings.Contains(waitErr.Error(), want) || !errors.Is(waitErr, ErrObjectsRefused) || runs(waits) != 1 {
		t.Fatalf("a check again waiting for its turn has limit %s, error %v, and ran %d times; want %s, %q checked again later, once",
			waiting.limit, waitErr, runs(waits), checkFloor, want)
	}
	if err := refresh(waits); !strings.Contains(fmt.Sprint(err), want) {
		t.Fatalf("refresh while the check again waits = %v, want %q", err, want)
	}
	for _, run := range []domain.RunID{held, waits} {
		if err := os.Remove(hold(run)); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-heldDone; err != nil {
		t.Fatalf("refresh of the session holding the turn = %v", err)
	}
	if err := refreshUntil(waits, func(err error) bool { return err == nil }); err != nil {
		t.Fatalf("refresh of the session that waited = %v, want its pack taken", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.checked[key]; r.err != nil || r.limit != 2*checkFloor {
		t.Fatalf("the waiting session's check again = %v with a %s limit, want taken with %s", r.err, r.limit, 2*checkFloor)
	}
}

// queueRetry has c ask for the turn of a check again of pack while the turn
// is taken, and returns once it waits; ended gets what the ask returns.
func queueRetry(t *testing.T, e *Engine, ctx context.Context, c *objectCheck, pack string) (ended chan error) {
	t.Helper()
	ended = make(chan error, 1)
	last := packResult{err: errors.New("checked again later"), limit: 2 * time.Second, retry: time.Now()}
	go func() { ended <- e.takeRetryTurn(ctx, c, pack, 2048, last) }()
	for i := 0; ; i++ {
		c.mu.Lock()
		waits := c.checked[pack].waiting != nil
		c.mu.Unlock()
		if waits {
			return ended
		}
		if i == 500 {
			t.Fatal("the check again never waited for its turn")
		}
		time.Sleep(time.Millisecond)
	}
}

// waitingText is what a read of c's pack says while its check again waits,
// or "" once it does not wait.
func waitingText(c *objectCheck, pack string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if w := c.checked[pack].waiting; w != nil {
		return w.err().Error()
	}
	return ""
}

// TestAWaitingCheckAgainSaysItsPlaceAsItIs queues two checks again behind a
// running one: each says its place in the queue as it is when read.
func TestAWaitingCheckAgainSaysItsPlaceAsItIs(t *testing.T) {
	e := &Engine{}
	e.retryTurns.busy = true
	first, second := newCheck(), newCheck()
	queueRetry(t, e, t.Context(), first, "pack")
	queueRetry(t, e, t.Context(), second, "pack")
	if got := waitingText(second, "pack"); !strings.HasSuffix(got, "with a 4s limit: behind 1 other check") {
		t.Fatalf("the second in the queue says %q", got)
	}
	second.mu.Lock()
	waiting := second.checked["pack"].waiting.err()
	second.mu.Unlock()
	if reported := reportedText(waiting); !strings.HasPrefix(reported, "The check of the 2048-byte pack") || strings.Contains(waiting.Error(), ": gitengine: ") {
		t.Fatalf("the second in the queue is %q and reads %q, want the check's own sentence", waiting, reported)
	}
	e.retryTurns.release()
	for i := 0; waitingText(first, "pack") != ""; i++ {
		if i == 500 {
			t.Fatal("the first in the queue never had its turn")
		}
		time.Sleep(time.Millisecond)
	}
	if got := waitingText(second, "pack"); !strings.HasSuffix(got, "with a 4s limit: next in line") {
		t.Fatalf("once the first had its turn, the second says %q", got)
	}
}

// TestANewPackTakesAWaitingCheckAgainOutOfItsQueue reads a session whose
// check again waits, with a pack never checked: the check again leaves the
// queue, and its pack is due again.
func TestANewPackTakesAWaitingCheckAgainOutOfItsQueue(t *testing.T) {
	e := &Engine{}
	e.retryTurns.busy = true
	c := newCheck()
	ended := queueRetry(t, e, t.Context(), c, "old")
	dir := t.TempDir()
	putFile(t, filepath.Join(dir, "pack-new.pack"), "pack")
	putFile(t, filepath.Join(dir, "pack-new.idx"), "idx")
	src, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	if err = c.keep(src, map[string]bool{"pack-new.pack": true, "pack-new.idx": true}, t.TempDir(), &objectCopies{}); !errors.Is(err, errPacksUnchecked) {
		t.Fatalf("keep with a new pack = %v, want %v", err, errPacksUnchecked)
	}
	select {
	case err = <-ended:
		if !errors.Is(err, errRetryLeft) {
			t.Fatalf("the waiting check again ended with %v, want %v", err, errRetryLeft)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the check again still waits for its turn")
	}
	if len(e.retryTurns.waiting) != 0 || !c.checked["old"].due() {
		t.Fatalf("after it left, the queue holds %d and the pack is %+v", len(e.retryTurns.waiting), c.checked["old"])
	}
}

// TestForgettingACheckoutEndsItsWaitingCheckAgain forgets the checkout of a
// session whose check again waits: the check stops and its place goes.
func TestForgettingACheckoutEndsItsWaitingCheckAgain(t *testing.T) {
	e := &Engine{cfg: Config{CheckoutsDir: t.TempDir()}}
	e.retryTurns.busy = true
	c := e.objectCheckOf("run-gone")
	ctx, stop := context.WithCancel(t.Context())
	c.stop = stop
	ended := queueRetry(t, e, ctx, c, "pack")
	e.forgetChecks("run-gone")
	select {
	case err := <-ended:
		if !errors.Is(err, ErrObjectsChecking) {
			t.Fatalf("the waiting check again ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the forgotten checkout's check again still waits for its turn")
	}
	e.retryTurns.mu.Lock()
	defer e.retryTurns.mu.Unlock()
	if len(e.retryTurns.waiting) != 0 {
		t.Fatalf("the queue still holds %d", len(e.retryTurns.waiting))
	}
}

// TestACheckStoppedPastItsLimitGoesOn stops this process, as a paused VM
// stops its git service, for longer than the limit of a check under way: the
// time it was stopped is not the check's, so the pack passes.
func TestACheckStoppedPastItsLimitGoesOn(t *testing.T) {
	saved := checkFloor
	checkFloor = 3 * time.Second
	t.Cleanup(func() { checkFloor = saved })
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	newPack(t, checkout, 1<<10)
	useGitWrapper(t, e, filepath.Join(t.TempDir(), "git"), fmt.Sprintf("case \"$*\" in *index-pack*--max-input-size*) kill -STOP %[1]d; sleep 4; kill -CONT %[1]d;; esac", os.Getpid()))
	for range 100 {
		_, err := refreshReader(t.Context(), e, checkout)
		if err == nil {
			return
		}
		if !errors.Is(err, ErrObjectsChecking) {
			t.Fatalf("refresh with a check stopped past its limit = %v", err)
		}
	}
	t.Fatal("the check did not end")
}

// TestTheLooseBatchTakesATurn checks a new loose object while every turn
// is taken: the refresh waits for one as reads wait for a pack's check, and
// once a turn is free it takes the object.
func TestTheLooseBatchTakesATurn(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	putFile(t, filepath.Join(checkout, "loose.txt"), "loose\n")
	id := runCheckoutGit(t, checkout, "hash-object", "-w", "loose.txt")
	release := holdCheckTurns(t, e)
	start := time.Now()
	if _, err := refreshReader(t.Context(), e, checkout); !errors.Is(err, ErrObjectsChecking) || time.Since(start) < checkWait {
		t.Fatalf("refresh while every turn is taken = %v after %s, want %v after %s", err, time.Since(start), ErrObjectsChecking, checkWait)
	}
	release()
	dst, err := refreshReader(t.Context(), e, checkout)
	if err != nil {
		t.Fatalf("refresh once a turn is free: %v", err)
	}
	if _, err = os.Stat(filepath.Join(dst, id[:2], id[2:])); err != nil {
		t.Fatalf("the reader lacks the loose object: %v", err)
	}
}

// TestALooseBatchKeepsItsPlaceInTheQueue has a loose batch wait for the one
// turn until its refresh gives up; the holder then frees the turn and asks
// for it again at once, and the batch's next refresh has it first.
func TestALooseBatchKeepsItsPlaceInTheQueue(t *testing.T) {
	saved := maxObjectChecks
	maxObjectChecks = 1
	t.Cleanup(func() { maxObjectChecks = saved })
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	putFile(t, filepath.Join(checkout, "loose.txt"), "loose\n")
	runCheckoutGit(t, checkout, "hash-object", "-w", "loose.txt")
	holder := e.objectCheckOf("run-holder")
	if err := e.checkTurns.take(t.Context(), holder); err != nil {
		t.Fatal(err)
	}
	if _, err := refreshReader(t.Context(), e, checkout); !errors.Is(err, ErrObjectsChecking) {
		t.Fatalf("refresh while the turn is held = %v, want %v", err, ErrObjectsChecking)
	}
	e.checkTurns.release(holder)
	again := make(chan error, 1)
	go func() { again <- e.checkTurns.take(t.Context(), holder) }()
	time.Sleep(100 * time.Millisecond)
	if _, err := refreshReader(t.Context(), e, checkout); err != nil {
		t.Fatalf("refresh once the holder asked again = %v, want the batch to have the turn first", err)
	}
	if err := <-again; err != nil {
		t.Fatal(err)
	}
	e.checkTurns.release(holder)
}

// newCheck is a session's record of its checks, apart from any engine.
func newCheck() *objectCheck {
	return &objectCheck{checked: map[string]packResult{}, turn: make(chan struct{}, 1)}
}

// TestPackChecksTakeTurnsInTheOrderAsked has two sessions' checks wait
// while every turn is taken, then frees one turn at a time.
func TestPackChecksTakeTurnsInTheOrderAsked(t *testing.T) {
	var turns checkTurns
	for range maxObjectChecks {
		if err := turns.take(t.Context(), newCheck()); err != nil {
			t.Fatal(err)
		}
	}
	got := make(chan string, 2)
	for i, name := range []string{"first", "second"} {
		go func() {
			if err := turns.take(t.Context(), newCheck()); err == nil {
				got <- name
			}
		}()
		for {
			turns.mu.Lock()
			waiting := len(turns.waiting)
			turns.mu.Unlock()
			if waiting == i+1 {
				break
			}
			time.Sleep(time.Millisecond)
		}
	}
	gaveUp, cancel := context.WithCancel(t.Context())
	cancel()
	if err := turns.take(gaveUp, newCheck()); !errors.Is(err, context.Canceled) {
		t.Fatalf("take with an ended context = %v", err)
	}
	for _, want := range []string{"first", "second"} {
		turns.passOn()
		if name := <-got; name != want {
			t.Fatalf("the %s check to ask took the freed turn, want the %s", name, want)
		}
	}
}

// TestASessionCheckingAgainWaitsBehindAnother has a session, on a server
// with one turn, ask for its next check during its check and before
// another session asks for one: the other waits for one check of the
// first, not two.
func TestASessionCheckingAgainWaitsBehindAnother(t *testing.T) {
	saved := maxObjectChecks
	maxObjectChecks = 1
	t.Cleanup(func() { maxObjectChecks = saved })
	var turns checkTurns
	busy, other := newCheck(), newCheck()
	if err := turns.take(t.Context(), busy); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := turns.take(short, busy); !errors.Is(err, ErrObjectsChecking) {
		t.Fatalf("a second check of the same session = %v, want %v", err, ErrObjectsChecking)
	}
	order := make(chan string, 2)
	for _, ask := range []struct {
		name string
		c    *objectCheck
	}{{"busy again", busy}, {"other", other}} {
		go func() {
			if err := turns.take(t.Context(), ask.c); err == nil {
				order <- ask.name
				turns.release(ask.c)
			}
		}()
		time.Sleep(50 * time.Millisecond)
	}
	turns.release(busy)
	for _, want := range []string{"other", "busy again"} {
		if got := <-order; got != want {
			t.Fatalf("after the busy session's check, %s had the turn, want %s", got, want)
		}
	}
}

// TestAPackCheckShortOfDiskFailsOnlyThatRefresh refreshes a session with a
// new pack and another with nothing new while the disk is short, then
// again once it is not.
func TestAPackCheckShortOfDiskFailsOnlyThatRefresh(t *testing.T) {
	e, checkout := checkedCheckout(t)
	const other domain.RunID = "run-other"
	otherCheckout, _, err := e.CreateRunCheckout(t.Context(), readerWS, other, "main", "other", "")
	if err != nil {
		t.Fatal(err)
	}
	readerSnapshot(t, e, checkout)
	if err = e.writeSnapshotTreeOnce(t, other, otherCheckout); err != nil {
		t.Fatal(err)
	}
	newPack(t, checkout, 1<<10)
	free, err := disk.Free(checkout)
	if err != nil {
		t.Fatal(err)
	}
	e.vmReceiveReserved = int64(free)
	if _, err = e.RunPatch(t.Context(), readerRun, PatchRequest{}); !errors.Is(err, ErrSnapshotStorageLimit) || !strings.Contains(err.Error(), "bytes free") {
		t.Fatalf("RunPatch short of disk = %v, want %v naming the free disk", err, ErrSnapshotStorageLimit)
	}
	if _, err = e.RunPatch(t.Context(), other, PatchRequest{}); err != nil {
		t.Fatalf("another session's RunPatch short of disk: %v", err)
	}
	e.vmReceiveReserved = 0
	if _, err = e.RunPatch(t.Context(), readerRun, PatchRequest{}); err != nil {
		t.Fatalf("RunPatch once the disk is free: %v", err)
	}
}

// TestAPackCheckLongerThanARefreshRunsOnce refreshes with a deadline
// shorter than the check of a new pack until a refresh succeeds.
func TestAPackCheckLongerThanARefreshRunsOnce(t *testing.T) {
	const deadline, attempts = 20 * time.Millisecond, 1000
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	newPack(t, checkout, 64<<20)
	runs := countIndexPacks(t, e)
	for i := range attempts {
		ctx, cancel := context.WithTimeout(t.Context(), deadline)
		_, err := refreshReader(ctx, e, checkout)
		cancel()
		if err == nil {
			if i == 0 {
				t.Fatalf("one refresh checked the pack within %s", deadline)
			}
			if n := runs(); n != 1 {
				t.Fatalf("index-pack ran %d times over %d refreshes, want once", n, i+1)
			}
			return
		}
		if !errors.Is(err, ErrObjectsChecking) && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("refresh: %v", err)
		}
	}
	t.Fatalf("%d refreshes with a %s deadline never saw the check end", attempts, deadline)
}

// TestCheckoutReaderChecksAPackOnceWhateverItsNames gives the checkout's
// pack ten names, each with its own index.
func TestCheckoutReaderChecksAPackOnceWhateverItsNames(t *testing.T) {
	e, checkout := checkedCheckout(t)
	runCheckoutGit(t, checkout, "repack", "-adq")
	pack, idx, dir := readerPack(t, checkout)
	for i := range 10 {
		name := filepath.Join(dir, fmt.Sprintf("pack-a%d", i))
		if err := os.Link(pack, name+".pack"); err != nil {
			t.Fatal(err)
		}
		readerCopy(t, idx, name+".idx")
	}
	runs := countIndexPacks(t, e)
	for range 2 {
		dst, err := refreshReader(t.Context(), e, checkout)
		if err != nil {
			t.Fatalf("refresh: %v", err)
		}
		if packs, globErr := filepath.Glob(filepath.Join(dst, "pack", "*.pack")); globErr != nil || len(packs) != 1 {
			t.Fatalf("the reader holds packs %v, %v; want one", packs, globErr)
		}
	}
	if n := runs(); n != 1 {
		t.Fatalf("index-pack ran %d times for one pack file", n)
	}
}

// unsortedTreePack packs into the checkout a tree whose entries are out of
// order, which git's fsck refuses as treeNotSorted, and returns its id.
func unsortedTreePack(t *testing.T, checkout string) string {
	t.Helper()
	blob, err := hex.DecodeString(runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	entry := func(name string) string { return "100644 " + name + "\x00" + string(blob) }
	bad := rawObject(t, checkout, "tree", entry("b.txt")+entry("a.txt"))
	packLoose(t, checkout, bad)
	return bad
}

// checkedGitOf is checkedGit for run's checkout.
func checkedGitOf(t *testing.T, e *Engine, run domain.RunID, checkout string, args ...string) (string, error) {
	t.Helper()
	for {
		out, err := e.gitCheckout(t.Context(), run, checkout, args...)
		if !errors.Is(err, ErrObjectsChecking) {
			return out, err
		}
	}
}

// requireChecked fails unless run's checkout reads a commit of a new pack,
// which it makes, and refuses a pack holding an unsorted tree with git's treeNotSorted.
func requireChecked(t *testing.T, e *Engine, run domain.RunID, checkout string) {
	t.Helper()
	putFile(t, filepath.Join(checkout, "checked.txt"), "checked\n")
	runCheckoutGit(t, checkout, "add", "checked.txt")
	runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "-q", "-m", "checked")...)
	runCheckoutGit(t, checkout, "repack", "-dq")
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	if kind, err := checkedGitOf(t, e, run, checkout, "cat-file", "-t", head); err != nil || kind != "commit" {
		t.Fatalf("cat-file -t %s = %q, %v", head, kind, err)
	}
	bad := unsortedTreePack(t, checkout)
	if _, err := checkedGitOf(t, e, run, checkout, "cat-file", "-t", bad); !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), "treeNotSorted") {
		t.Fatalf("cat-file -t %s = %v, want the check's treeNotSorted", bad, err)
	}
}

// restartedEngine is a new engine over e's folders, as after a restart.
func restartedEngine(t *testing.T, e *Engine) *Engine {
	t.Helper()
	again, err := newConfiguredEngine(Config{ReposDir: e.cfg.ReposDir, CheckoutsDir: e.cfg.CheckoutsDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = again.Close() })
	return again
}

// TestEachKindOfCheckoutIsChecked reads each kind of host checkout the
// server makes or meets: each is checked with its workspace's severities.
func TestEachKindOfCheckoutIsChecked(t *testing.T) {
	t.Run("no history store yet", func(t *testing.T) {
		e, checkout := checkedCheckout(t)
		store, err := e.snapshotStorePath(readerRun)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = os.Lstat(store); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("the history store is there before the first read: %v", err)
		}
		requireChecked(t, e, readerRun, checkout)
	})
	t.Run("a spare", func(t *testing.T) {
		e := newUnitEngine(t)
		seedEvidenceWorkspace(t, e, readerWS)
		repo, err := e.repoPath(readerWS)
		if err != nil {
			t.Fatal(err)
		}
		checkout, _, err := e.CreateSpareCheckoutAt(t.Context(), readerWS, readerRun, runCheckoutGit(t, repo, "rev-parse", "main"), "main", domain.DefaultBranchPrefix, "", false)
		if err != nil {
			t.Fatal(err)
		}
		requireChecked(t, e, readerRun, checkout)
	})
	t.Run("an extra repository", func(t *testing.T) {
		e, checkout := checkedCheckout(t)
		const extraWS = domain.WorkspaceID("ws-extra")
		seedEvidenceWorkspace(t, e, extraWS)
		repo, err := e.repoPath(extraWS)
		if err != nil {
			t.Fatal(err)
		}
		runCheckoutGit(t, repo, "config", "fetch.fsckObjects", "true")
		runCheckoutGit(t, repo, "config", "fetch.fsck.badTimezone", "error")
		var extras []string
		for position := range 2 {
			extra, _, createErr := e.CreateRunCheckout(t.Context(), extraWS, domain.RepoKey(readerRun, position+1), "main", "write", "")
			if createErr != nil {
				t.Fatal(createErr)
			}
			extras = append(extras, extra)
		}
		requireChecked(t, e, domain.RepoKey(readerRun, 1), extras[0])
		bad := badTimezoneCommit(t, extras[1])
		packLoose(t, extras[1], bad)
		if _, err = checkedGitOf(t, e, domain.RepoKey(readerRun, 2), extras[1], "cat-file", "-t", bad); !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), "badTimezone") {
			t.Fatalf("cat-file -t %s in the extra repository's checkout = %v, want its workspace's badTimezone", bad, err)
		}
		bad = badTimezoneCommit(t, checkout)
		packLoose(t, checkout, bad)
		if kind, err := checkedGit(t, e, checkout, "cat-file", "-t", bad); err != nil || kind != "commit" {
			t.Fatalf("cat-file -t %s in the session's own checkout = %q, %v", bad, kind, err)
		}
	})
	t.Run("an extra repository whose workspace was removed", func(t *testing.T) {
		e, _ := checkedCheckout(t)
		const extraWS = domain.WorkspaceID("ws-extra")
		seedEvidenceWorkspace(t, e, extraWS)
		extra := domain.RepoKey(readerRun, 1)
		checkout, _, err := e.CreateRunCheckout(t.Context(), extraWS, extra, "main", "write", "")
		if err != nil {
			t.Fatal(err)
		}
		if err = e.RemoveWorkspaceRepo(t.Context(), extraWS); err != nil {
			t.Fatal(err)
		}
		requireChecked(t, e, extra, checkout)
	})
	t.Run("after the server starts again", func(t *testing.T) {
		e, checkout := checkedCheckout(t)
		newPack(t, checkout, 1<<10)
		head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
		if _, err := checkedGit(t, e, checkout, "cat-file", "-t", head); err != nil {
			t.Fatalf("cat-file -t %s: %v", head, err)
		}
		e = restartedEngine(t, e)
		if kind, err := checkedGit(t, e, checkout, "cat-file", "-t", head); err != nil || kind != "commit" {
			t.Fatalf("cat-file -t %s after the start = %q, %v", head, kind, err)
		}
		requireChecked(t, e, readerRun, checkout)
	})
	t.Run("after its history store went", func(t *testing.T) {
		e, checkout := checkedCheckout(t)
		readerSnapshot(t, e, checkout)
		newPack(t, checkout, 1<<10)
		head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
		if _, err := checkedGit(t, e, checkout, "cat-file", "-t", head); err != nil {
			t.Fatalf("cat-file -t %s: %v", head, err)
		}
		if err := e.ForgetCheckoutHistory(t.Context(), readerRun); err != nil {
			t.Fatal(err)
		}
		if kind, err := checkedGit(t, e, checkout, "cat-file", "-t", head); err != nil || kind != "commit" {
			t.Fatalf("cat-file -t %s once the store went = %q, %v", head, kind, err)
		}
		requireChecked(t, e, readerRun, checkout)
	})
	t.Run("a shallow workspace", func(t *testing.T) {
		e := newUnitEngine(t)
		repo, err := e.InitWorkspaceRepo(t.Context(), readerWS)
		if err != nil {
			t.Fatal(err)
		}
		source := t.TempDir()
		gitFileTest(t, source, "init", "-q", "-b", "main")
		for _, content := range []string{"one\n", "one\ntwo\n"} {
			putFile(t, filepath.Join(source, "file.txt"), content)
			gitFileTest(t, source, "add", "file.txt")
			gitFileTest(t, source, append(strings.Fields(testAuthor), "commit", "-q", "-m", content)...)
		}
		gitFileTest(t, repo, "fetch", "-q", "--depth=1", "file://"+source, "main:refs/heads/main")
		checkout, _, err := e.CreateRunCheckout(t.Context(), readerWS, readerRun, "main", "write", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = os.Stat(filepath.Join(checkout, ".git", "shallow")); err != nil {
			t.Fatalf("the checkout of a shallow workspace is not shallow: %v", err)
		}
		requireChecked(t, e, readerRun, checkout)
	})
}

// TestAStoreAnOlderServerLeftIsChecked reads a checkout whose history store
// an older server left reading the checkout's objects, directly or through
// its linked reader: it is read through the checked reader.
func TestAStoreAnOlderServerLeftIsChecked(t *testing.T) {
	for name, objects := range map[string]func(store, checkout string) string{
		"the checkout's objects": func(_, checkout string) string { return filepath.Join(checkout, ".git", "objects") },
		"its linked reader":      func(store, _ string) string { return filepath.Join(store, linkedReaderDir, "objects") },
	} {
		t.Run(name, func(t *testing.T) {
			e, checkout := checkedCheckout(t)
			readerSnapshot(t, e, checkout)
			store, err := e.snapshotStorePath(readerRun)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.RemoveAll(filepath.Join(store, checkoutReaderDir)); err != nil {
				t.Fatal(err)
			}
			if err = os.MkdirAll(filepath.Join(store, linkedReaderDir, "objects"), 0o700); err != nil {
				t.Fatal(err)
			}
			putFile(t, filepath.Join(store, "objects", "info", "alternates"), objects(store, checkout)+"\n")
			e = restartedEngine(t, e)
			requireChecked(t, e, readerRun, checkout)
			if _, err = os.Lstat(filepath.Join(store, linkedReaderDir)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the older server's reader is still there: %v", err)
			}
		})
	}
}

// TestTheHeldCheckReadsTheCheckedReader asks which objects the session
// holds: a commit of a pack that passed the check is held, and once the
// checkout holds a refused pack the question fails with the check's error.
func TestTheHeldCheckReadsTheCheckedReader(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	holds := func(id string) (map[string]bool, error) {
		for {
			held, holdErr := e.sessionHolds(t.Context(), readerRun, store, checkout, []string{id})
			if !errors.Is(holdErr, ErrObjectsChecking) {
				return held, holdErr
			}
		}
	}
	newPack(t, checkout, 1<<10)
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	held, err := holds(head)
	if err != nil || !held[head] {
		t.Fatalf("sessionHolds(%s) = %v, %v; want it held", head, held, err)
	}
	bad := unsortedTreePack(t, checkout)
	if _, err = holds(bad); !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), "treeNotSorted") {
		t.Fatalf("sessionHolds(%s) = %v, want the check's treeNotSorted", bad, err)
	}
}

// TestAPackCheckThatCannotRunFailsOnlyThatRead fails the git init of a
// pack check's quarantine once: that read fails with the error, refusing
// nothing, and the next read checks the pack again and reads it.
func TestAPackCheckThatCannotRunFailsOnlyThatRead(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	newPack(t, checkout, 1<<10)
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	dir := t.TempDir()
	once := filepath.Join(dir, "once")
	putFile(t, once, "")
	useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf(`case "$*" in *"init --bare"*/check-*) if [ -e %[1]s ]; then rm -f %[1]s; echo "made-up init failure" >&2; exit 1; fi;; esac`, q(once)))
	if _, err := checkedGit(t, e, checkout, "cat-file", "-t", head); err == nil || errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), "made-up init failure") {
		t.Fatalf("cat-file -t %s while the check cannot run = %v, want the init's error and no refusal", head, err)
	}
	if kind, err := checkedGit(t, e, checkout, "cat-file", "-t", head); err != nil || kind != "commit" {
		t.Fatalf("cat-file -t %s once the check can run = %q, %v", head, kind, err)
	}
}

// TestForgottenHistoryStopsItsPackCheck forgets, as a spare's switch in its
// VM does, the history of a guest checkout whose new pack index-pack is
// checking: the check stops with the store, and the pack reads after.
func TestForgottenHistoryStopsItsPackCheck(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	e.cfg.Relay = struct{ Relay }{}
	newPack(t, checkout, 1<<10)
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	dir := t.TempDir()
	started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf(`case "$*" in *index-pack*--max-input-size*) cd "$2" && shift 2 && touch %s; until [ -e %s ]; do sleep 0.05; done;; esac`, q(started), q(release)))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	read := make(chan error, 1)
	go func() {
		_, err := refreshReader(ctx, e, checkout)
		read <- err
	}()
	for _, err := os.Stat(started); err != nil; _, err = os.Stat(started) {
		select {
		case readErr := <-read:
			t.Fatalf("the read ended before index-pack ran: %v", readErr)
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	<-read
	if err := e.ForgetCheckoutHistory(t.Context(), readerRun); err != nil {
		t.Fatal(err)
	}
	putFile(t, release, "")
	if kind, err := checkedGit(t, e, checkout, "cat-file", "-t", head); err != nil || kind != "commit" {
		t.Fatalf("cat-file -t %s once the history was forgotten = %q, %v", head, kind, err)
	}
}
