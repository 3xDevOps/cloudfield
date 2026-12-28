package scheduler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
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

// placedWorkers is fakeWorkerSessions that also answers where a session
// is, and counts nothing as asked by it.
type placedWorkers struct {
	*fakeWorkerSessions
	worker     string
	generation int64
	err        error
}

func (p placedWorkers) Placed(context.Context, domain.RunID) (string, int64, error) {
	return p.worker, p.generation, p.err
}

// layoutRT is the Enhanced test runtime, VM-shaped, that keeps a layout
// for each sandbox it made.
type layoutRT struct {
	vmACPRuntime
	layout string
}

func (r layoutRT) Layout(runtime.ID) (string, bool) { return r.layout, r.layout != "" }

func newReplacingEnv(t *testing.T, layout string, workers WorkerSessions) *testEnv {
	t.Helper()
	e, _ := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")), func(cfg *Config) {
		cfg.Runtime = layoutRT{vmACPRuntime{cfg.Runtime.(*acpRuntime)}, layout}
		cfg.WorkerSessions = workers
	})
	withCoordination(t, e)
	return e
}

func (e *testEnv) launchCodex(t *testing.T) *domain.Run {
	t.Helper()
	run, err := e.sched.LaunchWithOptions(domain.WithInPerson(t.Context()), e.ws.ID, e.member.ID, e.member.ID, "say pong", "codex", domain.LaunchACP, domain.LaunchOptions{})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	e.opened(t, run.ID)
	return run
}

// handed keeps what a preparation gave its caller.
type handed struct {
	err     error
	specs   []runtime.Spec
	layouts []string
}

func (h *handed) take(_ context.Context, spec runtime.Spec, layout string) error {
	h.specs, h.layouts = append(h.specs, spec), append(h.layouts, layout)
	return h.err
}

