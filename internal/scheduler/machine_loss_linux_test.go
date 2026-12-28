package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// machineStore has the session given to the machine host-a, until it began
// to leave, and keeps the record of that.
type machineStore struct {
	storetest.Unscoped
	run     domain.RunID
	removed *atomic.Bool
	mu      *sync.Mutex
	move    *store.RunTransfer
}

func (s machineStore) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	r, err := s.Unscoped.GetRun(ctx, id)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil && id == s.run && s.move.Stage == "" {
		r.ChosenMachine = "host-a"
	}
	return r, err
}

func (s machineStore) GetHost(context.Context, domain.HostID) (*domain.Host, error) {
	h := &domain.Host{ID: "host-a", Name: "big-1"}
	if s.removed.Load() {
		now := time.Now()
		h.RemovedAt = &now
	}
	return h, nil
}

func (s machineStore) BeginRunTransfer(_ context.Context, t store.RunTransfer, _ bool, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	*s.move = t
	return nil
}

func (s machineStore) RunTransfer(_ context.Context, run domain.RunID) (store.RunTransfer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.move.Stage == "" || run != s.run {
		return store.RunTransfer{}, store.ErrNotFound
	}
	return *s.move, nil
}

func (s machineStore) SetRunTransferStage(_ context.Context, _ domain.RunID, from, to string, work json.RawMessage, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.move.Stage != from {
		return store.ErrConflict
	}
	s.move.Stage, s.move.Work = to, work
	return nil
}

func (s machineStore) UnpublishedRunTransfers(context.Context) (map[domain.RunID]string, error) {
	if stage := s.stage(); stage == store.TransferLeaving || stage == store.TransferPublishing {
		return map[domain.RunID]string{s.run: stage}, nil
	}
	return nil, nil
}

func (s machineStore) stage() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.move.Stage
}

// leavingWorkers notes when the session left, among what else was done.
type leavingWorkers struct {
	recoveringWorkers
	stopped, down error
	did           *[]string
}

func (w *leavingWorkers) StoppedOnMachine(context.Context, domain.RunID, int64, domain.HostID) error {
	return w.stopped
}

func (w *leavingWorkers) LeftMachine(context.Context, domain.RunID, int64, domain.HostID) error {
	*w.did = append(*w.did, "leave")
	return w.down
}

// lastSave is the git engine of a session with one save.
type lastSave struct {
	at  time.Time
	did *[]string
	// fails has each publish fail.
	fails *atomic.Bool
}

func (s lastSave) LastSaved(*domain.Run) (gitengine.SavedWork, error) {
	return gitengine.SavedWork{Digest: "save-1", At: s.at}, nil
}

func (s lastSave) PublishSaved(_ context.Context, _ *domain.Run, digest, _ string, _ domain.GitIdentity, _ []byte) (gitengine.PublishedSave, error) {
	if s.fails != nil && s.fails.Load() {
		return gitengine.PublishedSave{}, errors.New("the save does not read back")
	}
	*s.did = append(*s.did, "publish "+digest)
	return gitengine.PublishedSave{Commit: "0123456789abcdef0123456789abcdef01234567"}, nil
}

type machineGit struct {
	GitEngine
	lastSave
}

func (st machineStore) configure(t *testing.T, cfg *Config, workers *leavingWorkers, fails *atomic.Bool) {
	t.Helper()
	cfg.Store, cfg.WorkerSessions = st, workers
	cfg.StateObjects, cfg.StatePoints = moveObjects(t), st.DB
	cfg.Git = machineGit{cfg.Git, lastSave{at: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC), did: workers.did, fails: fails}}
}

func moveObjects(t *testing.T) *artifact.Folder {
	t.Helper()
	objects, err := artifact.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return objects
}

