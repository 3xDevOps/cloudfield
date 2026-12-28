package scheduler

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"

	sqlite "modernc.org/sqlite"
)

func startScheduler(t *testing.T, sched *Scheduler) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := sched.Start(ctx); err != nil {
			t.Errorf("Start: %v", err)
		}
	}()
	t.Cleanup(func() { cancel(); <-done })
}

// failingRecoveryStore fails the first store call of recovery, standing in
// for a backend failure that is not a cancellation.
type failingRecoveryStore struct {
	store.Store
	err error
}

func (s *failingRecoveryStore) CopyAgentCosts(context.Context, map[domain.RunID]float64) error {
	return s.err
}

// cancellingRecoveryStore stops the scheduler inside the transaction of
// recovery's first write. database/sql rolls the transaction back when its
// context ends, and the commit then reports sql.ErrTxDone.
type cancellingRecoveryStore struct {
	store.Store
	cancel context.CancelFunc
}

func (s *cancellingRecoveryStore) CopyAgentCosts(context.Context, map[domain.RunID]float64) error {
	s.cancel()
	return fmt.Errorf("store: copy session agent costs: %w", sql.ErrTxDone)
}

// A shutdown inside recovery is a clean stop, but a failure it only raced
// must still be reported: Server.Run names whatever Start returns as the
// reason the server went down.
func TestStartCancelledDuringRecoveryIsACleanStop(t *testing.T) {
	t.Parallel()
	t.Run("cancellation", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := e.sched.Start(ctx); err != nil {
			t.Fatalf("Start after shutdown = %v, want nil", err)
		}
	})

	t.Run("cancellation inside a write transaction", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		e := newTestEnv(t, func(c *Config) {
			c.Store = &cancellingRecoveryStore{Store: c.Store, cancel: cancel}
		})
		if err := e.sched.Start(ctx); err != nil {
			t.Fatalf("Start stopped inside a transaction = %v, want nil", err)
		}
	})

	t.Run("finished transaction while running", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, func(c *Config) {
			c.Store = &cancellingRecoveryStore{Store: c.Store, cancel: func() {}}
		})
		if err := e.sched.Start(t.Context()); !errors.Is(err, sql.ErrTxDone) {
			t.Fatalf("Start while running = %v, want %v", err, sql.ErrTxDone)
		}
	})

	t.Run("backend failure during the same shutdown", func(t *testing.T) {
		t.Parallel()
		diskErr := errors.New("disk I/O error")
		e := newTestEnv(t, func(c *Config) {
			c.Store = &failingRecoveryStore{Store: c.Store, err: diskErr}
		})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := e.sched.Start(ctx); !errors.Is(err, diskErr) {
			t.Fatalf("Start after shutdown with a failing store = %v, want %v", err, diskErr)
		}
	})
}

var queryCancels sync.Map

func init() {
	sqlite.MustRegisterScalarFunction("cancel_query", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if cancel, ok := queryCancels.Load(args[0]); ok {
			cancel.(context.CancelFunc)()
		}
		return int64(1), nil
	})
}

// sqliteInterrupt returns the error the driver gives an open Rows once a
// cancelled query on the same connection interrupted it, as when a shutdown
// lands while recovery iterates rows.
func sqliteInterrupt(t *testing.T) error {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatalf("conn: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	rows, err := conn.QueryContext(t.Context(), `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c LIMIT 3) SELECT x FROM c`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		t.Fatalf("first row: %v", rows.Err())
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	key := t.Name()
	queryCancels.Store(key, cancel)
	defer queryCancels.Delete(key)
	if _, err := conn.ExecContext(ctx, `WITH RECURSIVE c(x) AS (SELECT cancel_query(?) UNION ALL SELECT x+1 FROM c) SELECT count(*) FROM c`, key); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled query = %v, want context.Canceled", err)
	}
	for rows.Next() {
	}
	if !store.IsInterrupted(rows.Err()) {
		t.Fatalf("rows after the interrupt = %v, want SQLITE_INTERRUPT", rows.Err())
	}
	return rows.Err()
}

func TestRecoveryErrorTreatsAnInterruptOnlyAfterShutdownAsClean(t *testing.T) {
	t.Parallel()
	err := fmt.Errorf("scheduler: list terminal members: store: iterate rows: %w", sqliteInterrupt(t))

	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if got := recoveryError(stopped, err); got != nil {
		t.Fatalf("recoveryError after shutdown = %v, want nil", got)
	}
	if got := recoveryError(t.Context(), err); !errors.Is(got, err) {
		t.Fatalf("recoveryError while running = %v, want %v", got, err)
	}
}

func TestRebootRecoveryResumesSupervision(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)

	run, c := e.launchFake(t, "survive the reboot")
	// The first scheduler dies without finalizing; the container keeps running.
	if closeErr := e.sched.Close(); closeErr != nil {
		t.Fatalf("Close: %v", closeErr)
	}

	pty2 := newFakePTY()
	s2 := e.newScheduler(t, e.rt, pty2)
	startScheduler(t, s2)

	waitFor(t, "resumed pty session", func() bool { return pty2.session(run.ID) != nil })
	c.output("back online\r\n")
	waitFor(t, "output after recovery", func() bool {
		sess := pty2.session(run.ID)
		return sess != nil && sess.output() != ""
	})

	r, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r.Status != domain.RunRunning {
		t.Fatalf("recovered run status = %s, want running", r.Status)
	}

	c.exitNow(0)
	ev := waitStatusEvent(t, sub, run.ID, domain.RunCompleted)
	if p := ev.Payload.(events.RunStatusPayload); p.Reason != "agent exited; results committed" {
		t.Fatalf("reason = %q", p.Reason)
	}
	if got := e.git.commitsFor(run.ID); len(got) != 1 || got[0] != "cloudfield: survive the reboot" {
		t.Fatalf("commits = %v", got)
	}
}

type pendingRecoveryPTY struct {
	*fakePTY
	mu                sync.Mutex
	pending           int
	attempts          int
	attachment        runtime.Attachment
	changedAttachment bool
}

func (p *pendingRecoveryPTY) StartSession(ctx context.Context, key ptyhost.SessionKey, att runtime.Attachment) error {
	p.mu.Lock()
	p.attempts++
	if p.attachment == nil {
		p.attachment = att
	} else if p.attachment != att {
		p.changedAttachment = true
	}
	pending := p.attempts <= p.pending
	p.mu.Unlock()
	if pending {
		return ptyhost.ErrSnapshotPending
	}
	return p.fakePTY.StartSession(ctx, key, att)
}

func (p *pendingRecoveryPTY) stats() (attempts int, reusedAttachment bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.attempts, !p.changedAttachment
}

func TestRecoveryRetriesPendingSnapshotWithSameAttachment(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, c := e.launchFake(t, "pending recovery snapshot")
	beforeAttach := e.rt.attachCount()
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	sub := e.subscribe(t)

	pty := &pendingRecoveryPTY{fakePTY: newFakePTY(), pending: 2}
	s2 := e.newScheduler(t, e.rt, pty.fakePTY)
	s2.cfg.PTY = pty
	startScheduler(t, s2)
	waitFor(t, "PTY session after snapshot repair", func() bool {
		return pty.session(run.ID) != nil
	})

	attempts, reusedAttachment := pty.stats()
	if attempts != 3 {
		t.Fatalf("PTY start attempts = %d, want 3", attempts)
	}
	if !reusedAttachment || e.rt.attachCount() != beforeAttach+1 {
		t.Fatalf("recovery attachment changed across retries; reused = %v, attach count = %d -> %d", reusedAttachment, beforeAttach, e.rt.attachCount())
	}
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if row.Status != domain.RunRunning {
		t.Fatalf("recovered run status = %s, want running", row.Status)
	}

	// PTY publication may precede supervision startup. A real exit must still
	// be observed and finalized after retrying the snapshot on one attachment.
	c.exitNow(0)
	ev := waitStatusEvent(t, sub, run.ID, domain.RunCompleted)
	if p := ev.Payload.(events.RunStatusPayload); p.Reason != "agent exited; results committed" {
		t.Fatalf("reason = %q", p.Reason)
	}
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	if got := e.git.commitsFor(run.ID); len(got) != 1 || got[0] != "cloudfield: pending recovery snapshot" {
		t.Fatalf("commits = %v", got)
	}
}

