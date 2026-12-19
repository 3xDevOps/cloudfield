package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const sizeBase = 2 << 30

// sizeRuntime is a VM runtime whose stopped VMs take another memory limit.
type sizeRuntime struct {
	*memoryRuntime
	sizeMu sync.Mutex
	limits map[runtime.ID]int64
	// failStartAt fails the start of a VM whose limit it is.
	failStartAt int64
	// failSet fails every change of a limit, and failSetTo, when not zero,
	// every change to that limit.
	failSet   error
	failSetTo int64
	// total is the host's memory, 32 GiB when zero.
	total uint64
}

func (r *sizeRuntime) hostTotal() uint64 {
	r.sizeMu.Lock()
	defer r.sizeMu.Unlock()
	return cmp.Or(r.total, 32<<30)
}

func (r *sizeRuntime) Capacity(ctx context.Context) (runtime.HostCapacity, error) {
	host, err := r.memoryRuntime.Capacity(ctx)
	host.MemoryTotalBytes = r.hostTotal()
	return host, err
}

func (r *sizeRuntime) hostMemory() (total, available uint64, err error) {
	_, available, err = r.memoryRuntime.hostMemory()
	return r.hostTotal(), available, err
}

// roomy gives the host 128 GiB of which 96 GiB are available, room for
// mem-32.
func (r *sizeRuntime) roomy() {
	r.set(func() { r.total = 128 << 30 })
	r.setAvailable(96 << 30)
}

func (r *sizeRuntime) MemoryLimit(_ context.Context, id runtime.ID) (int64, error) {
	r.sizeMu.Lock()
	defer r.sizeMu.Unlock()
	if limit, ok := r.limits[id]; ok {
		return limit, nil
	}
	return sizeBase, nil
}

// HostMemory is the limit and 1 GiB around it.
func (r *sizeRuntime) HostMemory(limit int64) int64 { return limit + 1<<30 }

func (r *sizeRuntime) SetMemoryLimit(ctx context.Context, id runtime.ID, bytes int64) error {
	info, err := r.Inspect(ctx, id)
	if err != nil {
		return err
	}
	r.sizeMu.Lock()
	defer r.sizeMu.Unlock()
	if r.failSet != nil {
		return r.failSet
	}
	if bytes == r.failSetTo {
		return errors.New("the record could not be written")
	}
	if !info.Exited || r.isSaved(id) {
		return errors.New("the VM is not stopped")
	}
	r.limits[id] = bytes
	return nil
}

func (r *sizeRuntime) Start(ctx context.Context, id runtime.ID) error {
	r.sizeMu.Lock()
	limit, ok := r.limits[id]
	fail := ok && limit == r.failStartAt
	r.sizeMu.Unlock()
	if fail {
		return fmt.Errorf("start the VM with %d bytes of memory: cannot allocate memory", limit)
	}
	return r.memoryRuntime.Start(ctx, id)
}

func (r *sizeRuntime) set(change func()) {
	r.sizeMu.Lock()
	defer r.sizeMu.Unlock()
	change()
}

// sizeCoordinator keeps the notices a session's agent gets: those that
// start a turn in messages, the quiet ones in notices.
type sizeCoordinator struct {
	*quietCoordinator
	msgMu    sync.Mutex
	messages map[domain.RunID][]string
	sent     map[string]bool
}

func (c *sizeCoordinator) NotifyRun(_ context.Context, _, to, _ domain.RunID, body, _, key string) (bool, error) {
	c.msgMu.Lock()
	defer c.msgMu.Unlock()
	if key = string(to) + "/" + key; c.sent[key] {
		return false, nil
	}
	c.sent[key] = true
	c.messages[to] = append(c.messages[to], body)
	return true, nil
}

func (c *sizeCoordinator) messagesOf(run domain.RunID) []string {
	c.msgMu.Lock()
	defer c.msgMu.Unlock()
	return append([]string(nil), c.messages[run]...)
}

// sizeEnv is a server with the sizes mem-4, mem-8 and mem-32 above a 2 GiB
// launch size, whose agents take up to line by themselves, on a host with
// 32 GiB of which 24 GiB are available.
func sizeEnv(t *testing.T, line string, opts ...func(*Config)) (*testEnv, *sizeRuntime, *sizeCoordinator) {
	t.Helper()
	sizes, err := ParseSizes("mem-8, mem-4,mem-32")
	if err != nil || len(sizes) != 3 || sizes[0].Name != "mem-4" || sizes[2].MemoryBytes != 32<<30 {
		t.Fatalf("sizes %+v, %v", sizes, err)
	}
	var sr *sizeRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		sr = &sizeRuntime{memoryRuntime: mr, limits: map[runtime.ID]int64{}}
		return sr
	}, append([]func(*Config){func(cfg *Config) {
		cfg.ServerBinary = fakeServerBinary(t, "#!/bin/sh\necho aether\n")
		cfg.RunMemoryBytes = sizeBase
		cfg.hostMemory = sr.hostMemory
		cfg.Sizes, cfg.AgentSizeLine = sizes, line
		cfg.LimitNotices = true
	}}, opts...)...)
	c := &sizeCoordinator{
		quietCoordinator: &quietCoordinator{fakeCoordinator: &fakeCoordinator{root: filepath.Join(t.TempDir(), "coord")}, notices: map[domain.RunID][]string{}, keys: map[string]string{}},
		messages:         map[domain.RunID][]string{}, sent: map[string]bool{},
	}
	e.sched.UseCoordination(c, filepath.Join(t.TempDir(), "bin"))
	// The env's scheduler is not started; a start settles the size changes
	// a server left open before it looks at sizes.
	e.sched.recoverSizes(t.Context())
	return e, sr, c
}

