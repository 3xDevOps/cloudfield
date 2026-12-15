package gitengine

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// Only a refusal a person acts on is one: a check still running, and a check
// past its limit that is checked again later, are not.
func TestOnlyARefusalAPersonActsOnIsRefused(t *testing.T) {
	ceiling := fmt.Errorf("gitengine: %w: the check passed its 2h0m0s limit, the longest a check gets", ErrObjectsRefused)
	again := fmt.Errorf("pack/x: %w", fmt.Errorf("%w: %w", ErrObjectsRefused, checkAgain{errors.New("checked again from later")}))
	if !Refused(ceiling) {
		t.Error("a check past the ceiling is not a refusal")
	}
	for name, err := range map[string]error{
		"a check still running":           fmt.Errorf("gitengine: %w", ErrObjectsChecking),
		"a check that is checked again":   again,
		"a failure that is not a refusal": errors.New("disk full"),
	} {
		if Refused(err) {
			t.Errorf("%s is a refusal", name)
		}
	}
}

// A diff a refusal stopped is recorded for its session, with when the diff
// stopped being current, until a state that is no refusal, a current diff or
// the watch's stop.
func TestADiffARefusalStoppedIsRecorded(t *testing.T) {
	e := &Engine{registry: map[domain.RunID]runInfo{"extra-key": {workspace: "ws-extra", extra: "run-1"}}}
	since := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	e.noteRefused("run-1", &events.DiffNotCurrent{Since: since, Error: "being checked"})
	if _, _, ok := e.ObjectsRefused("run-1"); ok {
		t.Fatal("a diff not current for no refusal is recorded")
	}
	e.noteRefused("extra-key", &events.DiffNotCurrent{Since: since, Error: "refused", Refused: true})
	if repo, got, ok := e.ObjectsRefused("run-1"); !ok || repo != "ws-extra" || !got.Since.Equal(since) {
		t.Fatalf("ObjectsRefused after a refusal in an extra repository = %q, %+v, %v", repo, got, ok)
	}
	if _, _, ok := e.ObjectsRefused("run-2"); ok {
		t.Fatal("another session's refusal is recorded for run-2")
	}
	e.noteRefused("extra-key", nil)
	if _, _, ok := e.ObjectsRefused("run-1"); ok {
		t.Fatal("a diff current again is still recorded as refused")
	}
	e.noteRefused("run-1", &events.DiffNotCurrent{Since: since, Error: "refused", Refused: true})
	e.stopDiffWatch("run-1", false)
	if _, _, ok := e.ObjectsRefused("run-1"); ok {
		t.Fatal("a stopped watch's refusal is still recorded")
	}
}

// A session VM's failed snapshot its guest marks as a refusal is recorded
// with the VM's own words, and one it does not mark is not. KVM is not
// needed: the watch's own marking runs on a bare engine.
func TestAVMSnapshotMarkedRefusedIsRecorded(t *testing.T) {
	e := &Engine{cfg: Config{CheckoutsDir: t.TempDir()}}
	w := &vmWatch{e: e, run: "run-vm"}
	ceiling := "the check of the 2048-byte pack passed its 2h0m0s limit, the longest a check gets: split it in the session with git repack -a -d --max-pack-size=64m, or close the session and Discard its checkout"
	_ = w.markNotCurrent(vmSnapshotFailed, "", ceiling, true)
	if _, got, ok := e.ObjectsRefused("run-vm"); !ok || got.Error != vmSnapshotFailed || got.Reported != ceiling {
		t.Fatalf("ObjectsRefused after a refused VM snapshot = %+v, %v", got, ok)
	}
	_ = w.markNotCurrent(vmSnapshotFailed, "", "the session's objects are being checked; try again when the check ends", false)
	if _, _, ok := e.ObjectsRefused("run-vm"); ok {
		t.Fatal("a VM snapshot not marked refused is recorded")
	}
}