// A session leaves its machine only once a person removed that machine and
// its sandbox there cannot run, and only with room for it here. Until then
// nothing of it changes, however long the machine is out of reach. Its move
// goes on from where it stopped, and one that is over touches nothing of
// what the session has here.
func TestASessionLeavesOnlyAMachineThatWasRemoved(t *testing.T) {
	t.Parallel()
	var (
		removed atomic.Bool
		did     []string
		st      machineStore
	)
	link := &linkedRuntime{down: true, inspects: 1 << 30}
	workers := &leavingWorkers{did: &did}
	s, run, _ := restartOnWorkers(t, link, &workers.recoveringWorkers, func(cfg *Config, sc *sidecar) {
		st = machineStore{Unscoped: cfg.Store.(storetest.Unscoped), run: domain.RunID(sc.RunID), removed: &removed, mu: &sync.Mutex{}, move: &store.RunTransfer{}}
		st.configure(t, cfg, workers, nil)
	})
	<-s.RecoveryReady()
	owner := &supervised{runID: run, status: domain.RunRunning, done: make(chan struct{})}
	s.mu.Lock()
	s.runs[run] = owner
	s.mu.Unlock()
	owned := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.runs[run] == owner
	}
	refused := func(when, want string) {
		t.Helper()
		_, err := s.ResumeSession(t.Context(), run, "", ResumeOptions{Elsewhere: true})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: a start elsewhere = %v; want %q", when, err, want)
		}
		if row, readErr := st.GetRun(t.Context(), run); readErr != nil || row.Status.Terminal() || len(did) != 0 || st.stage() != "" || !owned() {
			t.Fatalf("%s: the refusal left %+v, %v after %v, its owner kept %v", when, row, readErr, did, owned())
		}
	}
	refused("the machine is only out of reach", "big-1 was not removed")
	link.keptSandbox(t)
	removed.Store(true)
	workers.stopped = errors.New("it may run there")
	refused("its sandbox may still run", "it may run there")
	workers.stopped = nil
	s.mu.Lock()
	owner.moving = true
	s.mu.Unlock()
	refused("its login is being changed", "moved to another login")
	s.mu.Lock()
	owner.moving = false
	s.mu.Unlock()
	closed := func(by int) {
		s.capacityGate <- struct{}{}
		s.startsClosed += by
		<-s.capacityGate
	}
	closed(1)
	refused("no start is admitted here", ErrServerUpdating.Error())
	closed(-1)

	// A move that is cut short is on record, and the next one ends it.
	workers.down = errors.New("the home did not stop")
	if err := s.moveHere(t.Context(), run, "", nil); !errors.Is(err, workers.down) || st.stage() != store.TransferLeaving {
		t.Fatalf("a move cut short = %v at stage %q", err, st.stage())
	}
	workers.down = nil
	if err := s.moveHere(t.Context(), run, "", nil); err != nil {
		t.Fatal(err)
	}
	row, err := st.GetRun(t.Context(), run)
	if err != nil || row.Status != domain.RunInterrupted || row.Reason != "machine big-1 was removed" || st.stage() != store.TransferPublishing {
		t.Fatalf("the session is %+v, %v at stage %q; want it ended with its machine", row, err, st.stage())
	}
	if _, err = s.readSidecar(run); !os.IsNotExist(err) {
		t.Fatalf("the record of its sandbox is still there: %v", err)
	}
	if !slices.Equal(did, []string{"leave", "leave"}) {
		t.Fatalf("the steps were %v; want it to leave, and nothing restored yet", did)
	}

	// One that asked at the same time finds the session here, with an owner.
	s.mu.Lock()
	s.runs[run] = owner
	s.mu.Unlock()
	if err = s.moveHere(t.Context(), run, "", nil); err != nil || !owned() {
		t.Fatalf("a move that is over = %v, its owner here kept %v", err, owned())
	}
	for range 2 {
		if err = s.restoreMoved(t.Context(), row, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(did, []string{"leave", "leave", "publish save-1"}) || st.stage() != store.TransferDone {
		t.Fatalf("the steps were %v, at stage %q; want its save published once", did, st.stage())
	}
}

// lostSession is a session whose machine was removed as its worker held it,
// with one save.
func lostSession(t *testing.T) (s *Scheduler, st machineStore, run domain.RunID, did *[]string, fails *atomic.Bool) {
	t.Helper()
	removed := &atomic.Bool{}
	removed.Store(true)
	did, fails = &[]string{}, &atomic.Bool{}
	workers := &leavingWorkers{did: did}
	s, run, _ = restartOnWorkers(t, &linkedRuntime{down: true, inspects: 1 << 30}, &workers.recoveringWorkers, func(cfg *Config, sc *sidecar) {
		st = machineStore{Unscoped: cfg.Store.(storetest.Unscoped), run: domain.RunID(sc.RunID), removed: removed, mu: &sync.Mutex{}, move: &store.RunTransfer{}}
		st.configure(t, cfg, workers, fails)
	})
	<-s.RecoveryReady()
	return s, st, run, did, fails
}

func recordedMachineEnd(t *testing.T, s *Scheduler, run domain.RunID) *supervised {
	t.Helper()
	r, err := s.cfg.Store.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := s.readSidecar(run)
	if err != nil {
		t.Fatal(err)
	}
	sc.Ending = &endIntent{Kind: endKindEnding, Outcome: domain.RunAbandoned, Reason: "killed", Step: "save"}
	entry := s.entryFromSidecar(r, sc)
	if err = s.writeSidecar(entry.sidecar()); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.runs[run] = entry
	s.mu.Unlock()
	return entry
}

func TestAParentStopsASubsessionOnARemovedMachine(t *testing.T) {
	t.Parallel()
	s, st, run, did, _ := lostSession(t)
	ctx := t.Context()
	detached := errors.New("no longer attached")
	if err := s.StopForParent(ctx, run, "run-parent", func() error { return detached }); !errors.Is(err, detached) || len(*did) != 0 {
		t.Fatalf("detached: %v, steps %v", err, *did)
	}
	if err := s.StopForParent(ctx, run, "run-parent", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	row, err := st.GetRun(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != domain.RunCompleted || row.Reason != "stopped by parent session run-parent" || !slices.Equal(*did, []string{"leave", "publish save-1"}) {
		t.Fatalf("parent stop: %s, %q, steps %v", row.Status, row.Reason, *did)
	}
}

func TestARecordedCloseSurvivesAStopOnARemovedMachine(t *testing.T) {
	for _, by := range []string{"person", "parent"} {
		t.Run(by, func(t *testing.T) {
			t.Parallel()
			s, st, run, _, _ := lostSession(t)
			ctx := t.Context()
			entry := recordedMachineEnd(t, s, run)
			s.mu.Lock()
			entry.end.Outcome, entry.end.Reason = domain.RunMerged, "merged"
			sc := entry.sidecar()
			s.mu.Unlock()
			if err := s.writeSidecar(sc); err != nil {
				t.Fatal(err)
			}
			var err error
			if by == "parent" {
				err = s.StopForParent(ctx, run, "run-parent", func() error { return nil })
			} else {
				err = s.Kill(ctx, run, "")
			}
			if err != nil {
				t.Fatal(err)
			}
			if row, readErr := st.GetRun(ctx, run); readErr != nil || row.Status != domain.RunMerged || row.Reason != "merged" {
				t.Fatalf("after stop: %v, %v, want the recorded merge", row.Status, readErr)
			}
		})
	}
}

func TestARecordedEndRetriesLeavingARemovedMachine(t *testing.T) {
	t.Parallel()
	s, st, run, did, _ := lostSession(t)
	ctx := t.Context()
	workers := s.cfg.WorkerSessions.(*leavingWorkers)
	workers.down = errors.New("session home is still stopping")
	entry := recordedMachineEnd(t, s, run)
	s.runEnd(entry)
	s.mu.Lock()
	waiting := s.runs[run] == entry && entry.endDone == nil && entry.end != nil && entry.end.Failures == 1 && !entry.end.RetryAt.IsZero()
	s.mu.Unlock()
	if !waiting || st.stage() != store.TransferLeaving {
		t.Fatalf("retry queued: %v, stage %q", waiting, st.stage())
	}
	workers.down = nil
	s.updateEnd(entry, func(i *endIntent) { i.RetryAt = time.Time{} })
	s.drainOne(ctx)
	waitFor(t, "the recorded end to publish the save", func() bool { return st.stage() == store.TransferRestoring })
	row, err := st.GetRun(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != domain.RunAbandoned || row.Reason != "killed" || !slices.Equal(*did, []string{"leave", "leave", "publish save-1"}) {
		t.Fatalf("retried end: %s, %q, steps %v", row.Status, row.Reason, *did)
	}
}

// Whatever a person does with a session of a removed machine, its last save
// is on its branch once they are answered, and it ends as they said.
func TestALostSessionsSaveIsOnItsBranchHoweverItEnds(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		end  func(t *testing.T, s *Scheduler, run domain.RunID) error
		want domain.RunStatus
	}{
		"stopped": {func(t *testing.T, s *Scheduler, run domain.RunID) error { return s.Kill(t.Context(), run, "") }, domain.RunAbandoned},
		"closed as complete": {func(t *testing.T, s *Scheduler, run domain.RunID) error {
			return s.closeRun(t.Context(), run, humanClose(domain.RunCompleted, ""))
		}, domain.RunCompleted},
		// It was ending as its machine was removed, and its end asks again.
		"an end tried again": {func(t *testing.T, s *Scheduler, run domain.RunID) error {
			entry := recordedMachineEnd(t, s, run)
			s.runEnd(entry)
			return nil
		}, domain.RunAbandoned},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, st, run, did, _ := lostSession(t)
			if err := c.end(t, s, run); err != nil {
				t.Fatal(err)
			}
			row, err := st.GetRun(t.Context(), run)
			if err != nil || row.Status != c.want || row.ChosenMachine != "" {
				t.Fatalf("the session is %+v, %v; want it %s here", row, err, c.want)
			}
			if !slices.Equal(*did, []string{"leave", "publish save-1"}) || st.stage() != store.TransferRestoring {
				t.Fatalf("the steps were %v, at stage %q; want its save published", *did, st.stage())
			}
			s.mu.Lock()
			owner := s.runs[run]
			s.mu.Unlock()
			if owner != nil {
				t.Fatalf("it is still ending: %+v", owner.end)
			}
		})
	}
}

// A save that cannot be put on its branch is told, and a server that starts
// tries again. A delete is refused once with the reason, and not for ever.
func TestASaveThatIsNotPublishedIsToldAndTriedAgain(t *testing.T) {
	t.Parallel()
	s, st, run, did, fails := lostSession(t)
	ctx := t.Context()
	fails.Store(true)
	if err := s.Kill(ctx, run, ""); err != nil {
		t.Fatal(err)
	}
	if st.stage() != store.TransferPublishing {
		t.Fatalf("after a publish that failed the move is at %q", st.stage())
	}
	if err := s.DeleteRun(ctx, run, ""); err == nil || !strings.Contains(err.Error(), "does not read back") {
		t.Fatalf("a delete = %v; want it refused with the reason", err)
	}
	if _, err := st.GetRun(ctx, run); err != nil {
		t.Fatalf("the refused delete removed it: %v", err)
	}
	fails.Store(false)
	unpublished, err := st.UnpublishedRunTransfers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.finishMoves(unpublished)
	waitFor(t, "the save on its branch", func() bool { return st.stage() == store.TransferRestoring })
	if !slices.Equal(*did, []string{"leave", "publish save-1"}) {
		t.Fatalf("the steps were %v", *did)
	}

	s, st, run, _, fails = lostSession(t)
	fails.Store(true)
	if err = s.DeleteRun(ctx, run, ""); err == nil {
		t.Fatal("a session was deleted with its save on no branch, and nobody was told")
	}
	if err = s.DeleteRun(ctx, run, ""); err != nil {
		t.Fatalf("the second delete: %v", err)
	}
	if _, err = st.Unscoped.GetRun(ctx, run); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("it is still there: %v", err)
	}
}