// sleepsAtOnce makes a sleep sweep, which only the tests run, take an idle
// VM at once.
func sleepsAtOnce(cfg *Config) {
	cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, 100*time.Millisecond
}

func (e *testEnv) sizeOps(t *testing.T, run domain.RunID) []*store.SizeOp {
	t.Helper()
	ops, err := e.db.SizeOpsSince(t.Context(), run, e.sched.cfg.Now().Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("read the size operations: %v", err)
	}
	return ops
}

// waitSizeOp waits for run's only size operation to end and returns it.
func (e *testEnv) waitSizeOp(t *testing.T, run domain.RunID) *store.SizeOp {
	t.Helper()
	var op *store.SizeOp
	waitFor(t, "the size change ended", func() bool {
		ops := e.sizeOps(t, run)
		if len(ops) != 1 {
			return false
		}
		op = ops[0]
		return op.State.Ended()
	})
	return op
}

func (e *testEnv) sizeClaim(cid runtime.ID) uint64 {
	e.sched.capacityGate <- struct{}{}
	defer func() { <-e.sched.capacityGate }()
	return e.sched.sizeClaims[cid]
}

func TestParseSizesRefusesNamesThatAreNoSize(t *testing.T) {
	t.Parallel()
	if sizes, err := ParseSizes(""); err != nil || len(sizes) != 0 {
		t.Fatalf("no sizes = %v, %v", sizes, err)
	}
	for _, list := range []string{"large", "mem-", "mem-0", "mem-08", "mem--4", "mem-4,mem-4", "mem-1.5", "base"} {
		if sizes, err := ParseSizes(list); err == nil {
			t.Errorf("%q parsed as %+v", list, sizes)
		}
	}
}

// An agent's accepted size change stops nothing while it is asked: once
// the session is idle its VM stops, starts with the new memory limit on the
// same disks, and the agent gets one prompt. The size then counts at its
// full limit, and the next ask is too soon.
func TestAnAgentsSizeChangeRestartsItsVMOnce(t *testing.T) {
	t.Parallel()
	e, sr, c := sizeEnv(t, "mem-4")
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)

	if got, err := e.sched.SetRunSize(ctx, run, "", "mem-8", "the build needs it"); err != nil || got.Outcome != SizeNotAllowed {
		t.Fatalf("an ask above the agent's line = %+v, %v", got, err)
	}
	if _, err := e.sched.SetRunSize(ctx, run, "", "mem-4", " "); err == nil {
		t.Fatal("an ask with no reason was taken")
	}
	if _, err := e.sched.SetRunSize(ctx, run, "", "mem-5", "the build needs it"); err == nil {
		t.Fatal("an ask for a size the server lacks was taken")
	}
	got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "the build needs it")
	if err != nil || got.Outcome != SizeAccepted || len(got.Stops) == 0 {
		t.Fatalf("the ask = %+v, %v", got, err)
	}
	op := e.waitSizeOp(t, run)
	if op.State != store.SizeOpDone || op.FromSize != launchSize || op.FromMemory != sizeBase || op.ToMemory != 4<<30 || !op.ByAgent {
		t.Fatalf("the operation ended as %+v", op)
	}
	if limit, _ := sr.MemoryLimit(ctx, cid); limit != 4<<30 || containerState(e.container(t, run)) != "running" {
		t.Fatalf("limit %d, container %s; want the same VM running with 4 GiB", limit, containerState(e.container(t, run)))
	}
	waitFor(t, "the one prompt", func() bool { return len(c.messagesOf(run)) == 1 })
	if msg := c.messagesOf(run)[0]; !strings.HasPrefix(msg, "Restarted: this session's sandbox now has the size mem-4, 4.0 GiB of memory, in place of base, 2.0 GiB.") ||
		!strings.Contains(msg, "Kept: every file on disk, the checkout and the conversation.") {
		t.Fatalf("the prompt = %q", msg)
	}
	if claim := e.sizeClaim(cid); claim != uint64(sr.HostMemory(4<<30)) {
		t.Fatalf("the size claims %d bytes, want what a VM of 4 GiB may hold", claim)
	}
	look, err := e.sched.RunSize(ctx, run)
	if err != nil || look.Size != "mem-4" || len(look.Sizes) != 4 || look.Sizes[0].Name != launchSize {
		t.Fatalf("the look = %+v, %v", look, err)
	}
	if got, err = e.sched.SetRunSize(ctx, run, "", launchSize, "done with it"); err != nil || got.Outcome != SizeTooSoon || got.Until == "" {
		t.Fatalf("an ask right after the change = %+v, %v", got, err)
	}
	if n := len(e.sizeOps(t, run)); n != 1 || len(c.messagesOf(run)) != 1 {
		t.Fatalf("%d operations, %d prompts; want one of each", n, len(c.messagesOf(run)))
	}
}

