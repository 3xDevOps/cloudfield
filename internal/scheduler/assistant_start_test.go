package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// execPipeRuntime is the fake runtime with every StartExecPipe answered by
// start.
type execPipeRuntime struct {
	recoverRuntime
	start func(runtime.ID, runtime.ExecSpec) (runtime.ManagedExec, error)
}

type assistantWorkers struct {
	*fakeWorkerSessions
	started runtime.Spec
	removed runtime.ID
	refuse  error
}

func (*assistantWorkers) WorkerAssistantsEnabled() bool { return true }

func (w *assistantWorkers) StartWorkerAssistant(_ context.Context, _ domain.MemberID, spec runtime.Spec) (runtime.ID, error) {
	w.started = spec
	if w.refuse != nil {
		return "", w.refuse
	}
	return "remote-assistant", nil
}

func (w *assistantWorkers) RemoveWorkerAssistant(_ context.Context, _ domain.MemberID, id runtime.ID) error {
	w.removed = id
	return nil
}

func TestAssistantAttemptUsesOnlyTheIsolatedWorker(t *testing.T) {
	rt := newFakeRuntime()
	workers := &assistantWorkers{fakeWorkerSessions: &fakeWorkerSessions{}}
	refused := errors.New("worker unavailable")
	execErr := errors.New("exec interrupted")
	var reached runtime.ID
	e, _ := newAssistantStartEnv(t, rt, &fakeAssistantEgress{}, func(id runtime.ID, _ runtime.ExecSpec) (runtime.ManagedExec, error) {
		reached = id
		return nil, execErr
	})
	e.sched.cfg.WorkerSessions = workers
	if err := e.sched.PrepareAssistantContainer(t.Context(), e.member.ID); err != nil || workers.started.Name != "" {
		t.Fatalf("prewarm = %v", err)
	}
	start := func() error {
		_, err := e.sched.StartAssistantExec(t.Context(), e.member.ID, "claude", "", runtime.ExecSpec{CreationKey: "worker-assistant"}, nil)
		return err
	}
	workers.refuse = refused
	if err := start(); !errors.Is(err, refused) || reached != "" {
		t.Fatalf("worker refusal = %v, exec in %q", err, reached)
	}
	workers.refuse = nil
	if err := start(); !errors.Is(err, execErr) || reached != "remote-assistant" || workers.removed != reached {
		t.Fatalf("exec = %v, reached %q and removed %q", err, reached, workers.removed)
	}
	if !workers.started.Offline || workers.started.CreationKey != assistantCreationKey(e.member.ID) || workers.started.Env["CODEX_SQLITE_HOME"] != "/tmp" {
		t.Fatal("worker launch did not receive the isolated Assistant plan")
	}
}

func (r execPipeRuntime) StartExecPipe(_ context.Context, id runtime.ID, spec runtime.ExecSpec) (runtime.ManagedExec, error) {
	return r.start(id, spec)
}

// newAssistantStartEnv is a sandboxed assistant over rt, signed in to
// Claude Code.
func newAssistantStartEnv(t *testing.T, rt *fakeRuntime, proxy *fakeAssistantEgress, start func(runtime.ID, runtime.ExecSpec) (runtime.ManagedExec, error)) (*testEnv, string) {
	t.Helper()
	assistantDir := assistantTempDir(t)
	e := newTestEnv(t, func(c *Config) {
		c.Runtime = execPipeRuntime{recoverRuntime: recoverRuntime{fakeRuntime: rt}, start: start}
		c.ServerBinary = fakeServerBinary(t, "current build")
		c.AssistantDir = assistantDir
		c.AssistantSandbox = true
		c.AssistantEgress = proxy
		_, c.AssistantIssuer = newFakeIssuer(t)
	})
	withCoordination(t, e)
	writeHomeFile(t, AssistantHomeDir(assistantDir, e.member.ID), ".claude/.credentials.json", `{"claudeAiOauth":{"accessToken":"synthetic","refreshToken":"alice~0"}}`)
	if err := e.sched.markAssistantSignIn(e.member.ID, "claude"); err != nil {
		t.Fatal(err)
	}
	return e, assistantDir
}

