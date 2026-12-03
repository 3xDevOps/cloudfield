package scheduler

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// silentMachineRuntime is this server's runtime while some sessions' VMs
// are on another machine: a call that names one of that machine's sandboxes
// is recorded and does not answer until its context ends.
type silentMachineRuntime struct {
	*sweptBrowserRuntime
	askMu  sync.Mutex
	theirs map[string]bool
	asked  []string
}

func (r *silentMachineRuntime) silent(ctx context.Context, call, name string) error {
	r.askMu.Lock()
	theirs := r.theirs[name]
	if theirs {
		r.asked = append(r.asked, call+" "+name)
	}
	r.askMu.Unlock()
	if !theirs {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

func (r *silentMachineRuntime) calls() []string {
	r.askMu.Lock()
	defer r.askMu.Unlock()
	return append([]string(nil), r.asked...)
}

func (r *silentMachineRuntime) Start(ctx context.Context, id runtime.ID) error {
	if err := r.silent(ctx, "Start", string(id)); err != nil {
		return err
	}
	return r.sweptBrowserRuntime.Start(ctx, id)
}

func (r *silentMachineRuntime) Pause(ctx context.Context, id runtime.ID) error {
	if err := r.silent(ctx, "Pause", string(id)); err != nil {
		return err
	}
	return r.sweptBrowserRuntime.Pause(ctx, id)
}

func (r *silentMachineRuntime) Resume(ctx context.Context, id runtime.ID) error {
	if err := r.silent(ctx, "Resume", string(id)); err != nil {
		return err
	}
	return r.sweptBrowserRuntime.Resume(ctx, id)
}

func (r *silentMachineRuntime) Stop(ctx context.Context, id runtime.ID, grace time.Duration) error {
	if err := r.silent(ctx, "Stop", string(id)); err != nil {
		return err
	}
	return r.sweptBrowserRuntime.Stop(ctx, id, grace)
}

func (r *silentMachineRuntime) Destroy(ctx context.Context, id runtime.ID) error {
	if err := r.silent(ctx, "Destroy", string(id)); err != nil {
		return err
	}
	return r.sweptBrowserRuntime.Destroy(ctx, id)
}

func (r *silentMachineRuntime) Attach(ctx context.Context, id runtime.ID) (runtime.Attachment, error) {
	if err := r.silent(ctx, "Attach", string(id)); err != nil {
		return nil, err
	}
	return r.sweptBrowserRuntime.Attach(ctx, id)
}

func (r *silentMachineRuntime) ContainerIP(ctx context.Context, id runtime.ID) (string, error) {
	if err := r.silent(ctx, "ContainerIP", string(id)); err != nil {
		return "", err
	}
	return r.sweptBrowserRuntime.ContainerIP(ctx, id)
}

func (r *silentMachineRuntime) ExecTTY(ctx context.Context, id runtime.ID, argv []string, workDir string, cols, rows uint) (runtime.Attachment, error) {
	if err := r.silent(ctx, "ExecTTY", string(id)); err != nil {
		return nil, err
	}
	return r.sweptBrowserRuntime.ExecTTY(ctx, id, argv, workDir, cols, rows)
}

func (r *silentMachineRuntime) Exec(ctx context.Context, id runtime.ID, argv []string, workDir string) (int, string, string, error) {
	if err := r.silent(ctx, "Exec", string(id)); err != nil {
		return 0, "", "", err
	}
	return r.sweptBrowserRuntime.Exec(ctx, id, argv, workDir)
}

func (r *silentMachineRuntime) Wait(ctx context.Context, id runtime.ID) (runtime.ExitStatus, error) {
	if err := r.silent(ctx, "Wait", string(id)); err != nil {
		return runtime.ExitStatus{}, err
	}
	return r.sweptBrowserRuntime.Wait(ctx, id)
}

func (r *silentMachineRuntime) Inspect(ctx context.Context, id runtime.ID) (runtime.ContainerInfo, error) {
	if err := r.silent(ctx, "Inspect", string(id)); err != nil {
		return runtime.ContainerInfo{}, err
	}
	return r.sweptBrowserRuntime.Inspect(ctx, id)
}

func (r *silentMachineRuntime) FindByCreationKey(ctx context.Context, key string) (runtime.ID, error) {
	if err := r.silent(ctx, "FindByCreationKey", key); err != nil {
		return "", err
	}
	return r.sweptBrowserRuntime.FindByCreationKey(ctx, key)
}

func (r *silentMachineRuntime) Commit(ctx context.Context, id runtime.ID, tag string, labels map[string]string) error {
	if err := r.silent(ctx, "Commit", string(id)); err != nil {
		return err
	}
	return r.sweptBrowserRuntime.Commit(ctx, id, tag, labels)
}

func (r *silentMachineRuntime) InspectBrowser(ctx context.Context, id runtime.ID) (runtime.BrowserInfo, error) {
	if err := r.silent(ctx, "InspectBrowser", string(id)); err != nil {
		return runtime.BrowserInfo{}, err
	}
	return r.sweptBrowserRuntime.InspectBrowser(ctx, id)
}

// A session whose row names another machine is not this server's to judge.
// A restart, with a runtime that never answers for it, finishes recovery
// without it, and neither recovery nor the hourly sweeps change its row,
// its sidecar, its checkout or its browser companion, or ask this server's
// runtime about it; a parent's stop is refused and coordination keeps its
// sockets. A session of this server beside it is recovered as before.
func TestASessionOnAnotherMachineIsLeftAloneByRecoveryAndSweeps(t *testing.T) {
	t.Parallel()
	e, browsers, _ := newBrowserSweepEnv(t)
	ctx := t.Context()
	db := e.db.WithSpares()
	rt := &silentMachineRuntime{sweptBrowserRuntime: browsers, theirs: map[string]bool{}}
	var theirs []domain.RunID
	launch := func(task string) (*domain.Run, *fakeContainer) {
		t.Helper()
		run, c := e.launchFake(t, task)
		rt.theirs[string(run.ID)], rt.theirs[string(c.id)] = true, true
		theirs = append(theirs, run.ID)
		return run, c
	}
	running, runningContainer := launch("running there")
	ended, _ := launch("ended there")
	kept, _ := launch("closed there, sandbox kept")
	asleep, _ := launch("closed there, asleep")
	unrecorded, _ := launch("ended there, no sidecar here")
	local, localContainer := e.launchFake(t, "on this server")
	e.addCompanion(t, browsers, running.ID, runningContainer.id, "their-companion", true)
	rt.theirs["their-companion"] = true
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	create := func(status domain.RunStatus, spare bool, machine string) domain.RunID {
		t.Helper()
		r := &domain.Run{
			WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "made by the last server", Harness: "fake",
			Mode: domain.LaunchTUI, Status: status, Spare: spare, Machine: machine,
		}
		if err := db.CreateRun(ctx, r); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
		if machine != "" {
			rt.theirs[string(r.ID)] = true
			theirs = append(theirs, r.ID)
		}
		return r.ID
	}
	create(domain.RunQueued, false, "host-a")
	create(domain.RunInterrupted, true, "host-a")
	localSpare := create(domain.RunInterrupted, true, "")

	finished := time.Now().UTC().Add(-2 * time.Hour)
	end := func(id domain.RunID, reason string) {
		t.Helper()
		row, err := db.GetRun(ctx, id)
		if err != nil {
			t.Fatalf("GetRun: %v", err)
		}
		row.Status, row.Reason, row.FinishedAt = domain.RunCompleted, reason, &finished
		if err := db.UpdateRun(ctx, row); err != nil {
			t.Fatalf("UpdateRun: %v", err)
		}
	}
	keep := func(id domain.RunID, sleeping bool) {
		t.Helper()
		sc, err := e.sched.readSidecar(id)
		if err != nil {
			t.Fatalf("readSidecar: %v", err)
		}
		until := time.Now().UTC().Add(time.Hour)
		sc.Retained, sc.RetainedUntil = true, &until
		if sleeping {
			sc.AsleepSince = &finished
		}
		if err := e.sched.writeSidecar(sc); err != nil {
			t.Fatalf("writeSidecar: %v", err)
		}
	}
	end(ended.ID, "")
	end(kept.ID, retainedCloseReason)
	keep(kept.ID, false)
	end(asleep.ID, retainedCloseReason)
	keep(asleep.ID, true)
	end(unrecorded.ID, "")
	if err := os.Remove(e.sched.sidecarPath(unrecorded.ID)); err != nil {
		t.Fatal(err)
	}
	if err := e.rt.Destroy(ctx, localContainer.id); err != nil {
		t.Fatal(err)
	}

	raw, err := sql.Open("sqlite", filepath.Join(filepath.Dir(e.cfg.StateDir), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	for _, id := range theirs {
		if _, err = raw.ExecContext(ctx, `UPDATE runs SET machine = 'host-a' WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
	}

	type state struct {
		row     *domain.Run
		sidecar []byte
	}
	read := func(id domain.RunID) state {
		t.Helper()
		row, getErr := db.GetRun(ctx, id)
		if getErr != nil {
			t.Fatalf("GetRun(%s): %v", id, getErr)
		}
		sc, readErr := os.ReadFile(e.sched.sidecarPath(id))
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			t.Fatal(readErr)
		}
		return state{row: row, sidecar: sc}
	}
	before := map[domain.RunID]state{}
	for _, id := range theirs {
		before[id] = read(id)
		if before[id].row.Machine != "host-a" {
			t.Fatalf("session %s is on machine %q; want host-a", id, before[id].row.Machine)
		}
	}

	cfg := e.cfg
	cfg.Runtime = rt
	cfg.Store = storetest.Unscoped{DB: db}
	cfg.PTY = newFakePTY()
	cfg.CheckoutTTL = time.Hour
	next, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	startScheduler(t, next)
	select {
	case <-next.RecoveryReady():
	case <-time.After(waitTimeout):
		t.Fatalf("recovery waited for a session on another machine; runtime calls: %q", rt.calls())
	}
	e.waitStoreStatus(t, local.ID, domain.RunInterrupted)
	waitFor(t, "this server's leftover spare to go", func() bool {
		_, err := db.GetRun(ctx, localSpare)
		return errors.Is(err, store.ErrNotFound)
	})

	sweepCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	next.cleanupTerminalSidecars(sweepCtx)
	next.sweepCheckouts(sweepCtx, time.Now().UTC().Add(-cfg.CheckoutTTL))
	next.sweepBrowsers(sweepCtx)
	if err := next.StopForParent(sweepCtx, running.ID, local.ID, nil); err == nil {
		t.Error("StopForParent stopped a session on another machine from this server")
	}
	for _, id := range theirs {
		if !next.RetainsContainer(ctx, id) {
			t.Errorf("session %s on another machine is not retained, so coordination recovery would remove its sockets and mail", id)
		}
	}
	if err := next.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if asked := rt.calls(); len(asked) != 0 {
		t.Errorf("this server's runtime was asked about sessions on another machine: %q", asked)
	}
	for _, id := range theirs {
		was, now := before[id], read(id)
		if !reflect.DeepEqual(was.row, now.row) {
			t.Errorf("session %s changed:\n was %+v\n now %+v", id, was.row, now.row)
		}
		if !bytes.Equal(was.sidecar, now.sidecar) {
			t.Errorf("sidecar of session %s changed:\n was %s\n now %s", id, was.sidecar, now.sidecar)
		}
		if was.row.Worktree != "" {
			if _, err := os.Stat(was.row.Worktree); err != nil {
				t.Errorf("checkout of session %s: %v", id, err)
			}
		}
		if commits := e.git.commitsFor(id); len(commits) != 0 || e.git.publishedCount(id) != 0 {
			t.Errorf("session %s: commits %q, published %d times; want neither", id, commits, e.git.publishedCount(id))
		}
		next.mu.Lock()
		supervised := next.runs[id] != nil
		next.mu.Unlock()
		if supervised {
			t.Errorf("session %s is supervised by this server", id)
		}
	}
	if !browsers.has("their-companion") {
		t.Error("the browser companion of a session on another machine was removed")
	}
	if _, err := os.Stat(browserJournalDir(e, running.ID)); err != nil {
		t.Errorf("browser journal of a session on another machine: %v", err)
	}
}