// A start at the new size that fails is undone: the VM starts at the old
// size on the same disks, the session holds no size, and the one prompt
// says so.
func TestASizeChangeWhoseStartFailsIsUndone(t *testing.T) {
	t.Parallel()
	e, sr, c := sizeEnv(t, "mem-4")
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	sr.set(func() { sr.failStartAt = 4 << 30 })
	if got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("the ask = %+v, %v", got, err)
	}
	op := e.waitSizeOp(t, run)
	if op.State != store.SizeOpUndone || !strings.Contains(op.Detail, "cannot allocate memory") {
		t.Fatalf("the operation ended as %+v", op)
	}
	if limit, _ := sr.MemoryLimit(ctx, cid); limit != sizeBase || containerState(e.container(t, run)) != "running" {
		t.Fatalf("limit %d, container %s; want the VM running at its old size", limit, containerState(e.container(t, run)))
	}
	if _, err := e.db.HeldSizeOp(ctx, run); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the size held after the undo: %v", err)
	}
	if claim := e.sizeClaim(cid); claim != 0 {
		t.Fatalf("an undone change claims %d bytes", claim)
	}
	waitFor(t, "the one prompt", func() bool { return len(c.messagesOf(run)) == 1 })
	if msg := c.messagesOf(run)[0]; !strings.HasPrefix(msg, "Not restarted at mem-4: the start at mem-4 failed:") ||
		!strings.Contains(msg, "keeps the size base, 2.0 GiB of memory, on the same disks") || strings.Contains(msg, "did not start at base either") {
		t.Fatalf("the prompt = %q", msg)
	}
	e.prompt(t, e.sched, run, "after the undo")
	waitItems(t, e.sched, run, "a turn after the undo", turnEnded("end_turn", 2))
}

// A change is dropped with nothing stopped when the turn that asked is
// interrupted or another turn begins first, and when the machine has no
// room at the restart.
func TestASizeChangeIsDroppedWithNothingStopped(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(e *testEnv, sr *sizeRuntime, entry *supervised){
		"the turn that asked was interrupted": func(e *testEnv, _ *sizeRuntime, entry *supervised) {
			e.sched.mu.Lock()
			entry.sizeAsk.interrupted = true
			e.sched.mu.Unlock()
		},
		"another turn began before the restart": func(e *testEnv, _ *sizeRuntime, entry *supervised) {
			e.sched.mu.Lock()
			entry.turnStartedAt = entry.turnStartedAt.Add(1)
			e.sched.mu.Unlock()
		},
		"no_room": func(_ *testEnv, sr *sizeRuntime, _ *supervised) { sr.setAvailable(4 << 30) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, sr, c := sizeEnv(t, "mem-4")
			ctx := t.Context()
			cid := e.launchVM(t, sr.memoryRuntime, acpmock.PromptWait, 1<<30)
			run := e.runOf(t, cid)
			if got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
				t.Fatalf("the ask = %+v, %v", got, err)
			}
			if got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "again"); err != nil || got.Outcome != SizeAlready {
				t.Fatalf("the same ask again = %+v, %v", got, err)
			}
			ops := e.sizeOps(t, run)
			if done, _ := e.sched.settleSize(ctx, run, ops[0].ID); done || containerState(e.container(t, run)) != "running" {
				t.Fatalf("with its turn running the change ended (%v) or the VM stopped", done)
			}
			e.sched.mu.Lock()
			entry := e.sched.runs[run]
			e.sched.mu.Unlock()
			spoil(e, sr, entry)
			if name == "no_room" {
				// The room is judged once the turn has ended.
				sess := e.sched.acp.session(run)
				if err := sess.Cancel(ctx); err != nil {
					t.Fatalf("end the turn: %v", err)
				}
			}
			op := e.waitSizeOp(t, run)
			if op.State != store.SizeOpDropped || !strings.Contains(op.Detail, name) {
				t.Fatalf("the operation ended as %+v, want it dropped for %q", op, name)
			}
			if limit, _ := sr.MemoryLimit(ctx, cid); limit != sizeBase || containerState(e.container(t, run)) != "running" || len(sr.all()) != 1 {
				t.Fatalf("limit %d, container %s, %d agents; want nothing stopped", limit, containerState(e.container(t, run)), len(sr.all()))
			}
			told := append(c.messagesOf(run), c.noticesOf(run)...)
			if len(told) != 1 || !strings.HasPrefix(told[0], "Dropped: the restart of this session's sandbox at mem-4 did not happen:") {
				t.Fatalf("the agent was told %q, want one line", told)
			}
		})
	}
}