// The sandbox prepared in place of a worker session's is built from the
// session's row and record as its start built it: the same image, user,
// ceilings, command, environment and mounts, with the layout the record
// keeps. Nothing is created, written or asked of the workers for it.
func TestAReplacementIsPreparedAsTheSessionWasStarted(t *testing.T) {
	t.Parallel()
	workers := &fakeWorkerSessions{machine: "worker-a"}
	e := newReplacingEnv(t, "layout-1", placedWorkers{fakeWorkerSessions: workers, worker: "worker-a", generation: 1})
	run := e.launchCodex(t)
	created := e.rt.byName(string(run.ID)).spec
	record := func() string {
		t.Helper()
		sc, err := e.sched.readSidecar(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		// What a start writes of its sandbox. The rest follows the agent,
		// which works on while the test runs.
		return fmt.Sprintf("%s %s %s %s %s %s %s %v %s %v", sc.ContainerID, sc.WorkerLayout, sc.BridgeDigest, sc.BridgePath, sc.CoordDir,
			sc.RunUser, sc.Home, sc.Scoped, sc.LoginMember, sc.Starting)
	}
	before, asked := record(), len(workers.askedOf())
	e.rt.mu.Lock()
	creates := e.rt.seq
	e.rt.mu.Unlock()
	var got handed
	for range 2 {
		if err := e.sched.PrepareWorkerReplacement(t.Context(), run.ID, 1, 2, got.take); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"layout-1", "layout-1"}; !slices.Equal(got.layouts, want) {
		t.Fatalf("handed the layouts %v; want %v", got.layouts, want)
	}
	for i, spec := range got.specs {
		if spec.Image != created.Image || spec.User != created.User || spec.CPULimit != created.CPULimit || spec.MemoryLimitBytes != created.MemoryLimitBytes ||
			spec.PidsLimit != created.PidsLimit || spec.Sudo != created.Sudo || spec.NestedDocker != created.NestedDocker || spec.SetupScript != created.SetupScript ||
			spec.WorktreeMountPath != created.WorktreeMountPath || spec.CreationKey != created.CreationKey || !slices.Equal(spec.Command, created.Command) {
			t.Errorf("prepare %d: the sandbox differs from the one the start made:\n%+v\n%+v", i, spec, created)
		}
		if !slices.Equal(spec.Mounts, created.Mounts) {
			t.Errorf("prepare %d: mounts %+v; want the start's %+v", i, spec.Mounts, created.Mounts)
		}
		if !maps.Equal(spec.Env, created.Env) {
			t.Errorf("prepare %d: the environment differs from the start's", i)
		}
	}
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	if e.rt.seq != creates {
		t.Errorf("preparing made %d sandboxes", e.rt.seq-creates)
	}
	if after := record(); after != before {
		t.Errorf("preparing changed the session's record:\n%s\n%s", before, after)
	}
	if now := len(workers.askedOf()); now != asked {
		t.Errorf("preparing asked the workers to take the session %d times; it may make a row theirs", now-asked)
	}
}

// Nothing is built or handed over for a session with no layout in its
// record, one no worker holds now, one whose sandbox is not of the
// generation it is replaced from, a generation that is not after that
// one, a session that is not on workers, another kind of session, or
// where the workers cannot say where a session is. What the caller
// refuses is the error.
func TestAReplacementIsRefusedWithoutMatchingEvidence(t *testing.T) {
	t.Parallel()
	on := func() *fakeWorkerSessions { return &fakeWorkerSessions{machine: "worker-a"} }
	for name, tc := range map[string]struct {
		layout     string
		workers    func() (WorkerSessions, *fakeWorkerSessions)
		generation int64
		claude     bool
		want       string
	}{
		"no layout kept": {"", func() (WorkerSessions, *fakeWorkerSessions) {
			w := on()
			return placedWorkers{fakeWorkerSessions: w, worker: "worker-a", generation: 1}, w
		}, 2, false, "keeps no layout"},
		"no worker holds it": {"layout-1", func() (WorkerSessions, *fakeWorkerSessions) {
			w := on()
			return placedWorkers{fakeWorkerSessions: w, generation: 1}, w
		}, 2, false, "no worker holds one now"},
		"a source that is not the sandbox it has": {"layout-1", func() (WorkerSessions, *fakeWorkerSessions) {
			w := on()
			return placedWorkers{fakeWorkerSessions: w, worker: "worker-a", generation: 2}, w
		}, 3, false, "not the generation 1 it is replaced from"},
		"its source's own generation": {"layout-1", func() (WorkerSessions, *fakeWorkerSessions) {
			w := on()
			return placedWorkers{fakeWorkerSessions: w, worker: "worker-a", generation: 1}, w
		}, 1, false, "is not after it"},
		"a generation before its source": {"layout-1", func() (WorkerSessions, *fakeWorkerSessions) {
			w := on()
			return placedWorkers{fakeWorkerSessions: w, worker: "worker-a", generation: 1}, w
		}, 0, false, "is not after it"},
		"not on workers": {"layout-1", func() (WorkerSessions, *fakeWorkerSessions) {
			w := &fakeWorkerSessions{}
			return placedWorkers{fakeWorkerSessions: w, err: errors.New("the session is not on workers")}, w
		}, 2, false, "the session is not on workers"},
		"workers that cannot say": {"layout-1", func() (WorkerSessions, *fakeWorkerSessions) {
			w := on()
			return w, w
		}, 2, false, "replaces no sandbox"},
		"another agent": {"layout-1", func() (WorkerSessions, *fakeWorkerSessions) {
			w := on()
			return placedWorkers{fakeWorkerSessions: w, worker: "worker-a", generation: 1}, w
		}, 2, true, "only an Enhanced Codex session"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			seam, fake := tc.workers()
			e := newReplacingEnv(t, tc.layout, seam)
			var run *domain.Run
			if tc.claude {
				run = e.launchClaude(t, "say pong", domain.LaunchOptions{})
				e.opened(t, run.ID)
			} else {
				run = e.launchCodex(t)
			}
			asked := len(fake.askedOf())
			var got handed
			if err := e.sched.PrepareWorkerReplacement(t.Context(), run.ID, 1, tc.generation, got.take); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("prepare = %v; want a refusal that says %q", err, tc.want)
			}
			if len(got.specs) != 0 || len(fake.askedOf()) != asked {
				t.Fatalf("handed %d sandboxes and asked the workers %d more times; want neither", len(got.specs), len(fake.askedOf())-asked)
			}
		})
	}
	t.Run("a caller that refuses", func(t *testing.T) {
		t.Parallel()
		e := newReplacingEnv(t, "layout-1", placedWorkers{fakeWorkerSessions: on(), worker: "worker-a", generation: 1})
		run := e.launchCodex(t)
		got := handed{err: errors.New("would not be laid out as that one was")}
		if err := e.sched.PrepareWorkerReplacement(t.Context(), run.ID, 1, 2, got.take); !errors.Is(err, got.err) {
			t.Fatalf("prepare = %v; want the caller's refusal", err)
		}
	})
}

// A replacement may be prepared for a later generation than the one that
// follows its source, as after an earlier attempt's generation was given
// up: the source it names must still be the sandbox the session has.
func TestAReplacementIsPreparedForALaterGenerationOfTheSameSource(t *testing.T) {
	t.Parallel()
	workers := &fakeWorkerSessions{machine: "worker-a"}
	e := newReplacingEnv(t, "layout-1", placedWorkers{fakeWorkerSessions: workers, worker: "worker-a", generation: 1})
	run := e.launchCodex(t)
	var got handed
	if err := e.sched.PrepareWorkerReplacement(t.Context(), run.ID, 1, 3, got.take); err != nil {
		t.Fatalf("prepare for generation 3 from 1: %v", err)
	}
	if len(got.specs) != 1 || !slices.Equal(got.layouts, []string{"layout-1"}) {
		t.Fatalf("handed %d sandboxes with the layouts %v; want one with the session's", len(got.specs), got.layouts)
	}
	if err := e.sched.PrepareWorkerReplacement(t.Context(), run.ID, 2, 3, got.take); err == nil || len(got.specs) != 1 {
		t.Fatalf("prepare from a generation the session does not have = %v, after %d sandboxes", err, len(got.specs))
	}
}