// A session this server has made itself is no one's to bring here.
func TestOnlyASessionOfARemovedMachineStartsElsewhere(t *testing.T) {
	e := newTestEnv(t, nil)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunCompleted, Branch: "b", BaseBranch: "main"}
	if err := e.db.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	e.sched.cfg.WorkerSessions = &leavingWorkers{}
	e.sched.cfg.StateObjects, e.sched.saves = moveObjects(t), lastSave{}
	for want, moves := range map[string]transferStore{
		"this server has no joined machines": nil,
		"is on the main machine already":     e.sched.cfg.Store.(transferStore),
	} {
		e.sched.moves = moves
		if _, err := e.sched.ResumeSession(t.Context(), run.ID, "", ResumeOptions{Elsewhere: true}); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), want) {
			t.Errorf("a start elsewhere = %v; want %q", err, want)
		}
	}
}

func TestAnUnfinishedMoveStillBlocksAStartWithRecoveryOff(t *testing.T) {
	e, run := endedWithNoSandbox(t)
	st := machineStore{Unscoped: storetest.Unscoped{DB: e.db}, run: run.ID, mu: &sync.Mutex{},
		move: &store.RunTransfer{Run: run.ID, Stage: store.TransferRestoring, Work: json.RawMessage("{}")}}
	e.cfg.Store = st
	s := e.newScheduler(t, e.rt, newFakePTY())
	if err := s.restoreMoved(t.Context(), run, func() error { return nil }); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), "carry-git-work") || st.stage() != store.TransferRestoring {
		t.Fatalf("restore with recovery off = %v at stage %q", err, st.stage())
	}
}

