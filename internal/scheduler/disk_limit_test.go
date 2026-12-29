package scheduler

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordhooks"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const gib = int64(1 << 30)

// diskSizes is what each session's sandbox takes, as the test sets it,
// read as a Docker server's gauge reads it.
type diskSizes struct {
	mu    sync.Mutex
	sizes map[domain.RunID]runtime.DiskParts
}

func (d *diskSizes) set(run domain.RunID, n int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sizes[run] = runtime.DiskParts{Data: n}
}

func (d *diskSizes) read(context.Context) (map[domain.RunID]runtime.DiskParts, time.Time, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return maps.Clone(d.sizes), time.Now(), nil
}

// budget is one disk budget a sandbox was told.
type budget struct{ limit, used int64 }

// limitRuntime records the build cache trims and the disk budgets asked of
// it. A sandbox in old has a guest that predates disk budgets, one in
// answer has its guest answer as that function does, and onPause runs as a
// sandbox is paused.
type limitRuntime struct {
	*fakeRuntime
	mu      sync.Mutex
	trims   map[runtime.ID][]int64
	budgets map[runtime.ID][]budget
	old     map[runtime.ID]bool
	answer  map[runtime.ID]func(context.Context) error
	onPause func(runtime.ID)
}

func (r *limitRuntime) Pause(ctx context.Context, id runtime.ID) error {
	r.mu.Lock()
	hook := r.onPause
	r.mu.Unlock()
	if hook != nil {
		hook(id)
	}
	return r.fakeRuntime.Pause(ctx, id)
}

func (r *limitRuntime) TrimCache(_ context.Context, id runtime.ID, keep int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.trims[id] = append(r.trims[id], keep)
	return nil
}

func (r *limitRuntime) SetDiskBudget(ctx context.Context, id runtime.ID, limit, used int64) error {
	r.mu.Lock()
	answer := r.answer[id]
	r.mu.Unlock()
	if answer != nil {
		if err := answer(ctx); err != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.old[id] {
		return runtime.ErrDiskBudgetUnsupported
	}
	r.budgets[id] = append(r.budgets[id], budget{limit, used})
	return nil
}

func (r *limitRuntime) trimsOf(id runtime.ID) []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.trims[id]
}

func (r *limitRuntime) budgetsOf(id runtime.ID) []budget {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.budgets[id])
}

// noticeCoordinator keeps the notices a session sends its own agent.
type noticeCoordinator struct {
	*fakeCoordinator
	mu      sync.Mutex
	notices map[domain.RunID][]string
}

func (c *noticeCoordinator) NotifyRun(_ context.Context, from, to, _ domain.RunID, body, _, _ string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if from == to {
		c.notices[to] = append(c.notices[to], body)
	}
	return true, nil
}

func (c *noticeCoordinator) noticesOf(run domain.RunID) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.notices[run]
}

// diskEnv is a reporting env whose sandboxes take what sizes holds, under
// a 10 GiB limit, on a runtime that fails their writes at a budget.
func diskEnv(t *testing.T) (*testEnv, *diskSizes, *limitRuntime, *noticeCoordinator) {
	t.Helper()
	sizes := &diskSizes{sizes: map[domain.RunID]runtime.DiskParts{}}
	var rt *limitRuntime
	e := newTestEnv(t, func(cfg *Config) {
		cfg.ServerBinary = fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")
		cfg.RunDiskBytes = 10 * gib
		cfg.SessionDisks = sizes.read
		cfg.captureAnswer = 50 * time.Millisecond
		rt = &limitRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime), trims: map[runtime.ID][]int64{}, budgets: map[runtime.ID][]budget{}, old: map[runtime.ID]bool{},
			answer: map[runtime.ID]func(context.Context) error{}}
		cfg.Runtime = rt
	})
	c := &noticeCoordinator{fakeCoordinator: &fakeCoordinator{root: filepath.Join(t.TempDir(), "coord")}, notices: map[domain.RunID][]string{}}
	e.sched.UseCoordination(c, filepath.Join(t.TempDir(), "bin"))
	return e, sizes, rt, c
}

// diskNotes are the timeline notes of run that begin with one of the disk
// guard's notices, up to a note the test publishes last.
func diskNotes(t *testing.T, e *testEnv, sub events.Subscription, run domain.RunID) []string {
	t.Helper()
	const last = "the test's last note"
	e.sched.publishTimeline(t.Context(), e.ws.ID, run, "", events.TimelineNote, last)
	var notes []string
	for {
		msg := waitTimelineEvent(t, sub, run, events.TimelineNote).Payload.(events.TimelinePayload).Message
		if msg == last {
			return notes
		}
		if strings.HasPrefix(msg, "This session's sandbox") {
			notes = append(notes, msg)
		}
	}
}

// diskActions are the disk guard's logged actions for run.
func diskActions(logs *logLines, run domain.RunID) []string {
	var actions []string
	for _, line := range logs.of("scheduler: disk limit action", run) {
		_, action, _ := strings.Cut(line, " action=")
		actions = append(actions, strings.TrimSpace(action))
	}
	return actions
}

// fillToLimit has run's sandbox measured under the limit, then past it.
func fillToLimit(t *testing.T, e *testEnv, sizes *diskSizes, run domain.RunID) {
	t.Helper()
	sizes.set(run, 5*gib)
	e.sched.guardVMDisks(t.Context())
	sizes.set(run, 10*gib+1)
	e.sched.guardVMDisks(t.Context())
}