// TestAssistantStartLeftoverIsRemovedAtTheNextServerStart: a container a
// failed start could not destroy stays recorded, and the next server's
// recovery destroys that container and no other.
func TestAssistantStartLeftoverIsRemovedAtTheNextServerStart(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime()
	unavailable := errors.New("docker: daemon unavailable")
	e, assistantDir := newAssistantStartEnv(t, rt, &fakeAssistantEgress{}, func(runtime.ID, runtime.ExecSpec) (runtime.ManagedExec, error) {
		rt.mu.Lock()
		rt.destroyErr = unavailable
		rt.mu.Unlock()
		return nil, errors.New("exec: adapter missing")
	})
	other, err := rt.Create(t.Context(), runtime.Spec{Name: "unrelated", Image: "busybox", Command: assistantIdle, CreationKey: "terminal:someone-else"})
	if err != nil {
		t.Fatal(err)
	}
	if err = rt.Start(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	if _, err = e.sched.StartAssistantExec(t.Context(), e.member.ID, "claude", "", runtime.ExecSpec{CreationKey: "assistant-test"}, nil); !errors.Is(err, unavailable) {
		t.Fatalf("start = %v, want the failed destroy reported", err)
	}
	cid, err := rt.FindByCreationKey(t.Context(), assistantCreationKey(e.member.ID))
	if err != nil {
		t.Fatalf("the container the failed destroy kept: %v", err)
	}
	record := assistantStartRecord(assistantDir, e.member.ID)
	if got, readErr := os.ReadFile(record); readErr != nil || string(got) != string(cid) {
		t.Fatalf("start record = %q, %v; want %s", got, readErr, cid)
	}

	rt.mu.Lock()
	rt.destroyErr = nil
	rt.mu.Unlock()
	next := e.newScheduler(t, e.cfg.Runtime, newFakePTY())
	if err = next.ReleaseReadyAssistantContainers(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err = rt.get(cid); err == nil {
		t.Errorf("the recorded container %s still exists", cid)
	}
	if _, err = rt.get(other); err != nil {
		t.Errorf("the unrelated container %s is gone: %v", other, err)
	}
	if _, err = os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the start record stays after its container went: %v", err)
	}
}

// TestAssistantStartsForOneMemberRunOneAtATime: a second start waits until
// the first, failing in its exec, has destroyed its container and closed
// its listener.
func TestAssistantStartsForOneMemberRunOneAtATime(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime()
	proxy := &fakeAssistantEgress{}
	entered := make(chan runtime.ID, 2)
	release := make(chan struct{})
	var (
		mu         sync.Mutex
		calls      int
		firstID    runtime.ID
		firstGone  bool
		openAtNext int
	)
	e, _ := newAssistantStartEnv(t, rt, proxy, func(id runtime.ID, _ runtime.ExecSpec) (runtime.ManagedExec, error) {
		mu.Lock()
		calls++
		n := calls
		if n == 1 {
			firstID = id
		} else {
			_, err := rt.get(firstID)
			firstGone = err != nil
			proxy.mu.Lock()
			openAtNext = proxy.open
			proxy.mu.Unlock()
		}
		mu.Unlock()
		entered <- id
		if n == 1 {
			<-release
		}
		return nil, errors.New("exec: adapter missing")
	})
	unblock := sync.OnceFunc(func() { close(release) })
	// A failing test must not leave the lock held for the scheduler's Close.
	t.Cleanup(unblock)
	start := func() chan error {
		done := make(chan error, 1)
		go func() {
			_, err := e.sched.StartAssistantExec(context.Background(), e.member.ID, "claude", "", runtime.ExecSpec{CreationKey: "assistant-test"}, nil)
			done <- err
		}()
		return done
	}
	first := start()
	held := <-entered
	second := start()
	// Long enough for the second start to reach its exec were it not waiting.
	time.Sleep(200 * time.Millisecond)
	select {
	case id := <-entered:
		t.Fatalf("a second start reached its exec in %s while the first held %s", id, held)
	case err := <-second:
		t.Fatalf("a second start returned %v while the first held %s", err, held)
	default:
	}
	proxy.mu.Lock()
	served, open := len(proxy.served), proxy.open
	proxy.mu.Unlock()
	if served != 1 || open != 1 {
		t.Fatalf("served %d, %d open while the first start held its listener; want 1 and 1", served, open)
	}
	if _, err := rt.get(held); err != nil {
		t.Fatalf("the first start's container went while it ran: %v", err)
	}
	unblock()
	if err := <-first; err == nil {
		t.Fatal("the first start succeeded with an exec that cannot start")
	}
	next := <-entered
	if err := <-second; err == nil {
		t.Fatal("the second start succeeded with an exec that cannot start")
	}
	mu.Lock()
	defer mu.Unlock()
	if next == held || !firstGone || openAtNext != 1 {
		t.Fatalf("the second exec ran in %s (first %s, gone %v) with %d listeners open; want a new container after the first's cleanup, beside one listener", next, held, firstGone, openAtNext)
	}
}

// TestAssistantCodexStartRunsOnTheModelItIsGiven: CODEX_CONFIG and the
// catalog the start writes name the model the caller passes, whatever the
// member's settings hold, and Codex's default when it passes none. With the
// sandbox off a start passes no CODEX_CONFIG and leaves Codex no sandbox
// settings in /etc/codex.
func TestAssistantCodexStartRunsOnTheModelItIsGiven(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime()
	var (
		mu      sync.Mutex
		configs []string
	)
	e, assistantDir := newAssistantStartEnv(t, rt, &fakeAssistantEgress{}, func(_ runtime.ID, spec runtime.ExecSpec) (runtime.ManagedExec, error) {
		mu.Lock()
		defer mu.Unlock()
		for _, kv := range spec.Env {
			if config, ok := strings.CutPrefix(kv, "CODEX_CONFIG="); ok {
				configs = append(configs, config)
			}
		}
		return nil, errors.New("exec: stop after the config")
	})
	member := e.member.ID
	writeHomeFile(t, AssistantHomeDir(assistantDir, member), ".codex/auth.json", `{"auth_mode":"chatgpt","tokens":{"access_token":"`+codexToken("acct-alice")+`","refresh_token":"acct-alice~0"}}`)
	if err := e.sched.markAssistantSignIn(member, "codex"); err != nil {
		t.Fatal(err)
	}
	profile, _ := harness.Lookup("codex")
	if err := e.sched.installAssistant(t.Context(), member, profile, nil); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(AssistantInstallDir(assistantDir, member, "codex"), "node_modules", "@openai", "codex-linux-x64", "vendor", "x86_64-unknown-linux-musl", "bin", "codex")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	catalog := map[string]any{"models": []any{codexEntry("gpt-5.5"), codexEntry("gpt-6.1-sol"), codexEntry(codexDefaultModel)}}
	if err := os.Rename(fakeCodexBinary(t, catalog), bin); err != nil {
		t.Fatal(err)
	}
	if err := e.db.PutAssistantSettings(t.Context(), member, store.AssistantSettings{Model: "gpt-6.1-sol", ModelAgent: "codex"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ model, want string }{{"gpt-5.5", "gpt-5.5"}, {"", codexDefaultModel}} {
		if _, err := e.sched.StartAssistantExec(t.Context(), member, "codex", tc.model, runtime.ExecSpec{CreationKey: "assistant-test"}, nil); err == nil {
			t.Fatal("the start succeeded with an exec that cannot start")
		}
		mu.Lock()
		if len(configs) == 0 {
			mu.Unlock()
			t.Fatalf("model %q: the exec ran without CODEX_CONFIG", tc.model)
		}
		raw := configs[len(configs)-1]
		configs = nil
		mu.Unlock()
		var cfg struct {
			Model string `json:"model"`
		}
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Model != tc.want {
			t.Errorf("model %q: CODEX_CONFIG model %q, want %q", tc.model, cfg.Model, tc.want)
		}
		written, err := os.ReadFile(filepath.Join(assistantPolicyDir(assistantDir, member, codexPolicyPath), codexCatalogFile))
		if err != nil {
			t.Fatal(err)
		}
		var entries struct {
			Models []struct {
				Slug string `json:"slug"`
			} `json:"models"`
		}
		if err = json.Unmarshal(written, &entries); err != nil || len(entries.Models) != 1 || entries.Models[0].Slug != tc.want {
			t.Errorf("model %q: catalog %s (%v), want only %q", tc.model, written, err, tc.want)
		}
	}
	policy := assistantPolicyDir(assistantDir, member, codexPolicyPath)
	for _, name := range []string{codexSystemConfigFile, codexRequirementsFile} {
		if _, err := os.Stat(filepath.Join(policy, name)); err != nil {
			t.Errorf("the sandboxed start wrote no %s: %v", name, err)
		}
	}
	e.sched.cfg.AssistantSandbox = false
	if _, err := e.sched.StartAssistantExec(t.Context(), member, "codex", "", runtime.ExecSpec{CreationKey: "assistant-test"}, nil); err == nil {
		t.Fatal("the start succeeded with an exec that cannot start")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(configs) > 0 {
		t.Errorf("with the sandbox off the exec ran with CODEX_CONFIG %s", configs)
	}
	for _, name := range []string{codexSystemConfigFile, codexRequirementsFile} {
		if _, err := os.Stat(filepath.Join(policy, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("with the sandbox off %s is still in /etc/codex: %v", name, err)
		}
	}
}