func TestStartElsewhereRetriesAFailedBuild(t *testing.T) {
	e, run := endedWithNoSandbox(t)
	failedStart(t, e, run.ID)
	e.sched.moves = machineStore{Unscoped: storetest.Unscoped{DB: e.db}, run: run.ID, mu: &sync.Mutex{},
		move: &store.RunTransfer{Run: run.ID, Stage: store.TransferDone, Work: json.RawMessage("{}")}}
	if _, err := e.sched.ResumeSession(t.Context(), run.ID, e.member.ID, ResumeOptions{Elsewhere: true}); err != nil {
		t.Fatal(err)
	}
	waitAwake(t, e.sched, run.ID)
}

// parkedAt has one parked checkout, of a generation.
type parkedAt struct {
	key        domain.RunID
	generation int64
}

func (p parkedAt) SelectedParks(context.Context, domain.RunID) (map[domain.RunID]artifact.Park, error) {
	return map[domain.RunID]artifact.Park{p.key: {Point: artifact.Point{Capture: artifact.Capture{Generation: p.generation, Wake: 7}}, Checkout: p.key, Readable: true}}, nil
}

// savedAt is a save of generation 2 whose disk holds conversation-a.
type savedAt struct{ lastSave }

func (savedAt) LastSaved(*domain.Run) (gitengine.SavedWork, error) {
	return gitengine.SavedWork{Digest: "save-1", Generation: 2, At: time.Unix(1, 0), State: artifact.Digest{2}, Conversation: "conversation-a"}, nil
}