// A sidecar written before runs hung off workspaces has session_id and no
// workspace_id. The subscription is workspace-filtered, so receiving the exit
// event proves supervision publishes under the row's workspace.
func TestRecoveryOfLegacySidecarKeepsWorkspaceScope(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)

	run, c := e.launchFake(t, "written by an older build")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	raw, err := os.ReadFile(e.sched.sidecarPath(run.ID))
	if err != nil {
		t.Fatalf("read sidecar: %v", err)
	}
	var fields map[string]any
	if decErr := json.Unmarshal(raw, &fields); decErr != nil {
		t.Fatalf("decode sidecar: %v", decErr)
	}
	delete(fields, "workspace_id")
	fields["session_id"] = "sess_legacy"
	legacy, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal legacy sidecar: %v", err)
	}
	if err := os.WriteFile(e.sched.sidecarPath(run.ID), legacy, 0o644); err != nil {
		t.Fatalf("write legacy sidecar: %v", err)
	}

	s2 := e.newScheduler(t, e.rt, newFakePTY())
	startScheduler(t, s2)
	waitFor(t, "supervision resumed", func() bool {
		_, watching := e.git.watchingFor(run.ID)
		return watching
	})

	c.exitNow(0)
	ev := waitStatusEvent(t, sub, run.ID, domain.RunCompleted)
	if ev.WorkspaceID != e.ws.ID {
		t.Fatalf("recovered event workspace = %q, want %q", ev.WorkspaceID, e.ws.ID)
	}
}

func TestRecoveryOfLegacySidecarCapturesHomeForImages(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, container := e.launchFake(t, "legacy image")
	container.mu.Lock()
	container.spec.Env["HOME"] = "/home/recovered"
	container.mu.Unlock()
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatalf("readSidecar: %v", err)
	}
	sc.Home = ""
	if writeErr := e.sched.writeSidecar(sc); writeErr != nil {
		t.Fatalf("write legacy sidecar: %v", writeErr)
	}

	s2 := e.newScheduler(t, e.rt, newFakePTY())
	startScheduler(t, s2)
	waitFor(t, "legacy run supervision", func() bool {
		s2.mu.Lock()
		defer s2.mu.Unlock()
		entry := s2.runs[run.ID]
		return entry != nil && entry.home == "/home/recovered"
	})

	data := []byte("legacy recovered image")
	path, err := s2.SaveTerminalImage(t.Context(), e.member.ID, run.ID, ".png", data)
	if err != nil {
		t.Fatalf("SaveTerminalImage: %v", err)
	}
	if got := readSavedTerminalImage(t, e, e.member.ID, path); string(got) != string(data) {
		t.Fatalf("saved image = %q, want %q", got, data)
	}
	if !strings.HasPrefix(path, "/home/recovered/.cloudfield/terminal-images/") {
		t.Fatalf("image path = %q, want recovered HOME", path)
	}
	persisted, err := s2.readSidecar(run.ID)
	if err != nil {
		t.Fatalf("read recovered sidecar: %v", err)
	}
	if persisted.Home != "/home/recovered" {
		t.Fatalf("persisted HOME = %q, want /home/recovered", persisted.Home)
	}
}

type gatedRecoveryPTY struct {
	*fakePTY
	started chan struct{}
	release chan struct{}
}

func (p *gatedRecoveryPTY) StartSession(ctx context.Context, key ptyhost.SessionKey, att runtime.Attachment) error {
	if err := p.fakePTY.StartSession(ctx, key, att); err != nil {
		return err
	}
	close(p.started)
	<-p.release
	return nil
}

func TestRecoveryPublishesRunBeforePTYStartReturns(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "publish before pty return")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	gated := &gatedRecoveryPTY{
		fakePTY: newFakePTY(),
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	s2 := e.newScheduler(t, e.rt, gated.fakePTY)
	s2.cfg.PTY = gated
	startScheduler(t, s2)
	t.Cleanup(func() { close(gated.release) })
	select {
	case <-gated.started:
	case <-time.After(waitTimeout):
		t.Fatal("recovery never published PTY session")
	}
	if _, err := s2.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "inject while PTY starts"}, false, nil); err != nil {
		t.Fatalf("Inject during PTY start: %v", err)
	}
}

func TestRebootRecoveryContainerGone(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)

	run, _ := e.launchFake(t, "lost to the reboot")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// The container did not survive: a fresh, empty runtime.
	s2 := e.newScheduler(t, newFakeRuntime(), newFakePTY())
	startScheduler(t, s2)

	ev := waitStatusEvent(t, sub, run.ID, domain.RunInterrupted)
	if p := ev.Payload.(events.RunStatusPayload); p.Reason != "server restarted" {
		t.Fatalf("interrupted reason = %q", p.Reason)
	}
	r := e.waitStoreStatus(t, run.ID, domain.RunInterrupted)
	if got := e.git.commitsFor(run.ID); len(got) != 1 || got[0] != "wip: lost to the reboot" {
		t.Fatalf("commits = %v", got)
	}
	if e.git.publishedCount(run.ID) == 0 {
		t.Fatal("branch not published during recovery")
	}
	waitFor(t, "sidecar removed", func() bool {
		_, err := os.Stat(s2.sidecarPath(run.ID))
		return os.IsNotExist(err)
	})
	waitFor(t, "the checkout removed once its work is on its branch", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		_, statErr := os.Stat(e.git.checkoutPath(run.ID))
		s2.mu.Lock()
		held := s2.runs[run.ID] != nil
		s2.mu.Unlock()
		return err == nil && row.Worktree == "" && os.IsNotExist(statErr) && !held
	})
	reopened, err := s2.ResumeSession(t.Context(), run.ID, e.member.ID, ResumeOptions{})
	if err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	if reopened.Branch != r.Branch {
		t.Fatalf("resumed branch = %q, want %q", reopened.Branch, r.Branch)
	}
	waitAwake(t, s2, run.ID)
	e.git.mu.Lock()
	did := slices.Clone(e.git.reopened)
	e.git.mu.Unlock()
	if len(did) != 1 || did[0].Key != run.ID || did[0].How != gitengine.ReopenAtTip {
		t.Fatalf("checkouts made for the resume = %+v; want one, new, at the branch tip", did)
	}
}

