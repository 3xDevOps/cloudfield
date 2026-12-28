package gitengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// ctxLog is an event log that, like the server's, refuses an append under
// an ended context, and every append while failing is set.
type ctxLog struct{ failing atomic.Bool }

func (l *ctxLog) Append(ctx context.Context, _ events.Event) error {
	if l.failing.Load() {
		return errors.New("event log unavailable")
	}
	return ctx.Err()
}

func (*ctxLog) Read(context.Context, events.Filter, uint64, uint64, int) ([]events.Event, error) {
	return nil, nil
}

func (*ctxLog) ReadBefore(context.Context, events.Filter, uint64, uint64, int) ([]events.Event, error) {
	return nil, nil
}
func (*ctxLog) LastSeq(context.Context) (uint64, error) { return 0, nil }
func (*ctxLog) Close() error                            { return nil }

// vmDiffs gives r's engine a bus over a ctxLog and returns the log and the
// next run.diff it publishes, or nil after wait.
func vmDiffs(t *testing.T, r *baseReceive) (*ctxLog, func(wait time.Duration) *events.RunDiffPayload) {
	t.Helper()
	log := &ctxLog{}
	bus, err := events.NewInProc(t.Context(), log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	r.e.cfg.Bus = bus
	if _, err = r.e.registerWatch("ws", baseRun, r.meta); err != nil {
		t.Fatal(err)
	}
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunDiff}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	return log, func(wait time.Duration) *events.RunDiffPayload {
		select {
		case ev := <-sub.Events():
			p := ev.Payload.(events.RunDiffPayload)
			return &p
		case <-time.After(wait):
			return nil
		}
	}
}

