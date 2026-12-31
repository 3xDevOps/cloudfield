package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// fakeHelperGuest is a guest and its git service that record the helper
// calls they get, in order. fail answers a call by its name and how many
// times it was made before; hang makes a call wait for its deadline.
type fakeHelperGuest struct {
	stats []guest.HelperSample
	mu    sync.Mutex
	calls []string
	fail  func(call string, made int) error
	hang  func(call string, made int) bool
	// refused is what a copy without discard refuses.
	refused map[string]string
	parked  guest.Parked
	// quiesced tells a park or copy that came before a quiesce succeeded.
	quiesced bool
	// answered records the discard flag for each tree parked since the
	// last thaw. A plain park cannot reuse an answer made with discard.
	answered map[string]bool
	started  []guest.HelperSpec
	// noKeepers is a guest from before helpers had root's directories.
	noKeepers bool
	// shown is a guest that shows a helper directories of its layer inside
	// one of its own.
	shown bool
	// conversation is what a read of the helper's layer sends: a path
	// starts a file, an empty one carries more of it. asked are the
	// patterns of the last read.
	conversation []sentFile
	asked        []string
	// wrote is what WriteHomeFiles got, by home and path, and held the
	// files it answers the home held already.
	wrote map[string]string
	held  []string
	// setsAsked is every set of session-directory files the guest was asked
	// to take and sets those it took; failSet refuses one.
	setsAsked, sets [][]guest.HelperFile
	failSet         func(ctx context.Context, files []guest.HelperFile) error
}

func (f *fakeHelperGuest) HelperStats(context.Context) ([]guest.HelperSample, error) {
	return f.stats, nil
}

func (f *fakeHelperGuest) SetHelperFiles(ctx context.Context, _ guest.HelperRef, files []guest.HelperFile) error {
	f.mu.Lock()
	f.setsAsked = append(f.setsAsked, files)
	fail := f.failSet
	f.mu.Unlock()
	if fail != nil {
		if err := fail(ctx, files); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets = append(f.sets, files)
	return nil
}

func (f *fakeHelperGuest) did(ctx context.Context, call string) error {
	f.mu.Lock()
	made := 0
	for _, c := range f.calls {
		if c == call {
			made++
		}
	}
	f.calls = append(f.calls, call)
	fail, hang := f.fail, f.hang
	f.mu.Unlock()
	// No call reaches a guest for a caller that is gone.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("guest: %s: %w", call, status.FromContextError(err).Err())
	}
	if hang != nil && hang(call, made) {
		<-ctx.Done()
		return fmt.Errorf("guest: %s: %w", call, status.FromContextError(ctx.Err()).Err())
	}
	if fail != nil {
		return fail(call, made)
	}
	return nil
}