// A session goes on from one checkout and the state disk that goes with it:
// its last save, unless a later sandbox was stopped with its checkout whole.
// It takes up the conversation that disk holds, not the one it had last.
func TestASessionGoesOnFromOneCheckoutAndItsOwnStateDisk(t *testing.T) {
	ctx := t.Context()
	for parked, want := range map[int64]movedWork{
		1: {Save: "save-1", State: artifact.Digest{2}, Conversation: "conversation-a"},
		3: {Park: true, State: artifact.Digest{3}},
	} {
		e := newTestEnv(t, nil)
		s := e.sched
		var removed atomic.Bool
		removed.Store(true)
		row := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunInterrupted,
			Branch: "b", BaseBranch: "main", HarnessSessionID: "conversation-b"}
		if err := e.db.CreateRun(ctx, row); err != nil {
			t.Fatal(err)
		}
		st := machineStore{Unscoped: storetest.Unscoped{DB: e.db}, run: row.ID, removed: &removed, mu: &sync.Mutex{}, move: &store.RunTransfer{}}
		var did []string
		s.cfg.Store, s.moves, s.saves, s.parkIndex = st, st, savedAt{lastSave{did: &did}}, parkedAt{row.ID, parked}
		s.cfg.StateObjects = moveObjects(t)
		s.cfg.WorkerSessions = &leavingWorkers{did: &did}
		s.cfg.StatePoints = testPoints{points: []artifact.Point{
			{Capture: artifact.Capture{Generation: 3, Wake: 9}, Manifest: artifact.Digest{4}},
			{Capture: artifact.Capture{Generation: parked, Wake: 7}, Manifest: artifact.Digest{3}},
		}}
		dir := s.vmStateDir(row.ID, false)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeStateDirs(dir, []string{"agent"}); err != nil {
			t.Fatal(err)
		}
		if err := s.moveHere(ctx, row.ID, "", nil); err != nil {
			t.Fatal(err)
		}
		var got movedWork
		if err := json.Unmarshal(st.move.Work, &got); err != nil || got.Save != want.Save || got.Park != want.Park || got.State != want.State || got.Conversation != want.Conversation || !got.Database {
			t.Fatalf("with a checkout parked at generation %d it goes on from %+v, %v; want %+v", parked, got, err, want)
		}
		if !want.Park {
			// The disk is here, so its conversation is taken up.
			if err := os.WriteFile(filepath.Join(dir, "disk.img"), []byte("disk"), 0o600); err != nil {
				t.Fatal(err)
			}
			s.moves = &keptPoints{transferStore: st}
			run, err := st.GetRun(ctx, row.ID)
			if err != nil {
				t.Fatal(err)
			}
			interrupted := errors.New("sidecar write interrupted")
			if err = s.restoreMoved(ctx, run, func() error { return interrupted }); !errors.Is(err, interrupted) || st.stage() != store.TransferRestoring {
				t.Fatalf("failed sidecar write: %v at stage %q", err, st.stage())
			}
			run, err = st.GetRun(ctx, row.ID)
			if err != nil {
				t.Fatal(err)
			}
			var settled string
			if err = s.restoreMoved(ctx, run, func() error {
				settled = run.HarnessSessionID
				return nil
			}); err != nil || settled != "conversation-a" || st.stage() != store.TransferDone {
				t.Fatalf("retry settled %q at stage %q: %v", settled, st.stage(), err)
			}
			if after, readErr := st.GetRun(ctx, row.ID); readErr != nil || after.HarnessSessionID != "conversation-a" || run.HarnessSessionID != "conversation-a" {
				t.Fatalf("it takes up %q, %v; want the conversation on its disk", after.HarnessSessionID, readErr)
			}
		}
	}
}

