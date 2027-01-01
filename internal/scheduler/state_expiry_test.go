package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

const expireAfter = 90 * 24 * time.Hour

// pastExpiry makes every session of e long unused by moving the clock on.
func (e *testEnv) pastExpiry() {
	e.sched.cfg.StateExpireAfter = expireAfter
	e.ahead.Store(int64(expireAfter + time.Hour))
}

func gone(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err != nil
}

func TestExpiryRemovesTheStateDiskAndLeavesTheSession(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	disk := e.makeStateDisk(t, ended.ID)
	open, _ := e.launchFake(t, "still open")
	openDisk := e.makeStateDisk(t, open.ID)
	e.pastExpiry()
	e.sched.cfg.StateExpireAfter = 0
	if err := e.sched.expireStates(t.Context()); err != nil || gone(t, disk) {
		t.Fatalf("0 expired the state: %v", err)
	}
	e.pastExpiry()
	sub := e.subscribe(t)
	if err := e.sched.expireStates(t.Context()); err != nil || !gone(t, disk) {
		t.Fatalf("the state disk of an unused session is still there: %v", err)
	}
	agentNote(t, sub, ended.ID, "Removed this session's stored agent state")
	if gone(t, openDisk) {
		t.Fatal("expiry removed an open session's disk")
	}
	row, err := e.db.GetRun(t.Context(), ended.ID)
	if err != nil || row.Status != ended.Status || row.Branch != ended.Branch || row.HarnessSessionID != ended.HarnessSessionID {
		t.Fatalf("row after the expiry %+v, %v; want %+v", row, err, ended)
	}
	left, err := os.ReadDir(e.sched.vmDatabasesRoot())
	if err != nil || len(left) != 1 {
		t.Fatalf("left %v, %v; want the open session's disk alone", left, err)
	}
}

func TestExpirySkipsASessionTheSchedulerHolds(t *testing.T) {
	t.Parallel()
	for name, hold := range map[string]func(*testing.T, *Scheduler, domain.RunID){
		"kept record": func(_ *testing.T, s *Scheduler, run domain.RunID) {
			s.mu.Lock()
			s.runs[run] = &supervised{runID: run, gone: true}
			s.mu.Unlock()
		},
		"pending": func(_ *testing.T, s *Scheduler, run domain.RunID) { s.beginPending(run) },
		"record on disk": func(t *testing.T, s *Scheduler, run domain.RunID) {
			if err := s.writeSidecar(sidecar{RunID: string(run), ContainerID: "left"}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			ended := createStatusRun(t, e, domain.RunMerged)
			disk := e.makeStateDisk(t, ended.ID)
			hold(t, e.sched, ended.ID)
			t.Cleanup(func() {
				e.sched.mu.Lock()
				delete(e.sched.runs, ended.ID)
				delete(e.sched.pending, ended.ID)
				e.sched.mu.Unlock()
			})
			e.pastExpiry()
			if err := e.sched.expireStates(t.Context()); err != nil || gone(t, disk) {
				t.Fatalf("expired the state of a session the scheduler holds: %v", err)
			}
		})
	}
}

// expiryStore calls listed between the list and the first removal, and
// removing within a removal. A test that launches installs it as the
// scheduler is made: work that outlives an end still reads the store.
type expiryStore struct {
	storetest.Unscoped
	listed, removing func()
}

func (s *expiryStore) UnusedRuns(ctx context.Context, before time.Time) ([]store.UnusedRun, error) {
	runs, err := s.Unscoped.UnusedRuns(ctx, before)
	s.listed()
	return runs, err
}

func (s *expiryStore) ExpireRunState(ctx context.Context, run domain.RunID, before time.Time) (bool, error) {
	s.removing()
	return s.Unscoped.ExpireRunState(ctx, run, before)
}

func (s *expiryStore) install(cfg *Config) {
	s.Unscoped = cfg.Store.(storetest.Unscoped)
	cfg.Store = s
}