func (f *fakeHelperGuest) made() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeHelperGuest) Ping(context.Context) (guest.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return guest.Info{Helpers: true, HelperKeepers: !f.noKeepers, HelperShown: f.shown}, nil
}
func (f *fakeHelperGuest) StartHelper(ctx context.Context, spec guest.HelperSpec) error {
	f.mu.Lock()
	f.started = append(f.started, spec)
	f.mu.Unlock()
	return f.did(ctx, "start")
}
func (f *fakeHelperGuest) FreezeHelper(ctx context.Context, _ guest.HelperRef, frozen bool) error {
	if frozen {
		return f.did(ctx, "freeze")
	}
	err := f.did(ctx, "thaw")
	// A thawed helper's trees may change again, so the guest parks none
	// before the next quiesce.
	f.mu.Lock()
	f.quiesced = f.quiesced && err != nil
	if err == nil {
		f.answered = nil
	}
	f.mu.Unlock()
	return err
}
func (f *fakeHelperGuest) QuiesceHelper(ctx context.Context, _ guest.HelperRef) error {
	err := f.did(ctx, "quiesce")
	f.mu.Lock()
	f.quiesced = f.quiesced || err == nil
	f.mu.Unlock()
	return err
}
func (f *fakeHelperGuest) CopyHelperHome(ctx context.Context, _ guest.HelperRef, discard bool) (guest.HelperCopy, error) {
	call := "copy"
	if discard {
		call = "copy-discard"
	}
	if err := f.needsQuiesce(call); err != nil {
		return guest.HelperCopy{}, err
	}
	if err := f.did(ctx, call); err != nil {
		return guest.HelperCopy{}, err
	}
	return guest.HelperCopy{Kept: []string{"/home/dev/.agent/index"}, Refused: f.refused, Dropped: discard && len(f.refused) > 0}, nil
}
func (f *fakeHelperGuest) RemoveHelper(ctx context.Context, _ guest.HelperRef) error {
	return f.did(ctx, "remove")
}
func (f *fakeHelperGuest) Cut(ctx context.Context, _ guest.HelperRef, key string) error {
	return f.did(ctx, "cut "+key)
}
func (f *fakeHelperGuest) Park(ctx context.Context, _ guest.HelperRef, key string, discard bool) (guest.Parked, error) {
	call := "park " + key
	if discard {
		call = "park-discard " + key
	}
	if err := f.needsQuiesce(call); err != nil {
		return guest.Parked{}, err
	}
	f.mu.Lock()
	withDiscard, ok := f.answered[key]
	answered := ok && (!withDiscard || discard)
	if answered {
		f.calls = append(f.calls, call)
	}
	f.mu.Unlock()
	if answered {
		return f.parked, ctx.Err()
	}
	if err := f.did(ctx, call); err != nil {
		return guest.Parked{}, err
	}
	f.mu.Lock()
	if f.answered == nil {
		f.answered = map[string]bool{}
	}
	f.answered[key] = discard
	f.mu.Unlock()
	return f.parked, nil
}

func (f *fakeHelperGuest) needsQuiesce(call string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.quiesced {
		f.calls = append(f.calls, call+" before a quiesce")
		return status.Error(codes.FailedPrecondition, "the helper is not quiesced")
	}
	return nil
}

// fakeHelperSlots keeps one slot's state as the store would.
type fakeHelperSlots struct {
	mu     sync.Mutex
	state  string
	moves  []string
	head   string
	kept   string
	failTo string
}

func (f *fakeHelperSlots) MoveHelperSlot(_ context.Context, _ domain.RunID, _ string, to string, _ time.Time, from ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Contains(from, f.state) || to == f.failTo {
		return store.ErrConflict
	}
	f.state = to
	f.moves = append(f.moves, to)
	return nil
}

func (f *fakeHelperSlots) SetHelperSlotParked(_ context.Context, _ domain.RunID, _, head, kept string, _ bool, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.head, f.kept = head, kept
	return nil
}

type helperEndCase struct {
	guest    *fakeHelperGuest
	slots    *fakeHelperSlots
	unlinked []uint32
	ender    helperEnder
	slot     *store.HelperSlot
}

func newHelperEndCase(state string) *helperEndCase {
	c := &helperEndCase{
		guest: &fakeHelperGuest{parked: guest.Parked{Head: "c0ffee"}},
		slots: &fakeHelperSlots{state: state},
		slot:  &store.HelperSlot{Run: "run-helper", Host: "run-host", Incarnation: "life", State: state},
	}
	c.ender = helperEnder{
		guest: c.guest, git: c.guest, slots: c.slots, now: time.Now,
		limits:  helperLimits{Quiesce: 20 * time.Millisecond, Thaw: 20 * time.Millisecond, Park: 20 * time.Millisecond, Copy: 20 * time.Millisecond, Remove: 20 * time.Millisecond, Tries: 3},
		removed: func(ports []uint32) error { c.unlinked = append(c.unlinked, ports...); return nil },
	}
	return c
}

func (c *helperEndCase) end(t *testing.T, discard bool) (ended helperEnded, err error) {
	t.Helper()
	// Only a guest waiting on ctx.Done should run out its deadline.
	synctest.Test(t, func(t *testing.T) {
		ended, err = c.ender.end(t.Context(), c.slot, []string{"main", "docs"}, []uint32{65536, 65537}, discard)
	})
	return ended, err
}