// A host reboot or a Docker restart stops every container before the server
// returns, and Docker still lists them as exited: 143 from the run
// supervisor's SIGTERM, 137 after SIGKILL, 255 when the host went down hard.
func TestRebootRecoveryContainerStopped(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		code int
		// An older server armed an interactive run's report for a terminal
		// finish; recovery turns it into an idle outcome, which explains no exit.
		legacyReport bool
		reason       string
	}{
		{name: "sigterm", code: 143, reason: "server restarted: container exited 143"},
		{name: "sigkill", code: 137, reason: "server restarted: container exited 137"},
		{name: "host crash", code: 255, reason: "server restarted: container exited 255"},
		{name: "legacy interactive report", code: 143, legacyReport: true, reason: "server restarted: container exited 143"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			run, c := e.launchFake(t, "stopped by the reboot")
			if err := e.sched.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if tc.legacyReport {
				sc, err := e.sched.readSidecar(run.ID)
				if err != nil {
					t.Fatalf("readSidecar: %v", err)
				}
				sc.ReportedOutcome = domain.RunCompleted
				if err := e.sched.writeSidecar(sc); err != nil {
					t.Fatalf("writeSidecar: %v", err)
				}
			}
			c.exitNow(tc.code)

			s2 := e.newScheduler(t, e.rt, newFakePTY())
			startScheduler(t, s2)

			r := e.waitStoreStatus(t, run.ID, domain.RunInterrupted)
			if r.Reason != tc.reason {
				t.Fatalf("interrupted reason = %q, want %q", r.Reason, tc.reason)
			}
			if got := e.git.commitsFor(run.ID); len(got) != 1 || !strings.HasPrefix(got[0], "wip: ") {
				t.Fatalf("commits = %v, want one wip commit", got)
			}
			if e.git.publishedCount(run.ID) == 0 {
				t.Fatal("branch not published during recovery")
			}
			waitFor(t, "container destroyed", func() bool { return e.rt.byName(string(run.ID)) == nil })
			waitFor(t, "sidecar removed", func() bool {
				_, err := os.Stat(s2.sidecarPath(run.ID))
				return os.IsNotExist(err)
			})
			waitFor(t, "the checkout removed once its work is on its branch", func() bool {
				row, err := e.db.GetRun(t.Context(), run.ID)
				_, statErr := os.Stat(e.git.checkoutPath(run.ID))
				return err == nil && row.Worktree == "" && os.IsNotExist(statErr)
			})
		})
	}
}

// An exit that the agent chose, a member's kill or the agent's report
// explains keeps that outcome across the restart.
func TestRebootRecoveryKeepsAnExplainedExit(t *testing.T) {
	t.Parallel()
	recover := func(t *testing.T, e *testEnv, run *domain.Run, code int, status domain.RunStatus, reason string) {
		t.Helper()
		e.rt.byName(string(run.ID)).exitNow(code)
		startScheduler(t, e.newScheduler(t, e.rt, newFakePTY()))
		if r := e.waitStoreStatus(t, run.ID, status); !strings.HasPrefix(r.Reason, reason) {
			t.Fatalf("%s reason = %q, want %q", status, r.Reason, reason)
		}
	}

	t.Run("agent failure", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		run, _ := e.launchFake(t, "failed on its own")
		if err := e.sched.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		recover(t, e, run, 1, domain.RunFailed, "agent exited 1")
	})

	t.Run("accepted kill", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		run, _ := e.launchFake(t, "killed before the reboot")
		if err := e.sched.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		sc, err := e.sched.readSidecar(run.ID)
		if err != nil {
			t.Fatalf("readSidecar: %v", err)
		}
		sc.KillRequested = true
		if err := e.sched.writeSidecar(sc); err != nil {
			t.Fatalf("writeSidecar: %v", err)
		}
		recover(t, e, run, 137, domain.RunAbandoned, "killed")
	})

	t.Run("reported outcome", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "reported before the reboot", "fake", domain.LaunchHeadless)
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		if err := e.sched.FinishReported(t.Context(), run.ID, "report-1", domain.RunCompleted, time.Now()); err != nil {
			t.Fatalf("FinishReported: %v", err)
		}
		if err := e.sched.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		recover(t, e, run, 143, domain.RunCompleted, reportedSuccessReason)
	})
}

func TestRebootRecoveryQueuedAndMissingSidecar(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()

	queued := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "never started",
		Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunQueued,
	}
	if err := e.db.CreateRun(ctx, queued); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	orphan := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "no sidecar",
		Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunRunning,
	}
	if err := e.db.CreateRun(ctx, orphan); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	startScheduler(t, e.sched)
	e.waitStoreStatus(t, queued.ID, domain.RunInterrupted)
	e.waitStoreStatus(t, orphan.ID, domain.RunInterrupted)
}

