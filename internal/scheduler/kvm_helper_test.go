//go:build kvm

package scheduler

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// kvmHelperVMs reaches real session VMs for their helpers, as the server's
// own adapter does.
type kvmHelperVMs struct{ vms *vm.Runtime }

func (h kvmHelperVMs) HelperGuest(ctx context.Context, host domain.RunID) (HelperGuest, error) {
	client, err := h.vms.HelperClient(ctx, host)
	if err != nil {
		return nil, err
	}
	return client, nil
}

func (h kvmHelperVMs) HelperGit(ctx context.Context, host domain.RunID) (HelperGit, error) {
	git, err := h.vms.Git(ctx, host)
	if err != nil {
		return nil, err
	}
	return git, nil
}

func (h kvmHelperVMs) HelperValues(host domain.RunID, env, secret []string) error {
	return h.vms.HelperValues(host, env, secret)
}
func (h kvmHelperVMs) HostFrozen(host domain.RunID) (bool, error) { return h.vms.HostFrozen(host) }

func (h kvmHelperVMs) HelperAddress(ctx context.Context, host, run domain.RunID) (netip.Addr, error) {
	return h.vms.HelperAddress(ctx, host, run)
}

func (h kvmHelperVMs) LinkHelperSockets(host domain.RunID, links map[uint32]string) error {
	return h.vms.LinkHelperSockets(host, links)
}

func (h kvmHelperVMs) UnlinkHelperSockets(host domain.RunID, ports []uint32) {
	h.vms.UnlinkHelperSockets(host, ports)
}

func (h kvmHelperVMs) HelperID(host domain.RunID, ref guest.HelperRef) runtime.ID {
	return vm.HelperID(host, ref)
}

func (h kvmHelperVMs) HelperEnvKept(id runtime.ID) (bool, error) { return h.vms.HelperEnvKept(id) }

func (h kvmHelperVMs) ForgetHelper(id runtime.ID) error { return h.vms.ForgetHelper(id) }

func (h kvmHelperVMs) HelperUser(ctx context.Context, host domain.RunID) (int, int, error) {
	return h.vms.HelperUser(ctx, host)
}

func (h kvmHelperVMs) HelperSockets(mounts []runtime.Mount, ports []uint32) ([]guest.Socket, map[uint32]string, error) {
	return h.vms.HelperSockets(mounts, ports)
}

func (h kvmHelperVMs) StartHelperMain(ctx context.Context, id runtime.ID, spec runtime.ExecSpec, secret []string) error {
	return h.vms.StartHelperMain(ctx, id, spec, secret)
}

// answeringCoordinator gives each session directory a socket under the
// coordination socket's name that answers a line with the run it is of.
type answeringCoordinator struct {
	*fakeCoordinator
	t *testing.T
}

func (c answeringCoordinator) Provision(ctx context.Context, run domain.RunID, files map[string][]byte) (string, error) {
	dir, err := c.fakeCoordinator.Provision(ctx, run, files)
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, coordtransport.SocketName)
	if _, statErr := os.Stat(p); statErr == nil {
		return dir, nil
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: p, Net: "unix"})
	if err != nil {
		return "", err
	}
	ln.SetUnlinkOnClose(false)
	if err = os.Chmod(p, 0o666); err != nil {
		return "", err
	}
	c.t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				if _, readErr := bufio.NewReader(conn).ReadString('\n'); readErr == nil {
					_, _ = conn.Write([]byte(string(run) + " answered\n"))
				}
			}()
		}
	}()
	return dir, nil
}

// WriteCoAuthors keeps the list as a file of the run's directory too, as
// the coordination service does.
func (c answeringCoordinator) WriteCoAuthors(run domain.RunID, trailers []string) error {
	if err := c.fakeCoordinator.WriteCoAuthors(run, trailers); err != nil {
		return err
	}
	var list []byte
	if len(trailers) > 0 {
		list = []byte(strings.Join(trailers, "\n") + "\n")
	}
	return c.WriteFiles(run, map[string][]byte{"co-authors": list})
}

// kvmCheckouts is the git engine the VM runtime asks for checkout disks,
// which is made after the runtime, as on a server.
type kvmCheckouts struct{ *gitengine.Engine }

// kvmHelperImage has git and bash: a helper's work is committed in its
// tree by a process of the helper.
const kvmHelperImage = "docker.io/library/buildpack-deps:bookworm-scm"

func kvmHostGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@localhost"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// kvmPublished checks that the workspace's repository has run's branch at
// head, the commit a park left in its session's checkout.
func kvmPublished(t *testing.T, e *testEnv, run *domain.Run, head string) {
	t.Helper()
	repo, err := e.cfg.Git.(*gitengine.Engine).InitWorkspaceRepo(t.Context(), e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+run.Branch).Output()
	if got := strings.TrimSpace(string(out)); err != nil || got != head {
		t.Errorf("the workspace's repository has the subsession's branch at %q (%v), want the parked commit %s", got, err, head)
	}
}