func TestTheAgentIsWarnedOnceAtEightyPercent(t *testing.T) {
	logs := captureLog(t)
	e, sizes, rt, c := diskEnv(t)
	sub := e.subscribe(t)
	run := e.idleSession(t)
	cid := e.cid(t, run.ID)
	sizes.set(run.ID, 7*gib)
	e.sched.guardVMDisks(t.Context())
	if got := diskNotes(t, e, sub, run.ID); len(got) != 0 {
		t.Fatalf("notes at 70%% = %q; want none", got)
	}
	sizes.set(run.ID, 8*gib+gib/2)
	e.sched.guardVMDisks(t.Context())
	sizes.set(run.ID, 9*gib)
	e.sched.guardVMDisks(t.Context())
	got := diskNotes(t, e, sub, run.ID)
	if len(got) != 1 || !strings.HasPrefix(got[0], "This session's sandbox holds 8.5 GB of its 10.0 GB disk limit: data disk with /tmp 8.5 GB. ") ||
		!strings.Contains(got[0], `writes fail with "No space left on device" until files are deleted; the session keeps running. df -h shows what is left.`) {
		t.Fatalf("notes past 80%% = %q; want one with the size, the limit, the largest part and that writes fail", got)
	}
	waitFor(t, "the agent's notice and the cache trim", func() bool {
		return len(c.noticesOf(run.ID)) == 1 && len(rt.trimsOf(cid)) == 1
	})
	if actions := diskActions(logs, run.ID); !slices.Equal(actions, []string{"notice"}) {
		t.Fatalf("disk actions = %q; want one notice", actions)
	}
	if told, trims := c.noticesOf(run.ID), rt.trimsOf(cid); told[0] != got[0] || trims[0] != cacheTrimKeep {
		t.Fatalf("agent told %q, trims %v; want the note's text and one trim to %d", told, trims, int64(cacheTrimKeep))
	}
	if d := e.sched.Sandbox(run.ID).Disk; d == nil || d.Bytes != 9*gib || d.LimitBytes != 10*gib || d.BoundBytes != 10*gib || d.Parts.Data != 9*gib {
		t.Fatalf("sandbox disk = %+v; want 9 GiB of 10", d)
	}
	if sc, err := e.sched.readSidecar(run.ID); err != nil || !sc.DiskNoticed {
		t.Fatalf("record %+v, %v; want the notice recorded", sc.DiskNoticed, err)
	}
}

// Each measure of an awake sandbox tells it its bound and what it holds,
// its own writes only; one that sleeps or is paused is told nothing.
func TestEachMeasureTellsTheSandboxItsBudget(t *testing.T) {
	t.Parallel()
	e, sizes, rt, _ := diskEnv(t)
	run := e.idleSession(t)
	cid := e.cid(t, run.ID)
	sizes.set(run.ID, 5*gib)
	e.sched.guardVMDisks(t.Context())
	sizes.mu.Lock()
	sizes.sizes[run.ID] = runtime.DiskParts{Data: 6 * gib, Checkouts: gib, Memory: 2 * gib, Base: 3 * gib}
	sizes.mu.Unlock()
	e.sched.guardVMDisks(t.Context())
	if got := rt.budgetsOf(cid); !slices.Equal(got, []budget{{10 * gib, 5 * gib}, {10 * gib, 7 * gib}}) {
		t.Fatalf("budgets = %v; want the limit and each measure, saved memory and base left out", got)
	}
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	entry.asleepSince = time.Now()
	e.sched.mu.Unlock()
	e.sched.guardVMDisks(t.Context())
	e.sched.mu.Lock()
	entry.asleepSince, entry.paused = time.Time{}, true
	e.sched.mu.Unlock()
	e.sched.guardVMDisks(t.Context())
	if got := rt.budgetsOf(cid); len(got) != 2 {
		t.Fatalf("budgets = %v; want none told to a sandbox asleep or paused", got)
	}
}