// A change the server stopped in the middle of, with the VM stopped and its
// old limit not given back, is undone by the next server: the VM has its
// old limit, the agent is told once, and the session's next use starts it.
func TestAServerRestartUndoesASizeChangeLeftHalfDone(t *testing.T) {
	t.Parallel()
	e, sr, c := sizeEnv(t, "mem-4")
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	// The start at the new size fails and the undo cannot give the old
	// limit back, as with a server that stops there.
	sr.set(func() { sr.failStartAt, sr.failSetTo = 4<<30, sizeBase })
	if got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("the ask = %+v, %v", got, err)
	}
	waitFor(t, "the undo under way", func() bool {
		ops := e.sizeOps(t, run)
		return len(ops) == 1 && ops[0].State == store.SizeOpReverting && containerState(e.container(t, run)) == "stopped"
	})
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	if ops := e.sizeOps(t, run); len(ops) != 1 || ops[0].State != store.SizeOpReverting {
		t.Fatalf("the server stopped with the operation %+v, want it left reverting", ops)
	}
	if limit, _ := sr.MemoryLimit(ctx, cid); limit != 4<<30 {
		t.Fatalf("the stopped VM's limit = %d, want the new one the undo could not take back", limit)
	}
	sr.set(func() { sr.failStartAt, sr.failSetTo = 0, 0 })

	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	s2.UseCoordination(c, filepath.Join(t.TempDir(), "bin"))
	startScheduler(t, s2)
	<-s2.RecoveryReady()

	op := e.waitSizeOp(t, run)
	if op.State != store.SizeOpUndone {
		t.Fatalf("the next server ended the operation as %+v", op)
	}
	if limit, _ := sr.MemoryLimit(ctx, cid); limit != sizeBase {
		t.Fatalf("the VM's limit after the restart = %d, want its old one", limit)
	}
	if _, err = e.db.HeldSizeOp(ctx, run); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the size held after the undo: %v", err)
	}
	waitFor(t, "the one prompt", func() bool { return len(c.messagesOf(run)) == 1 })
	if msg := c.messagesOf(run)[0]; !strings.HasPrefix(msg, "Not restarted at mem-4:") {
		t.Fatalf("the prompt = %q", msg)
	}
	e.prompt(t, s2, run, "after the restart")
	waitFor(t, "the VM started at its old size", func() bool { return containerState(e.container(t, run)) == "running" })
	if n := len(c.messagesOf(run)); n != 1 {
		t.Fatalf("%d prompts about the change, want one", n)
	}
}

// A VM whose limit is above 16 GiB is stopped, not saved, when it sleeps.
// That stop ends a size its agent took: the VM gets its launch memory
// back, the agent is told in one line, and the next wake starts it at the
// launch size. The size is returned once.
func TestAStopAboveTheSavedLimitEndsAnAgentsSize(t *testing.T) {
	t.Parallel()
	e, sr, c := sizeEnv(t, "mem-32", sleepsAtOnce)
	ctx := t.Context()
	sr.roomy()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	if got, err := e.sched.SetRunSize(ctx, run, "", "mem-32", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("the ask = %+v, %v", got, err)
	}
	if op := e.waitSizeOp(t, run); op.State != store.SizeOpDone {
		t.Fatalf("the operation ended as %+v", op)
	}

	waitFor(t, "the VM stopped instead of saved, and its size ended", func() bool {
		e.sched.sleepIdle(ctx)
		state := e.sched.Sleep(run)
		_, err := e.db.HeldSizeOp(ctx, run)
		limit, _ := sr.MemoryLimit(ctx, cid)
		return state.AsleepSince != nil && !state.Saved && containerState(e.container(t, run)) == "stopped" &&
			errors.Is(err, store.ErrNotFound) && limit == sizeBase
	})
	if sr.saveCount() != 0 {
		t.Fatalf("%d saves of a VM above the saved limit", sr.saveCount())
	}
	if limit, _ := sr.MemoryLimit(ctx, cid); limit != sizeBase {
		t.Fatalf("the stopped VM's limit = %d, want its launch memory", limit)
	}
	if _, err := e.db.HeldSizeOp(ctx, run); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the size held after the stop: %v", err)
	}
	if claim := e.sizeClaim(cid); claim != 0 {
		t.Fatalf("a returned size claims %d bytes", claim)
	}
	if e.sched.returnSize(ctx, run, cid, true) {
		t.Fatal("the size was returned a second time")
	}
	e.sched.retellSizes(ctx)
	lines := c.noticesOf(run)
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "Back at base: this session's sandbox was stopped or released, which ended the size mem-32, 32.0 GiB of memory.") {
		t.Fatalf("the agent was told %q, want one line", lines)
	}
	e.prompt(t, e.sched, run, "after the stop")
	waitFor(t, "the VM started at the launch size", func() bool { return containerState(e.container(t, run)) == "running" })
	if limit, _ := sr.MemoryLimit(ctx, cid); limit != sizeBase {
		t.Fatalf("the woken VM's limit = %d, want its launch memory", limit)
	}
	look, err := e.sched.RunSize(ctx, run)
	if err != nil || look.Size != launchSize {
		t.Fatalf("the look = %+v, %v", look, err)
	}
}

// Launch memory a stop could not give back stays owed, and the wake gives
// it before the VM starts.
func TestAWakeGivesBackTheLaunchMemoryAStopOwes(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t, "mem-32", sleepsAtOnce)
	ctx := t.Context()
	sr.roomy()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	if got, err := e.sched.SetRunSize(ctx, run, "", "mem-32", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("the ask = %+v, %v", got, err)
	}
	if op := e.waitSizeOp(t, run); op.State != store.SizeOpDone {
		t.Fatalf("the operation ended as %+v", op)
	}
	sr.set(func() { sr.failSet = errors.New("the record could not be written") })
	var owed *store.SizeOp
	waitFor(t, "the VM stopped with its launch memory owed", func() bool {
		e.sched.sleepIdle(ctx)
		var err error
		owed, err = e.db.OwedSizeReturn(ctx, run)
		return err == nil && containerState(e.container(t, run)) == "stopped"
	})
	if owed.ReturnMemory != sizeBase {
		t.Fatalf("owed = %+v; want the launch memory owed", owed)
	}
	if limit, _ := sr.MemoryLimit(ctx, cid); limit != 32<<30 {
		t.Fatalf("the stopped VM's limit = %d, want the one the stop could not change", limit)
	}
	sr.set(func() { sr.failSet = nil })
	e.prompt(t, e.sched, run, "after the stop")
	waitFor(t, "the VM started", func() bool { return containerState(e.container(t, run)) == "running" })
	if limit, _ := sr.MemoryLimit(ctx, cid); limit != sizeBase {
		t.Fatalf("the woken VM's limit = %d, want its launch memory", limit)
	}
	if _, err := e.db.OwedSizeReturn(ctx, run); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("still owed after the wake: %v", err)
	}
}