func TestAResumeRacingAnExpiry(t *testing.T) {
	t.Parallel()
	t.Run("resume first", func(t *testing.T) {
		t.Parallel()
		db := &expiryStore{removing: func() {}}
		e, ended := endedWithNoSandbox(t, db.install)
		disk := e.makeStateDisk(t, ended.ID)
		e.pastExpiry()
		db.listed = func() {
			if _, err := e.sched.ResumeSession(t.Context(), ended.ID, e.member.ID, ResumeOptions{}); err != nil {
				t.Errorf("ResumeSession: %v", err)
			}
		}
		if err := e.sched.expireStates(t.Context()); err != nil || gone(t, disk) {
			t.Fatalf("expired the state a resume took: %v", err)
		}
		waitAwake(t, e.sched, ended.ID)
	})
	t.Run("expiry first", func(t *testing.T) {
		t.Parallel()
		db := &expiryStore{listed: func() {}}
		e, ended := endedWithNoSandbox(t, db.install)
		disk := e.makeStateDisk(t, ended.ID)
		e.pastExpiry()
		resumed := make(chan error, 1)
		db.removing = func() {
			go func() {
				_, err := e.sched.ResumeSession(context.WithoutCancel(t.Context()), ended.ID, e.member.ID, ResumeOptions{})
				resumed <- err
			}()
			select {
			case err := <-resumed:
				t.Errorf("a resume went on during the removal: %v", err)
				resumed <- err
			case <-time.After(200 * time.Millisecond):
			}
		}
		if err := e.sched.expireStates(t.Context()); err != nil || !gone(t, disk) {
			t.Fatalf("the state is still there: %v", err)
		}
		if err := <-resumed; err != nil {
			t.Fatalf("a resume that met the expiry was refused: %v", err)
		}
		waitAwake(t, e.sched, ended.ID)
	})
}