// At and past the limit nothing is stopped, committed or removed, for an
// interactive session and a Background one: the sandbox and its session
// stay as they were, and the session is told once that writes fail.
func TestNothingIsRemovedAtTheDiskLimit(t *testing.T) {
	for _, mode := range []domain.LaunchMode{domain.LaunchTUI, domain.LaunchHeadless} {
		t.Run(string(mode), func(t *testing.T) {
			logs := captureLog(t)
			e, sizes, rt, c := diskEnv(t)
			ctx := t.Context()
			sub := e.subscribe(t)
			var run *domain.Run
			if mode == domain.LaunchTUI {
				run = e.idleSession(t)
			} else {
				var err error
				if run, err = e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "build it all", "fake", domain.LaunchHeadless); err != nil {
					t.Fatalf("Launch: %v", err)
				}
			}
			before, err := e.db.GetRun(ctx, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			cid, container := e.cid(t, run.ID), e.rt.byName(string(run.ID))
			fillToLimit(t, e, sizes, run.ID)
			sizes.set(run.ID, 12*gib)
			e.sched.guardVMDisks(ctx)

			got := diskNotes(t, e, sub, run.ID)
			want := `This session's sandbox is at its 10.0 GB disk limit: data disk with /tmp 10.0 GB. Writes fail with "No space left on device" until files are deleted. The session keeps running.`
			if len(got) != 1 || got[0] != want {
				t.Fatalf("notes = %q; want only %q", got, want)
			}
			waitFor(t, "the agent's notice and the cache trim", func() bool {
				return slices.Equal(c.noticesOf(run.ID), got) && len(rt.trimsOf(cid)) == 1
			})
			if actions := diskActions(logs, run.ID); !slices.Equal(actions, []string{"full"}) {
				t.Fatalf("disk actions = %q; want one full", actions)
			}
			if got := rt.budgetsOf(cid); len(got) != 3 || got[2] != (budget{10 * gib, 12 * gib}) {
				t.Fatalf("budgets = %v; want one at each measure, the last over the limit", got)
			}
			row, err := e.db.GetRun(ctx, run.ID)
			if err != nil || row.Status != before.Status || row.Reason != before.Reason || e.rt.byName(string(run.ID)) != container || container.currentState() != "running" {
				t.Fatalf("row %+v, %v, container %s; want the session and its sandbox as they were", row, err, container.currentState())
			}
			if commits := e.git.commitsFor(run.ID); len(commits) != 0 {
				t.Fatalf("commits %q; want none", commits)
			}
			entry := e.entryOf(run.ID)
			e.sched.mu.Lock()
			end := entry.end
			e.sched.mu.Unlock()
			if got := e.sched.Sandbox(run.ID); end != nil || got.State != protocol.SandboxAwake || got.Error != "" || got.Disk.Bytes != 12*gib {
				t.Fatalf("sandbox %+v, end %+v; want it awake, measured over the limit, and no end", got, end)
			}
		})
	}
}

// The notice at the limit comes once each time the sandbox reaches it from
// under 80 percent of it.
func TestTheNoticeAtTheLimitComesOncePerCrossing(t *testing.T) {
	logs := captureLog(t)
	e, sizes, _, _ := diskEnv(t)
	ctx := t.Context()
	sub := e.subscribe(t)
	run := e.idleSession(t)
	full := func() int {
		n := 0
		for _, note := range diskNotes(t, e, sub, run.ID) {
			if strings.HasPrefix(note, "This session's sandbox is at its") {
				n++
			}
		}
		return n
	}
	fillToLimit(t, e, sizes, run.ID)
	if n := full(); n != 1 {
		t.Fatalf("notices at the limit = %d; want one", n)
	}
	for _, step := range []struct {
		size  int64
		notes int
	}{{10 * gib, 0}, {8*gib + gib/2, 0}, {10 * gib, 0}, {7 * gib, 0}, {10 * gib, 1}} {
		sizes.set(run.ID, step.size)
		e.sched.guardVMDisks(ctx)
		if n := full(); n != step.notes {
			t.Fatalf("notices at the limit after a measure of %d bytes = %d; want %d", step.size, n, step.notes)
		}
	}
	if actions := diskActions(logs, run.ID); !slices.Equal(actions, []string{"full", "full"}) {
		t.Fatalf("disk actions = %q; want two at the limit", actions)
	}
}

