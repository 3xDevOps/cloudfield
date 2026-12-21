package workerreplace

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workerrecovery"
)

var (
	lost   = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	target = workerrecovery.Target{
		Source: workerrecovery.Session{Team: "team", Worker: "worker-a", Run: "run-1", Generation: 4},
		Worker: "worker-b", Generation: 5,
	}
	point = artifact.Point{Capture: artifact.Capture{Run: "run-1", Generation: 4, Wake: 2, At: lost.Add(-time.Hour)}, Manifest: artifact.Digest{1}, Size: 5, Disk: artifact.Digest{2}}
)

// trial is one replacement over stand-ins that write down each step and
// fail the step named in fail.
type trial struct {
	steps []string
	fail  map[string]error
	// park says the recovery gives a parked checkout with the state.
	park bool
	// lostAt is what Fenced answers, each time it is asked.
	lostAt []time.Time
	// kept is what the store reads back of the handover, and readErr why
	// it cannot.
	kept    *store.Handover
	readErr error
	handed  []store.Handover
}

func (t *trial) step(name string) error {
	t.steps = append(t.steps, name)
	return t.fail[name]
}

func (t *trial) Restore(ctx context.Context, dst workerrecovery.Target, install workerrecovery.Install) (artifact.Point, error) {
	if err := t.step("restore"); err != nil {
		return artifact.Point{}, err
	}
	disks := workerrecovery.Restore{Point: point, Dirs: []string{"home"}, State: strings.NewReader("state")}
	if t.park {
		disks.Park, disks.Checkout = &artifact.Park{Point: point, Checkout: "run-1", Readable: true}, strings.NewReader("checkout")
	}
	if err := install(ctx, dst, disks); err != nil {
		return artifact.Point{}, err
	}
	return point, nil
}

func (t *trial) PrepareGit(context.Context, workerrecovery.Target, *gitengine.Engine, *guest.Git) (string, error) {
	return "head-1", t.step("prepare git")
}

func (t *trial) RestoreGit(ctx context.Context, _ workerrecovery.Target, _ *gitengine.Engine, _ *guest.Git, apply workerrecovery.ApplyFiles) error {
	if err := t.step("restore git"); err != nil {
		return err
	}
	return apply(ctx, "run-1", "head-1", "tree-1")
}

func (t *trial) Stage(_ context.Context, _ workerrecovery.Target, disks workerrecovery.Restore) error {
	for _, r := range []io.Reader{disks.State, disks.Checkout} {
		if r != nil {
			if _, err := io.Copy(io.Discard, r); err != nil {
				return err
			}
		}
	}
	return t.step("stage")
}

func (t *trial) Fresh(context.Context, workerrecovery.Target) error { return t.step("fresh") }

func (t *trial) Guest(context.Context, workerrecovery.Target) (Guest, error) {
	return held{t}, t.step("guest")
}

func (t *trial) Discard(context.Context, workerrecovery.Target) error { return t.step("discard") }

func (t *trial) HandOverRun(_ context.Context, h store.Handover) error {
	t.handed = append(t.handed, h)
	return t.step("hand over")
}

func (t *trial) RunHandover(context.Context, domain.RunID, int64) (store.Handover, error) {
	t.steps = append(t.steps, "read back")
	if t.kept == nil {
		return store.Handover{}, t.readErr
	}
	return *t.kept, nil
}

type held struct{ t *trial }

func (held) Git() *guest.Git { return nil }

func (h held) Setup(_ context.Context, head string) error { return h.t.step("setup " + head) }

func (h held) Apply(_ context.Context, key domain.RunID, head, tree string) error {
	return h.t.step("apply " + string(key) + " " + head + " " + tree)
}

func (h held) Close() error { return h.t.step("close") }

func (t *trial) replace(ctx context.Context) (artifact.Point, error) {
	asked, reserved := 0, 0
	return Replacement{
		Recovery: t, Worker: t, Records: t,
		Fenced: func(_ context.Context, src workerrecovery.Session) (time.Time, error) {
			if src != target.Source {
				return time.Time{}, errors.New("asked of another session")
			}
			at := lost
			if asked < len(t.lostAt) {
				at = t.lostAt[asked]
			}
			asked++
			return at, t.step("fenced")
		},
		Reserved: func(context.Context, workerrecovery.Target) error {
			if reserved++; reserved == 2 && t.fail["reserved again"] != nil {
				return t.step("reserved again")
			}
			return t.step("reserved")
		},
		Now: func() time.Time { return lost.Add(time.Minute) },
	}.Replace(ctx, target)
}

var (
	parkedSteps = []string{"fenced", "reserved", "restore", "stage", "fenced", "reserved", "hand over"}
	freshSteps  = []string{"fenced", "reserved", "restore", "stage", "fresh", "guest", "prepare git", "setup head-1", "restore git",
		"apply run-1 head-1 tree-1", "close", "fenced", "reserved", "hand over"}
)