// Crash window between Runtime.Create and the sidecar write: recovery finds
// the container by its creation key and destroys it.
func TestRecoveryFindsContainerByCreationKey(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()

	r := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "narrow window",
		Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunQueued,
	}
	if err := e.db.CreateRun(ctx, r); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := e.db.UpdateRunStatus(ctx, r.ID, domain.RunProvisioning, "", "", nil, nil); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	cid, err := e.rt.Create(ctx, runtime.Spec{
		Name: string(r.ID), Image: "busybox:1.36", Command: []string{"fake-agent"},
		TTY: true, CreationKey: string(r.ID),
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if serr := e.rt.Start(ctx, cid); serr != nil {
		t.Fatalf("Start: %v", serr)
	}

	startScheduler(t, e.sched)
	e.waitStoreStatus(t, r.ID, domain.RunInterrupted)
	waitFor(t, "orphaned container destroyed", func() bool { return e.rt.byName(string(r.ID)) == nil })
}

func TestRecoveryUnstartedDestroyFailureRetainsPendingOwner(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	r := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "pending unstarted cleanup",
		Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunQueued,
	}
	if err := e.db.CreateRun(ctx, r); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := e.db.UpdateRunStatus(ctx, r.ID, domain.RunProvisioning, "", "", nil, nil); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	cid, err := e.rt.Create(ctx, runtime.Spec{
		Name: string(r.ID), Image: "busybox:1.36", Command: []string{"fake-agent"},
		TTY: true, CreationKey: string(r.ID),
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if startErr := e.rt.Start(ctx, cid); startErr != nil {
		t.Fatalf("Start: %v", startErr)
	}
	if closeErr := e.sched.Close(); closeErr != nil {
		t.Fatalf("Close scheduler: %v", closeErr)
	}

	retry := &destroyRetryRuntime{Runtime: e.rt}
	s2 := e.newScheduler(t, retry, newFakePTY())
	if recoverErr := s2.recoverRuns(ctx); recoverErr != nil {
		t.Fatalf("recoverRuns: %v", recoverErr)
	}
	failures, destroys := retry.counts()
	if failures != 1 || destroys != 1 {
		t.Fatalf("initial unstarted cleanup calls = failures %d, destroys %d; want one failed destroy", failures, destroys)
	}
	if e.rt.byName(string(r.ID)) == nil {
		t.Fatal("failed unstarted destroy must retain the container")
	}
	s2.mu.Lock()
	owner := s2.runs[r.ID]
	pending := owner != nil && owner.destroyPending
	s2.mu.Unlock()
	if !pending {
		t.Fatalf("unstarted owner after failed destroy = %+v, want active destroy-pending owner", owner)
	}
	sc, err := s2.readSidecar(r.ID)
	if err != nil {
		t.Fatalf("read unstarted pending sidecar: %v", err)
	}
	if !sc.DestroyPending {
		t.Fatalf("unstarted pending sidecar = %+v, want destroy-pending active state", sc)
	}
	if sc.CleanupError != cleanupRuntimeError {
		t.Fatalf("destroy failure diagnostic = %+v", sc)
	}
	s2.sweepRetained(ctx)
	waitFor(t, "unstarted retry destroy", func() bool { return e.rt.byName(string(r.ID)) == nil })
	row := e.waitStoreStatus(t, r.ID, domain.RunInterrupted)
	if row.Status != domain.RunInterrupted {
		t.Fatalf("unstarted row after retry = %s, want interrupted", row.Status)
	}
	if _, err = s2.readSidecar(r.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("successful retry left its record: %v", err)
	}
	s2.mu.Lock()
	defer s2.mu.Unlock()
	if s2.runs[r.ID] != nil {
		t.Fatal("unstarted owner survived successful retry")
	}
}

func TestRecoveryUnstartedLookupFailureKeepsSyntheticOwner(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	r := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "unstarted lookup outage",
		Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunQueued,
	}
	if err := e.db.CreateRun(ctx, r); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := e.db.UpdateRunStatus(ctx, r.ID, domain.RunProvisioning, "", "", nil, nil); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	cid, err := e.rt.Create(ctx, runtime.Spec{
		Name: string(r.ID), Image: "busybox:1.36", Command: []string{"fake-agent"},
		TTY: true, CreationKey: string(r.ID),
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := e.rt.Start(ctx, cid); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close scheduler: %v", err)
	}
	retry := &creationKeyFailureRuntime{
		Runtime: e.rt, findErr: errors.New("runtime API unavailable"),
	}
	s2 := e.newScheduler(t, retry, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatalf("recoverRuns: %v", err)
	}
	s2.mu.Lock()
	owner := s2.runs[r.ID]
	pending := owner != nil && owner.containerID == "" && owner.destroyPending &&
		owner.userReservation != nil
	s2.mu.Unlock()
	if !pending {
		t.Fatalf("owner after unstarted lookup failure = %+v, want synthetic pending owner", owner)
	}
	if e.rt.byName(string(r.ID)) == nil {
		t.Fatal("lookup outage must retain the live container")
	}

	retry.clearFindErr()
	s2.sweepRetained(ctx)
	waitFor(t, "unstarted lookup retry destroy", func() bool { return e.rt.byName(string(r.ID)) == nil })
	row := e.waitStoreStatus(t, r.ID, domain.RunInterrupted)
	if row.Status != domain.RunInterrupted {
		t.Fatalf("row after unstarted lookup retry = %s, want interrupted", row.Status)
	}
}

// A terminal row whose record was never written, and whose container the
// runtime cannot look up at boot, leaves a record for the next pass and
// counts as not listed; that pass ends it once the lookup works.
func TestTerminalCreationKeyFailureLeavesARecordToRetry(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "synthetic creation-key cleanup")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close scheduler: %v", err)
	}
	if _, err := e.db.UpdateRunStatus(ctx, run.ID, domain.RunMerged, "closed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(e.sched.sidecarPath(run.ID)); err != nil {
		t.Fatalf("remove sidecar: %v", err)
	}

	findErr := errors.New("runtime API unavailable")
	retry := &creationKeyFailureRuntime{Runtime: e.rt, findErr: findErr}
	s2 := e.newScheduler(t, retry, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatalf("recoverRuns: %v", err)
	}
	sc, err := s2.readSidecar(run.ID)
	if err != nil || sc.ContainerID != "" || sc.Ending == nil || sc.RunUser != unknownRecoveryRunUser || s2.retainedListed.Load() || e.rt.byName(string(run.ID)) == nil {
		t.Fatalf("after the failed lookup: record %+v, %v, listed %v; want an end that waits and holds the home, nothing listed, and the container kept", sc, err, s2.retainedListed.Load())
	}

	retry.clearFindErr()
	s2.cleanupTerminalSidecars(ctx)
	if got := s2.Sandbox(run.ID); got.State != protocol.SandboxEnding || !s2.retainedListed.Load() {
		t.Fatalf("after the next pass: sandbox %+v, listed %v; want its end waiting, and every sandbox listed", got, s2.retainedListed.Load())
	}
	s2.drainOne(ctx)
	waitEnded(t, s2, run.ID)
	if e.rt.byName(string(run.ID)) != nil {
		t.Fatal("the end left the container the lookup found")
	}
	if got := retry.emptyDestroyCount(); got != 0 {
		t.Fatalf("Destroy was called with an empty ID %d times", got)
	}
}

func TestCheckoutGC(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()

	mk := func(task string, finished time.Time) *domain.Run {
		r := &domain.Run{
			WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: task,
			Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunQueued,
		}
		if err := e.db.CreateRun(ctx, r); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		path, _, err := e.git.CreateRunCheckout(ctx, e.ws.ID, r.ID, "main", task, "")
		if err != nil {
			t.Fatalf("CreateRunCheckout: %v", err)
		}
		r.Worktree, r.Branch = path, "cloudfield/run-"+string(r.ID)
		if err := e.db.SetRunCheckout(ctx, r.ID, r.Worktree, r.Branch); err != nil {
			t.Fatalf("SetRunCheckout: %v", err)
		}
		if _, err := e.db.UpdateRunStatus(ctx, r.ID, domain.RunAbandoned, "", "", nil, &finished); err != nil {
			t.Fatalf("UpdateRunStatus: %v", err)
		}
		return r
	}
	expired := mk("old", time.Now().UTC().Add(-2*time.Hour))
	fresh := mk("new", time.Now().UTC())
	archivedAt := time.Now().UTC().Add(-30 * 24 * time.Hour)
	if _, archiveErr := e.db.SetRunArchived(ctx, expired.ID, &archivedAt); archiveErr != nil {
		t.Fatal(archiveErr)
	}
	historyDir := e.git.checkoutPath(expired.ID) + ".diffsnap"
	if mkdirErr := os.MkdirAll(historyDir, 0o700); mkdirErr != nil {
		t.Fatal(mkdirErr)
	}
	historyPaths := []string{
		e.pty.ItemLogPath(expired.ID),
		filepath.Join(historyDir, "recorded-range"),
	}
	for _, path := range historyPaths {
		if writeErr := os.WriteFile(path, []byte("original user history"), 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}

	e.sched.goRetryKept(ctx)
	for _, ended := range []*domain.Run{expired, fresh} {
		waitFor(t, "the checkout of "+ended.Task+" removed", func() bool {
			r, err := e.db.GetRun(ctx, ended.ID)
			return err == nil && r.Worktree == ""
		})
		if _, err := os.Stat(e.git.checkoutPath(ended.ID)); !os.IsNotExist(err) {
			t.Fatalf("checkout of %s not removed: %v", ended.Task, err)
		}
	}
	r, err := e.db.GetRun(ctx, expired.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r.ArchivedAt == nil || !r.ArchivedAt.Equal(archivedAt) {
		t.Fatalf("checkout cleanup changed the archived record: %+v", r)
	}
	for _, path := range historyPaths {
		content, readErr := os.ReadFile(path)
		if readErr != nil || string(content) != "original user history" {
			t.Fatalf("checkout cleanup lost history %s: %q, %v", path, content, readErr)
		}
	}
	if deleteErr := e.sched.DeleteRun(ctx, expired.ID, e.member.ID); deleteErr != nil {
		t.Fatal(deleteErr)
	}
	for _, path := range historyPaths {
		if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("explicit deletion left history %s: %v", path, statErr)
		}
	}
	if _, lookupErr := e.db.GetRun(ctx, expired.ID); !errors.Is(lookupErr, store.ErrNotFound) {
		t.Fatalf("explicit deletion left run record: %v", lookupErr)
	}
}

func TestRecoveryProbeErrorRetainsRunAndContainer(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "inconclusive recovery")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	e.rt.setWaitError(errors.New("runtime API unavailable"))

	stored, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	before := e.rt.attachCount()
	s2.recoverSupervised(t.Context(), stored)

	after, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun after recovery: %v", err)
	}
	if after.Status != domain.RunRunning {
		t.Fatalf("status = %s, want running", after.Status)
	}
	if e.rt.byName(string(run.ID)) == nil {
		t.Fatal("inconclusive probe destroyed the live container")
	}
	if e.rt.attachCount() != before {
		t.Fatal("inconclusive probe must not attach")
	}
	if _, err := os.Stat(s2.sidecarPath(run.ID)); err != nil {
		t.Fatalf("sidecar removed after inconclusive probe: %v", err)
	}
}