// failVMSnapshot records a snapshot the VM reports as failed and returns
// the not-current state published for it.
func failVMSnapshot(t *testing.T, w *vmWatch, next func(time.Duration) *events.RunDiffPayload) events.DiffNotCurrent {
	t.Helper()
	data, err := json.Marshal(events.RunDiffPayload{NotCurrent: &events.DiffNotCurrent{Error: "git add: disk full"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = w.record(data); err != nil {
		t.Fatal(err)
	}
	got := next(10 * time.Second)
	if got == nil || got.NotCurrent == nil {
		t.Fatalf("a failed VM snapshot published %+v, want the diff not current", got)
	}
	return *got.NotCurrent
}

func TestVMSwitchDuringRepeatedSnapshotFailureSurvivesRecovery(t *testing.T) {
	r := newBaseReceive(t)
	_, next := vmDiffs(t, r)
	w := r.watch(t)
	first := failVMSnapshot(t, w, next)
	var saved string
	r.e.cfg.OnCheckoutBranch = func(_ context.Context, run domain.RunID, repo domain.WorkspaceID, name string) error {
		if run != baseRun || repo != "" {
			t.Fatalf("unexpected checkout %s/%s", run, repo)
		}
		saved = name
		return nil
	}
	failed, err := json.Marshal(events.RunDiffPayload{WorkingBranch: "backports/auth", NotCurrent: &events.DiffNotCurrent{Error: "git add: disk full"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = w.record(failed); err != nil {
		t.Fatal(err)
	}
	got := next(5 * time.Second)
	if got == nil || got.NotCurrent == nil || !got.NotCurrent.Since.Equal(first.Since) || got.WorkingBranch != "backports/auth" || saved != got.WorkingBranch {
		t.Fatalf("same failure after switching published %+v, saved %q", got, saved)
	}
	tree, data := r.reportedSnapshot(t)
	if err = w.record(data); err != nil {
		t.Fatal(err)
	}
	if got = next(5 * time.Second); got == nil || got.NotCurrent != nil || got.Tree != tree || saved != "backports/auth" {
		t.Fatalf("recovery without another switch published %+v, saved %q", got, saved)
	}
}

// A tree whose file list is too long to list is recorded and acknowledged;
// only its list is marked not current, from the first moment it stopped
// being current until a tree whose list is shown.
func TestATreeTooLongToListMarksTheDiffNotCurrent(t *testing.T) {
	r := newBaseReceive(t)
	_, next := vmDiffs(t, r)
	w := r.watch(t)
	dir := t.TempDir()
	tooLong, calls := filepath.Join(dir, "too-long"), filepath.Join(dir, "raw-calls")
	if err := os.WriteFile(tooLong, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	useGitWrapper(t, r.e, filepath.Join(dir, "git"), fmt.Sprintf(`case " $* " in *" --raw "*) echo >> %q; [ -e %q ] && exec head -c 17000000 /dev/zero ;; esac`, calls, tooLong))
	rawCalls := func() int {
		data, _ := os.ReadFile(calls)
		return len(data)
	}
	tree, data := r.reportedSnapshot(t)
	if err := w.record(data); err != nil {
		t.Fatalf("a tree too long to list = %v, want it recorded", err)
	}
	if got := gitOutput(t, r.store(t), "rev-parse", snapshotPublishedRef); got != tree {
		t.Fatalf("%s is %s after a tree too long to list, want the tree %s", snapshotPublishedRef, got, tree)
	}
	got := next(10 * time.Second)
	if got == nil || got.NotCurrent == nil || got.NotCurrent.Error != "2 files changed: too many to list." || len(got.Files) != 0 {
		t.Fatalf("a new session's tree too long to list published %+v, want the diff not current with the count of its 2 changed files", got)
	}
	marker := filepath.Join(r.store(t), notCurrentFile)
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("a tree too long to list kept no not-current state: %v", err)
	}
	listed := rawCalls()
	if err := w.record(data); err != nil {
		t.Fatalf("the same tree sent again = %v, want it acknowledged", err)
	}
	if again := next(2 * time.Second); again != nil || rawCalls() != listed {
		t.Fatalf("the same tree sent again published %+v and listed its files %d more times, want nothing", again, rawCalls()-listed)
	}
	first := failVMSnapshot(t, w, next)
	if !first.Since.Equal(got.NotCurrent.Since) {
		t.Fatalf("a failure after a tree too long to list is not current since %v, want since %v", first.Since, got.NotCurrent.Since)
	}
	switched, err := json.Marshal(events.RunDiffPayload{Tree: tree, Head: gitOutput(t, r.checkout, "rev-parse", "HEAD"), WorkingBranch: "topic/fix"})
	if err != nil {
		t.Fatal(err)
	}
	if err = w.record(switched); err != nil {
		t.Fatalf("a tree too long to list after a failure = %v, want it recorded", err)
	}
	got = next(10 * time.Second)
	if got == nil || got.WorkingBranch != "topic/fix" || got.NotCurrent == nil || got.NotCurrent.Error != "2 files changed: too many to list." || !got.NotCurrent.Since.Equal(first.Since) {
		t.Fatalf("a tree too long to list published %+v, want the diff still not current since %v", got, first.Since)
	}
	if err = os.Remove(tooLong); err != nil {
		t.Fatal(err)
	}
	r.write(t, "more.txt", "a listable change\n")
	r.commit(t, "more")
	_, data = r.reportedSnapshot(t)
	if err = w.record(data); err != nil {
		t.Fatalf("a listable tree = %v, want it recorded", err)
	}
	if got = next(10 * time.Second); got == nil || got.NotCurrent != nil || len(got.Files) == 0 {
		t.Fatalf("a listable tree after one too long to list published %+v, want its files as current", got)
	}
	if _, err = os.Stat(marker); !errors.Is(err, os.ErrNotExist) || w.notCurrent != nil {
		t.Fatalf("a listable tree left the not-current state %+v, marker: %v", w.notCurrent, err)
	}
}

// A record cut short when the session's watch stops still marks the diff
// not current.
func TestARecordCutShortByStopMarksTheDiffNotCurrent(t *testing.T) {
	r := newBaseReceive(t)
	_, next := vmDiffs(t, r)
	w := r.watch(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w.ctx = ctx
	_, data := r.reportedSnapshot(t)
	if err := w.record(data); err == nil {
		t.Fatal("a record under a stopped watch recorded the snapshot")
	}
	if got := next(5 * time.Second); got == nil || got.NotCurrent == nil {
		t.Fatalf("a record cut short by stop published %+v, want the diff not current", got)
	}
}

// A not-current state kept from before a restart is published again when
// the watch starts, since the last event may say current.
func TestAKeptNotCurrentStateIsPublishedAtStart(t *testing.T) {
	r := newBaseReceive(t)
	_, next := vmDiffs(t, r)
	kept := events.DiffNotCurrent{Since: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Error: vmSnapshotFailed}
	data, err := json.Marshal(kept)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(r.store(t), notCurrentFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	r.e.mu.Lock()
	delete(r.e.registry, baseRun)
	r.e.mu.Unlock()
	if err = r.e.startVMWatch(t.Context(), "ws", baseRun, r.meta); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.e.stopDiffWatch(baseRun, false) })
	if got := next(10 * time.Second); got == nil || got.NotCurrent == nil || !got.NotCurrent.Since.Equal(kept.Since) {
		t.Fatalf("a watch started over a kept not-current state published %+v, want it not current since %v", got, kept.Since)
	}
}

// The not-current state is written before it is published, so a restart
// keeps its first failure time, and a write that failed is tried again.
func TestTheNotCurrentStateIsWrittenFirstAndAgain(t *testing.T) {
	r := newBaseReceive(t)
	log, next := vmDiffs(t, r)
	w := r.watch(t)
	marker := filepath.Join(r.store(t), notCurrentFile)
	log.failing.Store(true)
	data, err := json.Marshal(events.RunDiffPayload{NotCurrent: &events.DiffNotCurrent{Error: "disk full"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = w.record(data); err == nil {
		t.Fatal("a not-current state the bus refused reported no error")
	}
	if _, err = os.Stat(marker); err != nil {
		t.Fatalf("a not-current state the bus refused was not written first: %v", err)
	}
	log.failing.Store(false)
	if err = os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = w.record(data); err == nil {
		t.Fatal("a not-current state that could not be written reported no error")
	}
	if got := next(10 * time.Second); got == nil || got.NotCurrent == nil {
		t.Fatalf("a not-current state that could not be written published %+v, want it published anyway", got)
	}
	if err = os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	_ = w.record(data)
	if _, err = os.Stat(marker); err != nil {
		t.Fatalf("a not-current state whose write failed was not written on the same failure again: %v", err)
	}
}

// A recovered tree publishes current only once the kept not-current state
// is gone, so a restart never brings back a state the last event denies.
func TestARecoveredTreeForgetsTheNotCurrentStateFirst(t *testing.T) {
	r := newBaseReceive(t)
	_, next := vmDiffs(t, r)
	w := r.watch(t)
	failVMSnapshot(t, w, next)
	marker := filepath.Join(r.store(t), notCurrentFile)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(marker, "stuck"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, data := r.reportedSnapshot(t)
	_ = w.record(data)
	for got := next(2 * time.Second); got != nil; got = next(2 * time.Second) {
		if got.NotCurrent == nil {
			t.Fatalf("published %+v as current while the kept not-current state could not be removed", got)
		}
	}
}

// A tree published while its record's acknowledgement fails keeps the
// first failure's time on the not-current state that follows.
func TestAFailedAcknowledgementKeepsTheFirstFailureTime(t *testing.T) {
	r := newBaseReceive(t)
	_, next := vmDiffs(t, r)
	w := r.watch(t)
	first := failVMSnapshot(t, w, next)
	if err := os.WriteFile(filepath.Join(r.store(t), filepath.FromSlash(snapshotPublishedRef)+".lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, data := r.reportedSnapshot(t)
	for range 2 {
		if err := w.record(data); err == nil {
			t.Fatal("a record whose acknowledgement could not take its ref lock succeeded")
		}
		var last *events.RunDiffPayload
		for got := next(2 * time.Second); got != nil; got = next(2 * time.Second) {
			last = got
		}
		if last == nil || last.NotCurrent == nil || !last.NotCurrent.Since.Equal(first.Since) {
			t.Fatalf("after a failed acknowledgement the last run.diff is %+v, want not current since %v", last, first.Since)
		}
	}
}

// refusingGuest is packingGuest whose object copy fails with its own text.
type refusingGuest struct{ packingGuest }

func (refusingGuest) Objects(*guestpb.ObjectsRequest, grpc.ServerStreamingServer[guestpb.Chunk]) error {
	return errors.New("planted guest words")
}

// A record the server could not finish is shown with the server's own
// sentence; nothing the guest's git service said reaches the error.
func TestAFailedRecordShowsOnlyTheServersSentence(t *testing.T) {
	r := newBaseReceiveServing(t, func(checkout string) guestpb.GitServer {
		return refusingGuest{packingGuest{checkout: checkout}}
	})
	_, next := vmDiffs(t, r)
	w := r.watch(t)
	_, data := r.reportedSnapshot(t)
	if err := w.record(data); err == nil || !strings.Contains(err.Error(), "planted guest words") {
		t.Fatalf("a record the guest refused = %v, want its error", err)
	}
	got := next(10 * time.Second)
	if got == nil || got.NotCurrent == nil || got.NotCurrent.Error != vmRecordFailed || got.NotCurrent.Reported != "" {
		t.Fatalf("a record the guest refused published %+v, want only the server's sentence", got)
	}
	// The guest's own value, quoted in the server's refusal of it.
	planted, err := json.Marshal(events.RunDiffPayload{Tree: strings.Repeat("a", 40), Base: "planted sentence from the guest"})
	if err != nil {
		t.Fatal(err)
	}
	w.notCurrent = nil
	if err = w.record(planted); err == nil {
		t.Fatal("a payload with a sentence for its base was recorded")
	}
	got = next(10 * time.Second)
	if got == nil || got.NotCurrent == nil || got.NotCurrent.Error != vmRecordFailed {
		t.Fatalf("a payload with a sentence for its base published %+v, want only the server's sentence", got)
	}
}