// keptPoints notes the points it is told to keep.
type keptPoints struct {
	transferStore
	kept []artifact.Digest
}

func (k *keptPoints) KeepOnlyStatePoint(_ context.Context, _ domain.RunID, manifest artifact.Digest) error {
	k.kept = append(k.kept, manifest)
	return nil
}

// The state disk of a joined machine has the agent's directories one level
// down. Brought here, each is mounted from there, and still is once this
// server saved the disk and restored it itself.
func TestAStateDiskFromAMachineKeepsItsDirectories(t *testing.T) {
	ctx, data := t.Context(), t.TempDir()
	objects, err := artifact.OpenLocal(data)
	if err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{ID: "run-a", VMGeneration: 1}
	c := artifact.Capture{Run: run.ID, Generation: 1, Wake: 1, At: time.Now(), Live: true}
	point, err := objects.SaveState(ctx, c, []string{"var/lib/state"}, strings.NewReader("conversation"))
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, nil)
	s := e.sched
	// The files were saved with this disk, and a newer one goes with none.
	c.At = c.At.Add(time.Minute)
	newer, err := objects.SaveState(ctx, c, []string{"var/lib/state"}, strings.NewReader("conversation about newer files"))
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.StateObjects, s.cfg.StatePoints = objects, testPoints{points: []artifact.Point{newer, point}}
	kept := &keptPoints{}
	s.moves = kept
	dir := s.vmStateDir(run.ID, false)
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = writeStateDirs(dir, []string{"agent/one", "agent/two"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if brought, bringErr := s.bringState(ctx, run, point.Manifest); bringErr != nil || !brought {
			t.Fatalf("bringState = %v, %v", brought, bringErr)
		}
	}
	if got, readErr := os.ReadFile(filepath.Join(dir, "disk.img")); readErr != nil || string(got) != "conversation" {
		t.Fatalf("the disk is %q, %v", got, readErr)
	}
	want := map[string]string{"agent/two": "0/1", "agent/one": "0/0", "agent/three": "2"}
	mounted := func() map[string]string { return stateMountDirs(t, e, run.ID, "agent/two", "agent/one", "agent/three") }
	if got := mounted(); !maps.Equal(got, want) {
		t.Fatalf("mounted from %v; want %v", got, want)
	}

	dirs, err := readStateDirs(dir)
	if err != nil {
		t.Fatal(err)
	}
	c.Wake, c.At, c.Live = 2, c.At.Add(time.Hour), false
	if point, err = objects.SaveState(ctx, c, dirs, strings.NewReader("conversation, later")); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	s.cfg.StatePoints = testPoints{points: []artifact.Point{point}}
	if err = s.restoreMissingState(ctx, run); err != nil {
		t.Fatal(err)
	}
	if got := mounted(); !maps.Equal(got, want) {
		t.Fatalf("mounted from %v after a restore here; want %v", got, want)
	}
}

