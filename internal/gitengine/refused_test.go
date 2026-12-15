package gitengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// Only a refusal a person acts on is one: a check still running, a check
// past its limit that is checked again later and one waiting its turn to
// be are not.
func TestOnlyARefusalAPersonActsOnIsRefused(t *testing.T) {
	ceiling := fmt.Errorf("gitengine: %w: the check passed its 2h0m0s limit, the longest a check gets", ErrObjectsRefused)
	again := fmt.Errorf("pack/x: %w", fmt.Errorf("%w: %w", ErrObjectsRefused, checkAgain{errors.New("checked again from later")}))
	waiting := fmt.Errorf("pack/x: %w", (&retryWait{turns: &retryTurns{}, size: 2048, limit: time.Second, after: 2 * time.Second}).err())
	if !Refused(ceiling) {
		t.Error("a check past the ceiling is not a refusal")
	}
	for name, err := range map[string]error{
		"a check still running":             fmt.Errorf("gitengine: %w", ErrObjectsChecking),
		"a check that is checked again":     again,
		"a check waiting to be again":       waiting,
		"a failure that is not a refusal":   errors.New("disk full"),
		"a refusal's words with no refusal": errors.New(ceiling.Error()),
	} {
		if Refused(err) {
			t.Errorf("%s is a refusal", name)
		}
	}
}

// noted is what a watch recorded of one checkout's refusal.
type noted struct {
	run, key domain.RunID
	since    time.Time
	reason   string
	ended    bool
}

type notedRefusals struct {
	mu   sync.Mutex
	list []noted
}

func (n *notedRefusals) SetCheckoutRefused(_ context.Context, run, key domain.RunID, since time.Time, reason, _ string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.list = append(n.list, noted{run: run, key: key, since: since, reason: reason})
	return nil
}

func (n *notedRefusals) EndCheckoutRefusal(_ context.Context, key domain.RunID) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.list = append(n.list, noted{key: key, ended: true})
	return nil
}

func (n *notedRefusals) DeleteCheckoutRefusal(context.Context, domain.RunID) error { return nil }

func (n *notedRefusals) take() []noted {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := n.list
	n.list = nil
	return out
}

// A watch records a refusal before it publishes it: from when it became
// one, once for a state that stays, again when its error changes, and its
// end with the next current diff. A diff not current while a check runs
// records only that no refusal stands. A state read back with the same
// error and no refusal mark, as an earlier release left it, is recorded as
// a refusal since that state's time, and published again with its mark.
func TestAWatchRecordsARefusalBeforeItPublishesIt(t *testing.T) {
	refusals := &notedRefusals{}
	e := &Engine{cfg: Config{Refusals: refusals}}
	w := &diffWatch{e: e, run: "run-1-r2", checkout: filepath.Join(t.TempDir(), "checkout")}
	checking := fmt.Errorf("gitengine: %w", ErrObjectsChecking)
	ceiling := fmt.Errorf("gitengine: %w: the check passed its 2h0m0s limit, the longest a check gets", ErrObjectsRefused)
	cut := fmt.Errorf("gitengine: %w: the checkout's object file is cut short", ErrObjectsRefused)

	w.publishNotCurrent(checking)
	if got := refusals.take(); len(got) != 1 || !got[0].ended {
		t.Fatalf("a diff not current while a check runs recorded %+v; want only that no refusal stands", got)
	}
	start := time.Now()
	w.publishNotCurrent(ceiling)
	got := refusals.take()
	if len(got) != 1 || got[0].ended || got[0].run != "run-1" || got[0].key != "run-1-r2" || got[0].since.Before(start) || got[0].reason != ceiling.Error() {
		t.Fatalf("a refusal after a check recorded %+v; want run-1's refusal of run-1-r2 since %s or later", got, start)
	}
	w.publishNotCurrent(ceiling)
	if got = refusals.take(); len(got) != 0 {
		t.Fatalf("the same refusal again recorded %+v", got)
	}
	w.publishNotCurrent(cut)
	if got = refusals.take(); len(got) != 1 || got[0].reason != cut.Error() {
		t.Fatalf("another refusal recorded %+v", got)
	}

	past := time.Now().UTC().Add(-time.Hour)
	read := &diffWatch{e: e, run: "run-1", checkout: w.checkout, notCurrent: &events.DiffNotCurrent{Since: past, Error: ceiling.Error()}}
	read.publishNotCurrent(ceiling)
	if got = refusals.take(); len(got) != 1 || got[0].ended || !got[0].since.Equal(past) {
		t.Fatalf("a refusal read back without its mark recorded %+v; want it refused since %s", got, past)
	}
	if !read.notCurrent.Refused {
		t.Fatal("a refusal read back without its mark is not published with it")
	}
}