func TestCloseRunReconcilesInconclusiveRecoveryOwner(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "close after inconclusive recovery")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	e.rt.setWaitError(errors.New("runtime API unavailable"))
	stored, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	t.Cleanup(func() { _ = s2.Close() })
	s2.recoverSupervised(ctx, stored)
	e.rt.setWaitError(nil)

	if err := s2.CloseRun(ctx, run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	waitFor(t, "inconclusive recovery container destroyed", func() bool {
		return e.rt.byName(string(run.ID)) == nil
	})
	waitFor(t, "inconclusive recovery sidecar removed", func() bool {
		_, statErr := os.Stat(s2.sidecarPath(run.ID))
		return os.IsNotExist(statErr)
	})
}

func TestCrashExitBeforeMarker(t *testing.T) {
	t.Parallel()
	// (a) Runtime has recorded exit, no exit_observed marker yet: the
	// startup probe finalizes the original outcome once.
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)

	run, c := e.launchFake(t, "crash before marker")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	c.exitNow(0)

	pty2 := newFakePTY()
	s2 := e.newScheduler(t, e.rt, pty2)
	before := e.rt.attachCount()
	startScheduler(t, s2)

	ev := waitStatusEvent(t, sub, run.ID, domain.RunCompleted)
	if p := ev.Payload.(events.RunStatusPayload); p.Reason != "agent exited; results committed" {
		t.Fatalf("reason = %q", p.Reason)
	}
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	if got := e.git.commitsFor(run.ID); len(got) != 1 || got[0] != "cloudfield: crash before marker" {
		t.Fatalf("commits = %v", got)
	}
	waitFor(t, "container destroyed", func() bool { return e.rt.byName(string(run.ID)) == nil })
	waitFor(t, "sidecar removed", func() bool {
		_, err := os.Stat(s2.sidecarPath(run.ID))
		return os.IsNotExist(err)
	})
	if e.rt.attachCount() != before {
		t.Fatalf("reattached stopped container: attaches %d -> %d", before, e.rt.attachCount())
	}
	if pty2.session(run.ID) != nil {
		t.Fatal("must not start a PTY session for a stopped container")
	}
}

func TestCrashExitAfterMarkerBeforeStatus(t *testing.T) {
	t.Parallel()
	// (b) Marker fsynced, commit/status not done: startup finalizes from
	// the marker once with the original outcome.
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)

	run, _ := e.launchFake(t, "crash after marker")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatalf("readSidecar: %v", err)
	}
	sc.ExitObserved = true
	sc.ExitCode = 0
	data, err := json.Marshal(sc)
	if err != nil {
		t.Fatalf("marshal sidecar: %v", err)
	}
	if err := os.WriteFile(e.sched.sidecarPath(run.ID), data, 0o644); err != nil {
		t.Fatalf("write sidecar: %v", err)
	}

	pty2 := newFakePTY()
	s2 := e.newScheduler(t, e.rt, pty2)
	before := e.rt.attachCount()
	startScheduler(t, s2)

	ev := waitStatusEvent(t, sub, run.ID, domain.RunCompleted)
	if p := ev.Payload.(events.RunStatusPayload); p.Reason != "agent exited; results committed" {
		t.Fatalf("reason = %q", p.Reason)
	}
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	if got := e.git.commitsFor(run.ID); len(got) != 1 || got[0] != "cloudfield: crash after marker" {
		t.Fatalf("commits = %v", got)
	}
	waitFor(t, "container destroyed", func() bool { return e.rt.byName(string(run.ID)) == nil })
	if e.rt.attachCount() != before {
		t.Fatalf("reattached after marker: attaches %d -> %d", before, e.rt.attachCount())
	}
	if pty2.session(run.ID) != nil {
		t.Fatal("must not Attach when exit_observed is set")
	}
}

func TestCrashExitAfterStatusBeforeDestroy(t *testing.T) {
	t.Parallel()
	// (c) Status already completed, destroy not done: the drain removes the
	// leftover container without reattaching or marking the run interrupted.
	e := newTestEnv(t, func(cfg *Config) { cfg.PollInterval = 200 * time.Millisecond })
	ctx := t.Context()

	run, c := e.launchFake(t, "crash after status")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatalf("readSidecar: %v", err)
	}
	sc.ExitObserved = true
	sc.ExitCode = 0
	data, err := json.Marshal(sc)
	if err != nil {
		t.Fatalf("marshal sidecar: %v", err)
	}
	if err = os.WriteFile(e.sched.sidecarPath(run.ID), data, 0o644); err != nil {
		t.Fatalf("write sidecar: %v", err)
	}
	now := time.Now().UTC()
	if _, err = e.db.UpdateRunStatus(ctx, run.ID, domain.RunCompleted, "", "", nil, &now); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}
	c.exitNow(0)

	pty2 := newFakePTY()
	s2 := e.newScheduler(t, e.rt, pty2)
	before := e.rt.attachCount()
	startScheduler(t, s2)

	waitFor(t, "container destroyed", func() bool { return e.rt.byName(string(run.ID)) == nil })
	waitFor(t, "sidecar removed", func() bool {
		_, statErr := os.Stat(s2.sidecarPath(run.ID))
		return os.IsNotExist(statErr)
	})
	fresh, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if fresh.Status != domain.RunCompleted {
		t.Fatalf("status = %s, want completed (not interrupted)", fresh.Status)
	}
	if e.rt.attachCount() != before {
		t.Fatalf("reattached leftover container: attaches %d -> %d", before, e.rt.attachCount())
	}
	if pty2.session(run.ID) != nil {
		t.Fatal("must not reattach a leftover stopped container")
	}
}

// A crash after the terminal row is recorded but before destruction leaves
// the exited container and its record for recovery. Release before then
// says the cleanup is under way; after, it ends that sandbox at once.
func TestReleaseEndsAKeptSandboxNow(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, container := e.launchFake(t, "release during interrupted finish")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	container.exitNow(0)
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatalf("readSidecar: %v", err)
	}
	sc.ExitObserved = true
	sc.ExitCode = 0
	if err := e.sched.writeSidecar(sc); err != nil {
		t.Fatalf("writeSidecar: %v", err)
	}
	finished := time.Now().UTC()
	if _, err := e.db.UpdateRunStatus(ctx, run.ID, domain.RunCompleted, "agent exited; results committed", "", nil, &finished); err != nil {
		t.Fatalf("UpdateRunStatus: %v", err)
	}

	s2 := e.newScheduler(t, e.rt, newFakePTY())
	if err := s2.Release(ctx, run.ID, e.member.ID); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("Release before recovery = %v, want ErrInvalidTransition while cleanup is pending", err)
	}
	if got := e.rt.byName(string(run.ID)); got != container {
		t.Fatalf("Release changed container ownership: got %v, want original container", got)
	}

	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatalf("recoverRuns: %v", err)
	}
	if got := e.rt.byName(string(run.ID)); got != container {
		t.Fatalf("container after recovery = %v, want it kept for its end", got)
	}
	if err := s2.Release(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Release after recovery: %v", err)
	}
	waitEnded(t, s2, run.ID)
	if got := e.rt.byName(string(run.ID)); got != nil {
		t.Fatalf("container after Release = %v, want it removed", got)
	}
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	if err := s2.Release(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Release with nothing kept: %v", err)
	}
}

// destroyRetryRuntime fails its first Destroy, as a runtime that is briefly
// unavailable does.
type destroyRetryRuntime struct {
	runtime.Runtime
	mu       sync.Mutex
	failures int
	destroys int
}

