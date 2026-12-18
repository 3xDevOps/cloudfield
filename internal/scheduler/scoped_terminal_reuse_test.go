package scheduler

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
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
