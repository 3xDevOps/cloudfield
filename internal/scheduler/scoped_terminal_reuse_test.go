package scheduler

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// terminalHides is what the home of the terminal container id hides.
func terminalHides(t *testing.T, rt *fakeRuntime, id string) []string {
	t.Helper()
	container, err := rt.get(runtime.ID(id))
	if err != nil {
		t.Fatal(err)
	}
	container.mu.Lock()
	defer container.mu.Unlock()
	for _, m := range container.spec.Mounts {
		if m.Hidden != "" {
			return m.HiddenPaths()
		}
	}
	return nil
}

func shellsIn(rt *fakeRuntime, id string) int {
	n := 0
	for _, call := range rt.execTTYCalls() {
		if string(call.id) == id {
			n++
		}
	}
	return n
}

func registerAgent(t *testing.T, db *store.DB, member domain.MemberID, name, credentialPath string) {
	t.Helper()
	blob, err := json.Marshal(harness.Definition{Name: name, TUIArgs: []string{name}, CredentialPaths: []string{credentialPath}})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.UpsertHarnessDefinition(t.Context(), &store.HarnessDefinition{MemberID: member, Name: name, Definition: blob}); err != nil {
		t.Fatal(err)
	}
}

// A terminal a server without scoped sessions left running shows the whole
// home. The next server, with them on, could not probe it at its start and
// kept it: the next open replaces it, and no shell opens in it.
func TestATerminalKeptAfterAFailedProbeIsReplacedBeforeItOpens(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Runtime = vmFakeRuntime{c.Runtime.(*fakeRuntime)} })
	first, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
	if err != nil {
		t.Fatalf("EnsureTerminal: %v", err)
	}
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	e.cfg.ScopedSessions, e.cfg.VMUnloadAfter = true, time.Hour
	next := e.newScheduler(t, vmFakeRuntime{e.rt}, newFakePTY())
	probeErr := errors.New("test: probe unavailable")
	e.rt.setWaitError(probeErr)
	row, err := e.db.GetTerminal(t.Context(), e.member.ID)
	if err != nil {
		t.Fatalf("GetTerminal: %v", err)
	}
	lock := next.terminalLock(e.member.ID)
	lock.Lock()
	recoverErr := next.recoverTerminalLocked(t.Context(), e.member, row)
	lock.Unlock()
	if !errors.Is(recoverErr, probeErr) {
		t.Fatalf("recovery error = %v, want the probe error", recoverErr)
	}
	if sup := next.lookupTerminal(e.member.ID); sup == nil || string(sup.containerID) != first.ContainerID {
		t.Fatalf("the terminal after the failed probe = %+v, want the first one kept", sup)
	}
	e.rt.setWaitError(nil)
	old, err := e.rt.get(runtime.ID(first.ContainerID))
	if err != nil {
		t.Fatal(err)
	}
	attachedTo := func() int {
		old.mu.Lock()
		defer old.mu.Unlock()
		return len(old.atts)
	}
	attached, shells := attachedTo(), shellsIn(e.rt, first.ContainerID)

	if err = next.EnsureTerminalTab(t.Context(), e.member.ID, "logs", 80, 24); err != nil {
		t.Fatalf("EnsureTerminalTab after the probe recovered: %v", err)
	}
	sup := next.lookupTerminal(e.member.ID)
	if sup == nil || string(sup.containerID) == first.ContainerID {
		t.Fatalf("the open kept the terminal that shows the whole home: %+v", sup)
	}
	if _, getErr := e.rt.get(runtime.ID(first.ContainerID)); getErr == nil {
		t.Error("the terminal that shows the whole home is still there")
	}
	if got := shellsIn(e.rt, first.ContainerID); got != shells {
		t.Errorf("%d shells opened in the terminal that shows the whole home", got-shells)
	}
	if got := attachedTo(); got > attached {
		t.Errorf("%d attaches to the terminal that shows the whole home", got-attached)
	}
	if hidden := terminalHides(t, e.rt, string(sup.containerID)); !slices.Contains(hidden, ".config/gh/hosts.yml") {
		t.Errorf("the new terminal does not hide gh's login: %v", hidden)
	}
}

