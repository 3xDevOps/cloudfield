package scheduler

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// A session whose row names a worker, or says that no machine holds its
// VM, is given no sandbox by this server, which has no sessions on
// workers switched on: the start is refused before the runtime is asked.
func TestASessionOnWorkersGetsNoSandboxOfThisServer(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	creates := func() int {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		return e.rt.seq
	}
	before := creates()
	for _, machine := range []string{"worker-a", "workers:none"} {
		run := &domain.Run{ID: "run-0000000001", Machine: machine}
		_, err := e.sched.startRunContainer(t.Context(), nil, run, nil, nil, harness.Profile{}, nil, nil, nil)
		if err == nil || !strings.Contains(err.Error(), machine) {
			t.Fatalf("start of a session on %q: %v; want a refusal that names the machine", machine, err)
		}
	}
	if made := creates() - before; made != 0 {
		t.Fatalf("the runtime made %d sandboxes for sessions on workers; want none", made)
	}
}

// fakeWorkerSessions takes every session it is asked about when machine
// is set, and keeps the sessions it was asked about, as the scheduler
// holds them.
type fakeWorkerSessions struct {
	machine string
	err     error

	mu    sync.Mutex
	asked []*domain.Run
}

func (f *fakeWorkerSessions) Session(_ context.Context, run *domain.Run) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, run)
	return f.machine, f.err
}

func (f *fakeWorkerSessions) askedOf() []*domain.Run {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*domain.Run(nil), f.asked...)
}

// A session the workers take at its first start is handed to the runtime,
// which reaches it on its machine, with the machine the workers named.
func TestASessionTheWorkersTakeIsStartedThroughTheRuntime(t *testing.T) {
	t.Parallel()
	workers := &fakeWorkerSessions{machine: "workers:none"}
	e := newTestEnv(t, func(c *Config) { c.WorkerSessions = workers })
	run, c := e.launchFake(t, "on a worker")
	asked := workers.askedOf()
	if len(asked) != 1 || asked[0].ID != run.ID {
		t.Fatalf("the workers were asked about %d sessions; want session %s once", len(asked), run.ID)
	}
	if c.spec.CreationKey != string(run.ID) {
		t.Fatalf("the runtime made a sandbox for %q; want session %s", c.spec.CreationKey, run.ID)
	}
	if asked[0].Machine != workers.machine {
		t.Fatalf("the scheduler holds the session on machine %q; want %q", asked[0].Machine, workers.machine)
	}
}

// A session the workers fail to take is started nowhere: this server
// makes no sandbox in its place.
func TestASessionTheWorkersFailToTakeIsStartedNowhere(t *testing.T) {
	t.Parallel()
	workers := &fakeWorkerSessions{err: errors.New("no worker serves this team")}
	e := newTestEnv(t, func(c *Config) { c.WorkerSessions = workers })
	_, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "on a worker", "fake", domain.LaunchTUI)
	if err == nil || !strings.Contains(err.Error(), workers.err.Error()) {
		t.Fatalf("Launch: %v; want the workers' own error", err)
	}
	if len(workers.askedOf()) != 1 {
		t.Fatalf("the workers were asked %d times; want once", len(workers.askedOf()))
	}
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	if e.rt.seq != 0 {
		t.Fatalf("the runtime made %d sandboxes for a session the workers did not take; want none", e.rt.seq)
	}
}

// With workers switched on, a row that names a machine is still refused
// unless the workers say the session is theirs, and they are never asked
// about a helper or a spare.
func TestOnlyASessionTheWorkersNameIsLetThrough(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		workers *fakeWorkerSessions
		entry   *supervised
		spare   bool
		asked   int
	}{
		"a joined machine's session": {workers: &fakeWorkerSessions{}, entry: &supervised{}, asked: 1},
		"a helper":                   {workers: &fakeWorkerSessions{machine: "worker-a"}, entry: &supervised{helper: &helperSandbox{}}},
		"a spare":                    {workers: &fakeWorkerSessions{machine: "worker-a"}, entry: &supervised{}, spare: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, func(c *Config) { c.WorkerSessions = tc.workers })
			run := &domain.Run{ID: "run-0000000001", Machine: "host-a", Spare: tc.spare}
			_, err := e.sched.startRunContainer(t.Context(), tc.entry, run, nil, nil, harness.Profile{}, nil, nil, nil)
			if err == nil || !strings.Contains(err.Error(), `"host-a"`) {
				t.Fatalf("start: %v; want a refusal that names the machine", err)
			}
			if asked := len(tc.workers.askedOf()); asked != tc.asked {
				t.Fatalf("the workers were asked %d times; want %d", asked, tc.asked)
			}
			e.rt.mu.Lock()
			defer e.rt.mu.Unlock()
			if e.rt.seq != 0 {
				t.Fatalf("the runtime made %d sandboxes; want none", e.rt.seq)
			}
		})
	}
}

// layoutFake is the fake runtime as one that keeps the layout of each
// sandbox it made on another machine.
type layoutFake struct{ *fakeRuntime }

func (layoutFake) Layout(id runtime.ID) (string, bool) { return "layout of " + string(id), true }

// The layout the runtime keeps of a worker session's sandbox is written
// with the session's own record, and a session of this server has none.
func TestAWorkerSessionKeepsTheLayoutItWasCreatedFrom(t *testing.T) {
	t.Parallel()
	for name, workers := range map[string]*fakeWorkerSessions{
		"on workers":     {machine: "workers:none"},
		"on this server": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, func(c *Config) {
				c.WorkerSessions = workers
				c.Runtime = layoutFake{c.Runtime.(*fakeRuntime)}
			})
			run, c := e.launchFake(t, "keep the layout")
			sc, err := e.sched.readSidecar(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := ""
			if workers.machine != "" {
				want = "layout of " + string(c.id)
			}
			if sc.WorkerLayout != want {
				t.Fatalf("the session's record keeps the layout %q; want %q", sc.WorkerLayout, want)
			}
		})
	}
}