func TestAHelperEndsInTheGuestsOrder(t *testing.T) {
	t.Parallel()
	c := newHelperEndCase(store.HelperPlaced)
	c.guest.parked = guest.Parked{Head: "c0ffee", Kept: "refs/cloudfield/helpers/run-helper/life/work"}
	ended, err := c.end(t, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"quiesce", "park main", "park docs", "copy", "remove"}
	if got := c.guest.made(); !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	// The kept ref is the guest's answer, read and not built.
	if ended.Head != "c0ffee" || ended.KeptRef != c.guest.parked.Kept || c.slots.head != "c0ffee" || c.slots.kept != c.guest.parked.Kept {
		t.Fatalf("ended = %+v, slot head %q kept %q", ended, c.slots.head, c.slots.kept)
	}
	if !slices.Equal(ended.Kept, []string{"/home/dev/.agent/index"}) {
		t.Fatalf("kept files = %v, want the guest's list for the session", ended.Kept)
	}
	if !slices.Equal(c.slots.moves, []string{store.HelperEnding, store.HelperRemoved}) || !slices.Equal(c.unlinked, []uint32{65536, 65537}) {
		t.Fatalf("slot moves = %v, unlinked ports = %v", c.slots.moves, c.unlinked)
	}
}

func TestAFailedQuiesceIsRepeatedThenThawedAndNeverParked(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(*fakeHelperGuest)
		calls []string
	}{
		{"the guest refuses", func(g *fakeHelperGuest) {
			g.fail = func(call string, _ int) error {
				if call == "quiesce" {
					return status.Error(codes.Internal, "write the helper's record: no space left on device")
				}
				return nil
			}
		}, []string{"quiesce", "thaw"}},
		{"the guest does not answer", func(g *fakeHelperGuest) {
			g.hang = func(call string, _ int) bool { return call == "quiesce" }
		}, []string{"quiesce", "quiesce", "quiesce", "thaw"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newHelperEndCase(store.HelperPlaced)
			tc.setup(c.guest)
			_, err := c.end(t, true)
			if !errors.Is(err, errQuiesce) {
				t.Fatalf("end = %v, want errQuiesce", err)
			}
			if got := c.guest.made(); !slices.Equal(got, tc.calls) {
				t.Fatalf("calls = %v, want %v", got, tc.calls)
			}
			if c.slots.state != store.HelperPlaced || len(c.unlinked) != 0 {
				t.Fatalf("slot = %s, unlinked = %v; want a placed helper with its sockets", c.slots.state, c.unlinked)
			}
		})
	}
}

func TestAHelperCallCutShortIsRepeatedNotSkipped(t *testing.T) {
	t.Parallel()
	for _, call := range []string{"quiesce", "park main", "park docs", "copy", "remove"} {
		t.Run(call, func(t *testing.T) {
			t.Parallel()
			c := newHelperEndCase(store.HelperPlaced)
			c.guest.hang = func(made string, before int) bool { return made == call && before == 0 }
			if _, err := c.end(t, false); err != nil {
				t.Fatal(err)
			}
			var want []string
			for _, step := range []string{"quiesce", "park main", "park docs", "copy", "remove"} {
				want = append(want, step)
				if step == call {
					want = append(want, step)
				}
			}
			if got := c.guest.made(); !slices.Equal(got, want) {
				t.Fatalf("calls = %v, want %v", got, want)
			}
			if c.slots.state != store.HelperRemoved {
				t.Fatalf("slot = %s, want removed", c.slots.state)
			}
		})
	}
	// A call that never answers ends the attempt where it stands: nothing
	// after it is made, and the slot stays ending for the next attempt.
	c := newHelperEndCase(store.HelperPlaced)
	c.guest.hang = func(made string, _ int) bool { return made == "park docs" }
	if _, err := c.end(t, false); err == nil {
		t.Fatal("end with a park that never answers succeeded")
	}
	if got, want := c.guest.made(), []string{"quiesce", "park main", "park docs", "park docs", "park docs"}; !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	if c.slots.state != store.HelperEnding {
		t.Fatalf("slot = %s, want ending", c.slots.state)
	}
}