// A state disk that does not read back for now is asked for again, with
// nothing changed. One that is lost for good leaves an empty state, and no
// other disk of the session is taken in its place.
func TestALostStateDiskIsToldFromOneThatFailsForNow(t *testing.T) {
	ctx := t.Context()
	objects, err := artifact.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{ID: "run-a", VMGeneration: 1}
	c := artifact.Capture{Run: run.ID, Generation: 1, Wake: 1, At: time.Now(), Live: true}
	other, err := objects.SaveState(ctx, c, []string{"state"}, strings.NewReader("another disk"))
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, nil)
	s := e.sched
	kept := &keptPoints{}
	s.moves, s.cfg.StateObjects = kept, objects
	lost := other
	lost.Manifest = artifact.Digest{1}
	s.cfg.StatePoints = testPoints{points: []artifact.Point{other, lost}}
	dir := s.vmStateDir(run.ID, false)
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = writeStateDirs(dir, []string{"agent"}); err != nil {
		t.Fatal(err)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if brought, bringErr := s.bringState(stopped, run, other.Manifest); bringErr == nil || brought || len(kept.kept) != 0 {
		t.Fatalf("a read that was stopped = %v, %v, with %v kept; want its error", brought, bringErr, kept.kept)
	}
	if _, err = readStateDirs(dir); err != nil {
		t.Fatalf("after a read that was stopped its list is gone: %v", err)
	}
	if brought, bringErr := s.bringState(ctx, run, lost.Manifest); bringErr != nil || brought || !slices.Equal(kept.kept, []artifact.Digest{{}}) {
		t.Fatalf("a disk that is lost = %v, %v, with %v kept; want none", brought, bringErr, kept.kept)
	}
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the session does not start with an empty state: %v", err)
	}
}

func TestTheRestartSaysWhatIsLost(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		at      time.Time
		leftOut []string
		beside  string
		want    string
	}{
		{at, []string{"what is staged, since the index has conflicts", `nested repository "lib" holds uncommitted changes: commit and push them from a resumed session, or Discard the checkout`}, "", "This session is now on the main machine, with its last save on big-1, made 2026-12-23 10:00 UTC. Later changes to its files are lost, and so is what was running. That save left out: what is staged, since the index has conflicts; nested repository \"lib\" holds uncommitted changes."},
		{at, nil, "refs/carried/0123456789ab/HEAD", "This session is now on the main machine, with its last save on big-1, made 2026-12-23 10:00 UTC. Later changes to its files are lost, and so is what was running. Its branch has other commits by now, so its checkout is at those, and the saved files are the commit refs/carried/0123456789ab/HEAD there."},
		{at, nil, "", "This session is now on the main machine, with its last save on big-1, made 2026-12-23 10:00 UTC. Later changes to its files are lost, and so is what was running."},
		{time.Time{}, nil, "", "This session is now on the main machine. No files were saved from big-1, so it has the last commit the main machine has (0123456789)."},
	} {
		if got := movedHere(movedWork{Machine: "big-1", At: c.at, LeftOut: c.leftOut}, gitengine.PublishedSave{Commit: "0123456789abcdef", Beside: c.beside}); got != c.want {
			t.Errorf("told %q; want %q", got, c.want)
		}
	}
}

