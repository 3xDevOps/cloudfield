package workerreplace

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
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
	// prior is the handover the store holds before this attempt, and
	// priorErr why it cannot be read.
	prior    *store.Handover
	priorErr error
	// db, where set, keeps the records, and to and from stand for target
	// and point.
	db   *store.DB
	to   *workerrecovery.Target
	from *artifact.Point
}

func (t *trial) dst() workerrecovery.Target {
	if t.to != nil {
		return *t.to
	}
	return target
}

func (t *trial) point() artifact.Point {
	if t.from != nil {
		return *t.from
	}
	return point
}

func (t *trial) step(name string) error {
	t.steps = append(t.steps, name)
	return t.fail[name]
}

func (t *trial) Restore(ctx context.Context, dst workerrecovery.Target, _ workerrecovery.Saves, install workerrecovery.Install) (artifact.Point, error) {
	if err := t.step("restore"); err != nil {
		return artifact.Point{}, err
	}
	// As the controller's recovery does, refuse a source the session's
	// row no longer names.
	if t.db != nil {
		r, err := t.db.GetRun(ctx, dst.Source.Run)
		if err != nil {
			return artifact.Point{}, err
		}
		if r.Machine != dst.Source.Worker || r.VMGeneration != dst.Source.Generation {
			return artifact.Point{}, errors.New("the session is not at its source")
		}
	}
	disks := workerrecovery.Restore{Point: t.point(), Dirs: []string{"home"}, State: strings.NewReader("state")}
	if t.park {
		disks.Park, disks.Checkout = &artifact.Park{Point: t.point(), Checkout: "run-1", Readable: true}, strings.NewReader("checkout")
	}
	if err := install(ctx, dst, disks); err != nil {
		return artifact.Point{}, err
	}
	return t.point(), nil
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

func (t *trial) Make(context.Context, workerrecovery.Target) error { return t.step("make") }

func (t *trial) Guest(context.Context, workerrecovery.Target) (Guest, error) {
	return held{t}, t.step("guest")
}

func (t *trial) Discard(context.Context, workerrecovery.Target) error { return t.step("discard") }

func (t *trial) HandOverRun(_ context.Context, h store.Handover) error {
	t.handed = append(t.handed, h)
	return t.step("hand over")
}

func (t *trial) RunHandover(context.Context, domain.RunID, int64) (store.Handover, error) {
	// Before this attempt has handed anything over, the read is of what
	// an earlier one left.
	if len(t.handed) == 0 {
		switch {
		case t.prior != nil:
			return *t.prior, nil
		case t.priorErr != nil:
			return store.Handover{}, t.priorErr
		}
		return store.Handover{}, store.ErrNotFound
	}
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
	var records Records = t
	if t.db != nil {
		records = t.db
	}
	return Replacement{
		Recovery: t, Worker: t, Records: records,
		Fenced: func(_ context.Context, src workerrecovery.Session) (time.Time, error) {
			if src != t.dst().Source {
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
	}.Replace(ctx, t.dst())
}

var (
	parkedSteps = []string{"fenced", "reserved", "restore", "stage", "make", "fenced", "reserved", "hand over"}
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

// A replacement asked again after its handover was kept is that handover:
// nothing is staged for it a second time and nothing of it is discarded.
func TestReplaceAnswersAHandoverThatWasAlreadyKept(t *testing.T) {
	ours := store.Handover{Run: "run-1", FromMachine: "worker-a", FromGeneration: 4, ToMachine: "worker-b", ToGeneration: 5,
		Point: artifact.Point{Capture: point.Capture, Manifest: point.Manifest}, LostAt: lost, At: lost.Add(time.Minute)}
	asked := []string{"fenced", "reserved"}

	again := &trial{park: true, prior: &ours}
	if got, err := again.replace(t.Context()); err != nil || got != ours.Point || !slices.Equal(again.steps, asked) || len(again.handed) != 0 {
		t.Fatalf("a replacement that was kept = %+v, %v after %v, handed over %v; want %+v after %v", got, err, again.steps, again.handed, ours.Point, asked)
	}

	failure := errors.New("failed")
	theirs := ours
	theirs.ToMachine = "worker-c"
	for name, tr := range map[string]*trial{
		"kept for another machine":      {park: true, prior: &theirs},
		"kept, and no longer fenced":    {park: true, prior: &ours, fail: map[string]error{"fenced": failure}},
		"kept, and no longer reserved":  {park: true, prior: &ours, fail: map[string]error{"reserved": failure}},
		"kept for a loss at other time": {park: true, prior: &ours, lostAt: []time.Time{lost.Add(time.Second)}},
	} {
		_, err := tr.replace(t.Context())
		if err == nil || errors.Is(err, ErrUnknown) || len(tr.handed) != 0 {
			t.Fatalf("a replacement %s = %v, handed over %v", name, err, tr.handed)
		}
		for _, step := range []string{"restore", "stage", "discard"} {
			if slices.Contains(tr.steps, step) {
				t.Fatalf("a replacement %s ran %q: %v", name, step, tr.steps)
			}
		}
	}

	unread := errors.New("the database cannot be read")
	unknown := &trial{park: true, priorErr: unread}
	if _, err := unknown.replace(t.Context()); !errors.Is(err, ErrUnknown) || !errors.Is(err, unread) || len(unknown.steps) != 0 || len(unknown.handed) != 0 {
		t.Fatalf("a replacement whose earlier outcome cannot be read = %v after %v, handed over %v", err, unknown.steps, unknown.handed)
	}
}

// The handover is kept by a store that is then closed, as a server that
// stopped right after it: the same replacement on the reopened store.
func TestReplaceAgainAfterAStopLeavesTheReplacementInPlace(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "server.db")
	db, err := storetest.OpenDurable(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ws := &domain.Workspace{Name: "workspace", BaseBranch: "main"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Member", TailnetLogin: "trial@example.invalid", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	r := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "trial", Harness: "fake", Mode: domain.LaunchTUI,
		Status: domain.RunRunning, Machine: "worker-a", VMGeneration: 4}
	if err = db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	to := workerrecovery.Target{Source: workerrecovery.Session{Team: "team", Worker: "worker-a", Run: r.ID, Generation: 4}, Worker: "worker-b", Generation: 5}
	from := point
	from.Run = r.ID

	first := &trial{park: true, db: db, to: &to, from: &from}
	if got, replaceErr := first.replace(ctx); replaceErr != nil || got != from {
		t.Fatalf("Replace = %+v, %v after %v", got, replaceErr, first.steps)
	}
	kept, err := db.RunHandover(ctx, r.ID, 4)
	if err != nil || kept.ToMachine != "worker-b" || kept.ToGeneration != 5 || kept.Point.Manifest != from.Manifest {
		t.Fatalf("the handover kept = %+v, %v", kept, err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := storetest.OpenDurable(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	again := &trial{park: true, db: reopened, to: &to, from: &from}
	got, err := again.replace(ctx)
	if want := []string{"fenced", "reserved"}; err != nil || got != kept.Point || !slices.Equal(again.steps, want) {
		t.Fatalf("Replace again = %+v, %v after %v; want %+v after %v", got, err, again.steps, kept.Point, want)
	}
	placed, err := reopened.GetRun(ctx, r.ID)
	if err != nil || placed.Machine != "worker-b" || placed.VMGeneration != 5 {
		t.Fatalf("after Replace again the session is on %q at generation %d, %v", placed.Machine, placed.VMGeneration, err)
	}
	if still, readErr := reopened.RunHandover(ctx, r.ID, 4); readErr != nil || still != kept {
		t.Fatalf("after Replace again the handover is %+v, %v; want %+v", still, readErr, kept)
	}
}