func TestAHelperEndedWithDiscardLeavesBehindWhatWasRefused(t *testing.T) {
	t.Parallel()
	c := newHelperEndCase(store.HelperPlaced)
	c.guest.refused = map[string]string{"/home/dev/.agent/link": "a symbolic link"}
	c.guest.fail = func(call string, _ int) error {
		if call == "park docs" {
			return status.Error(codes.FailedPrecondition, "the tree has uncommitted files")
		}
		return nil
	}
	if _, err := c.end(t, false); err == nil || !strings.Contains(err.Error(), "uncommitted files") {
		t.Fatalf("end without discard = %v, want the park's refusal", err)
	}
	if c.slots.state != store.HelperEnding {
		t.Fatalf("slot after a refused park = %s, want ending", c.slots.state)
	}
	c.slot.State = store.HelperEnding
	ended, err := c.end(t, true)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"quiesce", "park main", "park docs", "quiesce", "park main", "park docs", "park-discard docs", "copy", "copy-discard", "remove"}
	if got := c.guest.made(); !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	if ended.Refused["/home/dev/.agent/link"] != "a symbolic link" || c.slots.state != store.HelperRemoved {
		t.Fatalf("ended = %+v, slot = %s", ended, c.slots.state)
	}
}

// A start that failed after its slot was written ends through the same
// order and leaves no slot starting, whether or not the guest holds the
// helper still.
func TestAFailedStartLeavesNoStartingSlot(t *testing.T) {
	t.Parallel()
	c := newHelperEndCase(store.HelperStarting)
	if _, err := c.end(t, true); err != nil {
		t.Fatal(err)
	}
	if got, want := c.guest.made(), []string{"quiesce", "park main", "park docs", "copy", "remove"}; !slices.Equal(got, want) || c.slots.state != store.HelperRemoved {
		t.Fatalf("calls = %v, slot = %s", got, c.slots.state)
	}
	c = newHelperEndCase(store.HelperStarting)
	c.guest.hang = func(call string, _ int) bool { return call == "quiesce" }
	if _, err := c.end(t, true); !errors.Is(err, errQuiesce) {
		t.Fatalf("end = %v, want errQuiesce", err)
	}
	if c.slots.state != store.HelperEnding {
		t.Fatalf("slot of a start that failed and could not be quiesced = %s, want ending", c.slots.state)
	}
}

type sentFile struct{ path, data string }

func (f *fakeHelperGuest) ReadHelperConversation(ctx context.Context, _ guest.HelperRef, patterns []string, take func(string, []byte) error) error {
	if err := f.needsQuiesce("read"); err != nil {
		return err
	}
	if err := f.did(ctx, "read"); err != nil {
		return err
	}
	f.mu.Lock()
	f.asked = patterns
	files := slices.Clone(f.conversation)
	f.mu.Unlock()
	for _, file := range files {
		if err := take(file.path, []byte(file.data)); err != nil {
			return err
		}
	}
	return nil
}
func (f *fakeHelperGuest) WriteHomeFiles(ctx context.Context, home string, files func(func(string, []byte) error) error) (written, kept []string, err error) {
	if err = f.did(ctx, "write"); err != nil {
		return nil, nil, err
	}
	got := map[string]string{}
	var name string
	err = files(func(path string, data []byte) error {
		if path != "" {
			name = home + "/" + path
			written = append(written, path)
		}
		got[name] += string(data)
		return nil
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wrote = got
	return written, f.held, err
}

func TestCleanHelperWithLockedBranchKeepsItsWork(t *testing.T) {
	c := newHelperEndCase(store.HelperPlaced)
	c.guest.fail = func(call string, _ int) error {
		if call == "park main" {
			return &guest.GitError{Reason: guest.ReasonCheckoutNotTaken, Message: "branch locked"}
		}
		return nil
	}
	c.guest.parked = guest.Parked{Head: "c0ffee", Kept: "refs/cloudfield/helpers/run-helper/life/work"}
	ended, err := c.end(t, true)
	if err != nil || ended.Discarded || ended.KeptRef == "" || !slices.Contains(c.guest.made(), "park-discard main") {
		t.Fatalf("park beside locked branch = %+v, %v", ended, err)
	}
	note := helperEndNote("run-parent", ended, true)
	if !strings.Contains(note, ended.Head) || !strings.Contains(note, ended.KeptRef) || strings.Contains(note, "moved or removed") || strings.Contains(note, "was not kept") {
		t.Fatalf("note for a locked branch = %q", note)
	}
}
