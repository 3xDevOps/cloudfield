package scheduler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

const expireAfter = 90 * 24 * time.Hour

// pastExpiry makes every session of e long unused by moving the clock on.
func (e *testEnv) pastExpiry() {
	e.sched.cfg.StateExpireAfter = expireAfter
	e.sched.cfg.Now = func() time.Time { return time.Now().Add(expireAfter + time.Hour) }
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
// removing within a removal.
type expiryStore struct {
	storetest.Unscoped
	listed, removing func()
}

func (s expiryStore) UnusedRuns(ctx context.Context, before time.Time) ([]store.UnusedRun, error) {
	runs, err := s.Unscoped.UnusedRuns(ctx, before)
	s.listed()
	return runs, err
}

func (s expiryStore) ExpireRunState(ctx context.Context, run domain.RunID, before time.Time, forget bool) (string, bool, error) {
	s.removing()
	return s.Unscoped.ExpireRunState(ctx, run, before, forget)
}

func TestAResumeRacingAnExpiry(t *testing.T) {
	t.Parallel()
	t.Run("resume first", func(t *testing.T) {
		t.Parallel()
		e, ended := endedWithNoSandbox(t)
		disk := e.makeStateDisk(t, ended.ID)
		e.pastExpiry()
		e.sched.cfg.Store = expiryStore{Unscoped: storetest.Unscoped{DB: e.db}, removing: func() {}, listed: func() {
			if _, err := e.sched.ResumeSession(t.Context(), ended.ID, e.member.ID, ResumeOptions{}); err != nil {
				t.Errorf("ResumeSession: %v", err)
			}
		}}
		if err := e.sched.expireStates(t.Context()); err != nil || gone(t, disk) {
			t.Fatalf("expired the state a resume took: %v", err)
		}
		waitAwake(t, e.sched, ended.ID)
	})
	t.Run("expiry first", func(t *testing.T) {
		t.Parallel()
		e, ended := endedWithNoSandbox(t)
		disk := e.makeStateDisk(t, ended.ID)
		e.pastExpiry()
		resumed := make(chan error, 1)
		e.sched.cfg.Store = expiryStore{Unscoped: storetest.Unscoped{DB: e.db}, listed: func() {}, removing: func() {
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
		}}
		if err := e.sched.expireStates(t.Context()); err != nil || !gone(t, disk) {
			t.Fatalf("the state is still there: %v", err)
		}
		if err := <-resumed; err != nil {
			t.Fatalf("a resume that met the expiry was refused: %v", err)
		}
		waitAwake(t, e.sched, ended.ID)
	})
}

func TestAnInterruptedExpiryIsFinished(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ended := createStatusRun(t, e, domain.RunMerged)
	disk := e.makeStateDisk(t, ended.ID)
	e.pastExpiry()
	if _, expired, err := e.db.ExpireRunState(t.Context(), ended.ID, e.sched.cfg.Now(), false); err != nil || !expired {
		t.Fatalf("expired %t, %v", expired, err)
	}
	if err := e.sched.expireStates(t.Context()); err != nil || !gone(t, disk) {
		t.Fatalf("a crash before the disk moved left it: %v", err)
	}
	aside := filepath.Dir(e.makeStateDisk(t, ".expired-1/state"))
	old := time.Now().Add(-2 * scratchOrphanAge)
	if err := os.Chtimes(aside, old, old); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepScratch(t.Context())
	if !gone(t, aside) {
		t.Fatal("a crash after the disk moved left it")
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
			if strings.Contains(note, "starts a new one. The earlier one was "+conversation) == keeps {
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
