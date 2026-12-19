//go:build linux

package helper

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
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
			// A repeat answers as the park did, whatever the tree holds by
			// then.
			runGit(t, h.files(run), "commit", "--quiet", "--allow-empty", "-m", "after the park")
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
		// A repeat answers as the park did, also once the checkout stores
		// packs again.
		if err = os.Remove(packs); err == nil {
			err = os.Mkdir(packs, 0o755)
		}
		if err != nil {
			t.Fatal(err)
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

func TestALaterLifeOfAHelperIsCutFromTheBranchItsEarlierLifeParked(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	head := h.worked(t)
	if _, err := h.svc.Park(ctx, h.park("a", false)); err != nil {
		t.Fatal(err)
	}
	if err := h.removes(t)("a"); err != nil {
		t.Fatal(err)
	}
	rec := h.recs["a"]
	rec.Incarnation, rec.Quiesces = "two", 0
	h.recs["a"] = rec
	h.state(t, "a", slotActive)
	if _, err := h.svc.Cut(ctx, h.cut("a")); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a cut from the commit the branch left: %v", err)
	}
	rec.Trees = []slotTree{rec.Trees[0]}
	rec.Trees[0].Commit = head
	h.recs["a"] = rec
	h.state(t, "a", slotActive)
	if _, err := h.svc.Cut(ctx, h.cut("a")); err != nil {
		t.Fatalf("a cut from the commit the branch is at: %v", err)
	}
	if at := runGit(t, h.files("a"), "rev-parse", "HEAD"); at != head {
		t.Fatalf("the tree is at %s, want %s", at, head)
	}
	if at := runGit(t, h.parent, "rev-parse", "task/a"); at != head {
		t.Fatalf("the checkout's branch is at %s, want %s", at, head)
	}
}

const keptOfA = "refs/cloudfield/helpers/a/one/task/a"

// worked cuts the tree of helper a, commits in it and quiesces the helper.
// It returns the commit.
func (h *treeHost) worked(t *testing.T) string {
	t.Helper()
	if _, err := h.svc.Cut(t.Context(), h.cut("a")); err != nil {
		t.Fatal(err)
	}
	runGit(t, h.files("a"), "commit", "--quiet", "--allow-empty", "-m", "work")
	h.state(t, "a", slotQuiesced)
	return runGit(t, h.files("a"), "rev-parse", "HEAD")
}

// moved has the session commit to its copy of helper a's branch. It returns
// that commit.
func (h *treeHost) moved(t *testing.T) string {
	t.Helper()
	runGit(t, h.parent, "commit", "--quiet", "--allow-empty", "-m", "the session's own")
	theirs := runGit(t, h.parent, "rev-parse", "HEAD")
	runGit(t, h.parent, "branch", "--force", "task/a", theirs)
	return theirs
}

func (h *treeHost) unparked(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(parkedPath(h.svc.slots.records, "a", "a-tree")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the tree is marked parked: %v", err)
	}
}