// kvmGitEnv is kvmEnhancedEnv with the git engine a server gives the
// scheduler, whose checkouts are VM disks of their own, an image with git,
// and a workspace repository of one commit.
func kvmGitEnv(t *testing.T, vmMutate func(*vm.Config), mutate func(*Config)) (*testEnv, *vm.Runtime) {
	t.Helper()
	repos, disks := t.TempDir(), &kvmCheckouts{}
	var images gitengine.VMDisks
	e, vms := kvmEnhancedEnv(t, func(c *vm.Config) {
		c.CheckoutDisks, images = disks, c.Images.(gitengine.VMDisks)
		vmMutate(c)
	}, func(cfg *Config) {
		git, err := gitengine.New(gitengine.Config{
			ReposDir: repos, CheckoutsDir: t.TempDir(), Bus: cfg.Bus,
			VM: &gitengine.VM{Disks: images, Guest: cfg.Runtime.(*vm.Runtime).Git},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = git.Close() })
		disks.Engine, cfg.Git, cfg.StandardImage = git, git, kvmHelperImage
		// TestMain keeps the tests off the host's procfs, which the boot
		// for an end reads for the host's memory.
		cfg.hostMemory = func() (total, available uint64, err error) { return 32 << 30, 24 << 30, nil }
		mutate(cfg)
	})
	seed := t.TempDir()
	kvmHostGit(t, seed, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(seed, "README"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	kvmHostGit(t, seed, "add", ".")
	kvmHostGit(t, seed, "commit", "--quiet", "-m", "seed")
	repo := filepath.Join(repos, string(e.ws.ID)+".git")
	kvmHostGit(t, repos, "clone", "--quiet", "--bare", seed, repo)
	e.base.mu.Lock()
	e.base.result.Commit = kvmHostGit(t, repo, "rev-parse", "main")
	e.base.mu.Unlock()
	return e, vms
}

// kvmHelperPair launches an Isolated Enhanced session in a real VM and,
// through the scheduler's own placement and start, a subsession beside it.
// It returns once the subsession's first turn ended, which its agent's
// keeper, reached through the guest's call for a helper's socket, carried.
// The scheduler has the git engine and the egress proxy a server gives it:
// the guest runs helpers only beside a session whose checkout is on a disk
// of its own, and an Isolated session starts with egress control. The
// names of the tests are short because each is part of the path of a socket in the test's directory.
func kvmHelperPair(t *testing.T, mutate ...func(*Config)) (e *testEnv, vms *vm.Runtime, parent, child *domain.Run, cid, hid runtime.ID) {
	t.Helper()
	return kvmHelperPairOn(t, func(*vm.Config) {}, mutate...)
}

// kvmHelperPairOn is kvmHelperPair in VMs that vmMutate changed.
func kvmHelperPairOn(t *testing.T, vmMutate func(*vm.Config), mutate ...func(*Config)) (e *testEnv, vms *vm.Runtime, parent, child *domain.Run, cid, hid runtime.ID) {
	t.Helper()
	e, vms = kvmGitEnv(t, func(c *vm.Config) { c.Helpers = true; vmMutate(c) }, func(cfg *Config) {
		cfg.Helpers, cfg.PlaceHelpers, cfg.HelperRoom = kvmHelperVMs{cfg.Runtime.(*vm.Runtime)}, true, 4
		cfg.HelperSlots = cfg.Store.(storetest.Unscoped).DB
		proxy := egress.New(cfg.Runtime.(*vm.Runtime), cfg.Store.(storetest.Unscoped).WithSpares(), cfg.Bus)
		t.Cleanup(func() { _ = proxy.Close() })
		cfg.Egress = proxy
		for _, m := range mutate {
			m(cfg)
		}
	})
	e.sched.UseCoordination(answeringCoordinator{&fakeCoordinator{root: t.TempDir()}, t}, t.TempDir(), false)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	isolated := domain.LaunchOptions{Permission: domain.PermissionIsolated}
	parent, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP, isolated)
	if err != nil {
		t.Fatalf("launch the session: %v", err)
	}
	sc, err := e.sched.readSidecar(parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	cid = runtime.ID(sc.ContainerID)
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
		defer ccancel()
		_ = vms.Destroy(cctx, cid)
	})
	waitItems(t, e.sched, parent.ID, "the session's turn", turnEnded("end_turn", 1))
	if parent, err = e.db.GetRun(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if reason := e.sched.HelperPlacement(ctx, parent, e.member.ID, parent.Account(), "claude", domain.LaunchACP, domain.PermissionIsolated, 4); reason != "" {
		t.Fatalf("the subsession takes a VM of its own: %s", reason)
	}
	isolated.HelperHost = parent.ID
	child, err = e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP, isolated)
	if err != nil {
		t.Fatalf("launch the subsession: %v", err)
	}
	waitItems(t, e.sched, child.ID, "the subsession's turn", turnEnded("end_turn", 1))
	if child, err = e.db.GetRun(ctx, child.ID); err != nil {
		t.Fatal(err)
	}
	if sc, err = e.sched.readSidecar(child.ID); err != nil {
		t.Fatal(err)
	}
	hid = runtime.ID(sc.ContainerID)
	slot := kvmSlot(t, e, child.ID)
	if want := vm.HelperID(parent.ID, guest.HelperRef{Run: string(child.ID), Generation: slot.Generation, Incarnation: slot.Incarnation}); hid != want || slot.State != store.HelperPlaced {
		t.Fatalf("the subsession runs as %s with slot %+v, want helper %s, placed", hid, slot, want)
	}
	if own, findErr := vms.FindByCreationKey(ctx, string(child.ID)); !errors.Is(findErr, runtime.ErrNotFound) {
		t.Fatalf("the subsession has a VM of its own: %s, %v", own, findErr)
	}
	return e, vms, parent, child, cid, hid
}