func TestDeleteWarnsBeforeDiscardingASaveBesideTheBranch(t *testing.T) {
	for _, when := range []string{"directly", "after kill", "after a failed start"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			git, err := gitengine.New(gitengine.Config{ReposDir: t.TempDir(), CheckoutsDir: t.TempDir(), CarryGitWork: true})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = git.Close() })
			id, err := store.NewRunID()
			if err != nil {
				t.Fatal(err)
			}
			var did []string
			st := machineStore{run: id, removed: &atomic.Bool{}, mu: &sync.Mutex{}, move: &store.RunTransfer{}}
			st.removed.Store(true)
			e := newTestEnv(t, func(c *Config) {
				st.Unscoped = c.Store.(storetest.Unscoped)
				st.configure(t, c, &leavingWorkers{did: &did}, nil)
				c.Git = git
			})
			recovered(e.sched)
			repo, err := git.InitWorkspaceRepo(ctx, e.ws.ID)
			if err != nil {
				t.Fatal(err)
			}
			tree := runGit(t, repo, "mktree")
			base := runGit(t, repo, "commit-tree", tree, "-m", "base")
			runGit(t, repo, "update-ref", "refs/heads/main", base)
			dir, branch, err := git.CreateRunCheckout(ctx, e.ws.ID, id, "main", "test", "")
			if err != nil {
				t.Fatal(err)
			}
			run := &domain.Run{ID: id, WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.member.ID, Task: "test", Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: branch, BaseBranch: "main", BaseCommit: base, VMGeneration: 1}
			if err = st.CreateRunWithID(ctx, run); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(dir, "work.txt"), []byte("saved"), 0600); err != nil {
				t.Fatal(err)
			}
			capture := artifact.Capture{Run: id, Generation: 1, Wake: 1, Live: true, At: time.Now()}
			if _, err = git.SaveRunning(ctx, run, capture, gitengine.SavedState{Keep: func(...artifact.Digest) error { return nil }}); err != nil {
				t.Fatal(err)
			}
			saved, err := git.LastSaved(run)
			if err != nil || saved.Digest == "" {
				t.Fatalf("save: %v, %v", saved, err)
			}
			ref := "refs/heads/" + branch
			tip := runGit(t, repo, "commit-tree", tree, "-p", base, "-m", "advanced separately")
			runGit(t, repo, "update-ref", ref, tip)
			if when == "after a failed start" {
				if err = e.sched.moveHere(ctx, id, "", nil); err != nil {
					t.Fatal(err)
				}
				row, readErr := st.GetRun(ctx, id)
				if readErr != nil {
					t.Fatal(readErr)
				}
				if err = e.sched.restoreMoved(ctx, row, func() error { return nil }); err != nil || st.stage() != store.TransferDone {
					t.Fatalf("before creating the new sandbox: %v, stage %s", err, st.stage())
				}
				// The start fails before a checkout exists.
			}
			if when != "directly" {
				if err = e.sched.Kill(ctx, id, ""); err != nil {
					t.Fatal(err)
				}
			}
			if err = e.sched.DeleteRun(ctx, id, ""); err == nil || !strings.Contains(err.Error(), "delete it again") {
				t.Fatalf("first delete: %v, want warning", err)
			}
			if _, err = st.GetRun(ctx, id); err != nil {
				t.Fatalf("first delete removed the session: %v", err)
			}
			archive := filepath.Join(repo, "saved", string(id)+".git")
			if got := runGit(t, archive, "show", "refs/cloudfield/capture/"+string(id)+"/"+saved.Digest+"/commit:work.txt"); got != "saved" {
				t.Fatalf("private commit holds %q", got)
			}
			if now := runGit(t, repo, "rev-parse", ref); now != tip {
				t.Fatalf("branch changed to %s", now)
			}
			if err = e.sched.DeleteRun(ctx, id, ""); err != nil {
				t.Fatalf("confirmed delete: %v", err)
			}
			if _, err = st.GetRun(ctx, id); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("session after confirmed delete: %v", err)
			}
		})
	}
}