// A size counts at its full limit in the machine's memory tests while its
// VM holds memory, whatever the VM uses of it.
func TestASizeClaimsItsFullLimit(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t, "mem-4")
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	claimed := func() uint64 {
		e.sched.capacityGate <- struct{}{}
		defer func() { <-e.sched.capacityGate }()
		return e.sched.claimedMemory(ctx)
	}
	before := claimed()
	e.sched.setSizeClaim(cid, 8<<30)
	if got := claimed() - before; got != 7<<30 {
		t.Fatalf("an 8 GiB size whose VM holds 1 GiB claims %d more bytes, want 7 GiB", got)
	}
	e.sched.setSizeClaim(cid, 0)
	if got := claimed(); got != before {
		t.Fatalf("after the size ended %d bytes are claimed, want %d", got, before)
	}
}

// sizeClock probes the usage ledger's clock of run: which of sizes it
// counts, empty when it counts none. Recording the size a clock has changes
// nothing, and another size is refused.
func (e *testEnv) sizeClock(t *testing.T, run domain.RunID, sizes ...string) string {
	t.Helper()
	ctx, now := t.Context(), e.sched.cfg.Now()
	err := e.db.RecordSizeHeld(ctx, run, "probe", now)
	if err == nil {
		if err = e.db.RecordSizeHeld(ctx, run, "", now); err != nil {
			t.Fatal(err)
		}
		return ""
	}
	for _, size := range sizes {
		if err = e.db.RecordSizeHeld(ctx, run, size, now); err == nil {
			return size
		}
	}
	t.Fatalf("the clock of %s counts none of %v: %v", run, sizes, err)
	return ""
}

// With usage recorded, the ledger counts a session VM at the size it
// holds: the new size after a change, the same across a server restart,
// and nothing once the VM is stopped and its agent's size ended.
func TestTheLedgerCountsAVMAtTheSizeItHolds(t *testing.T) {
	t.Parallel()
	e, sr, c := sizeEnv(t, "mem-32", sleepsAtOnce, func(cfg *Config) { cfg.AwakeChanged = func(AwakeChange) {} })
	ctx := t.Context()
	sr.roomy()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	waitFor(t, "the launch starting the clock at the launch size", func() bool {
		return e.sizeClock(t, run, launchSize, "mem-32") == launchSize
	})
	if got, err := e.sched.SetRunSize(ctx, run, "", "mem-32", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("the ask = %+v, %v", got, err)
	}
	if op := e.waitSizeOp(t, run); op.State != store.SizeOpDone {
		t.Fatalf("the operation ended as %+v", op)
	}
	if got := e.sizeClock(t, run, launchSize, "mem-32"); got != "mem-32" {
		t.Fatalf("the clock after the change counts %q, want mem-32", got)
	}

	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	s2.UseCoordination(c, filepath.Join(t.TempDir(), "bin"))
	startScheduler(t, s2)
	<-s2.RecoveryReady()
	s2.observeSizes(ctx)
	if got := e.sizeClock(t, run, launchSize, "mem-32"); got != "mem-32" {
		t.Fatalf("the clock after a server restart counts %q, want mem-32 still", got)
	}

	waitFor(t, "the VM stopped instead of saved, and its size ended", func() bool {
		s2.sleepIdle(ctx)
		_, heldErr := e.db.HeldSizeOp(ctx, run)
		return containerState(e.container(t, run)) == "stopped" && s2.Sleep(run).AsleepSince != nil && errors.Is(heldErr, store.ErrNotFound)
	})
	s2.observeSizes(ctx)
	if got := e.sizeClock(t, run, launchSize, "mem-32"); got != "" {
		t.Fatalf("the clock of a stopped VM counts %q, want none", got)
	}
}

// The removal of a sandbox ends its clock at once, and a look at the
// sessions before the session's entry lets go of the sandbox starts none.
func TestARemovedSandboxEndsItsSizeClock(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t, "mem-4", func(cfg *Config) { cfg.AwakeChanged = func(AwakeChange) {} })
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	waitFor(t, "the launch starting the clock", func() bool { return e.sizeClock(t, run, launchSize) == launchSize })
	e.sched.sizeLost(ctx, run, cid)
	e.sched.observeSizes(ctx)
	if got := e.sizeClock(t, run, launchSize); got != "" {
		t.Fatalf("the clock of a removed sandbox counts %q, want none", got)
	}
}