func kvmSlot(t *testing.T, e *testEnv, run domain.RunID) *store.HelperSlot {
	t.Helper()
	slot, err := e.cfg.HelperSlots.GetHelperSlot(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return slot
}

// kvmRecord says what the checkout record of run holds on the host.
func kvmRecord(run *domain.Run) string {
	entries, err := os.ReadDir(run.Worktree)
	if err != nil {
		return err.Error()
	}
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	return run.Worktree + ": [" + strings.Join(names, " ") + "]"
}

func kvmSh(t *testing.T, rt runtime.Runtime, id runtime.ID, dir, script string) string {
	t.Helper()
	code, out, errOut, err := rt.Exec(t.Context(), id, []string{"/bin/bash", "-c", script}, dir)
	if err != nil || code != 0 {
		t.Fatalf("%q in %s: exit %d, %v: %s", script, id, code, err, errOut)
	}
	return strings.TrimSpace(out)
}

// kvmSocketCall sends a line over the session directory's socket of where
// it runs and prints the answer. The forwarder only stands between bash,
// which opens no unix socket, and that socket.
const kvmSocketCall = coordtransport.BinaryPath + ` egress-forward --listen 127.0.0.1:4000 --socket ` + coordtransport.MountDir + "/" + coordtransport.SocketName + ` >/dev/null 2>&1 &
fwd=$!
sleep 1
exec 3<>/dev/tcp/127.0.0.1/4000 && echo report >&3 && head -n1 <&3
kill $fwd`

// TestKVMHelperEnds starts a subsession as a helper in its session's real
// VM. The helper reaches the host over its own session directory's socket
// and not its session's, has the network its session has, ranks its
// agent behind the agent's commands, and writes a file in its tree. Its end commits that file, parks
// the commit on its branch in the session's checkout, and removes the
// helper; the session then answers a prompt. The checkout record of the
// subsession, which never had a disk, is logged before and after the end.
func TestKVMHelperEnds(t *testing.T) {
	e, vms, parent, child, cid, hid := kvmHelperPair(t)
	if got, want := kvmSh(t, vms, hid, "/", kvmSocketCall), string(child.ID)+" answered"; got != want {
		t.Errorf("the helper's call over its session directory's socket was answered %q, want %q", got, want)
	}
	if got, want := kvmSh(t, vms, cid, "/", kvmSocketCall), string(parent.ID)+" answered"; got != want {
		t.Errorf("the session's call over its session directory's socket was answered %q, want %q", got, want)
	}
	inHelper := kvmEgress(t, e, vms, child.ID, parent.ID, hid, "helper")
	if inSession := kvmEgress(t, e, vms, parent.ID, child.ID, cid, "session"); inHelper != inSession {
		t.Errorf("a name lookup in the helper: %s; in the session: %s; want the same", inHelper, inSession)
	}
	kvmRanks(t, e, child.ID, 2)
	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > made-by-the-helper && git status --short")
	if seen := kvmSh(t, vms, cid, e.cfg.WorktreeMount, "ls"); strings.Contains(seen, "made-by-the-helper") {
		t.Errorf("the session's checkout shows the helper's file before its end: %s", seen)
	}
	t.Logf("checkout record before the end: %s", kvmRecord(child))

	sub := e.subscribe(t)
	if err := e.sched.Kill(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatalf("end the subsession: %v", err)
	}
	t.Logf("checkout record after the end: %s", kvmRecord(child))
	if _, err := os.Stat(child.Worktree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the subsession's checkout record is still there after its end: %v", err)
	}
	slot := kvmSlot(t, e, child.ID)
	if slot.State != store.HelperRemoved || slot.Head == "" {
		t.Fatalf("slot after the end = %+v, want removed with the commit its park left", slot)
	}
	kvmPublished(t, e, child, slot.Head)
	note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
	t.Logf("note on the subsession: %s", note)
	const git = "git -c safe.directory='*' "
	if head := kvmSh(t, vms, cid, e.cfg.WorktreeMount, git+"rev-parse refs/heads/"+child.Branch); head != slot.Head {
		t.Errorf("the session's checkout has the subsession's branch at %s, and the park left %s", head, slot.Head)
	}
	if made := kvmSh(t, vms, cid, e.cfg.WorktreeMount, git+"show "+slot.Head+":made-by-the-helper"); made != "made" {
		t.Errorf("the parked commit holds %q for the helper's file, want it as written", made)
	}
	if got, err := e.db.GetRun(t.Context(), child.ID); err != nil || !got.Status.Terminal() {
		t.Fatalf("subsession = %+v, %v; want ended", got, err)
	}
	if said, ended := kvmTurn(t, e, parent.ID, 2, "after the subsession"); !ended {
		t.Fatalf("the session's turn after its subsession ended did not end: %s", said)
	}
}

// kvmEgress checks the network of the session's VM from id, the session's
// sandbox or a helper in it. A connection that does not go through the
// egress proxy fails. The proxy answers for a host on an Isolated
// session's list without refusing it, whether or not that host can be
// reached from here, and refuses a host that is not on the list, which it
// notes on sender, the run id sends as, and not on other, the run beside
// it in the VM. It returns how a name lookup ended there.
func kvmEgress(t *testing.T, e *testEnv, rt runtime.Runtime, sender, other domain.RunID, id runtime.ID, from string) string {
	t.Helper()
	env, err := e.cfg.Egress.Prepare(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	proxy := strings.Replace(strings.TrimPrefix(env["HTTP_PROXY"], "http://"), ":", "/", 1)
	if direct := kvmSh(t, rt, id, "/", `timeout 10 bash -c 'exec 3<>/dev/tcp/1.1.1.1/443' 2>/dev/null; echo "exit $?"`); direct == "exit 0" {
		t.Errorf("from the %s a connection past the egress proxy was made", from)
	} else {
		t.Logf("from the %s a connection past the egress proxy: %s", from, direct)
	}
	connect := func(host string) string {
		return kvmSh(t, rt, id, "/", `exec 3<>/dev/tcp/`+proxy+` && printf 'CONNECT `+host+`:443 HTTP/1.1\r\nHost: `+host+`:443\r\n\r\n' >&3 && timeout 30 head -n1 <&3`)
	}
	if allowed := connect(egress.AgentHosts[0]); !strings.HasPrefix(allowed, "HTTP/1.1 ") || strings.Contains(allowed, " 403") {
		t.Errorf("from the %s the proxy answered %q for %s, want an answer that does not refuse the host", from, allowed, egress.AgentHosts[0])
	}
	sub := e.subscribe(t)
	refused := from + ".example.org"
	if answer := connect(refused); !strings.Contains(answer, " 403") {
		t.Errorf("from the %s the proxy answered %q for %s, want it refused", from, answer, refused)
	}
	if note := waitTimelineEvent(t, sub, sender, events.TimelineNote).Payload.(events.TimelinePayload).Message; !strings.Contains(note, "egress to "+refused+" denied; an isolated session reaches only the agents' own hosts") {
		t.Errorf("the note on the %s's own run for its refused host reads %q", from, note)
	}
	for quiet := time.After(2 * time.Second); ; {
		select {
		case ev := <-sub.Events():
			if tl, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == other && strings.Contains(tl.Message, refused) {
				t.Errorf("the run beside the %s has a note for its refused host: %q", from, tl.Message)
			}
			continue
		case <-quiet:
		}
		break
	}
	lookup := kvmSh(t, rt, id, "/", `timeout 10 getent hosts `+egress.AgentHosts[0]+` >/dev/null 2>&1; echo "exit $?"`)
	t.Logf("from the %s a lookup of %s: %s", from, egress.AgentHosts[0], lookup)
	return lookup
}

// TestKVMHelperParentEnds ends a session whose VM holds
// a live helper with an uncommitted file. The session's end commits and
// parks the helper's work while the VM still runs, which the slot and the
// note on the subsession show from the park's reply, and then removes the
// VM.
func TestKVMHelperParentEnds(t *testing.T) {
	e, vms, parent, child, cid, hid := kvmHelperPair(t)
	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > made-by-the-helper")
	t.Logf("checkout record before the end: %s", kvmRecord(child))
	sub := e.subscribe(t)
	if err := e.sched.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatalf("end the session: %v", err)
	}
	slot := kvmSlot(t, e, child.ID)
	if slot.State != store.HelperRemoved || slot.Head == "" || slot.Head == child.BaseCommit {
		t.Fatalf("slot after the session's end = %+v, want removed with a commit past %s that its park left", slot, child.BaseCommit)
	}
	kvmPublished(t, e, child, slot.Head)
	note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
	t.Logf("note on the subsession: %s", note)
	if !strings.Contains(note, slot.Head) {
		t.Errorf("the note on the subsession does not name the parked commit %s", slot.Head)
	}
	if got, err := e.db.GetRun(t.Context(), parent.ID); err != nil || !got.Status.Terminal() {
		t.Fatalf("session = %+v, %v; want ended", got, err)
	}
	if _, err := vms.Inspect(t.Context(), cid); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("the session's VM after its end: %v, want it gone", err)
	}
	waitFor(t, "the subsession to read ended after its session's end", func() bool {
		got, err := e.db.GetRun(t.Context(), child.ID)
		return err == nil && got.Status.Terminal()
	})
	t.Logf("checkout record after the session's end: %s", kvmRecord(child))
}