// A sandbox at its limit with no allowance stays at it across a restart:
// the first measure after it grants none, tells the session nothing again,
// and gives the guest the limit as its bound.
func TestARestartGivesASandboxAtItsLimitNoAllowance(t *testing.T) {
	t.Parallel()
	e, sizes, rt, _ := diskEnv(t)
	ctx := t.Context()
	sub := e.subscribe(t)
	run := e.idleSession(t)
	cid := e.cid(t, run.ID)
	fillToLimit(t, e, sizes, run.ID)
	if got := diskNotes(t, e, sub, run.ID); len(got) != 1 {
		t.Fatalf("notes = %q; want the one at the limit", got)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	e.sched = e.newScheduler(t, rt, newFakePTY())
	if err := e.sched.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	e.sched.guardVMDisks(ctx)
	if d := e.sched.Sandbox(run.ID).Disk; d == nil || d.AllowanceBytes != 0 || d.BoundBytes != 10*gib {
		t.Fatalf("sandbox disk after a restart = %+v; want no allowance and the limit as its bound", d)
	}
	if got := diskNotes(t, e, sub, run.ID); len(got) != 0 {
		t.Fatalf("notes after a restart = %q; want none", got)
	}
	if got := rt.budgetsOf(cid); got[len(got)-1] != (budget{10 * gib, 10*gib + 1}) {
		t.Fatalf("budgets = %v; want the limit after the restart", got)
	}
}

// A sandbox whose guest predates disk budgets is logged once, is never
// released, and is told only what it holds, as a container is: its writes
// do not fail, so it shows no bound.
func TestASandboxWithAnOldGuestIsLoggedOnceAndKept(t *testing.T) {
	logs := captureLog(t)
	e, sizes, rt, _ := diskEnv(t)
	sub := e.subscribe(t)
	run := e.idleSession(t)
	cid := e.cid(t, run.ID)
	rt.mu.Lock()
	rt.old[cid] = true
	rt.mu.Unlock()
	fillToLimit(t, e, sizes, run.ID)
	e.sched.guardVMDisks(t.Context())
	if lines := logs.of("scheduler: disk guard: this sandbox's guest predates disk budgets; its writes do not fail at its limit until it next boots", run.ID); len(lines) != 1 {
		t.Fatalf("old guest lines = %q; want one", lines)
	}
	want := "This session's sandbox holds 10.0 GB of its 10.0 GB disk limit: data disk with /tmp 10.0 GB. Delete what the work no longer needs."
	if got := diskNotes(t, e, sub, run.ID); len(got) != 1 || got[0] != want {
		t.Fatalf("notes = %q; want only %q", got, want)
	}
	if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxAwake || got.Disk.BoundBytes != 0 || e.rt.byName(string(run.ID)).currentState() != "running" {
		t.Fatalf("sandbox %+v; want it kept, with no bound", got)
	}
}

// Saved memory does not count toward the limit: it is shown as a part, and
// is not in the size the guard judges, tells the sandbox or names in a
// notice.
func TestSavedMemoryDoesNotCountTowardTheLimit(t *testing.T) {
	t.Parallel()
	e, sizes, rt, _ := diskEnv(t)
	sub := e.subscribe(t)
	run := e.idleSession(t)
	sizes.mu.Lock()
	sizes.sizes[run.ID] = runtime.DiskParts{Data: 8*gib + gib/2, Memory: 4 * gib}
	sizes.mu.Unlock()
	e.sched.guardVMDisks(t.Context())
	e.sched.guardVMDisks(t.Context())
	if d := e.sched.Sandbox(run.ID).Disk; d == nil || d.Bytes != 8*gib+gib/2 || d.Parts.Memory != 4*gib {
		t.Fatalf("sandbox disk = %+v; want 8.5 GiB counted and the saved memory shown apart", d)
	}
	if got := rt.budgetsOf(e.cid(t, run.ID)); !slices.Equal(got, []budget{{10 * gib, 8*gib + gib/2}, {10 * gib, 8*gib + gib/2}}) {
		t.Fatalf("budgets = %v; want the saved memory left out", got)
	}
	if got := diskNotes(t, e, sub, run.ID); len(got) != 1 || !strings.HasPrefix(got[0], "This session's sandbox holds 8.5 GB of its 10.0 GB disk limit: data disk with /tmp 8.5 GB. ") {
		t.Fatalf("notes = %q; want the one at 80%% naming only the parts that count", got)
	}
}

// A container's writes do not fail at its limit: its session is told only
// what its sandbox holds, once, and its sandbox gets no allowance and shows
// no bound.
func TestAContainerIsOnlyToldWhatItsSandboxHolds(t *testing.T) {
	t.Parallel()
	sizes := &diskSizes{sizes: map[domain.RunID]runtime.DiskParts{}}
	e := newTestEnv(t, func(cfg *Config) {
		cfg.ServerBinary = fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")
		cfg.RunDiskBytes = 10 * gib
		cfg.SessionDisks = sizes.read
	})
	grew, started := e.idleSession(t), e.idleSession(t)
	subs := map[domain.RunID]events.Subscription{grew.ID: e.subscribe(t), started.ID: e.subscribe(t)}
	sizes.set(grew.ID, 5*gib)
	sizes.set(started.ID, 12*gib)
	e.sched.guardVMDisks(t.Context())
	sizes.set(grew.ID, 11*gib)
	e.sched.guardVMDisks(t.Context())
	e.sched.guardVMDisks(t.Context())
	for run, size := range map[domain.RunID]string{grew.ID: "11.0", started.ID: "12.0"} {
		want := "This session's sandbox holds " + size + " GB of its 10.0 GB disk limit: data disk with /tmp " + size + " GB. Delete what the work no longer needs."
		if got := diskNotes(t, e, subs[run], run); len(got) != 1 || got[0] != want {
			t.Fatalf("notes = %q; want only %q", got, want)
		}
		if d := e.sched.Sandbox(run).Disk; d == nil || d.LimitBytes != 10*gib || d.AllowanceBytes != 0 || d.BoundBytes != 0 {
			t.Fatalf("sandbox disk = %+v; want the limit, and no allowance or bound", d)
		}
	}
}

// A sandbox whose files the gauge could not count is not judged, while
// another one is still judged on each reading.
func TestASandboxWithTooManyFilesToCountIsNotJudged(t *testing.T) {
	t.Parallel()
	e, sizes, _, c := diskEnv(t)
	sub := e.subscribe(t)
	flooded, other := e.idleSession(t), e.idleSession(t)
	for range 2 {
		sizes.mu.Lock()
		sizes.sizes[flooded.ID] = runtime.DiskParts{Data: 11 * gib, Uncounted: true}
		sizes.mu.Unlock()
		sizes.set(other.ID, 8*gib+gib/2)
		e.sched.guardVMDisks(t.Context())
	}
	if got := diskNotes(t, e, sub, flooded.ID); len(got) != 0 {
		t.Fatalf("notes = %q; want none for a sandbox the gauge could not count", got)
	}
	if got := e.sched.Sandbox(flooded.ID); got.State != protocol.SandboxAwake || got.Disk == nil || got.Disk.AllowanceBytes != 0 {
		t.Fatalf("sandbox = %+v; want it kept, measured and given no allowance", got)
	}
	waitFor(t, "the other session's notice at 80%", func() bool { return len(c.noticesOf(other.ID)) == 1 })
}

// A session an older server parked at its disk limit, with its reason, the
// cause and the size as its start error on record, is an ordinary released
// session after an update: mail and a Resume each start a new sandbox, and
// the new sandbox takes the session off that reason.
func TestASessionAnOlderServerParkedAtItsDiskLimitStartsAgain(t *testing.T) {
	e, _, rt, _ := diskEnv(t)
	ctx := t.Context()
	mailed, resumed := e.idleSession(t), e.idleSession(t)
	const reason = domain.DiskLimitReasonPrefix + "10.0 GB of 10.0 GB"
	for _, run := range []domain.RunID{mailed.ID, resumed.ID} {
		if err := e.sched.Release(ctx, run, e.member.ID); err != nil {
			t.Fatalf("Release: %v", err)
		}
		e.waitReleased(t, run)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	for _, run := range []domain.RunID{mailed.ID, resumed.ID} {
		if _, err := e.db.UpdateRunStatus(ctx, run, domain.RunNeedsAttention, reason, domain.ActivityNeedsYou, nil, nil); err != nil {
			t.Fatal(err)
		}
		path := e.sched.sidecarPath(run)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		raw = append([]byte(`{"released_for":"disk","start_error":"10.0 GB of 10.0 GB","disk_at_sleep":true,`), raw[1:]...)
		if err = os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.sched = e.newScheduler(t, rt, newFakePTY())
	if err := e.sched.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.sched.Sandbox(mailed.ID); got.State != protocol.SandboxNone || got.Error != "" {
		t.Fatalf("sandbox after the update = %+v; want none, with no start error", got)
	}
	// Mail starts a sandbox as a wake no person asked for.
	if err := e.sched.WakeRun(ctx, mailed.ID, ""); err != nil {
		t.Fatalf("a wake by mail: %v", err)
	}
	if err := e.sched.Resume(ctx, resumed.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	for _, run := range []domain.RunID{mailed.ID, resumed.ID} {
		waitAwake(t, e.sched, run)
		waitFor(t, "the session off the reason it had no sandbox", func() bool {
			row, err := e.db.GetRun(ctx, run)
			return err == nil && row.Reason != reason
		})
		if got := e.sched.Sandbox(run); got.Error != "" {
			t.Fatalf("sandbox after the start = %+v; want no error", got)
		}
	}
}

// A guest that does not answer costs the guard one short call: the tick
// ends, and every other sandbox is told its budget.
func TestAGuestThatDoesNotAnswerHoldsUpNoOtherSandbox(t *testing.T) {
	t.Parallel()
	e, sizes, rt, _ := diskEnv(t)
	silent, other := e.idleSession(t), e.idleSession(t)
	rt.mu.Lock()
	rt.answer[e.cid(t, silent.ID)] = func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}
	rt.mu.Unlock()
	sizes.set(silent.ID, 5*gib)
	sizes.set(other.ID, 5*gib)
	ticked := make(chan struct{})
	go func() {
		defer close(ticked)
		e.sched.guardVMDisks(t.Context())
	}()
	select {
	case <-ticked:
	case <-time.After(5 * time.Second):
		t.Fatal("the guard's check waits on a guest that does not answer")
	}
	if got := rt.budgetsOf(e.cid(t, other.ID)); !slices.Equal(got, []budget{{10 * gib, 5 * gib}}) {
		t.Fatalf("budgets of the other sandbox = %v; want its budget", got)
	}
	if got := e.sched.Sandbox(silent.ID).Disk; got.BoundBytes != 0 {
		t.Fatalf("disk of the sandbox whose guest did not answer = %+v; want no bound", got)
	}
}

// A guest's refusals are logged once each time their kind changes, however
// their words vary.
func TestABudgetRefusalIsLoggedOncePerKind(t *testing.T) {
	logs := captureLog(t)
	e, sizes, rt, _ := diskEnv(t)
	run := e.idleSession(t)
	var code atomic.Int32
	code.Store(int32(codes.Internal))
	var calls atomic.Int32
	rt.mu.Lock()
	rt.answer[e.cid(t, run.ID)] = func(context.Context) error {
		return status.Errorf(codes.Code(code.Load()), "set reserved_clusters to %d", calls.Add(1))
	}
	rt.mu.Unlock()
	sizes.set(run.ID, 5*gib)
	for _, c := range []codes.Code{codes.Internal, codes.Internal, codes.Internal, codes.Unavailable, codes.Unavailable} {
		code.Store(int32(c))
		e.sched.guardVMDisks(t.Context())
	}
	if lines := logs.of("scheduler: disk guard: tell a sandbox its disk budget", run.ID); len(lines) != 2 {
		t.Fatalf("logged refusals = %q; want one for each kind", lines)
	}
}

// While one guest's call hangs, the guard tells the other sandboxes their
// budgets and the end of another session lifts its own.
func TestAHangingGuestHoldsUpNoEnd(t *testing.T) {
	t.Parallel()
	e, sizes, rt, _ := diskEnv(t)
	hung, ended := e.idleSession(t), e.idleSession(t)
	cid := e.cid(t, ended.ID)
	entered, release := make(chan struct{}), make(chan struct{})
	rt.mu.Lock()
	rt.answer[e.cid(t, hung.ID)] = func(ctx context.Context) error {
		close(entered)
		<-release
		return ctx.Err()
	}
	rt.mu.Unlock()
	released := sync.OnceFunc(func() { close(release) })
	t.Cleanup(released)
	sizes.set(hung.ID, 5*gib)
	sizes.set(ended.ID, 5*gib)
	ticked := make(chan struct{})
	go func() {
		defer close(ticked)
		e.sched.guardVMDisks(t.Context())
	}()
	<-entered
	waitFor(t, "the other sandbox's budget", func() bool { return len(rt.budgetsOf(cid)) == 1 })
	e.git.mu.Lock()
	e.git.vm = true
	e.git.mu.Unlock()
	if err := e.sched.CloseRun(t.Context(), ended.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.waitEnded(t, ended.ID)
	if got := rt.budgetsOf(cid); !slices.Equal(got, []budget{{10 * gib, 5 * gib}, {0, 0}}) {
		t.Fatalf("budgets of the ended session = %v; want its budget, then the lift", got)
	}
	released()
	<-ticked
}

// After a restart the guard tells a session nothing until its guest
// answered a budget, and then what holds: a sandbox found over the limit
// is told once that its writes fail.
func TestARestartToldNothingBeforeTheGuestAnswered(t *testing.T) {
	t.Parallel()
	e, sizes, rt, _ := diskEnv(t)
	ctx := t.Context()
	sub := e.subscribe(t)
	run := e.idleSession(t)
	sizes.set(run.ID, 5*gib)
	e.sched.guardVMDisks(ctx)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	sizes.set(run.ID, 10*gib+1)
	e.sched = e.newScheduler(t, rt, newFakePTY())
	if err := e.sched.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	e.sched.guardVMDisks(ctx)
	if got := diskNotes(t, e, sub, run.ID); len(got) != 0 {
		t.Fatalf("notes at the first measure after a restart = %q; want none before the guest answered", got)
	}
	e.sched.guardVMDisks(ctx)
	e.sched.guardVMDisks(ctx)
	if got := diskNotes(t, e, sub, run.ID); len(got) != 1 || !strings.HasPrefix(got[0], "This session's sandbox is at its 10.0 GB disk limit: ") {
		t.Fatalf("notes once the guest answered = %q; want the one at the limit", got)
	}
}

// The end of a session lifts its sandbox's disk budget once its agent
// stopped and its sandbox froze, before it commits the work, and the guard
// tells it none after that.
func TestTheBudgetIsLiftedBeforeTheEndCommits(t *testing.T) {
	t.Parallel()
	e, sizes, rt, _ := diskEnv(t)
	run := e.idleSession(t)
	cid := e.cid(t, run.ID)
	fillToLimit(t, e, sizes, run.ID)
	atStop, atCommit := make(chan []budget, 1), make(chan []budget, 1)
	rt.mu.Lock()
	rt.onPause = func(paused runtime.ID) {
		if paused == cid {
			select {
			case atStop <- rt.budgetsOf(cid):
			default:
			}
		}
	}
	rt.mu.Unlock()
	e.git.mu.Lock()
	e.git.vm = true
	e.git.commitHook = func(committed domain.RunID, _ string) {
		if committed == run.ID {
			select {
			case atCommit <- rt.budgetsOf(cid):
			default:
			}
		}
	}
	e.git.mu.Unlock()
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.waitEnded(t, run.ID)
	e.sched.guardVMDisks(t.Context())
	want := []budget{{10 * gib, 5 * gib}, {10 * gib, 10*gib + 1}, {0, 0}}
	select {
	case told := <-atStop:
		if !slices.Equal(told, want[:2]) {
			t.Fatalf("budgets as the sandbox froze once its agent stopped %v; want %v, the limit still held", told, want[:2])
		}
	default:
		t.Fatal("the end froze no sandbox")
	}
	select {
	case told := <-atCommit:
		if !slices.Equal(told, want) || !slices.Equal(rt.budgetsOf(cid), want) {
			t.Fatalf("budgets at the commit %v, at the end %v; want %v", told, rt.budgetsOf(cid), want)
		}
	default:
		t.Fatal("the end made no commit")
	}
}

func TestTheGuardLeavesASessionWithAnIntentAlone(t *testing.T) {
	t.Parallel()
	e, sizes, rt, _ := diskEnv(t)
	ctx := t.Context()
	starting, releasing := e.idleSession(t), e.idleSession(t)
	cids := []runtime.ID{e.cid(t, starting.ID), e.cid(t, releasing.ID)}
	for _, run := range []domain.RunID{starting.ID, releasing.ID} {
		sizes.set(run, 5*gib)
	}
	e.sched.guardVMDisks(ctx)

	reached, release := e.holdCommits()
	go func() { _ = e.sched.Release(context.WithoutCancel(ctx), releasing.ID, e.member.ID) }()
	<-reached
	entry := e.entryOf(starting.ID)
	e.sched.mu.Lock()
	entry.starting = &startIntent{Step: protocol.SandboxStepStart}
	e.sched.mu.Unlock()
	for _, run := range []domain.RunID{starting.ID, releasing.ID} {
		sizes.set(run, 20*gib)
	}
	e.sched.guardVMDisks(ctx)
	e.sched.mu.Lock()
	measured := entry.disk.parts.Total()
	entry.starting = nil
	e.sched.mu.Unlock()
	release()
	if measured != 5*gib {
		t.Fatalf("measure %d; want the start's sandbox left as it was", measured)
	}
	for _, cid := range cids {
		if got := rt.budgetsOf(cid); len(got) != 1 {
			t.Fatalf("budgets of %s = %v; want only the one before its change", cid, got)
		}
	}
	e.waitReleased(t, releasing.ID)
}

// A sandbox over the limit at its first measure keeps that size: its
// writes fail only once it grows past it, and it is told when they do.
func TestASandboxOverTheLimitAtItsFirstMeasureKeepsItsSize(t *testing.T) {
	t.Parallel()
	e, sizes, rt, _ := diskEnv(t)
	sub := e.subscribe(t)
	run := e.idleSession(t)
	cid := e.cid(t, run.ID)
	sizes.set(run.ID, 12*gib)
	e.sched.guardVMDisks(t.Context())
	sizes.set(run.ID, 12*gib+vmDiskGrowth/2)
	e.sched.guardVMDisks(t.Context())
	bound := 12*gib + vmDiskGrowth
	if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxAwake || got.Disk == nil || got.Disk.AllowanceBytes != 12*gib || got.Disk.BoundBytes != bound {
		t.Fatalf("sandbox = %+v; want it awake with its start's 12 GiB allowed", got)
	}
	if got := diskNotes(t, e, sub, run.ID); len(got) != 1 ||
		got[0] != "This session's sandbox started at 12.0 GB, over its 10.0 GB disk limit: data disk with /tmp 12.0 GB. It may keep that size; writes fail once it grows." {
		t.Fatalf("notes = %q; want one that says it started over the limit", got)
	}
	sizes.set(run.ID, bound)
	e.sched.guardVMDisks(t.Context())
	if got := diskNotes(t, e, sub, run.ID); len(got) != 1 || !strings.HasPrefix(got[0], "This session's sandbox is at its 12.1 GB disk limit: ") {
		t.Fatalf("notes = %q; want one at its bound", got)
	}
	if got := rt.budgetsOf(cid); len(got) != 3 || got[0] != (budget{bound, 12 * gib}) || got[2] != (budget{bound, bound}) {
		t.Fatalf("budgets = %v; want its allowance and the growth each time", got)
	}
	if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxAwake {
		t.Fatalf("sandbox = %+v; want it kept", got)
	}
}

func TestABaseAnotherSessionLetGoDoesNotCountTowardTheLimit(t *testing.T) {
	t.Parallel()
	e, sizes, _, _ := diskEnv(t)
	sub := e.subscribe(t)
	run := e.idleSession(t)
	sizes.set(run.ID, 5*gib)
	e.sched.guardVMDisks(t.Context())
	sizes.mu.Lock()
	sizes.sizes[run.ID] = runtime.DiskParts{Data: 5 * gib, Base: 6 * gib}
	sizes.mu.Unlock()
	e.sched.guardVMDisks(t.Context())
	waitDiskShown(t, sub, run.ID, 6*gib)
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	allowance := entry.diskAllowance
	e.sched.mu.Unlock()
	if allowance != 0 {
		t.Fatalf("allowance %d; want the sandbox judged under the limit", allowance)
	}
	if got := diskNotes(t, e, sub, run.ID); len(got) != 0 {
		t.Fatalf("notes = %q; want none", got)
	}
	if d := e.sched.Sandbox(run.ID).Disk; d == nil || d.Bytes != 5*gib || d.Parts.Base != 6*gib {
		t.Fatalf("sandbox disk = %+v; want 5 GiB counted and the base shown apart", d)
	}
	sizes.set(run.ID, 5*gib)
	e.sched.guardVMDisks(t.Context())
	waitDiskShown(t, sub, run.ID, 0)
	if got := diskNotes(t, e, sub, run.ID); len(got) != 0 {
		t.Fatalf("notes after the base went = %q; want none", got)
	}
	if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxAwake {
		t.Fatalf("sandbox after the base went = %+v; want it kept", got)
	}
}

// waitDiskShown waits for the sleep event that has open clients re-read
// run's sandbox with 5 GiB counted and base as its checkout base.
func waitDiskShown(t *testing.T, sub events.Subscription, run domain.RunID, base int64) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-sub.Events():
			if p, isSleep := ev.Payload.(events.RunSleepPayload); isSleep && ev.RunID == run && p.Reread && p.Sandbox != nil && p.Sandbox.Disk != nil &&
				p.Sandbox.Disk.Bytes == 5*gib && p.Sandbox.Disk.Parts.Base == base {
				return
			}
		case <-deadline:
			t.Fatalf("no run.sleep event carried a checkout base of %d bytes", base)
		}
	}
}

// The allowance a sandbox kept is kept across a restart as it was, and one
// over the limit at the first measure after a restart gets none; neither
// is released past its bound.
func TestTheAllowanceSurvivesARestart(t *testing.T) {
	t.Parallel()
	e, sizes, rt, _ := diskEnv(t)
	ctx := t.Context()
	kept, _ := e.launchFake(t, "a kept checkout")
	grew, _ := e.launchFake(t, "grew while the server was down")
	sizes.set(kept.ID, 12*gib)
	sizes.set(grew.ID, 5*gib)
	e.sched.guardVMDisks(ctx)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}

	// The kept checkout grew past its allowance while the server was down.
	sizes.set(kept.ID, 12*gib+vmDiskGrowth)
	sizes.set(grew.ID, 11*gib)
	s2 := e.newScheduler(t, rt, newFakePTY())
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	s2.guardVMDisks(ctx)
	if d := s2.Sandbox(kept.ID).Disk; d == nil || d.AllowanceBytes != 12*gib || d.BoundBytes != 12*gib+vmDiskGrowth {
		t.Fatalf("kept checkout's disk after a restart = %+v; want the allowance it had", d)
	}
	if d := s2.Sandbox(grew.ID).Disk; d == nil || d.AllowanceBytes != 0 || d.BoundBytes != 10*gib {
		t.Fatalf("disk of a sandbox over the limit after a restart = %+v; want no allowance", d)
	}
	for _, run := range []domain.RunID{kept.ID, grew.ID} {
		if got := s2.Sandbox(run); got.State != protocol.SandboxAwake {
			t.Fatalf("sandbox of %s past its bound = %+v; want it kept", run, got)
		}
	}
	if got := rt.budgetsOf(e.cid(t, kept.ID)); got[len(got)-1] != (budget{12*gib + vmDiskGrowth, 12*gib + vmDiskGrowth}) {
		t.Fatalf("budgets of the kept checkout = %v; want its allowance's bound", got)
	}
	if got := rt.budgetsOf(e.cid(t, grew.ID)); got[len(got)-1] != (budget{10 * gib, 11 * gib}) {
		t.Fatalf("budgets of the sandbox that grew = %v; want the limit", got)
	}
}

