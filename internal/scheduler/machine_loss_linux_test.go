package scheduler

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// machineStore has the session given to the machine host-a, until it left.
type machineStore struct {
	storetest.Unscoped
	run     domain.RunID
	left    *atomic.Bool
	removed *atomic.Bool
}

func (s machineStore) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	r, err := s.Unscoped.GetRun(ctx, id)
	if err == nil && id == s.run && !s.left.Load() {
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

// leavingWorkers notes when the session left, among what else was done.
type leavingWorkers struct {
	recoveringWorkers
	left *atomic.Bool
	did  *[]string
}

func (w *leavingWorkers) LeaveMachine(context.Context, domain.RunID) error {
	*w.did = append(*w.did, "leave")
	w.left.Store(true)
	return nil
}

type lastSave struct {
	at  time.Time
	did *[]string
}

func (s lastSave) PublishSaved(context.Context, *domain.Run, string, domain.GitIdentity, []byte) (gitengine.LastWork, error) {
	*s.did = append(*s.did, "publish")
	return gitengine.LastWork{Commit: "0123456789abcdef0123456789abcdef01234567", At: s.at}, nil
}

// A session leaves its machine only once a person removed that machine,
// and is then an ended session of this server that a resume opens. Until
// then nothing of it changes, however long the machine is out of reach.
func TestASessionLeavesOnlyAMachineThatWasRemoved(t *testing.T) {
	t.Parallel()
	var (
		left, removed atomic.Bool
		did           []string
		st            machineStore
	)
	link := &linkedRuntime{down: true, inspects: 1 << 30}
	workers := &leavingWorkers{left: &left, did: &did}
	s, run, _ := restartOnWorkers(t, link, &workers.recoveringWorkers, func(cfg *Config, sc *sidecar) {
		st = machineStore{Unscoped: cfg.Store.(storetest.Unscoped), run: domain.RunID(sc.RunID), left: &left, removed: &removed}
		cfg.Store, cfg.WorkerSessions = st, workers
	})
	s.saves = lastSave{at: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC), did: &did}

	if err := s.BringFromLostMachine(t.Context(), run, ""); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), "big-1 was not removed") {
		t.Fatalf("a start elsewhere while the machine is only out of reach: %v", err)
	}
	if row, err := st.GetRun(t.Context(), run); err != nil || row.Status.Terminal() || len(did) != 0 {
		t.Fatalf("the refusal left %+v, %v after %v", row, err, did)
	}
	link.keptSandbox(t)

	// While this server admits no start it stays the machine's, to be asked
	// again.
	removed.Store(true)
	closed := func(by int) {
		s.capacityGate <- struct{}{}
		s.startsClosed += by
		<-s.capacityGate
	}
	closed(1)
	if err := s.BringFromLostMachine(t.Context(), run, ""); !errors.Is(err, ErrServerUpdating) || len(did) != 0 {
		t.Fatalf("with no start admitted here: %v, after %v; want a refusal that changes nothing", err, did)
	}
	closed(-1)
	if err := s.BringFromLostMachine(t.Context(), run, ""); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(did, []string{"publish", "leave"}) {
		t.Fatalf("the steps were %v; want the save published before the session left", did)
	}
	row, err := st.GetRun(t.Context(), run)
	if err != nil || row.Status != domain.RunInterrupted || row.Reason != "machine big-1 was removed" {
		t.Fatalf("the session is %+v, %v; want it ended with its machine", row, err)
	}
	if _, err = s.readSidecar(run); !os.IsNotExist(err) {
		t.Fatalf("the record of its sandbox is still there: %v", err)
	}
	if err = s.BringFromLostMachine(t.Context(), run, ""); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("a second start elsewhere: %v", err)
	}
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
	dir := s.vmStateDir(run.ID, false)
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = writeStateDirs(dir, []string{"agent/one", "agent/two"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if kept, bringErr := s.bringState(ctx, run, point.Manifest); bringErr != nil || !kept {
			t.Fatalf("bringState = %v, %v", kept, bringErr)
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

func TestTheRestartSaysWhatIsLost(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		at           time.Time
		leftOut      []string
		conversation bool
		want         string
	}{
		{at, []string{"what is staged, since the index has conflicts", `nested repository "lib" holds uncommitted changes: commit and push them from a resumed session, or Discard the checkout`}, true, "This session is now on the main server, with its last save on big-1, made 2026-12-23 10:00 UTC. Later changes to its files are lost, and so is what was running. That save left out: what is staged, since the index has conflicts; nested repository \"lib\" holds uncommitted changes."},
		{at, nil, true, "This session is now on the main server, with its last save on big-1, made 2026-12-23 10:00 UTC. Later changes to its files are lost, and so is what was running."},
		{time.Time{}, nil, false, "This session is now on the main server. No files were saved from big-1, so it has the last commit the main server has (0123456789). Its conversation was not saved, so it starts a new one."},
	} {
		if got := movedHere("big-1", gitengine.LastWork{Commit: "0123456789abcdef", At: c.at, LeftOut: c.leftOut}, c.conversation); got != c.want {
			t.Errorf("told %q; want %q", got, c.want)
		}
	}
}