// TestKVMHelperRestart restarts the server over a session with a live
// helper, with the relays of the helper's sockets ended, as they end with
// the server that made them. The next server takes the subsession up: a
// call over the helper's session directory's socket is answered for the
// subsession again, a command in the helper names the subsession, and the
// agent its keeper kept answers a prompt, as the session's does. The
// subsession's end then parks what the helper committed and removes it.
func TestKVMHelperRestart(t *testing.T) {
	e, vms, parent, child, _, hid := kvmHelperPair(t)
	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > made-by-the-helper && git add -A && git commit -q --no-verify -m 'made by the helper'")
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	vms.UnlinkHelperSockets(parent.ID, helperPorts(kvmSlot(t, e, child.ID).Place))
	next := e.startNextACP(t)
	waitFor(t, "the subsession's agent reattached after the restart", func() bool { return next.acp.session(child.ID) != nil })
	waitFor(t, "the session's agent reattached after the restart", func() bool { return next.acp.session(parent.ID) != nil })
	if got, err := e.db.GetRun(t.Context(), child.ID); err != nil || got.Status.Terminal() {
		t.Fatalf("subsession after the restart = %+v, %v; want it open", got, err)
	}
	if slot := kvmSlot(t, e, child.ID); slot.State != store.HelperPlaced {
		t.Fatalf("slot after the restart = %+v, want placed", slot)
	}
	if got, want := kvmSh(t, vms, hid, "/", kvmSocketCall), string(child.ID)+" answered"; got != want {
		t.Errorf("the helper's call over its session directory's socket after the restart was answered %q, want %q", got, want)
	}
	if got := kvmSh(t, vms, hid, "/", "echo $CLOUDFIELD_RUN_ID"); got != string(child.ID) {
		t.Errorf("a command in the helper after the restart runs for %q, want the subsession %s", got, child.ID)
	}
	for _, run := range []domain.RunID{child.ID, parent.ID} {
		if _, err := next.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "after the restart"}, false, nil); err != nil {
			t.Fatalf("a prompt to %s after the restart: %v", run, err)
		}
		waitItems(t, next, run, "the turn after the restart", turnEnded("end_turn", 2))
	}
	if err := next.Kill(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatalf("end the subsession: %v", err)
	}
	slot := kvmSlot(t, e, child.ID)
	if slot.State != store.HelperRemoved || slot.Head == "" || slot.Head == child.BaseCommit {
		t.Fatalf("slot after the subsession's end = %+v, want removed with the helper's commit parked", slot)
	}
	kvmPublished(t, e, child, slot.Head)
	if got, err := e.db.GetRun(t.Context(), parent.ID); err != nil || got.Status.Terminal() {
		t.Fatalf("session after its subsession's end = %+v, %v; want it open", got, err)
	}
}