// A server that records no sizes ends the clocks an earlier one left, also
// when its first try at the server's start failed.
func TestAServerThatRecordsNoSizesEndsEveryClock(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t, "mem-4")
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sched.observeSizes(ctx)
	if got := e.sizeClock(t, run, launchSize); got != "" {
		t.Fatalf("a server that records no sizes counts %q", got)
	}
	if err := e.db.RecordSizeHeld(ctx, run, "mem-4", e.sched.cfg.Now()); err != nil {
		t.Fatal(err)
	}
	e.sched.observeSizes(ctx)
	if got := e.sizeClock(t, run, "mem-4"); got != "mem-4" {
		t.Fatalf("a clock written after the reconciliation = %q; the look is not expected to read the ledger again", got)
	}
	e.sched.sizeUse.mu.Lock()
	e.sched.sizeUse.recovered = false
	e.sched.sizeUse.mu.Unlock()
	e.sched.observeSizes(ctx)
	if got := e.sizeClock(t, run, "mem-4"); got != "" {
		t.Fatalf("the clock after the reconciliation was tried again counts %q, want none", got)
	}
}

// A size fits when the machine has room for what a VM of it may hold, the
// limit and what runs the VM around it, and not one byte below that. The
// refusal gives the machine's totals and names no session.
func TestASizeFitsOnlyWithWhatItsVMMayHold(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t, "mem-4")
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, acpmock.PromptWait, 1<<30)
	run := e.runOf(t, cid)
	const available = 24 << 30
	room, _, err := e.sched.sizeRoom(ctx, cid, sr.HostMemory(sizeBase))
	if err != nil || room <= 0 {
		t.Fatalf("room = %d, %v", room, err)
	}
	need := sr.HostMemory(4<<30) - sr.HostMemory(sizeBase)
	sr.setAvailable(uint64(available - room + need - 1))
	got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "the build needs it")
	lines := strings.Split(got.Detail, "\n")
	if err != nil || got.Outcome != SizeNoRoom || len(lines) != 7 ||
		lines[0] != "this machine has no room for mem-4 right now." || lines[1] != "A sandbox of mem-4 may hold 2.0 GiB more than one of base." ||
		!strings.HasPrefix(lines[2], "Available on this machine: ") || !strings.HasPrefix(lines[3], "Kept free: ") ||
		!strings.HasPrefix(lines[4], "Set aside for other sandboxes: ") || !strings.HasPrefix(lines[5], "Set aside for what this session does not use of its size: ") ||
		lines[6] != "No larger size fits." ||
		strings.Contains(got.Detail, string(run)) || strings.Contains(got.Detail, string(e.member.ID)) {
		t.Fatalf("one byte short of the room = %+v, %v; want no_room with the machine's totals and no names", got, err)
	}
	sr.setAvailable(uint64(available - room + need))
	if got, err = e.sched.SetRunSize(ctx, run, "", "mem-4", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("with exactly the room = %+v, %v", got, err)
	}
}

// A restart keeps the session's standing claim until its new one is
// admitted, and the two are never counted together.
func TestARestartKeepsItsStandingClaimUntilTheNewOneIsAdmitted(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t, "mem-8")
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	standing := sr.HostMemory(4 << 30)
	e.sched.setSizeClaim(cid, standing)
	sr.setAvailable(6 << 30)
	if _, err := e.sched.reserveSize(ctx, run, cid, sr, 8<<30); err == nil {
		t.Fatal("a restart was admitted with no room for it")
	}
	if claim := e.sizeClaim(cid); claim != uint64(standing) {
		t.Fatalf("a refused restart left a standing claim of %d bytes, want %d", claim, standing)
	}
	// Room for the new claim alone, not for both.
	sr.setAvailable(13 << 30)
	release, err := e.sched.reserveSize(ctx, run, cid, sr, 8<<30)
	if err != nil {
		t.Fatalf("a restart that fits once its standing claim gives way: %v", err)
	}
	defer release()
	if claim := e.sizeClaim(cid); claim != 0 {
		t.Fatalf("the standing claim stayed at %d bytes beside the new one", claim)
	}
}

// The claim of a restart follows what the VM holds: all the new size may
// hold once the VM is stopped, so no other start is admitted into it.
func TestARestartsClaimCoversTheStoppedVM(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t, "mem-8")
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	claimed := func() uint64 {
		e.sched.capacityGate <- struct{}{}
		defer func() { <-e.sched.capacityGate }()
		return e.sched.claimedMemory(ctx)
	}
	before := claimed()
	release, err := e.sched.reserveSize(ctx, run, cid, sr, 8<<30)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	limit := uint64(sr.HostMemory(8 << 30))
	if got := claimed() - before; got != limit-1<<30 {
		t.Fatalf("with the VM holding 1 GiB the restart claims %d bytes, want %d", got, limit-1<<30)
	}
	// The stop: the VM holds nothing, and the host has its memory back.
	sr.memMu.Lock()
	delete(sr.vm, cid)
	sr.memMu.Unlock()
	if got := claimed() - before; got != limit {
		t.Fatalf("with the VM stopped the restart claims %d bytes, want all %d", got, limit)
	}
	sr.setAvailable(memoryFloor(sr.hostTotal()) + limit + startupMemoryBytes - 1)
	if other, err := e.sched.tryReserveCapacity(ctx, &memoryClaim{bytes: startupMemoryBytes, op: opWake}); err == nil {
		other()
		t.Fatal("another start was admitted into the memory of a VM stopped for its restart")
	}
	old := uint64(sr.HostMemory(sizeBase))
	if !e.sched.sizeReserved(cid, int64(old)) || claimed()-before != old {
		t.Fatalf("the claim for a start at the old size = %d bytes, want %d", claimed()-before, old)
	}
}