// A scoped terminal hides the logins known when it was made. Once the
// member registers an agent whose login is elsewhere, the running terminal
// shows that login: the next open replaces it, with the server running on
// and after a restart.
func TestAScopedTerminalMadeBeforeAnAgentWasRegisteredIsReplaced(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) {
		c.Runtime = vmFakeRuntime{c.Runtime.(*fakeRuntime)}
		c.ScopedSessions, c.VMUnloadAfter = true, time.Hour
	})
	first, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
	if err != nil {
		t.Fatalf("EnsureTerminal: %v", err)
	}
	if err = e.sched.EnsureTerminalTab(t.Context(), e.member.ID, "logs", 80, 24); err != nil {
		t.Fatalf("EnsureTerminalTab: %v", err)
	}
	if again, againErr := e.sched.EnsureTerminal(t.Context(), e.member.ID); againErr != nil || again.ContainerID != first.ContainerID {
		t.Fatalf("with no agent registered the open gave %+v, %v; want the same terminal", again, againErr)
	}
	if hidden := terminalHides(t, e.rt, first.ContainerID); slices.Contains(hidden, ".mine/token") {
		t.Fatalf("the first terminal already hides the login: %v", hidden)
	}

	registerAgent(t, e.db, e.member.ID, "mine", "/root/.mine/token")
	shells := shellsIn(e.rt, first.ContainerID)
	if err = e.sched.EnsureTerminalTab(t.Context(), e.member.ID, "build", 80, 24); err != nil {
		t.Fatalf("EnsureTerminalTab after the agent was registered: %v", err)
	}
	second := e.sched.lookupTerminal(e.member.ID)
	if second == nil || string(second.containerID) == first.ContainerID {
		t.Fatalf("the open kept the terminal made before the agent was registered: %+v", second)
	}
	if _, getErr := e.rt.get(runtime.ID(first.ContainerID)); getErr == nil {
		t.Error("the terminal made before the agent was registered is still there")
	}
	if got := shellsIn(e.rt, first.ContainerID); got != shells {
		t.Errorf("%d shells opened in the terminal made before the agent was registered", got-shells)
	}
	if hidden := terminalHides(t, e.rt, string(second.containerID)); !slices.Contains(hidden, ".mine/token") {
		t.Errorf("the new terminal does not hide the registered agent's login: %v", hidden)
	}

	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	registerAgent(t, e.db, e.member.ID, "other", "/root/.other/token")
	next := e.newScheduler(t, vmFakeRuntime{e.rt}, newFakePTY())
	third, err := next.EnsureTerminal(t.Context(), e.member.ID)
	if err != nil {
		t.Fatalf("EnsureTerminal on the next server: %v", err)
	}
	if third.ContainerID == string(second.containerID) {
		t.Fatal("the next server kept the terminal made before the second agent was registered")
	}
	if hidden := terminalHides(t, e.rt, third.ContainerID); !slices.Contains(hidden, ".mine/token") || !slices.Contains(hidden, ".other/token") {
		t.Errorf("the next server's terminal does not hide both registered agents' logins: %v", hidden)
	}
}

// Defining an agent while a scoped terminal runs stops that terminal, its
// tabs with it, before the definition is stored, with no open in between:
// it was made without the agent's login path. A terminal that cannot be
// stopped refuses the definition. A definition whose paths the terminal
// already hides stops nothing, and neither does a server without scoped
// sessions.
func TestDefiningAnAgentStopsTheScopedTerminalMadeBeforeIt(t *testing.T) {
	t.Parallel()
	for name, scoped := range map[string]bool{"scoped sessions": true, "no scoped sessions": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, func(c *Config) {
				c.Runtime = vmFakeRuntime{c.Runtime.(*fakeRuntime)}
				if scoped {
					c.ScopedSessions, c.VMUnloadAfter = true, time.Hour
				}
			})
			live := func(id string) bool {
				container, err := e.rt.get(runtime.ID(id))
				if err != nil {
					return false
				}
				container.mu.Lock()
				defer container.mu.Unlock()
				return container.exit == nil
			}
			tabs := func() int { return len(e.sched.cfg.PTY.ActiveSessions(terminalPrefix(e.member.ID))) }
			first, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
			if err != nil {
				t.Fatalf("EnsureTerminal: %v", err)
			}
			if err = e.sched.EnsureTerminalTab(t.Context(), e.member.ID, "logs", 80, 24); err != nil {
				t.Fatalf("EnsureTerminalTab: %v", err)
			}
			if !live(first.ContainerID) || tabs() != 2 {
				t.Fatalf("before any definition the terminal runs %v with %d shells; want it running with 2", live(first.ContainerID), tabs())
			}
			// define reports whether the definition was stored, and whether
			// the terminal id still ran or any shell was still open then.
			define := func(id, agent, credentialPath string) (stored, shown bool, defineErr error) {
				defineErr = e.sched.DefineAgent(t.Context(), e.member.ID, agent, []string{credentialPath}, func() error {
					stored, shown = true, live(id) || tabs() > 0
					registerAgent(t, e.db, e.member.ID, agent, credentialPath)
					return nil
				})
				return stored, shown, defineErr
			}
			if !scoped {
				if stored, shown, defineErr := define(first.ContainerID, "mine", "/root/.mine/token"); defineErr != nil || !stored || !shown {
					t.Fatalf("without scoped sessions: stored %v, terminal running %v, %v; want the definition stored and the terminal untouched", stored, shown, defineErr)
				}
				return
			}

			e.rt.mu.Lock()
			e.rt.stopErr = errors.New("test: stop is stuck")
			e.rt.mu.Unlock()
			if stored, _, defineErr := define(first.ContainerID, "mine", "/root/.mine/token"); stored || !errors.Is(defineErr, ErrScopedSessions) {
				t.Fatalf("with a terminal that cannot be stopped: stored %v, %v; want a refusal and nothing stored", stored, defineErr)
			}
			e.rt.mu.Lock()
			e.rt.stopErr = nil
			e.rt.mu.Unlock()

			stored, shown, err := define(first.ContainerID, "mine", "/root/.mine/token")
			if err != nil || !stored {
				t.Fatalf("defining the agent: stored %v, %v", stored, err)
			}
			if shown {
				t.Fatal("the definition was stored while the terminal made before it still ran or had a shell open")
			}
			second, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
			if err != nil {
				t.Fatalf("EnsureTerminal after the definition: %v", err)
			}
			if hidden := terminalHides(t, e.rt, second.ContainerID); !slices.Contains(hidden, ".mine/token") {
				t.Fatalf("the terminal opened after the definition does not hide the agent's login: %v", hidden)
			}
			if stored, shown, err = define(second.ContainerID, "mine", "/root/.mine/token"); err != nil || !stored || !shown {
				t.Fatalf("defining the agent again with the same path: stored %v, terminal running %v, %v; want it stored and the terminal untouched", stored, shown, err)
			}
		})
	}
}