// TestKVMHelperReportPublishes has a subsession beside its session report
// with a file it did not commit. The report commits and parks the file and
// publishes the subsession's branch in the workspace's repository, and the
// helper runs on: its agent answers the next prompt. A second report, after
// the thaw, parks and publishes again. A fetch then publishes the commit
// the tree holds and leaves a file no commit holds where it is, with no
// commit made, and the helper runs on. The subsession's end commits that
// file and publishes what it parks.
func TestKVMHelperReportPublishes(t *testing.T) {
	e, vms, parent, child, _, hid := kvmHelperPair(t)
	repo, err := e.cfg.Git.(*gitengine.Engine).InitWorkspaceRepo(t.Context(), e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.db.GetRun(t.Context(), child.ID)
	if err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + run.Branch
	published := func(file string) string {
		t.Helper()
		var head string
		waitFor(t, "the subsession's branch to hold "+file, func() bool {
			if exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", ref+":"+file).Run() != nil {
				return false
			}
			head = kvmHostGit(t, repo, "rev-parse", ref)
			return true
		})
		return head
	}
	report := func(id, file string) string {
		t.Helper()
		kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > "+file)
		if err = e.sched.FinishReported(t.Context(), child.ID, id, domain.RunCompleted, time.Now().UTC()); err != nil {
			t.Fatalf("report %s: %v", id, err)
		}
		head := published(file)
		waitFor(t, "the slot to name the published commit", func() bool { return kvmSlot(t, e, child.ID).Head == head })
		if slot := kvmSlot(t, e, child.ID); slot.State != store.HelperPlaced {
			t.Fatalf("slot after report %s = %+v, want placed", id, slot)
		}
		return head
	}
	first := report("report-1", "first-report")
	if first == child.BaseCommit {
		t.Fatalf("the published branch is still at the base %s", first)
	}
	if _, err = e.sched.Inject(t.Context(), child.ID, e.member.ID, domain.AgentPrompt{Text: "after the report"}, false, nil); err != nil {
		t.Fatalf("a prompt after the report: %v", err)
	}
	waitItems(t, e.sched, child.ID, "the turn after the report", turnEnded("end_turn", 2))
	if second := report("report-2", "second-report"); second == first {
		t.Fatalf("the second report left the branch at %s", second)
	}
	// A fetch between reports: the tree holds one commit of the agent's own
	// and a file no commit holds.
	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > fetched && git add fetched && git -c user.name=Test -c user.email=test@localhost commit -q -m fetched && echo made > not-committed")
	committed := kvmSh(t, vms, hid, e.cfg.WorktreeMount, "git rev-parse HEAD")
	if beside, fetchErr := e.sched.PublishHelper(t.Context(), child.ID); fetchErr != nil || !beside {
		t.Fatalf("publish for a fetch = %v, %v; want a subsession beside its session, published", beside, fetchErr)
	}
	if head := published("fetched"); head != committed {
		t.Fatalf("the fetch published %s, want the tree's commit %s", head, committed)
	}
	if exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", ref+":not-committed").Run() == nil {
		t.Fatal("the fetch published a file no commit held")
	}
	if got := kvmSh(t, vms, hid, e.cfg.WorktreeMount, "git rev-parse HEAD && git status --porcelain"); got != committed+"\n?? not-committed" {
		t.Fatalf("the tree after the fetch = %q, want head %s and the file not committed", got, committed)
	}
	if slot := kvmSlot(t, e, child.ID); slot.State != store.HelperPlaced || slot.Head != committed || slot.LeftBehind {
		t.Fatalf("slot after the fetch = %+v, want placed at %s with nothing left behind", slot, committed)
	}
	if _, err = e.sched.Inject(t.Context(), child.ID, e.member.ID, domain.AgentPrompt{Text: "after the fetch"}, false, nil); err != nil {
		t.Fatalf("a prompt after the fetch: %v", err)
	}
	waitItems(t, e.sched, child.ID, "the turn after the fetch", turnEnded("end_turn", 3))

	// A fetch beside a paused session says so and holds nothing still: once
	// the session is resumed the subsession answers a prompt, and a fetch
	// publishes.
	if err = e.sched.Pause(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatalf("pause the session: %v", err)
	}
	if _, fetchErr := e.sched.PublishHelper(t.Context(), child.ID); fetchErr == nil || !strings.Contains(fetchErr.Error(), "is paused") {
		t.Fatalf("publish for a fetch beside a paused session = %v, want it to say the session is paused", fetchErr)
	}
	if err = e.sched.Resume(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatalf("resume the session: %v", err)
	}
	if _, err = e.sched.Inject(t.Context(), child.ID, e.member.ID, domain.AgentPrompt{Text: "after the pause"}, false, nil); err != nil {
		t.Fatalf("a prompt after the pause: %v", err)
	}
	waitItems(t, e.sched, child.ID, "the turn after the pause", turnEnded("end_turn", 4))
	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > after-the-pause && git add after-the-pause && git -c user.name=Test -c user.email=test@localhost commit -q -m after-the-pause")
	committed = kvmSh(t, vms, hid, e.cfg.WorktreeMount, "git rev-parse HEAD")
	if beside, fetchErr := e.sched.PublishHelper(t.Context(), child.ID); fetchErr != nil || !beside {
		t.Fatalf("publish for a fetch after the resume = %v, %v; want it published", beside, fetchErr)
	}
	if head := published("after-the-pause"); head != committed {
		t.Fatalf("the fetch after the resume published %s, want the tree's commit %s", head, committed)
	}

	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > at-the-end")
	if err = e.sched.Kill(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatalf("end the subsession: %v", err)
	}
	head := published("at-the-end")
	if slot := kvmSlot(t, e, child.ID); slot.State != store.HelperRemoved || slot.Head != head || slot.LeftBehind {
		t.Fatalf("slot after the end = %+v, want removed at the published commit with nothing left behind", slot)
	}
	if published("not-committed") != head {
		t.Fatal("the end did not commit the file the fetch left in the tree")
	}
}