func TestAParkCutShortLeavesItsTreeToARepeat(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	head := h.worked(t)
	h.moved(t)
	// The checkout's git stops where it reads the kept ref, until the
	// park's call ends.
	held := filepath.Join(h.parent, ".git", filepath.FromSlash(keptOfA))
	if err := os.MkdirAll(filepath.Dir(held), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(held, 0o644); err != nil {
		t.Fatal(err)
	}
	short, end := context.WithCancel(ctx)
	defer end()
	writer := make(chan *os.File)
	go func() {
		// Opens once git reads the ref.
		w, _ := os.OpenFile(held, os.O_WRONLY, 0)
		end()
		writer <- w
	}()
	_, err := h.svc.Park(short, h.park("a", true))
	ended := short.Err() != nil
	reader, openErr := os.OpenFile(held, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if openErr != nil {
		t.Fatal(openErr)
	}
	_ = (<-writer).Close()
	_ = reader.Close()
	if !ended || err == nil {
		t.Fatalf("a park whose call ended while git read the checkout (%v): %v", ended, err)
	}
	h.unparked(t)
	if err = h.removes(t)("a"); !errors.Is(err, errPaused) {
		t.Fatalf("a removal after a park cut short: %v", err)
	}
	if err = os.Remove(held); err != nil {
		t.Fatal(err)
	}
	reply, err := h.svc.Park(ctx, h.park("a", true))
	if err != nil || reply.GetHead() != head || reply.GetKept() != keptOfA || reply.GetDropped() {
		t.Fatalf("the repeat: %v, head %s kept %q dropped %v; want head %s kept %s", err, reply.GetHead(), reply.GetKept(), reply.GetDropped(), head, keptOfA)
	}
}

func TestAParkedMarkerOfAnEarlierLifeParksNothingOfALaterOne(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	// A park of the run's first life ended after that life was removed,
	// and found no tree.
	if err := writeParked(parkedPath(h.svc.slots.records, "a", "a-tree"), parkedMark{Incarnation: "one", Quiesces: 1}); err != nil {
		t.Fatal(err)
	}
	rec := h.recs["a"]
	rec.Incarnation = "two"
	h.recs["a"] = rec
	h.state(t, "a", slotActive)
	head := h.worked(t)
	if err := h.removes(t)("a"); !errors.Is(err, errPaused) {
		t.Fatalf("a removal on the marker of an earlier life: %v", err)
	}
	reply, err := h.svc.Park(ctx, h.park("a", false))
	if err != nil || reply.GetHead() != head || reply.GetKept() != "" {
		t.Fatalf("the park of the later life: %v, head %q kept %q; want head %s", err, reply.GetHead(), reply.GetKept(), head)
	}
	if at := runGit(t, h.parent, "rev-parse", "refs/heads/task/a"); at != head {
		t.Fatalf("the checkout holds task/a at %s, want %s", at, head)
	}
	if err = h.removes(t)("a"); err != nil {
		t.Fatalf("the removal after the park: %v", err)
	}
}

func TestAStartKeepsNothingAnEarlierLifeLeftOfItsTrees(t *testing.T) {
	records := t.TempDir()
	table, err := newSlots(records, nil, slotCheckouts, (&countedSlots{}).system())
	if err != nil {
		t.Fatal(err)
	}
	left := append(treeNotes(records, "a", "a-tree"), copiedPath(records, "a"), copyingPath(records, "a"))
	for _, note := range left {
		mark(t, note)
	}
	if err = table.start(t.Context(), helperStart("a", "two")); err != nil {
		t.Fatal(err)
	}
	for _, note := range left {
		if _, err = os.Stat(note); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s outlived the life that left it: %v", filepath.Base(note), err)
		}
	}
}

func TestParkWithDiscardEndsAHelperWhoseCheckoutCannotBeRead(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	head := h.worked(t)
	if err := os.Rename(filepath.Join(h.parent, ".git"), filepath.Join(h.parent, ".git.aside")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Park(ctx, h.park("a", false)); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a park into a checkout that cannot be read: %v", err)
	}
	h.unparked(t)
	if at := runGit(t, h.files("a"), "rev-parse", "HEAD"); at != head {
		t.Fatalf("the tree is at %s after a park that failed, want %s", at, head)
	}
	reply, err := h.svc.Park(ctx, h.park("a", true))
	if err != nil || !reply.GetDropped() || reply.GetHead() != "" || reply.GetKept() != "" {
		t.Fatalf("a park with discard: %v, dropped %v head %q kept %q", err, reply.GetDropped(), reply.GetHead(), reply.GetKept())
	}
	if err = h.removes(t)("a"); err != nil {
		t.Fatalf("the removal after the park: %v", err)
	}
}

func TestParkStopsOnWhatOnlyTheGuestHolds(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	// Neither an ended call nor a record that cannot be read says anything
	// of the checkout: a park marks nothing on them, also for a tree that
	// was never cut and with discard on a branch the session moved.
	h.state(t, "b", slotQuiesced)
	ended, end := context.WithCancel(ctx)
	end()
	if _, err := h.svc.Park(ended, h.park("b", true)); err == nil {
		t.Fatal("a park whose call had ended went on")
	}
	if _, err := os.Stat(parkedPath(h.svc.slots.records, "b", "b-tree")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a park whose call had ended marked its tree: %v", err)
	}
	h.worked(t)
	h.moved(t)
	if err := os.Mkdir(landingPath(h.svc.slots.records, "a", "a-tree"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Park(ctx, h.park("a", true)); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a park that cannot read where a stopped one left the branch: %v", err)
	}
	h.unparked(t)
}

func TestARepeatedParkBringsBackAKeptCommitTheCheckoutLost(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	head := h.worked(t)
	h.moved(t)
	lost := filepath.Join(h.parent, ".git", "objects", head[:2], head[2:])
	for i := range 2 {
		reply, err := h.svc.Park(ctx, h.park("a", false))
		if err != nil || reply.GetHead() != head || reply.GetKept() != keptOfA {
			t.Fatalf("park %d: %v, head %s kept %q; want head %s kept %s", i, err, reply.GetHead(), reply.GetKept(), head, keptOfA)
		}
		runGit(t, h.parent, "cat-file", "-e", head+"^{commit}")
		// The park stopped before it marked the tree, and the checkout lost
		// the commit the kept ref names.
		if err = errors.Join(os.Remove(parkedPath(h.svc.slots.records, "a", "a-tree")), os.Remove(lost)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAQuiesceIsRecordedOnceItsHelperIsFrozen(t *testing.T) {
	ctx, records, vm := t.Context(), t.TempDir(), &countedSlots{}
	system := vm.system()
	svc := &gitService{slots: slotPaths{records: records}}
	ref := &guestpb.HelperRef{RunId: "a", Generation: 3, Incarnation: "one"}
	// While the helper freezes its record still says it runs, so a park
	// that waited from an earlier quiesce is refused.
	var during []slotRecord
	var parkErr error
	thaws := 0
	freeze := system.freeze
	system.freeze = func(ctx context.Context, s *slot, frozen bool) error {
		if !frozen {
			thaws++
		}
		if frozen {
			during, _ = readSlotRecords(records)
			_, parkErr = svc.Park(ctx, &guestpb.ParkRequest{Key: "a-tree", Helper: ref})
		}
		return freeze(ctx, s, frozen)
	}
	table, err := newSlots(records, nil, slotCheckouts, system)
	if err != nil {
		t.Fatal(err)
	}
	if err = table.start(ctx, helperStart("a", "one")); err != nil {
		t.Fatal(err)
	}
	mark(t, cutPath(records, "a", "a-tree"))
	for count := uint64(1); count <= 2; count++ {
		if err = table.quiesce(ctx, ref); err != nil {
			t.Fatal(err)
		}
		if len(during) != 1 || during[0].State != slotActive || during[0].Quiesces != count-1 || status.Code(parkErr) != codes.FailedPrecondition {
			t.Fatalf("while the helper froze its record was %+v and a park ended with %v", during, parkErr)
		}
		after, readErr := readSlotRecords(records)
		if readErr != nil || len(after) != 1 || after[0].State != slotQuiesced || after[0].Quiesces != count || !vm.frozen["a"] {
			t.Fatalf("after quiesce %d the record is %+v, %v, frozen %v", count, after, readErr, vm.frozen["a"])
		}
		// A repeat freezes nothing again.
		during = nil
		if err = table.quiesce(ctx, ref); err != nil || during != nil {
			t.Fatalf("a repeated quiesce: %v, froze again %v", err, during != nil)
		}
		if err = table.setFrozen(ctx, ref, false); err != nil {
			t.Fatal(err)
		}
	}
	// A record that cannot be written leaves the helper frozen and active,
	// with no thaw: a repeat records the quiesce without a second freeze.
	during, thaws = nil, 0
	if err = os.Chmod(records, 0o500); err != nil {
		t.Fatal(err)
	}
	err = table.quiesce(ctx, ref)
	if chmodErr := os.Chmod(records, 0o700); chmodErr != nil {
		t.Fatal(chmodErr)
	}
	recs, readErr := readSlotRecords(records)
	if err == nil || !vm.frozen["a"] || thaws != 0 || readErr != nil || recs[0].State != slotActive || recs[0].Quiesces != 2 {
		t.Fatalf("a quiesce whose record could not be written: %v, frozen %v, %d thaws, record %+v, %v", err, vm.frozen["a"], thaws, recs, readErr)
	}
	if _, _, admitErr := table.admit(ref); !errors.Is(admitErr, errPaused) {
		t.Fatalf("the frozen helper takes a process: %v", admitErr)
	}
	during = nil
	if err = table.quiesce(ctx, ref); err != nil || during != nil {
		t.Fatalf("the repeat: %v, froze again %v", err, during != nil)
	}
	if recs, readErr = readSlotRecords(records); readErr != nil || recs[0].State != slotQuiesced || recs[0].Quiesces != 3 {
		t.Fatalf("after the repeat the record is %+v, %v", recs, readErr)
	}
}

func TestAThawIsRecordedBeforeItsHelperRuns(t *testing.T) {
	ctx, records, vm := t.Context(), t.TempDir(), &countedSlots{}
	table, err := newSlots(records, nil, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	ref := &guestpb.HelperRef{RunId: "a", Generation: 3, Incarnation: "one"}
	if err = table.start(ctx, helperStart("a", "one")); err == nil {
		err = table.quiesce(ctx, ref)
	}
	if err != nil {
		t.Fatal(err)
	}
	mark(t, cutPath(records, "a", "a-tree"))
	recorded := func() slotState {
		t.Helper()
		recs, readErr := readSlotRecords(records)
		if readErr != nil || len(recs) != 1 {
			t.Fatalf("the records: %+v, %v", recs, readErr)
		}
		return recs[0].State
	}
	// A thaw whose record cannot be written leaves the helper quiesced and
	// frozen, also at its repeat.
	if err = os.Chmod(records, 0o500); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		err = table.setFrozen(ctx, ref, false)
		_, _, admitErr := table.admit(ref)
		if err == nil || !vm.frozen["a"] || !errors.Is(admitErr, errPaused) {
			t.Fatalf("a thaw whose record could not be written: %v, frozen %v, a process: %v", err, vm.frozen["a"], admitErr)
		}
	}
	if err = os.Chmod(records, 0o700); err != nil {
		t.Fatal(err)
	}
	if recorded() != slotQuiesced {
		t.Fatal("the record says the helper runs")
	}
	// The thaw that can write it records the helper as active, then thaws.
	// Its freezer thaws and then fails.
	vm.unthawable = errors.New("the thaw was not confirmed")
	if err = table.setFrozen(ctx, ref, false); !errors.Is(err, vm.unthawable) || recorded() != slotActive || vm.frozen["a"] {
		t.Fatalf("a thaw that was not confirmed: %v, record %s, frozen %v", err, recorded(), vm.frozen["a"])
	}
	if _, release, admitErr := table.admit(ref); admitErr != nil {
		t.Fatalf("the helper takes no process after its thaw: %v", admitErr)
	} else {
		release()
	}
	// The next quiesce freezes the helper again before it records.
	vm.unthawable = nil
	if err = table.quiesce(ctx, ref); err != nil || !vm.frozen["a"] || recorded() != slotQuiesced {
		t.Fatalf("the quiesce after it: %v, frozen %v, record %s", err, vm.frozen["a"], recorded())
	}
}

func TestParkWritesItsKeptRefThroughNoSymbolicRef(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	head := h.worked(t)
	theirs := h.moved(t)
	runGit(t, h.parent, "symbolic-ref", keptOfA, "refs/heads/task/a")
	reply, err := h.svc.Park(ctx, h.park("a", false))
	if err != nil || reply.GetHead() != head || reply.GetKept() != keptOfA {
		t.Fatalf("the park: %v, head %s kept %q; want head %s kept %s", err, reply.GetHead(), reply.GetKept(), head, keptOfA)
	}
	if at := runGit(t, h.parent, "rev-parse", "refs/heads/task/a", keptOfA); at != theirs+"\n"+head {
		t.Fatalf("the checkout holds its branch and the kept ref at %q, want %s and %s", at, theirs, head)
	}
	if target := runGitQuiet(h.parent, "symbolic-ref", "--quiet", keptOfA); target != "" {
		t.Fatalf("the kept ref still points at %s", target)
	}
}

func TestParkKeepsABranchWhoseNameAnotherBranchEndsWith(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	head := h.worked(t)
	// The session removed its copy of the branch and has another whose name
	// ends with the full name of that one, at the commit the tree was cut at.
	runGit(t, h.parent, "branch", "-D", "task/a")
	runGit(t, h.parent, "update-ref", "refs/heads/refs/heads/task/a", h.base)
	reply, err := h.svc.Park(ctx, h.park("a", false))
	if err != nil || reply.GetHead() != head || reply.GetKept() != keptOfA {
		t.Fatalf("the park: %v, head %s kept %q; want head %s kept %s", err, reply.GetHead(), reply.GetKept(), head, keptOfA)
	}
	if refs := runGitQuiet(h.parent, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/task/", "refs/heads/refs/"); refs != "refs/heads/refs/heads/task/a "+h.base {
		t.Fatalf("the checkout's branches after the park: %q", refs)
	}
}

func TestARepeatedParkWithDiscardFindsTheBranchItKept(t *testing.T) {
	if !apartFromTheReaper(t) {
		return
	}
	ctx, h := t.Context(), newTreeHost(t)
	head := h.worked(t)
	refs := filepath.Join(h.parent, ".git", "refs")
	if err := os.WriteFile(filepath.Join(refs, "heads", "task", "a.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// The second park stands for one that follows a park which stopped
	// before it marked the tree, with the kept ref locked by then.
	for i := range 2 {
		reply, err := h.svc.Park(ctx, h.park("a", true))
		if err != nil || reply.GetHead() != head || reply.GetKept() != keptOfA || reply.GetDropped() {
			t.Fatalf("park %d: %v, head %s kept %q dropped %v; want head %s kept %s", i, err, reply.GetHead(), reply.GetKept(), reply.GetDropped(), head, keptOfA)
		}
		if err = os.Remove(parkedPath(h.svc.slots.records, "a", "a-tree")); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(refs, "cloudfield", "helpers", "a", "one", "task", "a.lock"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAQuiesceWhoseFreezeFailsLeavesTheHelperActive(t *testing.T) {
	ctx, records, vm := t.Context(), t.TempDir(), &countedSlots{}
	table, err := newSlots(records, nil, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	ref := &guestpb.HelperRef{RunId: "a", Generation: 3, Incarnation: "one"}
	if err = table.start(ctx, helperStart("a", "one")); err != nil {
		t.Fatal(err)
	}
	mark(t, cutPath(records, "a", "a-tree"))
	// runs says the helper is recorded as active and takes a process.
	runs := func(after string) {
		t.Helper()
		recs, readErr := readSlotRecords(records)
		if readErr != nil || len(recs) != 1 || recs[0].State != slotActive {
			t.Fatalf("after %s the record is %+v, %v", after, recs, readErr)
		}
		_, release, admitErr := table.admit(ref)
		if admitErr != nil {
			t.Fatalf("after %s the helper takes no process: %v", after, admitErr)
		}
		release()
	}
	vm.unfreezable = errors.New("the freeze did not end")
	if err = table.quiesce(ctx, ref); !errors.Is(err, vm.unfreezable) {
		t.Fatalf("a quiesce whose freeze failed: %v", err)
	}
	runs("a quiesce whose freeze failed")
	// The next quiesce is the helper's first: the failed one was never
	// recorded.
	vm.unfreezable = nil
	if err = table.quiesce(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if recs, readErr := readSlotRecords(records); readErr != nil || recs[0].State != slotQuiesced || recs[0].Quiesces != 1 {
		t.Fatalf("after the quiesce the record is %+v, %v", recs, readErr)
	}
	// A freeze of the frozen helper has nothing to do, so it cannot fail
	// and thaw it.
	vm.unfreezable = errors.New("the freeze did not end")
	if err = table.setFrozen(ctx, ref, true); err != nil || !vm.frozen["a"] {
		t.Fatalf("a freeze of a quiesced helper: %v, frozen %v", err, vm.frozen["a"])
	}
	// The VM boots and cannot freeze the helper, which has no process then:
	// it stays quiesced through a quiesce and a freeze that fail too, and
	// the next quiesce freezes it without counting again.
	if table, err = newSlots(records, nil, slotCheckouts, vm.system()); err != nil {
		t.Fatal(err)
	}
	table.recover(ctx)
	for name, call := range map[string]func() error{
		"quiesce": func() error { return table.quiesce(ctx, ref) },
		"freeze":  func() error { return table.setFrozen(ctx, ref, true) },
	} {
		if err = call(); !errors.Is(err, vm.unfreezable) {
			t.Fatalf("a %s that failed after the boot: %v", name, err)
		}
		if _, _, admitErr := table.admit(ref); !errors.Is(admitErr, errPaused) {
			t.Fatalf("after a %s that failed the helper takes a process: %v", name, admitErr)
		}
	}
	vm.unfreezable = nil
	if err = table.quiesce(ctx, ref); err != nil || !vm.frozen["a"] {
		t.Fatalf("the quiesce after the boot: %v, frozen %v", err, vm.frozen["a"])
	}
	if recs, readErr := readSlotRecords(records); readErr != nil || recs[0].State != slotQuiesced || recs[0].Quiesces != 1 {
		t.Fatalf("after the boot the record is %+v, %v", recs, readErr)
	}
}