func TestReplaceRestoresThenHandsOver(t *testing.T) {
	for name, c := range map[string]struct {
		park bool
		want []string
	}{"a parked checkout": {true, parkedSteps}, "a fresh checkout": {false, freshSteps}} {
		tr := &trial{park: c.park}
		got, err := tr.replace(t.Context())
		if err != nil || got != point || !slices.Equal(tr.steps, c.want) {
			t.Fatalf("%s: Replace = %+v, %v after %v; want %v", name, got, err, tr.steps, c.want)
		}
		want := store.Handover{Run: "run-1", FromMachine: "worker-a", FromGeneration: 4, ToMachine: "worker-b", ToGeneration: 5,
			Point: point, LostAt: lost, At: lost.Add(time.Minute)}
		if len(tr.handed) != 1 || tr.handed[0] != want {
			t.Fatalf("%s: handed over %+v, want %+v", name, tr.handed, want)
		}
	}
}

func TestReplaceKeepsTheSessionWhereItWasAfterAnyFailure(t *testing.T) {
	failure := errors.New("failed")
	// Before anything is staged there is nothing to discard.
	for _, at := range []string{"fenced", "reserved"} {
		tr := &trial{fail: map[string]error{at: failure}}
		if _, err := tr.replace(t.Context()); !errors.Is(err, failure) || slices.Contains(tr.steps, "restore") || slices.Contains(tr.steps, "discard") || len(tr.handed) != 0 {
			t.Fatalf("a replacement not %s = %v after %v", at, err, tr.steps)
		}
	}
	for _, at := range []string{"restore", "stage", "fresh", "guest", "prepare git", "setup head-1", "restore git", "apply run-1 head-1 tree-1", "close"} {
		tr := &trial{fail: map[string]error{at: failure}}
		_, err := tr.replace(t.Context())
		if !errors.Is(err, failure) || errors.Is(err, ErrUnknown) || tr.steps[len(tr.steps)-1] != "discard" || len(tr.handed) != 0 {
			t.Fatalf("a replacement that failed at %q = %v after %v, handed over %v", at, err, tr.steps, tr.handed)
		}
		// A failed install tries no other point, and a guest that was
		// started is closed.
		if n := len(slices.DeleteFunc(slices.Clone(tr.steps), func(s string) bool { return s != "restore" })); n != 1 {
			t.Fatalf("a replacement that failed at %q restored %d times", at, n)
		}
		if slices.Contains(tr.steps, "guest") && at != "guest" && !slices.Contains(tr.steps, "close") {
			t.Fatalf("a replacement that failed at %q left its guest open: %v", at, tr.steps)
		}
	}

	// What was proved before staging must still hold before the handover.
	for name, tr := range map[string]*trial{
		"a loss found at another time": {park: true, lostAt: []time.Time{lost, lost.Add(time.Second)}},
		"a loss with no time":          {park: true, lostAt: []time.Time{{}}},
	} {
		if _, err := tr.replace(t.Context()); err == nil || len(tr.handed) != 0 {
			t.Fatalf("%s: Replace = %v, handed over %v", name, err, tr.handed)
		}
	}
	again := &trial{park: true, fail: map[string]error{"reserved again": failure}}
	if _, err := again.replace(t.Context()); !errors.Is(err, failure) || again.steps[len(again.steps)-1] != "discard" || len(again.handed) != 0 {
		t.Fatalf("a replacement no longer reserved before its handover = %v after %v", err, again.steps)
	}
}

func TestReplaceReadsBackAHandoverWhoseAnswerWasLost(t *testing.T) {
	failure := errors.New("the commit's answer was lost")
	ours := store.Handover{Run: "run-1", FromMachine: "worker-a", FromGeneration: 4, ToMachine: "worker-b", ToGeneration: 5}
	theirs := ours
	theirs.ToMachine = "worker-c"

	kept := &trial{park: true, fail: map[string]error{"hand over": failure}, kept: &ours}
	if got, err := kept.replace(t.Context()); err != nil || got != point || slices.Contains(kept.steps, "discard") {
		t.Fatalf("a handover that was kept = %+v, %v after %v", got, err, kept.steps)
	}
	for name, tr := range map[string]*trial{
		"not kept":                  {park: true, fail: map[string]error{"hand over": failure}, readErr: store.ErrNotFound},
		"kept for another machine":  {park: true, fail: map[string]error{"hand over": failure}, kept: &theirs},
		"refused and nothing moved": {park: true, fail: map[string]error{"hand over": store.ErrConflict}, readErr: store.ErrNotFound},
	} {
		_, err := tr.replace(t.Context())
		if err == nil || errors.Is(err, ErrUnknown) || tr.steps[len(tr.steps)-1] != "discard" {
			t.Fatalf("a handover %s = %v after %v", name, err, tr.steps)
		}
	}
	unread := errors.New("the database cannot be read")
	unknown := &trial{park: true, fail: map[string]error{"hand over": failure}, readErr: unread}
	if _, err := unknown.replace(t.Context()); !errors.Is(err, ErrUnknown) || !errors.Is(err, failure) || !errors.Is(err, unread) || slices.Contains(unknown.steps, "discard") {
		t.Fatalf("a handover that cannot be read back = %v after %v", err, unknown.steps)
	}
}