// TestKVMHelperCleanup has a subsession beside its session report with a
// file it did not commit, its parent's inbox return the report, and the
// time pass. The cleanup publishes the subsession's work and removes its
// helper from the guest, and the subsession stays open with no sandbox
// while its session runs on, and the workspace's repository holds the
// file on the subsession's branch. Its next start gives it a VM of its
// own: the file is in its tree at the published commit, its place stays
// removed, and its agent starts a new conversation.
func TestKVMHelperCleanup(t *testing.T) {
	e, vms, parent, child, _, hid := kvmHelperPair(t)
	ctx := t.Context()
	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > before-cleanup")
	before := e.sched.acp.session(child.ID)
	at := time.Now().UTC()
	report := &store.CoordReport{WorkspaceID: e.ws.ID, RunID: child.ID, Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "first", CreatedAt: at}
	if err := e.db.AppendCoordReport(ctx, report); err != nil {
		t.Fatal(err)
	}
	mail := &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: child.ID, ToRun: parent.ID, Body: "done", CorrelationID: report.ID, IdempotencyKey: "mail-first"}
	if err := e.db.AppendRunMessage(ctx, mail, 16); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.FinishReported(ctx, child.ID, report.ID, domain.RunCompleted, at); err != nil {
		t.Fatal(err)
	}
	// The row has the commit before the workspace's repository does: the
	// look waits for the publish to return.
	waitFor(t, "the report's park", func() bool {
		head := kvmSlot(t, e, child.ID).Head
		return head != "" && head != child.BaseCommit
	})
	// The inbox returns an earlier batch again until it is acknowledged.
	_, token, _, err := e.db.DeliverRunMessages(ctx, parent.ID, "", 16)
	if err == nil {
		_, _, _, err = e.db.DeliverRunMessages(ctx, parent.ID, token, 16)
	}
	if err != nil {
		t.Fatal(err)
	}

	if !e.cleaned(t, child.ID, time.Now().UTC().Add(16*time.Minute)) {
		t.Fatalf("slot after the time = %+v, want removed", kvmSlot(t, e, child.ID))
	}
	first := kvmSlot(t, e, child.ID)
	if first.Head == "" || first.Head == child.BaseCommit || first.LeftBehind {
		t.Fatalf("slot after the cleanup = %+v, want the published commit and nothing left behind", first)
	}
	row, err := e.db.GetRun(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.HarnessSessionID != "" {
		t.Fatalf("the subsession records the conversation %s after the cleanup, want none", row.HarnessSessionID)
	}
	kvmPublished(t, e, row, first.Head)
	repo, err := e.cfg.Git.(*gitengine.Engine).InitWorkspaceRepo(ctx, e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := kvmHostGit(t, repo, "show", "refs/heads/"+row.Branch+":before-cleanup"); got != "made" {
		t.Fatalf("the published branch holds %q in the file the subsession left uncommitted, want it committed", got)
	}
	if code, _, _, execErr := vms.Exec(ctx, hid, []string{"/bin/true"}, "/"); execErr == nil {
		t.Fatalf("a command in the removed helper ran and exited %d, want it refused", code)
	}
	for _, run := range []domain.RunID{child.ID, parent.ID} {
		if got, getErr := e.db.GetRun(ctx, run); getErr != nil || got.Status.Terminal() {
			t.Fatalf("session %s after the cleanup = %+v, %v; want it open", run, got, getErr)
		}
	}

	// The harness ends the session's VM alone.
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
		defer ccancel()
		if id, findErr := vms.FindByCreationKey(cctx, string(child.ID)); findErr == nil {
			_ = vms.Destroy(cctx, id)
		}
	})
	if err = e.sched.WakeRun(ctx, child.ID, e.member.ID); err != nil {
		t.Fatalf("the start a message asks for after the cleanup: %v", err)
	}
	own, err := vms.FindByCreationKey(ctx, string(child.ID))
	if err != nil {
		t.Fatalf("the VM of the subsession's own: %v", err)
	}
	if after := kvmSlot(t, e, child.ID); after.State != store.HelperRemoved || after.Incarnation != first.Incarnation {
		t.Fatalf("slot after the new start = %+v, want the removed place of %s", after, first.Incarnation)
	}
	if got, want := kvmSh(t, vms, own, e.cfg.WorktreeMount, "cat before-cleanup && git rev-parse HEAD && git status --porcelain"), "made\n"+first.Head; got != want {
		t.Fatalf("the tree in the subsession's own VM holds %q, want %q", got, want)
	}
	// The cleanup's stop took the session of the agent it stopped from the
	// driver. The stand-in agent gives every conversation the same id, so
	// the new one is known by its session, not by its id.
	var opened *acphost.Session
	waitFor(t, "the agent in the subsession's own VM to open a session", func() bool {
		opened = e.sched.acp.session(child.ID)
		return opened != nil && opened != before
	})
	waitFor(t, "the subsession to record its new conversation", func() bool {
		got, getErr := e.db.GetRun(ctx, child.ID)
		return getErr == nil && got.HarnessSessionID != ""
	})
	// The log keeps the turns of the conversation before.
	earlier := acphost.LastItem(opened.Log(), acphost.KindTurnEnd).Seq
	if _, err = e.sched.Inject(ctx, child.ID, e.member.ID, domain.AgentPrompt{Text: "after the cleanup"}, false, nil); err != nil {
		t.Fatalf("a prompt after the cleanup: %v", err)
	}
	waitFor(t, "the turn after the cleanup", func() bool {
		sess := e.sched.acp.session(child.ID)
		if sess != opened {
			return false
		}
		end := acphost.LastItem(sess.Log(), acphost.KindTurnEnd)
		return end.Seq > earlier && end.StopReason == "end_turn"
	})
}