func (r *destroyRetryRuntime) Destroy(ctx context.Context, id runtime.ID) error {
	r.mu.Lock()
	r.destroys++
	if r.failures == 0 {
		r.failures++
		r.mu.Unlock()
		return errors.New("destroy temporarily unavailable")
	}
	r.mu.Unlock()
	return r.Runtime.Destroy(ctx, id)
}

func (r *destroyRetryRuntime) counts() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failures, r.destroys
}

type failingRecoveryPTY struct {
	*fakePTY
	err         error
	started     chan struct{}
	startedOnce sync.Once
}

func (p *failingRecoveryPTY) StartSession(_ context.Context, _ ptyhost.SessionKey, _ runtime.Attachment) error {
	p.startedOnce.Do(func() { close(p.started) })
	return p.err
}

type destroyBarrierRuntime struct {
	runtime.Runtime
	started     chan struct{}
	release     chan struct{}
	startedOnce sync.Once
	releaseOnce sync.Once
}

func (r *destroyBarrierRuntime) Destroy(ctx context.Context, id runtime.ID) error {
	r.startedOnce.Do(func() { close(r.started) })
	select {
	case <-r.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return r.Runtime.Destroy(ctx, id)
}

func (r *destroyBarrierRuntime) releaseNow() {
	r.releaseOnce.Do(func() { close(r.release) })
}

type recoveryInspectBarrierRuntime struct {
	runtime.Runtime
	started  chan struct{}
	release  chan struct{}
	mu       sync.Mutex
	waits    int
	inspects int
}

func (r *recoveryInspectBarrierRuntime) Inspect(ctx context.Context, id runtime.ID) (runtime.ContainerInfo, error) {
	r.mu.Lock()
	r.inspects++
	call := r.inspects
	r.mu.Unlock()
	if call == 1 {
		close(r.started)
		select {
		case <-r.release:
		case <-ctx.Done():
			return runtime.ContainerInfo{}, ctx.Err()
		}
	}
	return r.Runtime.Inspect(ctx, id)
}

func (r *recoveryInspectBarrierRuntime) Wait(ctx context.Context, id runtime.ID) (runtime.ExitStatus, error) {
	r.mu.Lock()
	r.waits++
	r.mu.Unlock()
	return r.Runtime.Wait(ctx, id)
}

func (r *recoveryInspectBarrierRuntime) inspectCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inspects
}

func (r *recoveryInspectBarrierRuntime) waitCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.waits
}

type creationKeyFailureRuntime struct {
	runtime.Runtime
	mu                sync.Mutex
	findErr           error
	emptyDestroyCalls int
}

func (r *creationKeyFailureRuntime) FindByCreationKey(ctx context.Context, key string) (runtime.ID, error) {
	r.mu.Lock()
	err := r.findErr
	r.mu.Unlock()
	if err != nil {
		return "", err
	}
	return r.Runtime.FindByCreationKey(ctx, key)
}

func (r *creationKeyFailureRuntime) Destroy(ctx context.Context, id runtime.ID) error {
	if id == "" {
		r.mu.Lock()
		r.emptyDestroyCalls++
		r.mu.Unlock()
		return errors.New("empty container ID must not be destroyed")
	}
	return r.Runtime.Destroy(ctx, id)
}

func (r *creationKeyFailureRuntime) emptyDestroyCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.emptyDestroyCalls
}

func (r *creationKeyFailureRuntime) clearFindErr() {
	r.mu.Lock()
	r.findErr = nil
	r.mu.Unlock()
}

// An end the drain runs whose removal fails keeps the record, the sandbox
// and the user it runs as, and a later pass tries the removal again.
func TestADrainedEndWhoseRemovalFailsIsTriedAgain(t *testing.T) {
	t.Parallel()
	clock, advance := movableClock()
	e := newTestEnv(t, func(cfg *Config) { cfg.Now = clock })
	ctx := t.Context()
	run, container := e.launchFake(t, "retry the removal")
	leftByAnOlderServer(t, e, run)
	retry := &destroyRetryRuntime{Runtime: e.rt}
	s2 := e.newScheduler(t, retry, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	s2.drainOne(ctx)
	waitFor(t, "the failed removal", func() bool {
		failures, _ := retry.counts()
		s2.mu.Lock()
		defer s2.mu.Unlock()
		owner := s2.runs[run.ID]
		return failures == 1 && owner != nil && owner.endDone == nil
	})
	s2.mu.Lock()
	owner := s2.runs[run.ID]
	held := owner.end != nil && owner.end.Step == protocol.SandboxStepRemove && owner.userReservation != nil
	s2.mu.Unlock()
	sc, err := s2.readSidecar(run.ID)
	if !held || err != nil || sc.Ending == nil || e.rt.byName(string(run.ID)) != container {
		t.Fatalf("after the failed removal: owner %+v, record %+v, %v; want the end at its removal, holding the sandbox and its user", owner, sc, err)
	}
	if got := s2.Sandbox(run.ID); got.State != protocol.SandboxEnding || got.Step != protocol.SandboxStepRemove {
		t.Fatalf("sandbox state after the failed removal = %+v; want ending, removing", got)
	}
	advance(cleanupRetryBase)
	s2.drainOne(ctx)
	waitEnded(t, s2, run.ID)
	if _, destroys := retry.counts(); destroys != 2 || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("after the next pass: %d removals, sandbox %v; want it removed on the second", destroys, e.rt.byName(string(run.ID)))
	}
	if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Status != domain.RunMerged || row.Reason != "closed" {
		t.Fatalf("row after the end = %+v, %v; want it as it ended", row, err)
	}
}