// A session VM's snapshot its guest marks as a refusal is recorded with
// the VM's own words before it is published, one it does not mark ends it,
// and a state read back is recorded once since its own time.
func TestAVMSnapshotMarkedRefusedIsRecorded(t *testing.T) {
	refusals := &notedRefusals{}
	e := &Engine{cfg: Config{CheckoutsDir: t.TempDir(), Refusals: refusals}}
	w := &vmWatch{e: e, run: "run-vm"}
	if err := os.MkdirAll(filepath.Join(e.cfg.CheckoutsDir, "run-vm"+snapshotStoreSuffix), 0o700); err != nil {
		t.Fatal(err)
	}
	ceiling := "the check of the 2048-byte pack passed its 2h0m0s limit, the longest a check gets"
	_ = w.markNotCurrent(vmSnapshotFailed, "", ceiling, true)
	if got := refusals.take(); len(got) != 1 || got[0].ended || got[0].reason != vmSnapshotFailed {
		t.Fatalf("a refused VM snapshot recorded %+v", got)
	}
	_ = w.markNotCurrent(vmSnapshotFailed, "", "the session's objects are being checked; try again when the check ends", false)
	if got := refusals.take(); len(got) != 1 || !got[0].ended {
		t.Fatalf("a VM snapshot not marked refused recorded %+v; want the refusal ended", got)
	}

	past := time.Now().UTC().Add(-time.Hour)
	read := &vmWatch{e: e, run: "run-vm", notCurrent: &events.DiffNotCurrent{Since: past, Error: vmSnapshotFailed, Reported: ceiling, Refused: true}}
	_ = read.markNotCurrent(vmSnapshotFailed, "", ceiling, true)
	_ = read.markNotCurrent(vmSnapshotFailed, "", ceiling, true)
	if got := refusals.take(); len(got) != 1 || !got[0].since.Equal(past) {
		t.Fatalf("a refusal read back recorded %+v; want it once, since %s", got, past)
	}
}

// writeNotCurrent writes state as a watch leaves it in store.
func writeNotCurrent(t *testing.T, store string, state events.DiffNotCurrent) {
	t.Helper()
	data, err := json.Marshal(state)
	if err == nil {
		err = os.MkdirAll(store, 0o700)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(store, notCurrentFile), data, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// refusedRun is a session in db with a checkout of ws1 in e whose watch
// left a refusal, kept in db too, since since.
func refusedRun(t *testing.T, e *Engine, db interface {
	CreateRun(context.Context, *domain.Run) error
	Refusals
}, ws domain.WorkspaceID, member domain.MemberID, since time.Time) (*domain.Run, string) {
	t.Helper()
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: ws, MemberID: member, Task: "a task", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.CreateRunCheckout(ctx, "ws1", run.ID, "main", "a task", ""); err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeNotCurrent(t, store, events.DiffNotCurrent{Since: since, Error: "refused", Refused: true})
	if err = db.SetCheckoutRefused(ctx, run.ID, run.ID, since, "refused", ""); err != nil {
		t.Fatal(err)
	}
	return run, store
}

// A watch that starts on a checkout whose refusal it left, now whole, ends
// the refusal with its first current diff.
func TestACurrentDiffEndsARefusal(t *testing.T) {
	db, err := storetest.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws, member := seedOwner(t, db)
	e, _, _ := boundEngine(t)
	e.cfg.Refusals = db
	run, _ := refusedRun(t, e, db, ws, member, time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC))
	if err = e.StartDiffWatch(t.Context(), "ws1", run.ID); err != nil {
		t.Fatal(err)
	}
	defer e.StopDiffWatch(run.ID)
	for i := 0; ; i++ {
		if _, ok, err := db.CheckoutRefusal(t.Context(), run.ID); err != nil {
			t.Fatal(err)
		} else if !ok {
			return
		}
		if i == 500 {
			t.Fatal("the refusal still stands after the checkout's diff is current")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// seedOwner is a workspace and a member in db for sessions to be of.
func seedOwner(t *testing.T, db interface {
	CreateWorkspace(context.Context, *domain.Workspace) error
	CreateMember(context.Context, *domain.Member) error
}) (domain.WorkspaceID, domain.MemberID) {
	t.Helper()
	ws := &domain.Workspace{Name: "proj", BaseBranch: domain.DefaultBaseBranch}
	if err := db.CreateWorkspace(t.Context(), ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err := db.CreateMember(t.Context(), member); err != nil {
		t.Fatal(err)
	}
	return ws.ID, member.ID
}

// A session's refusal outlives its watch's stop, as for a session gone to
// sleep. Discarding its checkout removes the refusal and the not-current
// state its watch left, so a checkout made again at the same key starts
// without either; removing its history removes the refusal too.
func TestDiscardingACheckoutRemovesItsRefusal(t *testing.T) {
	db, err := storetest.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	ws, member := seedOwner(t, db)
	e, _, _ := boundEngine(t)
	e.cfg.Refusals = db
	for _, end := range []string{"discard", "history"} {
		run, store := refusedRun(t, e, db, ws, member, time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC))
		e.StopDiffWatch(run.ID)
		if _, ok, _ := db.CheckoutRefusal(ctx, run.ID); !ok {
			t.Fatalf("%s: the refusal went with the watch's stop", end)
		}
		if end == "discard" {
			err = e.DiscardRunCheckout(ctx, run.ID)
		} else {
			err = e.RemoveRunHistory(ctx, run.ID)
		}
		if err != nil {
			t.Fatal(err)
		}
		r, ok, readErr := db.CheckoutRefusal(ctx, run.ID)
		if ok || readErr != nil {
			t.Fatalf("%s: the refusal is still kept: %+v, %v", end, r, readErr)
		}
		if _, err = os.Stat(filepath.Join(store, notCurrentFile)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: the not-current state is still in the session's store: %v", end, err)
		}
	}
}