// TestKVMHelperVMKilled kills the VM of a session under a live helper with
// an uncommitted file. The session's end boots the VM from its disks,
// where the guest places the helper again from its record, commits and
// parks the helper's work there, which the slot and the note on the
// subsession show from the park's reply, and then removes the VM. Nothing
// asks the guest for its helpers between the helper's end and the VM's
// removal: the end job has no stop there.
func TestKVMHelperVMKilled(t *testing.T) {
	e, vms, parent, child, cid, hid := kvmHelperPair(t)
	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > made-by-the-helper && sync")
	sub := e.subscribe(t)
	if out, err := exec.Command("systemctl", "kill", "--signal=SIGKILL", "cloudfield-"+string(cid)+".service").CombinedOutput(); err != nil {
		t.Fatalf("kill the session's VM: %v: %s", err, out)
	}
	for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(time.Second) {
		got, err := e.db.GetRun(t.Context(), parent.ID)
		if err == nil && got.Status.Terminal() {
			t.Logf("session after its VM was killed: %s, %s", got.Status, got.Reason)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("session after its VM was killed = %+v, %v; want ended", got, err)
		}
	}
	slot := kvmSlot(t, e, child.ID)
	if slot.State != store.HelperRemoved || slot.Head == "" || slot.Head == child.BaseCommit {
		t.Fatalf("slot after the session's end = %+v, want removed with a commit past %s that its park left", slot, child.BaseCommit)
	}
	kvmPublished(t, e, child, slot.Head)
	waitTimelineNote(t, sub, child.ID, slot.Head)
	waitEnded(t, e.sched, parent.ID)
	if _, err := vms.Inspect(t.Context(), cid); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("the session's VM after its end: %v, want it gone", err)
	}
}

// TestKVMHelperRestartVMKilled kills the VM of a session under a live
// helper with an uncommitted file while no server runs. The server that
// starts ends the session as one whose sandbox was lost, through the end
// that boots the VM from its disks: the helper's work is committed and
// parked there, which the slot shows from the park's reply, before the VM
// is removed, and the subsession ends as interrupted.
func TestKVMHelperRestartVMKilled(t *testing.T) {
	e, vms, parent, child, cid, hid := kvmHelperPair(t)
	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > made-by-the-helper && sync")
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("systemctl", "kill", "--signal=SIGKILL", "cloudfield-"+string(cid)+".service").CombinedOutput(); err != nil {
		t.Fatalf("kill the session's VM: %v: %s", err, out)
	}
	waitFor(t, "the killed VM to be seen as exited", func() bool {
		info, err := vms.Inspect(t.Context(), cid)
		return err == nil && info.Exited
	})
	next := e.startNextACP(t)
	for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(time.Second) {
		next.drainOne(t.Context())
		p, pErr := e.db.GetRun(t.Context(), parent.ID)
		c, cErr := e.db.GetRun(t.Context(), child.ID)
		if pErr == nil && cErr == nil && p.Status == domain.RunInterrupted && c.Status == domain.RunInterrupted {
			t.Logf("session after the restart: %s; subsession: %s", p.Reason, c.Reason)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the restart the session = %+v, %v and the subsession = %+v, %v; want both interrupted", p, pErr, c, cErr)
		}
	}
	slot := kvmSlot(t, e, child.ID)
	if slot.State != store.HelperRemoved || slot.Head == "" || slot.Head == child.BaseCommit {
		t.Fatalf("slot after the restart = %+v, want removed with a commit past %s that its park left", slot, child.BaseCommit)
	}
	kvmPublished(t, e, child, slot.Head)
	waitEnded(t, next, parent.ID)
	if _, err := vms.Inspect(t.Context(), cid); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("the session's VM after its end: %v, want it gone", err)
	}
}

