//go:build kvm

package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestKVMScopedSessionSeesOnlyItsAgentAndStopsToItsDisks launches a scoped
// session of the mock agent in a real VM over a member home of made-up
// files. In the guest the agent's own login reads as the home's, and
// another agent's login, the SSH key, the gh login and a dotfile are
// absent, as the session's own user reads them. The home is that user's
// alone, and so is the read-only directory of its GitHub token. A dotfile
// the session writes stays out of the member home. Idle past its stop mark
// the VM is stopped with no memory saved and its token removed, and the
// next prompt boots it from its disks: another boot of the guest, with the
// file the session wrote, a new token and still none of the others. The
// release of its sandbox removes the home.
func TestKVMScopedSessionSeesOnlyItsAgentAndStopsToItsDisks(t *testing.T) {
	tokens := &vmStateTokens{state: func() string { return "" }}
	e, _, _ := kvmEnhancedSession(t, func(cfg *Config) {
		// The mock stands in for an agent that resumes its conversation.
		cfg.ScopedSessions, cfg.sleepAnyAgent, cfg.RepositoryTokens = true, true, tokens
		cfg.VMSleepAfter, cfg.VMUnloadAfter = 2*time.Second, 5*time.Second
	})
	vms := e.cfg.Runtime.(runtime.SaveRuntime)
	homePath, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	const own = "made-up claude login\n"
	absent := []string{".codex/auth.json", ".ssh/id_ed25519", ".config/gh/hosts.yml", ".bashrc"}
	for rel, content := range map[string]string{
		".claude/.credentials.json": own, ".codex/auth.json": "made-up codex login\n", ".ssh/id_ed25519": "made-up key\n",
		".config/gh/hosts.yml": "made-up gh login\n", ".bashrc": "made-up dotfile\n",
	} {
		full := filepath.Join(homePath, rel)
		if err = os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.ws.Origin = "https://github.com/example/alpha.git"
	if err = e.db.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatal(err)
	}
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatalf("launch over the made-up home: %v", err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	cid := runtime.ID(sc.ContainerID)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = e.cfg.Runtime.Destroy(ctx, cid)
	})
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sched.mu.Lock()
	home, user := e.sched.runs[run.ID].home, e.sched.runs[run.ID].runUser
	e.sched.mu.Unlock()

	guest := func(script string) string {
		t.Helper()
		release, holdErr := e.sched.HoldRunAwake(t.Context(), run.ID)
		if holdErr != nil {
			t.Fatalf("hold the session awake: %v", holdErr)
		}
		defer release()
		code, stdout, stderr, execErr := e.cfg.Runtime.Exec(t.Context(), cid, []string{"/bin/sh", "-c", "cd " + home + " && " + script}, "")
		if execErr != nil || code != 0 {
			t.Fatalf("%s in the guest: exit %d, %v: %s", script, code, execErr, stderr)
		}
		return stdout
	}
	seen := func(paths []string) string {
		t.Helper()
		return strings.TrimSpace(guest("for f in " + strings.Join(paths, " ") + `; do [ ! -e "$f" ] && [ ! -L "$f" ] || echo "$f"; done`))
	}
	// Every command below runs as the session's own user, as the agent does.
	if got := strings.Join(strings.Fields(guest("id -u; id -g")), ":"); got != user {
		t.Fatalf("commands in the guest run as %s, want the session's user %s", got, user)
	}
	if got := guest("cat .claude/.credentials.json"); got != own {
		t.Fatalf("the agent's own login reads %q to the session's user, want the home's", got)
	}
	if got := strings.TrimSpace(guest("stat -c '%u:%g %a' .")); got != user+" 700" {
		t.Fatalf("the session's home is %q, want %s 700", got, user)
	}
	token := func() string {
		t.Helper()
		owners := strings.Fields(guest("stat -c '%u:%g' " + repositoryTokenMount + " " + repositoryTokenMount + "/" + ghHosts + " " + repositoryTokenMount + "/" + gitCredentials))
		if !slices.Equal(owners, []string{user, user, user}) {
			t.Fatalf("the token directory and its files belong to %v, want %s", owners, user)
		}
		if out := strings.TrimSpace(guest("touch " + repositoryTokenMount + "/x 2>/dev/null && echo written; exit 0")); out != "" {
			t.Fatal("the session's user wrote its token directory")
		}
		return guest("cat " + repositoryTokenMount + "/" + gitCredentials)
	}
	first := token()
	if !strings.Contains(first, "made-up-token-") {
		t.Fatalf("the session's git credential reads %q", first)
	}
	if got := seen(absent); got != "" {
		t.Fatalf("the session sees %q of the member home", got)
	}
	boot := guest("cat /proc/sys/kernel/random/boot_id")
	guest("echo from-the-session > .bashrc && echo from-the-session > .written-in-the-session")
	if data, readErr := os.ReadFile(filepath.Join(homePath, ".bashrc")); readErr != nil || string(data) != "made-up dotfile\n" {
		t.Fatalf("the member's ~/.bashrc reads %q, %v after the session wrote its own", data, readErr)
	}
	if _, statErr := os.Lstat(filepath.Join(homePath, ".written-in-the-session")); !os.IsNotExist(statErr) {
		t.Fatalf("a dotfile the session wrote is in the member home: %v", statErr)
	}

	e.sleepRun(t, run.ID)
	waitFor(t, "the idle VM stopped at its mark", func() bool {
		e.sched.sleepIdle(t.Context())
		state := e.sched.Sleep(run.ID)
		info, inspectErr := e.cfg.Runtime.Inspect(t.Context(), cid)
		return state.AsleepSince != nil && !state.InMemory && inspectErr == nil && info.Exited
	})
	if saved, savedErr := vms.SavedMemory(t.Context(), cid); savedErr != nil || saved != 0 {
		t.Fatalf("the stopped VM has %d bytes of memory on disk, %v; want none", saved, savedErr)
	}
	waitFor(t, "the stopped VM's token removed", func() bool {
		return len(holders(t, "made-up-token", filepath.Join(e.sched.accountConfigRoot(), string(run.ID)))) == 0
	})
	if _, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after the stop"}, false, nil); err != nil {
		t.Fatalf("a prompt to the stopped session: %v", err)
	}
	waitItems(t, e.sched, run.ID, "a turn after the stop", turnEnded("end_turn", 2))
	if again := guest("cat /proc/sys/kernel/random/boot_id"); again == boot {
		t.Fatal("the session woke in the boot it was stopped in; want a start from its disks")
	}
	if got := guest("cat .written-in-the-session .bashrc"); got != "from-the-session\nfrom-the-session\n" {
		t.Fatalf("after the start from its disks the session's own files read %q", got)
	}
	if got := seen(absent[:3]); got != "" {
		t.Fatalf("after the start from its disks the session sees %q of the member home", got)
	}
	if got := guest("cat .claude/.credentials.json"); got != own {
		t.Fatalf("after the start from its disks the agent's own login reads %q", got)
	}
	if again := token(); again == first || !strings.Contains(again, "made-up-token-") {
		t.Fatalf("after the start from its disks the git credential reads %q, was %q; want a new token", again, first)
	}

	// The home is the session's alone on the host too, and goes with its sandbox.
	layer := filepath.Join(e.sched.scratchRoot(), string(run.ID), "home")
	info, err := os.Stat(layer)
	if err != nil {
		t.Fatal(err)
	}
	if owner := info.Sys().(*syscall.Stat_t); info.Mode().Perm() != 0o700 || strconv.Itoa(int(owner.Uid))+":"+strconv.Itoa(int(owner.Gid)) != user {
		t.Fatalf("the home on the host is %s of %d:%d, want 0700 of %s", info.Mode().Perm(), owner.Uid, owner.Gid, user)
	}
	if _, err = os.Lstat(filepath.Join(layer, ".written-in-the-session")); err != nil {
		t.Fatalf("the file the session wrote is not in its home on the host: %v", err)
	}
	if err = e.sched.Release(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	e.waitReleased(t, run.ID)
	if _, err = os.Lstat(layer); !os.IsNotExist(err) {
		t.Fatalf("the session's home after the release of its sandbox: %v, want it removed", err)
	}
}