func TestRecoveryAttachDoesNotReplaceCloseOwner(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "close wins recovery attach")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close scheduler: %v", err)
	}
	stored, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	barrier := &recoveryInspectBarrierRuntime{
		Runtime: e.rt, started: make(chan struct{}), release: make(chan struct{}),
	}
	beforeAttach := e.rt.attachCount()
	s2 := e.newScheduler(t, barrier, newFakePTY())
	recoveryDone := make(chan struct{})
	go func() {
		s2.recoverSupervised(ctx, stored)
		close(recoveryDone)
	}()
	select {
	case <-barrier.started:
	case <-time.After(waitTimeout):
		t.Fatal("recovery probe never reached barrier")
	}
	closeDone := make(chan error, 1)
	go func() {
		closeDone <- s2.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged)
	}()
	select {
	case closeErr := <-closeDone:
		if closeErr != nil {
			t.Fatalf("CloseRun: %v", closeErr)
		}
	case <-time.After(waitTimeout):
		t.Fatal("CloseRun did not win recovery probe race")
	}
	close(barrier.release)
	select {
	case <-recoveryDone:
	case <-time.After(waitTimeout):
		t.Fatal("recovery attach did not finish after probe release")
	}
	if got := e.rt.attachCount(); got != beforeAttach {
		t.Fatalf("recovery attached after Close won: attaches %d -> %d", beforeAttach, got)
	}
	// A probe that found the sandbox gone after the close's end leaves the
	// ended session to the drain, which finds nothing more to remove.
	s2.drainOne(ctx)
	waitEnded(t, s2, run.ID)
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun after race: %v", err)
	}
	if row.Status != domain.RunMerged || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("after the recovery/Close race: row %+v, sandbox %v; want it merged, with no sandbox", row, e.rt.byName(string(run.ID)))
	}
}
func TestRecoveryPTYFailureKeepsOwnerForDelete(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "recovery PTY failure")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close scheduler: %v", err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatalf("read sidecar: %v", err)
	}
	sc.RunUser = "1000:1000"
	if writeErr := e.sched.writeSidecar(sc); writeErr != nil {
		t.Fatalf("write sidecar: %v", writeErr)
	}
	stored, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}

	destroy := &destroyBarrierRuntime{
		Runtime: e.rt, started: make(chan struct{}), release: make(chan struct{}),
	}
	pty := &failingRecoveryPTY{
		fakePTY: newFakePTY(), err: errors.New("recovery PTY unavailable"),
		started: make(chan struct{}),
	}
	s2 := e.newScheduler(t, destroy, pty.fakePTY)
	s2.cfg.PTY = pty
	t.Cleanup(func() {
		destroy.releaseNow()
		_ = s2.Close()
	})

	recoveryDone := make(chan struct{})
	go func() {
		s2.recoverSupervised(ctx, stored)
		close(recoveryDone)
	}()
	select {
	case <-pty.started:
	case <-time.After(waitTimeout):
		t.Fatal("recovery never attempted PTY setup")
	}
	select {
	case <-destroy.started:
	case <-time.After(waitTimeout):
		t.Fatal("recovery never started cleanup")
	}

	s2.mu.Lock()
	owner := s2.runs[run.ID]
	pending := owner != nil && owner.destroyPending &&
		owner.userReservation != nil
	s2.mu.Unlock()
	if !pending {
		t.Fatalf("owner during failed PTY cleanup = %+v, want A destroy-pending owner", owner)
	}

	deleteDone := make(chan error, 1)
	go func() { deleteDone <- s2.DeleteRun(ctx, run.ID, e.member.ID) }()
	select {
	case err := <-deleteDone:
		t.Fatalf("DeleteRun completed before physical cleanup: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	if _, err := e.db.GetRun(ctx, run.ID); err != nil {
		t.Fatalf("GetRun while cleanup is blocked: %v", err)
	}
	if _, err := os.Stat(run.Worktree); err != nil {
		t.Fatalf("checkout removed before physical cleanup: %v", err)
	}
	s2.mu.Lock()
	if s2.runs[run.ID] != owner {
		s2.mu.Unlock()
		t.Fatalf("cleanup replaced owner A with %+v", s2.runs[run.ID])
	}
	s2.mu.Unlock()

	destroy.releaseNow()
	select {
	case <-recoveryDone:
	case <-time.After(waitTimeout):
		t.Fatal("recovery cleanup did not finish")
	}
	select {
	case err := <-deleteDone:
		if err != nil {
			t.Fatalf("DeleteRun after cleanup: %v", err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("DeleteRun did not finish after cleanup")
	}
	select {
	case <-owner.done:
	default:
		t.Fatal("owner A done channel is still open")
	}
	if _, err := e.db.GetRun(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetRun after DeleteRun: %v, want store.ErrNotFound", err)
	}
}

// After a restart, un-parking takes activity actually seen, and the recorded
// reporter comes back with the run, so a repaint while the member types does
// not release it.
func TestRecoveryKeepsARunParkedForItsMember(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) {
		// Far longer than the test: nothing here is a stall.
		cfg.StallThreshold = time.Hour
		cfg.PollInterval = 10 * time.Millisecond
	})
	run, c := e.launchReporting(t)
	waiting := agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}
	if err := e.sched.ReportAgentState(t.Context(), run.ID, waiting); err != nil {
		t.Fatalf("report waiting: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	pty2 := newFakePTY()
	s2 := e.newScheduler(t, e.rt, pty2)
	startScheduler(t, s2)
	waitFor(t, "supervision resumed", func() bool { return pty2.session(run.ID) != nil })
	time.Sleep(100 * time.Millisecond)
	r, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r.Status != domain.RunNeedsAttention || r.Reason != turnEndedReason {
		t.Fatalf("recovered run = %s because %q, want it still parked because %q", r.Status, r.Reason, turnEndedReason)
	}

	if rerr := s2.ReportAgentState(t.Context(), run.ID, waiting); rerr != nil {
		t.Fatalf("report waiting after recovery: %v", rerr)
	}
	for range 10 {
		c.output("redraw\r\n")
		time.Sleep(10 * time.Millisecond)
	}
	if r, err = e.db.GetRun(t.Context(), run.ID); err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r.Status != domain.RunNeedsAttention {
		t.Fatalf("run = %s after a repaint, want it still parked: the recovered run kept its reporter", r.Status)
	}
}

func TestRecoveryReadsAStoredReasonWhateverItsLetters(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reason string
		status       domain.RunStatus
		shownIdle    string
		store        func(t *testing.T, e *testEnv, run domain.RunID, c *fakeContainer, sc *sidecar)
	}{
		{"an idle reason", "blocked: ȺȾ Setup Script failed", domain.RunNeedsAttention, "blocked: ȺȾ Setup Script",
			func(t *testing.T, e *testEnv, run domain.RunID, _ *fakeContainer, sc *sidecar) {
				sc.IdleReason, sc.IdleShown = "blocked: ȺȾ Setup Script", true
				if _, err := e.db.UpdateRunStatus(t.Context(), run, domain.RunNeedsAttention, "blocked: ȺȾ Setup Script failed", domain.ActivityNeedsYou, nil, nil); err != nil {
					t.Fatalf("UpdateRunStatus: %v", err)
				}
			}},
		{"a recorded end", "agent exited 1: ȺȾ Setup Script failed", domain.RunFailed, "",
			func(_ *testing.T, _ *testEnv, _ domain.RunID, c *fakeContainer, sc *sidecar) {
				c.exitNow(1)
				sc.ExitObserved, sc.ExitCode = true, 1
				sc.Ending = &endIntent{Kind: endKindEnding, Step: protocol.SandboxStepSave, Outcome: domain.RunFailed,
					Reason: "agent exited 1: ȺȾ Setup Script", Prefix: "wip: "}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, func(cfg *Config) { cfg.StallThreshold, cfg.PollInterval = time.Hour, 10*time.Millisecond })
			run, c := e.launchFake(t, "first")
			other, otherContainer := e.launchFake(t, "second")
			if err := e.sched.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			sc, err := e.sched.readSidecar(run.ID)
			if err != nil {
				t.Fatalf("readSidecar: %v", err)
			}
			tc.store(t, e, run.ID, c, &sc)
			if err = e.sched.writeSidecar(sc); err != nil {
				t.Fatalf("writeSidecar: %v", err)
			}

			pty2 := newFakePTY()
			s2 := e.newScheduler(t, e.rt, pty2)
			startScheduler(t, s2)
			select {
			case <-s2.RecoveryReady():
			case <-time.After(waitTimeout):
				t.Fatal("recovery is not ready")
			}
			if tc.shownIdle != "" {
				s2.mu.Lock()
				var shown string
				if entry := s2.runs[run.ID]; entry != nil && entry.idleShown {
					shown = entry.idleReason
				}
				s2.mu.Unlock()
				if shown != tc.shownIdle {
					t.Fatalf("the recovered session's shown idle reason = %q, want %q", shown, tc.shownIdle)
				}
			}
			waitFor(t, "supervision of session "+string(other.ID), func() bool { return pty2.session(other.ID) != nil })
			if row := e.waitStoreStatus(t, run.ID, tc.status); row.Reason != tc.reason {
				t.Fatalf("reason = %q, want %q", row.Reason, tc.reason)
			}
			otherContainer.exitNow(0)
			e.waitStoreStatus(t, other.ID, domain.RunCompleted)
		})
	}
}