// With no limit the guard drops the allowance a sandbox kept, lifts a
// budget its guest still holds once, and then tells it nothing; a sandbox
// that holds none is not told at all.
func TestNoLimitDropsTheAllowanceAndLiftsTheBudget(t *testing.T) {
	t.Parallel()
	e, sizes, rt, _ := diskEnv(t)
	e.sched.cfg.RunDiskBytes = -1
	run, _ := e.launchFake(t, "kept over the limit by a server that had one")
	other, _ := e.launchFake(t, "never held a budget")
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	entry.diskAllowance, entry.diskFull, entry.diskEnforced = 12*gib, true, true
	e.sched.mu.Unlock()
	sizes.set(run.ID, 12*gib)
	sizes.set(other.ID, 5*gib)
	e.sched.guardVMDisks(t.Context())
	e.sched.guardVMDisks(t.Context())
	e.sched.mu.Lock()
	allowance, full := entry.diskAllowance, entry.diskFull
	e.sched.mu.Unlock()
	if allowance != 0 || full {
		t.Fatalf("allowance %d, at the limit %v with no limit; want neither", allowance, full)
	}
	if got := rt.budgetsOf(e.cid(t, run.ID)); !slices.Equal(got, []budget{{0, 12 * gib}}) {
		t.Fatalf("budgets = %v; want it lifted once", got)
	}
	if got := rt.budgetsOf(e.cid(t, other.ID)); len(got) != 0 {
		t.Fatalf("budgets of a sandbox that held none = %v; want none", got)
	}
}