// expiryEnv is an ended OpenCode session on conversation c1 with a state
// disk and a recovery point, on a bus that keeps its events.
func expiryEnv(t *testing.T) (e *testEnv, run domain.RunID, disk string, notes func() []string) {
	t.Helper()
	ctx := t.Context()
	log, err := events.OpenSQLiteLog(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	bus, err := events.NewInProc(ctx, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e = newTestEnv(t, func(cfg *Config) {
		cfg.Bus = bus
		cfg.Runtime = vmFakeRuntime{cfg.Runtime.(*fakeRuntime)}
	})
	r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: "opencode", Mode: domain.LaunchTUI,
		Status: domain.RunMerged, Branch: "cloudfield/run-t", HarnessSessionID: "c1"}
	if err = e.db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	db, err := store.OpenDurable(filepath.Join(filepath.Dir(e.cfg.StateDir), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	objects, err := artifact.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.CaptureState(ctx, objects, artifact.Capture{Run: r.ID, Generation: r.VMGeneration, At: time.Now()}, []string{"state"}, strings.NewReader("state")); err != nil {
		t.Fatal(err)
	}
	disk = e.makeStateDisk(t, r.ID)
	e.pastExpiry()
	return e, r.ID, disk, func() []string {
		t.Helper()
		all, readErr := log.Read(ctx, events.Filter{Runs: []domain.RunID{r.ID}}, 0, 1<<40, 100)
		if readErr != nil {
			t.Fatal(readErr)
		}
		var out []string
		for _, ev := range all {
			if p, ok := ev.Payload.(events.TimelinePayload); ok {
				out = append(out, p.Message)
			}
		}
		return out
	}
}

func (e *testEnv) conversationOf(t *testing.T, run domain.RunID) string {
	t.Helper()
	row, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return row.HarnessSessionID
}

// expiredOnce runs the next pass and checks that it leaves no state, no
// conversation and one note that names the one there was.
func expiredOnce(t *testing.T, e *testEnv, run domain.RunID, notes func() []string) {
	t.Helper()
	for range 2 {
		if err := e.sched.expireStates(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if left, err := os.ReadDir(e.sched.vmDatabasesRoot()); err != nil || len(left) != 0 {
		t.Fatalf("left %v, %v", left, err)
	}
	if got := e.conversationOf(t, run); got != "" {
		t.Fatalf("the session still records %q", got)
	}
	if said := notes(); len(said) != 1 || !strings.Contains(said[0], "c1") {
		t.Fatalf("the timeline says %q, want one note that names c1", said)
	}
}

func TestAnExpiryCutShortLosesNothingAndIsFinished(t *testing.T) {
	t.Parallel()
	drop := func(t *testing.T, e *testEnv, run domain.RunID) {
		t.Helper()
		if err := e.sched.prepareExpiry(t.Context(), run, e.sched.cfg.Now()); err != nil {
			t.Fatal(err)
		}
		if expired, err := e.db.ExpireRunState(t.Context(), run, e.sched.cfg.Now()); err != nil || !expired {
			t.Fatalf("expired %t, %v", expired, err)
		}
	}
	move := func(t *testing.T, e *testEnv, run domain.RunID, disk string) {
		t.Helper()
		if err := os.Rename(disk, filepath.Join(e.sched.expiredDir(run), expiredDisk)); err != nil {
			t.Fatal(err)
		}
	}
	whole := func(t *testing.T, e *testEnv, run domain.RunID, disk string, notes func() []string) {
		t.Helper()
		if gone(t, filepath.Join(disk, "disk.img")) || e.conversationOf(t, run) != "c1" || len(notes()) != 0 {
			t.Fatalf("a whole disk is left with conversation %q and the notes %q", e.conversationOf(t, run), notes())
		}
	}
	t.Run("preparing fails", func(t *testing.T) {
		t.Parallel()
		if os.Geteuid() == 0 {
			t.Skip("root writes to a read-only directory")
		}
		e, run, disk, notes := expiryEnv(t)
		root := e.sched.vmDatabasesRoot()
		if err := os.Chmod(root, 0o500); err != nil {
			t.Fatal(err)
		}
		err := e.sched.expireStates(t.Context())
		if chmodErr := os.Chmod(root, 0o700); chmodErr != nil {
			t.Fatal(chmodErr)
		}
		if err == nil {
			t.Fatal("the pass reports no error")
		}
		whole(t, e, run, disk, notes)
		if points, pointsErr := e.db.StatePoints(t.Context(), run); pointsErr != nil || len(points) != 1 {
			t.Fatalf("%d points, %v; want the one there was", len(points), pointsErr)
		}
		expiredOnce(t, e, run, notes)
	})
	t.Run("after the points", func(t *testing.T) {
		t.Parallel()
		e, run, disk, notes := expiryEnv(t)
		drop(t, e, run)
		whole(t, e, run, disk, notes)
		expiredOnce(t, e, run, notes)
	})
	t.Run("the move fails", func(t *testing.T) {
		t.Parallel()
		e, run, disk, notes := expiryEnv(t)
		e.sched.cfg.Store = &expiryStore{Unscoped: storetest.Unscoped{DB: e.db}, listed: func() {}, removing: func() {
			if err := os.WriteFile(filepath.Join(e.sched.expiredDir(run), expiredDisk), nil, 0o600); err != nil {
				t.Error(err)
			}
		}}
		if err := e.sched.expireStates(t.Context()); err == nil {
			t.Fatal("the pass reports no error")
		}
		whole(t, e, run, disk, notes)
		e.sched.cfg.Store = storetest.Unscoped{DB: e.db}
		expiredOnce(t, e, run, notes)
	})
	t.Run("after the move", func(t *testing.T) {
		t.Parallel()
		e, run, disk, notes := expiryEnv(t)
		drop(t, e, run)
		move(t, e, run, disk)
		old := time.Now().Add(-2 * scratchOrphanAge)
		if err := os.Chtimes(e.sched.expiredDir(run), old, old); err != nil {
			t.Fatal(err)
		}
		e.sched.sweepScratch(t.Context())
		e.sched.cfg.StateExpireAfter = 0
		expiredOnce(t, e, run, notes)
	})
	t.Run("after the note", func(t *testing.T) {
		t.Parallel()
		e, run, disk, notes := expiryEnv(t)
		drop(t, e, run)
		move(t, e, run, disk)
		file := filepath.Join(e.sched.expiredDir(run), expiredFile)
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err = e.sched.finishExpiry(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		if err = errors.Join(os.Mkdir(filepath.Dir(file), 0o700), os.Mkdir(filepath.Join(filepath.Dir(file), expiredDisk), 0o700),
			os.WriteFile(file, data, 0o600), e.db.SetRunAgentSession(t.Context(), run, "c1")); err != nil {
			t.Fatal(err)
		}
		expiredOnce(t, e, run, notes)
	})
	t.Run("a resume before the next pass", func(t *testing.T) {
		t.Parallel()
		e, run, disk, notes := expiryEnv(t)
		drop(t, e, run)
		move(t, e, run, disk)
		if _, err := e.sched.ResumeSession(t.Context(), run, e.member.ID, ResumeOptions{}); err != nil {
			t.Fatal(err)
		}
		if got := e.conversationOf(t, run); got != "" {
			t.Fatalf("the resumed session records %q, whose state is gone", got)
		}
		if said := notes(); !slices.ContainsFunc(said, func(n string) bool { return strings.Contains(n, "c1") }) {
			t.Fatalf("the timeline says %q, want a note that names c1", said)
		}
		waitBuilt(t, e.sched, run)
		live := e.makeStateDisk(t, run)
		if err := e.sched.expireStates(t.Context()); err != nil || !gone(t, e.sched.expiredDir(run)) {
			t.Fatalf("the expired disk is left while the session is open: %v", err)
		}
		if gone(t, filepath.Join(live, "disk.img")) {
			t.Fatal("the pass removed the open session's disk")
		}
	})
}

func TestAStandardSessionResumedAfterExpiryOpensAShell(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t, func(cfg *Config) {
		cfg.Runtime = vmACPRuntime{cfg.Runtime.(*acpRuntime)}
		cfg.Harnesses["opencode"] = cfg.Harnesses["fake"]
	})
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "opencode", domain.LaunchTUI)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	e.sup.run = run.ID
	if err = e.db.SetRunAgentSession(ctx, run.ID, "sess-1"); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil && e.testEnv.rt.byName(string(run.ID)) == nil
	})
	e.pastExpiry()
	sub := e.subscribe(t)
	if err = e.sched.expireStates(ctx); err != nil {
		t.Fatal(err)
	}
	if note := agentNote(t, sub, run.ID, "sess-1"); !strings.Contains(note, "opens a login shell") || strings.Contains(note, "starts a new one") {
		t.Fatalf("the timeline says %q", note)
	}
	if _, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	waitAwake(t, e.sched, run.ID)
	if state := e.sched.Sleep(run.ID); state.ConversationError != domain.ConversationUnrecorded {
		t.Fatalf("the resumed session's record = %+v, want a shell that waits for a new conversation", state)
	}
}

func TestAResumeAfterExpiryStartsANewConversation(t *testing.T) {
	t.Parallel()
	for agent, keeps := range map[string]bool{"opencode": false, "codex": true} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			e, rt := newACPEnv(t, hostMemoryAvailable(16<<30), func(cfg *Config) {
				cfg.Runtime = vmACPRuntime{cfg.Runtime.(*acpRuntime)}
				cfg.Harnesses[agent] = cfg.Harnesses["fake"]
			})
			ctx := t.Context()
			run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", agent, domain.LaunchACP)
			if err != nil {
				t.Fatalf("Launch: %v", err)
			}
			e.opened(t, run.ID)
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			conversation := e.sched.acp.session(run.ID).SessionID()
			if err = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
				t.Fatalf("CloseRun: %v", err)
			}
			waitFor(t, "the ended session's sandbox removed", func() bool {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				return e.sched.runs[run.ID] == nil && e.rt.byName(string(run.ID)) == nil
			})
			disk := e.sched.vmStateDir(run.ID, false)
			if gone(t, disk) {
				t.Fatal("the session has no state directory")
			}
			e.pastExpiry()
			sub := e.subscribe(t)
			if err = e.sched.expireStates(ctx); err != nil || !gone(t, disk) {
				t.Fatalf("the state is still there: %v", err)
			}
			note := agentNote(t, sub, run.ID, "Removed this session's stored agent state")
			if strings.Contains(note, "a resume starts a new one. The earlier conversation was "+conversation) == keeps {
				t.Fatalf("the timeline says %q; the conversation stays: %t", note, keeps)
			}
			if !keeps {
				rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"second"}`)
			}
			if _, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{}); err != nil {
				t.Fatalf("ResumeSession: %v", err)
			}
			waitAwake(t, e.sched, run.ID)
			e.opened(t, run.ID)
			want := conversation
			if !keeps {
				want = "second"
			}
			if sess := e.sched.acp.session(run.ID); sess == nil || sess.SessionID() != want {
				t.Fatalf("the resumed agent is not on conversation %s", want)
			}
			if state := e.sched.Sleep(run.ID); state.ConversationError != "" {
				t.Fatalf("the session waits for a person with %q", state.ConversationError)
			}
			waitItems(t, e.sched, run.ID, "the earlier chat", turnEnded("end_turn", 1))
			if sent := strings.Join(carryOn(t, e, rt, run.ID), "\n"); strings.Contains(sent, "already worked on") == keeps {
				t.Fatalf("the first prompt is %q; the conversation stays: %t", sent, keeps)
			}
		})
	}
}