// A restart on a machine with exactly the room for its size ends done, or
// undone with the VM running at its old size when the start fails: the wake
// that starts the VM runs on the restart's claim and adds none of its own.
func TestARestartWithExactlyItsRoomStartsItsVM(t *testing.T) {
	t.Parallel()
	for _, want := range []store.SizeOpState{store.SizeOpDone, store.SizeOpUndone} {
		t.Run(string(want), func(t *testing.T) {
			t.Parallel()
			e, sr, _ := sizeEnv(t, "mem-32")
			ctx := t.Context()
			sr.roomy()
			cid := e.launchVM(t, sr.memoryRuntime, "say pong", 0)
			run := e.runOf(t, cid)
			limit := int64(sizeBase)
			if want == store.SizeOpDone {
				limit = 32 << 30
			} else {
				sr.set(func() { sr.failStartAt = 32 << 30 })
			}
			sr.setAvailable(memoryFloor(sr.hostTotal()) + uint64(sr.HostMemory(32<<30)))
			if got, err := e.sched.SetRunSize(ctx, run, "", "mem-32", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
				t.Fatalf("the ask = %+v, %v", got, err)
			}
			if op := e.waitSizeOp(t, run); op.State != want {
				t.Fatalf("the operation ended as %+v, want %s", op, want)
			}
			if got, _ := sr.MemoryLimit(ctx, cid); got != limit || containerState(e.container(t, run)) != "running" {
				t.Fatalf("limit %d, container %s; want the VM running at %d", got, containerState(e.container(t, run)), limit)
			}
		})
	}
}

// stopsBeforeStarting is a store whose server stops once a size change has
// stopped its VM: the move from stopping to starting fails.
type stopsBeforeStarting struct {
	store.Store
	reached chan struct{}
}

func (s *stopsBeforeStarting) AdvanceSizeOp(ctx context.Context, id string, from, to store.SizeOpState, detail string, at time.Time) (*store.SizeOp, error) {
	if from == store.SizeOpStopping && to == store.SizeOpStarting {
		select {
		case s.reached <- struct{}{}:
		default:
		}
		return nil, errors.New("the server stopped here")
	}
	return s.Store.AdvanceSizeOp(ctx, id, from, to, detail, at)
}

// A change the server stopped in the middle of, with the VM stopped and
// its new limit not set, is gone on with by the next server: done with
// exactly the room for the size, undone with the VM running at its old
// size when a byte of that room is missing or the start fails. The agent
// is told once, and the restart's own claim is given up.
func TestAServerRestartGoesOnWithASizeChangeWhoseVMStopped(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		short     uint64
		failStart bool
		want      store.SizeOpState
	}{
		"exactly its room": {want: store.SizeOpDone},
		"a byte short":     {short: 1, want: store.SizeOpUndone},
		"the start fails":  {failStart: true, want: store.SizeOpUndone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var real store.Store
			reached := make(chan struct{}, 1)
			e, sr, c := sizeEnv(t, "mem-32", func(cfg *Config) {
				real = cfg.Store
				cfg.Store = &stopsBeforeStarting{Store: real, reached: reached}
			})
			ctx := t.Context()
			sr.roomy()
			cid := e.launchVM(t, sr.memoryRuntime, "say pong", 0)
			run := e.runOf(t, cid)
			if got, err := e.sched.SetRunSize(ctx, run, "", "mem-32", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
				t.Fatalf("the ask = %+v, %v", got, err)
			}
			<-reached
			if err := e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			if ops := e.sizeOps(t, run); len(ops) != 1 || ops[0].State != store.SizeOpStopping || containerState(e.container(t, run)) != "stopped" {
				t.Fatalf("the server stopped with the operation %+v and the container %s, want stopping and stopped", ops, containerState(e.container(t, run)))
			}
			sr.set(func() {
				if tc.failStart {
					sr.failStartAt = 32 << 30
				}
			})
			sr.setAvailable(memoryFloor(sr.hostTotal()) + uint64(sr.HostMemory(32<<30)) - tc.short)

			cfg := e.cfg
			cfg.Store = real
			cfg.PTY = newFakePTY()
			cfg.PTY.(*fakePTY).logDir = e.pty.logDir
			s2, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s2.Close() })
			s2.UseCoordination(c, filepath.Join(t.TempDir(), "bin"))
			startScheduler(t, s2)
			<-s2.RecoveryReady()

			if op := e.waitSizeOp(t, run); op.State != tc.want {
				t.Fatalf("the next server ended the operation as %+v, want %s", op, tc.want)
			}
			limit, standing := int64(sizeBase), uint64(0)
			if tc.want == store.SizeOpDone {
				limit, standing = 32<<30, uint64(sr.HostMemory(32<<30))
			}
			waitFor(t, "the VM running", func() bool { return containerState(e.container(t, run)) == "running" })
			if got, _ := sr.MemoryLimit(ctx, cid); got != limit {
				t.Fatalf("the VM's limit = %d, want %d", got, limit)
			}
			waitFor(t, "the restart's claim given up and the standing one set", func() bool {
				if s2.sizeReserved(cid, 0) {
					return false
				}
				s2.capacityGate <- struct{}{}
				defer func() { <-s2.capacityGate }()
				return s2.sizeClaims[cid] == standing
			})
			waitFor(t, "the one prompt", func() bool { return len(c.messagesOf(run)) == 1 })
		})
	}
}