// TestKVMHelperPause pauses one of two subsessions beside a session in its
// real VM. Each of the three runs a process that writes the VM's clock to
// a file of its own ten times a second, so what ran in a stretch of time
// is read afterwards: nothing can be read in a paused subsession. Over a
// stretch inside the pause the paused one wrote nothing while the other
// two went on, and the same holds after the session itself was paused and
// resumed. No process starts in the paused one. After its resume it goes
// on and answers a prompt, and its end, made while it is paused again,
// saves what its tree held uncommitted.
func TestKVMHelperPause(t *testing.T) {
	e, vms, parent, child, cid, hid := kvmHelperPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	other, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP,
		domain.LaunchOptions{Permission: domain.PermissionIsolated, HelperHost: parent.ID})
	if err != nil {
		t.Fatalf("launch the second subsession: %v", err)
	}
	waitItems(t, e.sched, other.ID, "the second subsession's turn", turnEnded("end_turn", 1))
	sc, err := e.sched.readSidecar(other.ID)
	if err != nil {
		t.Fatal(err)
	}
	oid := runtime.ID(sc.ContainerID)
	if slot := kvmSlot(t, e, other.ID); slot.State != store.HelperPlaced {
		t.Fatalf("the second subsession's slot = %+v, want placed", slot)
	}
	const ticking = `nohup bash -c 'while :; do date +%s >> /tmp/pause-ticks; sleep 0.1; done' >/dev/null 2>&1 &`
	for _, id := range []runtime.ID{cid, hid, oid} {
		kvmSh(t, vms, id, "/", ticking)
	}
	number := func(id runtime.ID, script string) int {
		t.Helper()
		n, convErr := strconv.Atoi(kvmSh(t, vms, id, "/", script))
		if convErr != nil {
			t.Fatal(convErr)
		}
		return n
	}
	// stretch is four seconds of the VM's clock, read in the session, and
	// ticked counts the ticks a process wrote in the whole seconds strictly
	// inside one: three, which is thirty ticks of a process that runs.
	stretch := func() [2]int {
		t.Helper()
		from := number(cid, "date +%s")
		time.Sleep(4 * time.Second)
		return [2]int{from, number(cid, "date +%s")}
	}
	ticked := func(id runtime.ID, in [2]int) int {
		t.Helper()
		return number(id, "n=0; while read -r s; do if (( s > "+strconv.Itoa(in[0])+" && s < "+strconv.Itoa(in[1])+" )); then n=$((n+1)); fi; done < /tmp/pause-ticks; echo $n")
	}
	for _, id := range []runtime.ID{cid, hid, oid} {
		waitFor(t, "the process in "+string(id)+" to tick", func() bool {
			return number(id, "if [ -f /tmp/pause-ticks ]; then wc -l < /tmp/pause-ticks; else echo 0; fi") > 0
		})
	}

	if err = e.sched.Pause(ctx, child.ID, e.member.ID); err != nil {
		t.Fatalf("pause the subsession: %v", err)
	}
	if !e.sched.Paused(child.ID) || e.sched.Paused(parent.ID) || e.sched.Paused(other.ID) {
		t.Fatalf("paused: subsession %v, session %v, second subsession %v; want the first alone",
			e.sched.Paused(child.ID), e.sched.Paused(parent.ID), e.sched.Paused(other.ID))
	}
	if code, _, _, execErr := vms.Exec(ctx, hid, []string{"/bin/true"}, "/"); status.Code(execErr) != codes.FailedPrecondition {
		t.Fatalf("a process in the paused subsession: exit %d, %v; want the guest to refuse it as one that takes no process", code, execErr)
	}
	paused := stretch()

	// The session's own pause and resume leave the subsession as its pause
	// had it.
	if err = e.sched.Pause(ctx, parent.ID, e.member.ID); err != nil {
		t.Fatalf("pause the session: %v", err)
	}
	if err = e.sched.Resume(ctx, parent.ID, e.member.ID); err != nil {
		t.Fatalf("resume the session: %v", err)
	}
	if !e.sched.Paused(child.ID) || e.sched.Paused(parent.ID) {
		t.Fatalf("after the session's resume: subsession paused %v, session paused %v; want the subsession alone", e.sched.Paused(child.ID), e.sched.Paused(parent.ID))
	}
	after := stretch()

	if err = e.sched.Resume(ctx, child.ID, e.member.ID); err != nil {
		t.Fatalf("resume the subsession: %v", err)
	}
	if e.sched.Paused(child.ID) {
		t.Fatal("the resumed subsession reads paused")
	}
	for what, in := range map[string][2]int{"the subsession's pause": paused, "the session's pause and resume": after} {
		if held := ticked(hid, in); held != 0 {
			t.Errorf("in three seconds after %s the paused subsession's process ticked %d times, want none", what, held)
		}
		if s, o := ticked(cid, in), ticked(oid, in); s < 10 || o < 10 {
			t.Errorf("in three seconds after %s the session's process ticked %d times and the second subsession's %d, want both to run on", what, s, o)
		}
	}
	const lines = "wc -l < /tmp/pause-ticks"
	resumed := number(hid, lines)
	time.Sleep(2 * time.Second)
	if made := number(hid, lines) - resumed; made < 5 {
		t.Fatalf("the resumed subsession's process ticked %d times in two seconds, want it to go on", made)
	}
	if _, err = e.sched.Inject(ctx, child.ID, e.member.ID, domain.AgentPrompt{Text: "after the pause"}, false, nil); err != nil {
		t.Fatalf("a prompt after the resume: %v", err)
	}
	waitItems(t, e.sched, child.ID, "the turn after the resume", turnEnded("end_turn", 2))

	// A paused subsession ends: its end thaws it for the commit of what its
	// tree holds.
	kvmSh(t, vms, hid, e.cfg.WorktreeMount, "echo made > kept-through-the-pause")
	if err = e.sched.Pause(ctx, child.ID, e.member.ID); err != nil {
		t.Fatalf("pause the subsession again: %v", err)
	}
	for _, run := range []domain.RunID{child.ID, other.ID} {
		// A Kill may answer before the end is through, and the run reads
		// ended only after its branch is published.
		if err = e.sched.Kill(ctx, run, e.member.ID); err != nil {
			t.Fatalf("end subsession %s: %v", run, err)
		}
		waitFor(t, "subsession "+string(run)+" to read ended", func() bool {
			e.sched.drainOne(ctx)
			got, getErr := e.db.GetRun(ctx, run)
			return getErr == nil && got.Status.Terminal()
		})
	}
	slot := kvmSlot(t, e, child.ID)
	if slot.State != store.HelperRemoved || slot.Head == "" {
		t.Fatalf("slot of the subsession that ended paused = %+v, want removed with the commit its park left", slot)
	}
	kvmPublished(t, e, child, slot.Head)
	if made := kvmSh(t, vms, cid, e.cfg.WorktreeMount, "git -c safe.directory='*' show "+slot.Head+":kept-through-the-pause"); made != "made" {
		t.Errorf("the commit of the subsession that ended paused holds %q for the file its tree held, want it as written", made)
	}
}