func TestTheGuardMeasuresEverySandboxWhileTheHostHasRoom(t *testing.T) {
	t.Parallel()
	var dr *diskRuntime
	e, _ := newACPEnv(t, func(cfg *Config) {
		dr = &diskRuntime{acpRuntime: cfg.Runtime.(*acpRuntime), use: map[runtime.ID]int64{}, held: map[runtime.ID]bool{}}
		cfg.Runtime = dr
		cfg.MinFreeBytes = 10 << 30
		cfg.RunDiskBytes = 10 * gib
		cfg.filesystemCapacity = func(string) (disk.Usage, error) {
			return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 50 << 30}, nil
		}
	})
	sub := e.subscribe(t)
	run := e.launchACP(t, "say pong").ID
	waitItems(t, e.sched, run, "the turn", turnEnded("end_turn", 1))
	dr.mu.Lock()
	dr.use[e.cid(t, run)] = 9 * gib
	dr.mu.Unlock()
	e.sched.guardVMDisks(t.Context())
	if d := e.sched.Sandbox(run).Disk; d == nil || d.Bytes != 9*gib {
		t.Fatalf("sandbox disk with the host at half full = %+v; want the 9 GiB measured", d)
	}
	if got := diskNotes(t, e, sub, run); len(got) != 1 {
		t.Fatalf("notes = %q; want the 80%% notice", got)
	}
}