// The row says needs-attention but not that the agent asked for the member.
// Without the report, the repaint reattaching triggers reads as work resuming.
func TestRecoveryKeepsAWaitingReportAcrossARestart(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) {
		// Far longer than the test: nothing here is a stall.
		cfg.StallThreshold = time.Hour
		cfg.PollInterval = 10 * time.Millisecond
	})
	run, c := e.launchReporting(t)
	waiting := agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}
	if err := e.sched.ReportAgentState(t.Context(), run.ID, waiting); err != nil {
		t.Fatalf("report waiting: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	pty2 := newFakePTY()
	s2 := e.newScheduler(t, e.rt, pty2)
	startScheduler(t, s2)
	waitFor(t, "supervision resumed", func() bool { return pty2.session(run.ID) != nil })

	// The agent has said nothing since the restart, so this repaint is not work.
	for range 10 {
		c.output("redraw\r\n")
		time.Sleep(10 * time.Millisecond)
	}
	r, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r.Status != domain.RunNeedsAttention || r.Reason != turnEndedReason {
		t.Fatalf("run = %s because %q after a repaint, want it still parked because %q: the waiting report survives a restart",
			r.Status, r.Reason, turnEndedReason)
	}

	if rerr := s2.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working}); rerr != nil {
		t.Fatalf("report working after recovery: %v", rerr)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
}

// The codex half: a recovered TUI paints at once on reattach, and without a
// park time to measure against, those frames would read as the next turn.
func TestRecoveryKeepsATurnEndRunParkedThroughItsTail(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) {
		// Far longer than the test: nothing here is a stall.
		cfg.StallThreshold = time.Hour
		cfg.PollInterval = 10 * time.Millisecond
	})
	run, c := e.launchTurnEnd(t)
	waiting := agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}
	if err := e.sched.ReportAgentState(t.Context(), run.ID, waiting); err != nil {
		t.Fatalf("report waiting: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	pty2 := newFakePTY()
	s2 := e.newScheduler(t, e.rt, pty2)
	startScheduler(t, s2)
	waitFor(t, "supervision resumed", func() bool { return pty2.session(run.ID) != nil })

	// The agent says nothing when a turn starts, so this soon after recovery
	// the redraw is still the old turn.
	stop := pump(t, c)
	defer stop()
	time.Sleep(time.Second)
	r, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if r.Status != domain.RunNeedsAttention || r.Reason != turnEndedReason {
		t.Fatalf("run = %s because %q after a recovered repaint, want it still parked because %q",
			r.Status, r.Reason, turnEndedReason)
	}

	e.waitStoreStatus(t, run.ID, domain.RunRunning)
}

func TestRecoveryEvidenceUsesPublishedTipIdentity(t *testing.T) {
	e := newTestEnv(t, nil)
	capture := newSchedulerEvidenceCapture(e.ws.ID)
	run, _ := e.launchFake(t, "recover published tip")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s2 := e.newScheduler(t, newFakeRuntime(), newFakePTY())
	s2.UseEvidence(capture)
	t.Cleanup(func() { _ = s2.Close() })
	if err := s2.recoverRuns(t.Context()); err != nil {
		t.Fatalf("recoverRuns: %v", err)
	}
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if row.Status != domain.RunInterrupted || row.LastCommit != "tip" {
		t.Fatalf("recovered run = %+v, want interrupted with published tip", row)
	}
	request := capture.lastRequest()
	want := "finish:" + string(run.ID) + ":tip:interrupted"
	if request.IdempotencyKey != want {
		t.Fatalf("recovery evidence key = %q, want %q", request.IdempotencyKey, want)
	}
}

func TestRecoveryAttachesRunningContainerWithoutWaiting(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "running container reattaches at once")
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close scheduler: %v", err)
	}
	stored, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	probe := &recoveryInspectBarrierRuntime{Runtime: e.rt, started: make(chan struct{}), release: make(chan struct{})}
	close(probe.release)
	s2 := e.newScheduler(t, probe, newFakePTY())
	beforeAttach := e.rt.attachCount()
	s2.recoverSupervised(t.Context(), stored)
	if got := e.rt.attachCount(); got != beforeAttach+1 {
		t.Fatalf("attaches %d -> %d, want the running container reattached", beforeAttach, got)
	}
	if got := probe.waitCount(); got > 1 {
		t.Fatalf("recovery called Wait %d times, want only the exit watcher", got)
	}
	if probe.inspectCount() != 1 {
		t.Fatalf("recovery inspected %d times, want one", probe.inspectCount())
	}
}

// A session whose checkout its end already removed has nothing left to
// clean up, and nothing left to capture evidence from. A runtime lookup
// failure at boot must not hand it a deferred cleanup owner: that owner
// demands evidence from the removed checkout on every pass and reserves the
// member's environment home as <unknown> while it retries.
func TestCleanedTerminalRunGainsNoDeferredCleanupOwner(t *testing.T) {
	e := newTestEnv(t, nil)
	capture := newSchedulerEvidenceCapture(e.ws.ID)
	e.sched.UseEvidence(capture)
	run, _ := e.launchFake(t, "merged work")
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	waitEnded(t, e.sched, run.ID)
	cleaned, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun after the end: %v", err)
	}
	if cleaned.Worktree != "" {
		t.Fatalf("worktree after the end = %q, want cleared", cleaned.Worktree)
	}
	if _, statErr := os.Stat(e.git.checkoutPath(run.ID)); !os.IsNotExist(statErr) {
		t.Fatalf("checkout after the end: %v", statErr)
	}
	if _, serr := e.sched.readSidecar(run.ID); !os.IsNotExist(serr) {
		t.Fatalf("cleanup ownership after the end: %v", serr)
	}
	captured := capture.requestCount()

	// The checkout is gone, so every later capture fails as production did.
	capture.refusal = fmt.Errorf("evidence: retain git state: %w", gitengine.ErrCheckoutNotFound)
	e.rt.mu.Lock()
	e.rt.findErr = errors.New("fake runtime: daemon unavailable")
	e.rt.mu.Unlock()
	e.sched.cleanupTerminalCreationKeyContainers(t.Context())

	if sc, serr := e.sched.readSidecar(run.ID); serr == nil {
		t.Fatalf("cleaned session regained cleanup ownership: %+v", sc)
	}
	e.sched.mu.Lock()
	owner := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	if owner != nil {
		t.Fatalf("cleaned session regained a lifecycle owner: destroy_pending=%v run_user=%q",
			owner.destroyPending, owner.runUser)
	}
	e.sched.drainOne(t.Context())
	if got := capture.requestCount(); got != captured {
		t.Fatalf("evidence capture attempts %d -> %d, want none for a removed checkout", captured, got)
	}
}

func TestARestartKeepsASessionOpenWithNoSandbox(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	failure := failedStart(t, e, ended.ID)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	t.Cleanup(func() { _ = s2.Close() })
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	row, err := e.db.GetRun(ctx, ended.ID)
	if err != nil || row.Status != domain.RunNeedsAttention || row.SandboxReleasedAt == nil {
		t.Fatalf("row after the restart = %+v, %v; want the session still open with no sandbox", row, err)
	}
	sandbox := s2.Sandbox(ended.ID)
	if sandbox.State != protocol.SandboxNone || !strings.Contains(sandbox.Error, failure) || sandbox.ReleasedAt == nil || sandbox.EndedBefore != string(domain.RunMerged) {
		t.Fatalf("sandbox after the restart = %+v; want none, with the start error and the end it reopened from", sandbox)
	}
	if e.rt.byName(string(ended.ID)) != nil {
		t.Fatal("the restart started a sandbox nobody asked for")
	}
	if err = s2.Resume(ctx, ended.ID, e.member.ID); err != nil {
		t.Fatalf("Resume after the restart: %v", err)
	}
	if got := s2.Sandbox(ended.ID); got.State != protocol.SandboxAwake || e.rt.byName(string(ended.ID)) == nil {
		t.Fatalf("sandbox after the resume = %+v; want a new one", got)
	}
}