// placesBeforeStop is a store in which something takes place after a size
// change was judged and before its stop is recorded.
type placesBeforeStop struct {
	store.Store
	place func()
}

func (s *placesBeforeStop) AdvanceSizeOp(ctx context.Context, id string, from, to store.SizeOpState, detail string, at time.Time) (*store.SizeOp, error) {
	if from == store.SizeOpPending && to == store.SizeOpStopping {
		s.place()
	}
	return s.Store.AdvanceSizeOp(ctx, id, from, to, detail, at)
}

// A subsession that takes a place in the session's VM after a size change
// was judged, before the VM stops, ends the change: nothing stops, the
// session keeps its size and its claim, and the subsession its place.
func TestASubsessionPlacedBeforeTheStopDropsTheSizeChange(t *testing.T) {
	t.Parallel()
	var helper domain.RunID
	var host domain.RunID
	var db *store.DB
	placed := make(chan error, 1)
	e, sr, c := sizeEnv(t, "mem-8", func(cfg *Config) {
		cfg.HelperSlots = cfg.Store.(store.HelperSlotStore)
		cfg.Store = &placesBeforeStop{Store: cfg.Store, place: func() {
			_, err := db.PlaceHelper(context.Background(), helper, host, 0, "a", 4, time.Now().UTC())
			placed <- err
		}}
	})
	ctx := t.Context()
	db = e.db
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	host = e.runOf(t, cid)
	beside := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Mode: domain.LaunchTUI, Status: domain.RunQueued}
	if err := e.db.CreateRun(ctx, beside); err != nil {
		t.Fatal(err)
	}
	helper = beside.ID
	// The session took mem-4 an hour ago.
	then := e.sched.cfg.Now().Add(-time.Hour)
	held := &store.SizeOp{RunID: host, WorkspaceID: e.ws.ID, FromSize: launchSize, FromMemory: sizeBase, ToSize: "mem-4", ToMemory: 4 << 30, ByAgent: true, Reason: "the build needs it", CreatedAt: then}
	if err := e.db.CreateSizeOp(ctx, held); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.AdvanceSizeOp(ctx, held.ID, store.SizeOpPending, store.SizeOpStopping, "", then); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.AdvanceSizeOp(ctx, held.ID, store.SizeOpStopping, store.SizeOpStarting, "", then); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.CompleteSizeOp(ctx, held.ID, false, then); err != nil {
		t.Fatal(err)
	}
	standing := sr.HostMemory(4 << 30)
	sr.set(func() { sr.limits[cid] = 4 << 30 })
	e.sched.setSizeClaim(cid, standing)

	if got, err := e.sched.SetRunSize(ctx, host, "", "mem-8", "the build needs more"); err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("the ask = %+v, %v", got, err)
	}
	waitFor(t, "the subsession taking its place before the stop", func() bool {
		select {
		case err := <-placed:
			if err != nil {
				t.Fatalf("the subsession's place: %v", err)
			}
			return true
		default:
			return false
		}
	})
	var op *store.SizeOp
	waitFor(t, "the size change ended", func() bool {
		ops := e.sizeOps(t, host)
		i := slices.IndexFunc(ops, func(o *store.SizeOp) bool { return o.ToSize == "mem-8" })
		if i < 0 {
			return false
		}
		op = ops[i]
		return op.State.Ended()
	})
	if op.State != store.SizeOpDropped || op.Detail != SizeRunning+": a subsession shares this VM; try again after it ends to avoid stopping it" {
		t.Fatalf("the operation ended as %+v, want dropped for the subsession", op)
	}
	if limit, _ := sr.MemoryLimit(ctx, cid); limit != 4<<30 || containerState(e.container(t, host)) != "running" || e.memorySaved(host) != 0 {
		t.Fatalf("limit %d, container %s; want the VM running untouched at mem-4", limit, containerState(e.container(t, host)))
	}
	waitFor(t, "the standing claim kept and the restart's given up", func() bool {
		return e.sizeClaim(cid) == uint64(standing) && !e.sched.sizeReserved(cid, 0)
	})
	if slot, err := e.db.GetHelperSlot(ctx, helper); err != nil || slot.Host != host || slot.State != store.HelperStarting {
		t.Fatalf("the subsession's place = %+v, %v; want it kept", slot, err)
	}
	if now, err := e.db.HeldSizeOp(ctx, host); err != nil || now.ID != held.ID {
		t.Fatalf("the size the session holds = %+v, %v; want mem-4 still", now, err)
	}
	waitFor(t, "the one prompt", func() bool { return len(c.messagesOf(host)) == 1 })
	if msg := c.messagesOf(host)[0]; !strings.Contains(msg, "a subsession shares this VM; try again after it ends to avoid stopping it. Nothing stopped: it keeps mem-4.") {
		t.Fatalf("the prompt = %q", msg)
	}
}