func TestANewMeasureIsNotASleepChange(t *testing.T) {
	t.Parallel()
	e, sizes, _, _ := diskEnv(t)
	sub := e.subscribe(t)
	run := e.idleSession(t)
	sizes.set(run.ID, 5*gib)
	e.sched.guardVMDisks(t.Context())
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-sub.Events():
			if p, isSleep := ev.Payload.(events.RunSleepPayload); isSleep && ev.RunID == run.ID && p.Sandbox != nil && p.Sandbox.Disk != nil {
				if !p.Reread {
					t.Fatalf("the event that carries a new measure = %+v; want it marked a reread", p)
				}
				return
			}
		case <-deadline:
			t.Fatal("no run.sleep event carried the sandbox's size")
		}
	}
}

// Only a launch whose writes fail at a disk limit, a runtime's with disk
// budgets on a server with a limit, is told of the limit on its card.
func TestOnlyALaunchHeldToADiskLimitIsToldOfIt(t *testing.T) {
	t.Parallel()
	held, _, _, _ := diskEnv(t)
	unlimited, _, _, _ := diskEnv(t)
	unlimited.sched.cfg.RunDiskBytes = -1
	container := newTestEnv(t, nil)
	for _, c := range []struct {
		name string
		e    *testEnv
		want bool
	}{{"held", held, true}, {"no limit", unlimited, false}, {"no disk budgets", container, false}} {
		card := coordhooks.RoleCard(c.e.sched.runGuide(t.Context(), "", false, true))
		if got := strings.Contains(card, coordhooks.DiskLine); got != c.want {
			t.Errorf("%s: the launch card has the disk line = %v, want %v:\n%s", c.name, got, c.want, card)
		}
	}
}
