//go:build kvm

package vm

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// The checkout tests boot real session VMs as kvm_integration_test.go does,
// with the same CLOUDFIELD_VM_TEST_* variables, from CLOUDFIELD_TEST_IMAGE or else
// an image with git.

const checkoutImage = "docker.io/library/buildpack-deps:bookworm-scm"

type checkoutHost struct {
	e     *engine
	git   *gitengine.Engine
	repos string
	diffs <-chan events.Event
	// newGit makes the git engine a server start makes over the same
	// repositories and checkouts.
	newGit func() (*gitengine.Engine, error)
	// cpus and memory size the VMs boot starts, when set.
	cpus   float64
	memory int64
}

func newCheckoutHost(t *testing.T) *checkoutHost {
	t.Helper()
	dir, kernel, server := os.Getenv("CLOUDFIELD_VM_TEST_DIR"), os.Getenv("CLOUDFIELD_VM_TEST_KERNEL"), os.Getenv("CLOUDFIELD_VM_TEST_SERVER")
	if dir == "" || kernel == "" || server == "" || os.Geteuid() != 0 {
		t.Skip("set CLOUDFIELD_VM_TEST_DIR, CLOUDFIELD_VM_TEST_KERNEL and CLOUDFIELD_VM_TEST_SERVER and run as root to boot real VMs")
	}
	images, err := vmimage.Open(filepath.Join(dir, "vm", "images"), kernel, nil, disk.NewLedger(nil, -1, 0))
	if err != nil {
		t.Fatal(err)
	}
	h := &checkoutHost{repos: filepath.Join(dir, "repos")}
	bus, err := events.NewInProc(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunDiff}}})
	if err != nil {
		t.Fatal(err)
	}
	h.diffs = sub.Events()
	h.e = newEngine(Config{
		DataDir: dir, Images: images, Monitor: []string{server, MonitorCommand}, Helper: server, MinFreeDisk: -1,
		CheckoutDisks: hostCheckouts{h},
	}, SystemdUnits{}, dialHelper)
	vms := &Runtime{vms: h.e}
	h.newGit = func() (*gitengine.Engine, error) {
		return gitengine.New(gitengine.Config{
			ReposDir: h.repos, CheckoutsDir: filepath.Join(dir, "checkouts"), Bus: bus,
			VM: &gitengine.VM{Disks: h.e.cfg.Images.(*vmimage.Store), Guest: vms.Git},
		})
	}
	if h.git, err = h.newGit(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.git.Close() })
	return h
}

// hostCheckouts is the git engine h has now, which is made after the VM
// engine and again for a server restart.
type hostCheckouts struct{ h *checkoutHost }

func (c hostCheckouts) VMCheckoutDisk(ctx context.Context, path, target string, uid, gid int) (string, guest.Checkout, bool, error) {
	return c.h.git.VMCheckoutDisk(ctx, path, target, uid, gid)
}

func (c hostCheckouts) VMCheckout(key domain.RunID, uid, gid int) (guest.Checkout, bool, error) {
	return c.h.git.VMCheckout(key, uid, gid)
}

func (c hostCheckouts) InstallVMCheckoutHead(ctx context.Context, key domain.RunID, g *guest.Git) error {
	return c.h.git.InstallVMCheckoutHead(ctx, key, g)
}

func (c hostCheckouts) CheckoutReset(key domain.RunID, reset guest.Reset) error {
	return c.h.git.CheckoutReset(key, reset)
}

func (c hostCheckouts) RestoreVMCheckoutCarry(ctx context.Context, key domain.RunID, g *guest.Git) error {
	return c.h.git.RestoreVMCheckoutCarry(ctx, key, g)
}

func hostGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@localhost"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// workspace makes a workspace repository of n files and returns its main
// commit.
func (h *checkoutHost) workspace(t *testing.T, ws domain.WorkspaceID, n int) string {
	t.Helper()
	repo := filepath.Join(h.repos, string(ws)+".git")
	if _, err := os.Stat(repo); err == nil {
		return hostGit(t, repo, "rev-parse", "main")
	}
	seed := t.TempDir()
	hostGit(t, seed, "init", "--quiet", "--initial-branch=main")
	for i := range n {
		sub := filepath.Join(seed, "src", strconv.Itoa(i%200))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, fmt.Sprintf("f%d.txt", i)), []byte(fmt.Sprintf("file %d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hostGit(t, seed, "add", ".")
	// A local clone can miss both the new pack and the loose objects
	// a background repack removes. Finish maintenance before cloning.
	hostGit(t, seed, "-c", "gc.autoDetach=false", "-c", "maintenance.autoDetach=false", "commit", "--quiet", "-m", "seed")
	hostGit(t, h.repos, "clone", "--quiet", "--bare", seed, repo)
	return hostGit(t, repo, "rev-parse", "main")
}

func (h *checkoutHost) session(t *testing.T, ws domain.WorkspaceID, key, base string, mounts ...runtime.Mount) time.Duration {
	t.Helper()
	t.Cleanup(func() { _ = h.e.destroy(context.Background(), key) })
	t.Cleanup(func() { _ = h.git.RemoveRunHistory(context.Background(), domain.RunID(key)) })
	checkout, _, err := h.git.CreateRunCheckoutAt(t.Context(), ws, domain.RunID(key), base, "main", domain.DefaultBranchPrefix, "a task", "", false)
	if err != nil {
		t.Fatal(err)
	}
	created := h.boot(t, key, checkout, "1000:1000", mounts...)
	if err := h.git.StartDiffWatch(t.Context(), ws, domain.RunID(key)); err != nil {
		t.Fatal(err)
	}
	return created
}

// boot creates and starts the VM of the session key as user, and returns
// how long the create took.
func (h *checkoutHost) boot(t *testing.T, key, checkout, user string, mounts ...runtime.Mount) time.Duration {
	t.Helper()
	spec := runtime.Spec{
		Image: cmp.Or(os.Getenv("CLOUDFIELD_TEST_IMAGE"), checkoutImage), CreationKey: key, TTY: true, User: user,
		Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
		Env:     map[string]string{"CLOUDFIELD_RUN_ID": key, "HOME": "/home/cloudfield"}, CPULimit: cmp.Or(h.cpus, 2), MemoryLimitBytes: cmp.Or(h.memory, 1<<30),
		WorktreeHostPath: checkout, WorktreeMountPath: "/workspace", WorkingDir: "/workspace", Mounts: mounts,
	}
	start := time.Now()
	if _, err := h.e.create(t.Context(), key, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	created := time.Since(start)
	if err := h.e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	return created
}

func (h *checkoutHost) sh(t *testing.T, key, script string) string {
	t.Helper()
	code, out, errOut, err := h.e.exec(t.Context(), key, []string{"/bin/sh", "-c", script}, "/workspace")
	if err != nil || code != 0 {
		t.Fatalf("%s: %d %v: %s%s", script, code, err, out, errOut)
	}
	return strings.TrimSpace(out)
}

func TestKVMCheckoutLivesOnTheVMDisk(t *testing.T) {
	h := newCheckoutHost(t)
	const files = 40000
	ws := domain.WorkspaceID("wscheckout" + strconv.Itoa(files))
	base := h.workspace(t, ws, files)
	prefix := fmt.Sprintf("run-vmco-%x", time.Now().Unix())
	first := h.session(t, ws, prefix+"-a", base)
	second := h.session(t, ws, prefix+"-b", base)
	t.Logf("%d files: the first checkout disk took %s with its prepared disk, the second %s", files, first, second)
	if second > 2*time.Second {
		t.Errorf("a checkout over an existing prepared disk took %s", second)
	}
	// Started again as another user, as from an older image after its own
	// failed to start, a session gets its checkout handed over.
	other := prefix + "-b"
	if err := h.e.destroy(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	h.boot(t, other, filepath.Join(filepath.Dir(h.repos), "checkouts", other), "1001:1001")
	if owner := h.sh(t, other, "stat -c %u:%g /workspace /workspace/src/0/f0.txt /workspace/.git/index | sort -u"); owner != "1001:1001" {
		t.Errorf("the checkout of a session started again as 1001:1001 is owned by %q", owner)
	}
	if fs := h.sh(t, other, "stat -f -c %T /workspace"); fs != "xfs" {
		t.Errorf("the checkout is on %s, want xfs", fs)
	}

	key := prefix + "-a"
	run := domain.RunID(key)
	branch := h.sh(t, key, "git symbolic-ref --short HEAD")
	if !strings.HasPrefix(branch, "cloudfield/a-task") {
		t.Fatalf("checkout is on %q, not its run branch", branch)
	}
	if owner := h.sh(t, key, "stat -c %u:%g /workspace /workspace/src/0/f0.txt /workspace/.git/index | sort -u"); owner != "1000:1000" {
		t.Errorf("checkout files are owned by %q", owner)
	}
	h.sh(t, key, "echo one > new.txt && echo two >> src/0/f0.txt")
	waitDiff(t, h.diffs, "new.txt", time.Minute)
	patch, err := h.git.RunPatch(t.Context(), run, gitengine.PatchRequest{})
	if err != nil || !strings.Contains(patch.Text, "+++ b/new.txt") || !strings.Contains(patch.Text, "+two") {
		t.Fatalf("live patch = %+v, %v", patch, err)
	}

	h.sh(t, key, "git add -A && git -c user.name=Agent -c user.email=agent@localhost commit -qm 'agent work'")
	head := h.sh(t, key, "git rev-parse HEAD")
	repo := filepath.Join(h.repos, string(ws)+".git")
	deadline := time.Now().Add(30 * time.Second)
	for {
		out, _ := exec.Command("git", "-C", repo, "rev-parse", "refs/heads/"+branch).Output()
		if strings.TrimSpace(string(out)) == head {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run branch %s never reached the VM's commit %s", branch, head)
		}
		time.Sleep(200 * time.Millisecond)
	}

	ctx := t.Context()
	entries, err := h.git.FilesTree(ctx, ws, run, "", "")
	if err != nil || !hasEntry(entries, "new.txt") || !hasEntry(entries, "src") {
		t.Fatalf("files tree = %+v, %v", entries, err)
	}
	read, err := h.git.FilesRead(ctx, ws, run, "", "new.txt", 0)
	if err != nil || string(read.Content) != "one\n" {
		t.Fatalf("files read = %+v, %v", read, err)
	}
	upload := []byte{0, 1, 2, 'x', '\n'}
	if _, err = h.git.FilesWrite(ctx, ws, run, "", "uploads/blob.bin", upload, "", domain.GitIdentity{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := h.sh(t, key, "od -An -tx1 uploads/blob.bin | tr -d ' \n'; stat -c ' %u' uploads/blob.bin"); got != "000102780a 1000" {
		t.Fatalf("uploaded file in the VM: %q", got)
	}
	diff, err := h.git.FileDiff(ctx, run, "src/0/f0.txt")
	if err != nil || !strings.Contains(diff.Text, "+two") {
		t.Fatalf("file diff = %+v, %v", diff, err)
	}
	child := t.TempDir()
	hostGit(t, h.repos, "clone", "--quiet", repo, child)
	hostGit(t, child, "commit", "--quiet", "--allow-empty", "-m", "subsession work")
	hostGit(t, child, "push", "--quiet", "origin", "HEAD:refs/heads/cloudfield/run-vmco-child-"+prefix)
	childHead := hostGit(t, child, "rev-parse", "HEAD")
	fetched, err := h.git.FetchRunBranch(ctx, ws, "cloudfield/run-vmco-child-"+prefix, run, "refs/remotes/children/c1")
	if err != nil || fetched != childHead {
		t.Fatalf("subsession fetch = %s, %v", fetched, err)
	}
	if got := h.sh(t, key, "git rev-parse refs/remotes/children/c1"); got != childHead {
		t.Fatalf("the VM's children ref is %s, want %s", got, childHead)
	}

	// An unwind's restore runs in the VM, and its undo takes it back.
	state := "cat src/0/f0.txt new.txt added.txt 2>/dev/null; stat -c '%u %a %n' src/0/f0.txt new.txt added.txt 2>/dev/null; git rev-parse HEAD; true"
	recorded, wasState := "", h.sh(t, key, state)
	if recorded, err = h.git.CheckoutTree(ctx, run); err != nil {
		t.Fatal(err)
	}
	h.sh(t, key, "echo three >> src/0/f0.txt && rm new.txt && echo added > added.txt")
	changed, changedState := "", h.sh(t, key, state)
	if changed, err = h.git.CheckoutTree(ctx, run); err != nil {
		t.Fatal(err)
	}
	if changed, recorded, err = h.git.PlanRestore(ctx, run, changed, recorded); err != nil {
		t.Fatal(err)
	}
	if err = h.git.RestoreFiles(ctx, run, changed, recorded); err != nil {
		t.Fatal(err)
	}
	if got := h.sh(t, key, state); got != wasState {
		t.Fatalf("the restored files are\n%s\nwant\n%s", got, wasState)
	}
	if err = h.git.RestoreFiles(ctx, run, recorded, changed); err != nil {
		t.Fatal(err)
	}
	if got := h.sh(t, key, state); got != changedState {
		t.Fatalf("after the undo the files are\n%s\nwant\n%s", got, changedState)
	}
	h.sh(t, key, "git checkout -q -- src new.txt && rm added.txt")

	// Pause freezes the session, not the VM: a writer in it stops, exec is
	// refused, and git still serves the checkout, so a close can commit a
	// paused session as it commits a paused container.
	// The writer renames each tick into place, so a pause never lands on an
	// empty file.
	h.sh(t, key, "date +%s%N > tick; (while [ ! -e stop ]; do date +%s%N > tick.new && mv tick.new tick; sleep 0.05; done) >/dev/null 2>&1 &")
	tick := func() string {
		t.Helper()
		got, readErr := h.git.FilesRead(ctx, ws, run, "", "tick", 0)
		if readErr != nil {
			t.Fatal(readErr)
		}
		return string(got.Content)
	}
	if err = h.e.pause(ctx, key); err != nil {
		t.Fatal(err)
	}
	frozen := tick()
	time.Sleep(300 * time.Millisecond)
	if now := tick(); now != frozen {
		t.Fatalf("a paused session still writes: %q then %q", frozen, now)
	}
	if _, _, _, err = h.e.exec(ctx, key, []string{"true"}, "/"); err == nil {
		t.Fatal("exec into a paused session was not refused")
	}
	if patch, err = h.git.RunPatch(ctx, run, gitengine.PatchRequest{}); err != nil || patch.Recorded || !strings.Contains(patch.Text, "+++ b/tick\n") {
		t.Fatalf("patch of a paused session = %+v, %v", patch, err)
	}
	member := domain.GitIdentity{Name: "Member", Email: "member@localhost"}
	pausedCommit, err := h.git.CommitAll(ctx, run, "wip: a task", member, nil)
	if err != nil || pausedCommit == "" {
		t.Fatalf("commit of a paused session = %q, %v", pausedCommit, err)
	}
	store := filepath.Join(filepath.Dir(h.repos), "checkouts", key+".diffsnap")
	if got := hostGit(t, store, "show", pausedCommit+":tick"); got != strings.TrimSpace(frozen) || tick() != frozen {
		t.Fatalf("the paused session's commit holds tick %q, the checkout %q; both should be %q", got, tick(), frozen)
	}
	head = pausedCommit
	if err = h.e.resume(ctx, key); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if now := tick(); now == frozen {
		t.Fatal("a resumed session does not write")
	}
	h.sh(t, key, "touch stop && sleep 0.3 && rm -f stop tick tick.new")

	// Finalize's order: the main process exits, then the last snapshot, the
	// commit, publication and evidence, then the VM goes.
	h.sh(t, key, "echo after > after-commit.txt")
	if err = h.e.stop(ctx, key, time.Second); err != nil {
		t.Fatal(err)
	}
	h.git.StopDiffWatch(run)
	if got := hostGit(t, store, "ls-tree", "--name-only", "refs/cloudfield/published", "after-commit.txt"); got != "after-commit.txt" {
		t.Fatalf("the last snapshot, taken after the main process exited, lacks the last file: %q", got)
	}
	final, err := h.git.CommitAll(ctx, run, "cloudfield: a task", member, nil)
	if err != nil || final == "" {
		t.Fatalf("final commit = %q, %v", final, err)
	}
	published, err := h.git.PublishRunBranch(ctx, run)
	if err != nil || published != final {
		t.Fatalf("publish after the final commit = %s, %v", published, err)
	}
	if author := hostGit(t, repo, "log", "-1", "--format=%an <%ae>|%cn|%P", "refs/heads/"+branch); author != "Member <member@localhost>|Cloudfield|"+head {
		t.Fatalf("published final commit: %s", author)
	}
	if files := hostGit(t, repo, "ls-tree", "-r", "--name-only", final); !strings.Contains(files, "after-commit.txt") || !strings.Contains(files, "uploads/blob.bin") {
		t.Fatalf("final commit holds %q", files)
	}
	revision, err := h.git.CaptureEvidence(ctx, run, "packet-"+prefix)
	if err != nil || revision.Tree != hostGit(t, repo, "rev-parse", final+"^{tree}") {
		t.Fatalf("evidence = %+v, %v", revision, err)
	}
	if err = h.e.destroy(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	patch, err = h.git.RunPatch(t.Context(), run, gitengine.PatchRequest{})
	if err != nil || !patch.Recorded || !strings.Contains(patch.Text, "after-commit.txt") {
		t.Fatalf("patch of an ended session = %+v, %v", patch, err)
	}
	if read, err = h.git.FilesRead(ctx, ws, run, "", "after-commit.txt", 0); err != nil || string(read.Content) != "after\n" {
		t.Fatalf("files read of an ended session = %+v, %v", read, err)
	}
	if err = h.git.RemoveRunCheckout(ctx, run); err != nil {
		t.Fatal(err)
	}
	t.Logf("history store of the removed checkout: %s", strings.Join(strings.Fields(hostGit(t, store, "count-objects", "-vH")), " "))
	fork, last := hostGit(t, store, "rev-parse", "refs/cloudfield/base"), hostGit(t, store, "rev-parse", "refs/cloudfield/published")
	if pin := hostGit(t, repo, "rev-parse", "refs/cloudfield/sessions/"+key); pin != fork {
		t.Fatalf("the workspace pins %s for the history, not its fork point %s", pin, fork)
	}
	// The workspace drops the session's commits, which the history borrowed
	// while the VM ran; main keeps the fork point for the tests after this.
	unrelated := hostGit(t, repo, "commit-tree", "-m", "unrelated", hostGit(t, repo, "hash-object", "-t", "tree", "-w", "/dev/null"))
	for _, ref := range strings.Fields(hostGit(t, repo, "for-each-ref", "--format=%(refname)", "refs/heads/")) {
		if ref != "refs/heads/main" {
			hostGit(t, repo, "update-ref", ref, unrelated)
		}
	}
	hostGit(t, repo, "reflog", "expire", "--expire=now", "--all")
	hostGit(t, repo, "gc", "--prune=now", "--quiet")
	if patch, err = h.git.RunPatch(ctx, run, gitengine.PatchRequest{From: fork, To: last}); err != nil ||
		!strings.Contains(patch.Text, "+two") || !strings.Contains(patch.Text, "+++ b/after-commit.txt") {
		t.Fatalf("history of a removed checkout after its workspace pruned the session's commits = %+v, %v", patch, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(h.repos), "checkouts", key, "disk.qcow2")); !os.IsNotExist(err) {
		t.Fatalf("removed checkout's disk remains: %v", err)
	}
}

// TestKVMGitServiceBesideAFullSession runs the git service's heaviest work
// while the session holds all the memory its cap leaves: a snapshot and a
// commit of every file of a checkout, then a Files write and read at the
// size limit. The service must come through with no OOM kill. Then it is
// killed during a commit: nothing it started may outlive it, and the run
// must be picked back up.
func TestKVMGitServiceBesideAFullSession(t *testing.T) {
	files := 40000
	if v := os.Getenv("CLOUDFIELD_VM_TEST_GIT_FILES"); v != "" {
		if n, err := strconv.Atoi(v); err != nil || n < 1 {
			t.Fatalf("CLOUDFIELD_VM_TEST_GIT_FILES=%q is not a positive number of files", v)
		} else {
			files = n
		}
	}
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wscheckout" + strconv.Itoa(files))
	base := h.workspace(t, ws, files)
	key := fmt.Sprintf("run-vmgit-%x", time.Now().Unix())
	run := domain.RunID(key)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h.session(t, ws, key, base, runtime.Mount{HostPath: self, ContainerPath: "/opt/cloudfield-vmtest", ReadOnly: true})
	free := h.sh(t, key, "echo $(( $(cat /sys/fs/cgroup/session/memory.max) - $(cat /sys/fs/cgroup/session/memory.current) - (32 << 20) ))")
	_, att, err := h.e.spawn(t.Context(), key, guest.ProcessSpec{
		ID: "hold", Argv: []string{"/opt/cloudfield-vmtest", "-test.run", "^TestKVMHoldNow$"}, Env: []string{"CLOUDFIELD_VM_TEST_HOLD_NOW=" + free},
	})
	if err != nil {
		t.Fatal(err)
	}
	readUntil(t, att, "held")
	const gitService = "for p in $(cat /sys/fs/cgroup/git/cgroup.procs); do tr '\\0' ' ' < /proc/$p/cmdline | grep -q git-service && echo $p; done; true"
	service := h.sh(t, key, gitService)
	// Page cache is reclaimable, so only the git cgroup's anonymous memory
	// competes with the helper's reserve: sample its peak while git works.
	h.sh(t, key, `(peak=0; while [ ! -e /tmp/anon-stop ]; do while read -r k v; do [ "$k" = anon ] && [ "$v" -gt "$peak" ] && peak=$v && echo $peak > /tmp/anon-peak; done < /sys/fs/cgroup/git/memory.stat; sleep 0.05; done) >/dev/null 2>&1 &`)
	sampled := h.sampleGitSteps(t, key)
	copies := h.watchServerCopies(t, key)
	h.sh(t, key, "for f in src/*/*.txt; do echo changed >> $f; done; head -c 100M /dev/urandom > big.bin")
	start := time.Now()
	// 31 seconds on the KVM test host for 40,000 files; CI's nested VMs
	// are slower.
	arrived, previous := h.waitWholeChange(t, key, files, max(3*time.Minute, time.Duration(files)*3*time.Minute/40000))
	snapshot := arrived.Sub(start)
	if previous.IsZero() {
		t.Logf("the whole change arrived %s after git step sampling began, with no run.diff with a tree before it", arrived.Sub(sampled))
	} else {
		t.Logf("the whole change arrived %s after git step sampling began, the run.diff with a tree before it at %s", arrived.Sub(sampled), previous.Sub(sampled))
	}
	if first, last, n := copies(previous, arrived); n == 0 {
		t.Logf("the server recorded the snapshot of %d files with no object copy seen", files)
	} else {
		t.Logf("the server recorded the snapshot of %d files %s after the last of %d object copies seen since the previous tree began, %s after the first",
			files, arrived.Sub(last), n, arrived.Sub(first))
	}
	member := domain.GitIdentity{Name: "Member", Email: "member@localhost"}
	start = time.Now()
	commit, err := h.git.CommitAll(t.Context(), run, "cloudfield: a task", member, nil)
	if err != nil || commit == "" {
		t.Errorf("final commit beside a full session = %q, %v", commit, err)
	}
	committed := time.Since(start)
	content := bytes.Repeat([]byte("0123456789abcde\n"), guest.MaxFileBytes/16)
	start = time.Now()
	if _, err = h.git.FilesWrite(t.Context(), ws, run, "", "upload.txt", content, "", domain.GitIdentity{}, nil); err != nil {
		t.Errorf("upload at the size limit beside a full session: %v", err)
	}
	read, err := h.git.FilesRead(t.Context(), ws, run, "", "upload.txt", 0)
	if err != nil || !bytes.Equal(read.Content, content) {
		t.Errorf("read of that upload: %d bytes, %v", len(read.Content), err)
	}
	transfer := time.Since(start)
	anon := h.sh(t, key, "touch /tmp/anon-stop; sleep 0.2; cat /tmp/anon-peak")
	t.Logf("with the session holding %s bytes: snapshot %s, commit %s, a 64 MiB write and read %s; git's anonymous memory peaked at %s bytes", free, snapshot, committed, transfer, anon)
	if after := h.sh(t, key, gitService+"; grep -h oom_kill /sys/fs/cgroup/git/memory.events /sys/fs/cgroup/session/memory.events"); after != service+"\noom_kill 0\noom_kill 0" {
		t.Errorf("git service %s; afterwards the git service, then OOM kills in its cgroup and the session: %q", service, after)
	}

	// The two big files would keep every later snapshot over its input
	// bound.
	h.sh(t, key, "rm big.bin upload.txt; for f in src/1*/*.txt; do echo again >> $f; done")
	committing := make(chan error, 1)
	go func() {
		_, commitErr := h.git.CommitAll(context.WithoutCancel(t.Context()), run, "cloudfield: again", member, nil)
		committing <- commitErr
	}()
	time.Sleep(time.Second)
	// The file is written while no service runs, so no watch sees it: the
	// next service must record it without another change.
	before := h.sh(t, key, "cat /sys/fs/cgroup/git/cgroup.procs")
	service = h.sh(t, key, gitService)
	killer, _, err := h.e.spawn(t.Context(), key, guest.ProcessSpec{
		ID: "kill", Argv: []string{"/bin/sh", "-c", "kill -9 " + service + " && echo during > /workspace/during-kill.txt"}, User: "0:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if code, waitErr := killer.Wait(t.Context()); waitErr != nil || code != 0 {
		t.Fatalf("kill the git service: %d, %v", code, waitErr)
	}
	if commitErr := <-committing; commitErr == nil {
		t.Error("the commit outlived the git service it ran in, so the kill missed it")
	}
	deadline := time.Now().Add(time.Minute)
	for ; ; time.Sleep(200 * time.Millisecond) {
		procs := h.sh(t, key, "cat /sys/fs/cgroup/git/cgroup.procs")
		left := false
		for _, pid := range strings.Fields(before) {
			left = left || slices.Contains(strings.Fields(procs), pid)
		}
		next := h.sh(t, key, gitService)
		if !left && next != "" && !strings.Contains(next, "\n") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a minute after the kill the git cgroup holds %q (before: %q), not one new service and none of what it started", procs, before)
		}
	}
	store := filepath.Join(filepath.Dir(h.repos), "checkouts", key+".diffsnap")
	for deadline = time.Now().Add(3 * time.Minute); ; time.Sleep(time.Second) {
		out, _ := exec.Command("git", "-C", store, "ls-tree", "--name-only", "refs/cloudfield/published", "during-kill.txt").Output()
		if strings.TrimSpace(string(out)) == "during-kill.txt" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the file written while the git service was down never reached the server")
		}
	}
	if commit, err = h.git.CommitAll(t.Context(), run, "cloudfield: after", member, nil); err != nil || commit == "" {
		t.Errorf("commit after the git service was killed mid-commit = %q, %v", commit, err)
	}
}

// TestKVMHelperOutlivesConnectionsHungUpAtBirth checks that PID 1 keeps
// the console as descriptors 1 and 2 (docs/vm-guest.md#boot). Then it
// hangs connections to the helper up as soon as they open, as a wake
// resets a new connection that reuses a saved one's ports, and requires
// the guest to survive them. The engine's own connection is closed first,
// so a hung-up one can take its descriptor.
func TestKVMHelperOutlivesConnectionsHungUpAtBirth(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wshangup")
	key := fmt.Sprintf("run-vmhangup-%x", time.Now().Unix())
	h.session(t, ws, key, h.workspace(t, ws, 1))
	api, err := h.e.helper(key)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := h.e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	// Only root may read PID 1's descriptors.
	code, fds, err := h.e.runAsRoot(t.Context(), api, rec, []string{"/bin/sh", "-c", "readlink -v /proc/1/fd/1; readlink -v /proc/1/fd/2"})
	if err != nil || code != 0 || fds != "/dev/console\n/dev/console\n" {
		t.Fatalf("PID 1's descriptors 1 and 2: %d %v %q", code, err, fds)
	}
	h.e.forgetHelper(key)
	socket := h.e.path(key, vsockSocket)
	// An OK shows the helper is listening before the hang-ups below.
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = fmt.Fprintf(conn, "CONNECT %d\n", guest.APIPort)
	reply, err := bufio.NewReader(conn).ReadString('\n')
	_ = conn.Close()
	if !strings.HasPrefix(reply, "OK ") {
		t.Fatalf("CONNECT %d: %q, %v%s", guest.APIPort, reply, err, h.e.logTail(key))
	}
	for range 10 {
		// A failed dial is left to the checks below.
		if conn, err = net.Dial("unix", socket); err == nil {
			_, _ = fmt.Fprintf(conn, "CONNECT %d\n", guest.APIPort)
			_ = conn.Close()
		}
		time.Sleep(100 * time.Millisecond)
	}
	// After an exec, so a death at the last hang-up has shown.
	code, _, errOut, err := h.e.exec(t.Context(), key, []string{"/bin/sh", "-c", "true"}, "/workspace")
	if rebooted := h.e.rebooted(key); rebooted || err != nil || code != 0 {
		t.Fatalf("after the hang-ups: rebooted %t, exec %d %v %s%s", rebooted, code, err, errOut, h.e.logTail(key))
	}
}

// waitWholeChange waits for a run.diff of key whose tree, as the server
// recorded it, holds all of big.bin's 100 MiB and the line "changed" added
// to each of the files under src, as the tests' edit writes them. It
// returns when that run.diff arrived, and when the run.diff of key with a
// tree before it did, or the zero time. It logs each run.diff of key that
// says the diff is not current.
func (h *checkoutHost) waitWholeChange(t *testing.T, key string, files int, within time.Duration) (arrived, previous time.Time) {
	t.Helper()
	store := filepath.Join(filepath.Dir(h.repos), "checkouts", key+".diffsnap")
	git := func(args ...string) string {
		out, _ := exec.Command("git", append([]string{"-C", store}, args...)...).Output()
		return strings.TrimSpace(string(out))
	}
	timeout := time.After(within)
	for {
		select {
		case ev := <-h.diffs:
			at := time.Now()
			p := ev.Payload.(events.RunDiffPayload)
			if ev.RunID == domain.RunID(key) && p.NotCurrent != nil {
				t.Logf("diff not current since %s: %s; reported by the session: %q", p.NotCurrent.Since.Format(time.RFC3339), p.NotCurrent.Error, p.NotCurrent.Reported)
			}
			tree := p.Tree
			if ev.RunID != domain.RunID(key) || tree == "" {
				continue
			}
			last := fmt.Sprintf("src/%d/f%d.txt", (files-1)%200, files-1)
			whole := git("cat-file", "-s", tree+":big.bin") == strconv.Itoa(100<<20) &&
				git("cat-file", "-p", tree+":"+last) == fmt.Sprintf("file %d\nchanged", files-1)
			if whole {
				stats := strings.Split(git("diff", "--numstat", "--no-renames", "refs/cloudfield/base", tree, "--", "src"), "\n")
				whole = len(stats) == files && !slices.ContainsFunc(stats, func(line string) bool { return !strings.HasPrefix(line, "1\t0\t") })
			}
			if whole {
				return at, previous
			}
			previous = at
		case <-timeout:
			t.Fatalf("no run.diff whose tree holds all of big.bin and the %d edited files", files)
		}
	}
}

// watchServerCopies notes, every 50 ms until the test ends, when each copy
// of a VM's objects into key's snapshot store on the server begins: its
// quarantine, objects/tmp_objdir-incoming-*, appears. copies returns the
// first and last such begin after from and no later than to, and how many
// there were.
func (h *checkoutHost) watchServerCopies(t *testing.T, key string) (copies func(from, to time.Time) (first, last time.Time, n int)) {
	t.Helper()
	objects := filepath.Join(filepath.Dir(h.repos), "checkouts", key+".diffsnap", "objects")
	var mu sync.Mutex
	seen := map[string]time.Time{}
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			entries, _ := os.ReadDir(objects)
			now := time.Now()
			mu.Lock()
			for _, entry := range entries {
				if _, ok := seen[entry.Name()]; !ok && strings.HasPrefix(entry.Name(), "tmp_objdir-incoming-") {
					seen[entry.Name()] = now
				}
			}
			mu.Unlock()
			select {
			case <-done:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}()
	t.Cleanup(func() {
		close(done)
		<-stopped
	})
	return func(from, to time.Time) (first, last time.Time, n int) {
		mu.Lock()
		defer mu.Unlock()
		for _, at := range seen {
			if !at.After(from) || at.After(to) {
				continue
			}
			n++
			if first.IsZero() || at.Before(first) {
				first = at
			}
			if at.After(last) {
				last = at
			}
		}
		return first, last, n
	}
}

// gitStepsSampler samples the git commands of the git service in the VM
// every 100 ms into /tmp/git-steps, until /tmp/steps-stop exists.
const gitStepsSampler = `(while [ ! -e /tmp/steps-stop ]; do now=$(date +%s%N); ` +
	`for p in $(cat /sys/fs/cgroup/git/cgroup.procs); do c=$(tr '\0' ' ' < /proc/$p/cmdline 2>/dev/null) && echo "$now $p $c"; done; ` +
	`sleep 0.1; done) >> /tmp/git-steps 2>/dev/null &`

// gitStepsSummary prints each run of one git command gitStepsSampler saw:
// when it began after the sampling did, how long it lasted and how many
// processes ran it.
const gitStepsSummary = `awk '
BEGIN { n = split("ls-files update-index add write-tree ls-tree diff hash-object rev-parse cat-file pack-objects for-each-ref update-ref index-pack read-tree commit-tree merge-base check-ignore", k, " "); for (i = 1; i <= n; i++) known[k[i]] = 1 }
function flush() { if (cur != "") printf "%s at %.1fs for %.1fs, %d processes\n", cur, (begin - first) / 1000, (last - begin) / 1000, procs }
{ if (first == "") first = $1 / 1e6
  label = ""; for (i = 3; i <= NF; i++) if ($i in known) { label = $i; break }
  if (label == "") next
  now = $1 / 1e6
  if (label != cur || now - last > 1000) { flush(); cur = label; begin = now; procs = 0; split("", seen) }
  if (!($2 in seen)) { seen[$2] = 1; procs++ }
  last = now }
END { flush() }' /tmp/git-steps`

// sampleGitSteps starts gitStepsSampler in the VM of key and logs its
// summary once the test ends, failed or not. It returns when sampling began.
func (h *checkoutHost) sampleGitSteps(t *testing.T, key string) time.Time {
	t.Helper()
	began := time.Now()
	h.sh(t, key, gitStepsSampler)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		code, out, errOut, err := h.e.exec(ctx, key, []string{"/bin/sh", "-c", "touch /tmp/steps-stop; sleep 0.2; " + gitStepsSummary}, "/workspace")
		if err != nil || code != 0 {
			t.Logf("git steps in the VM: %d %v: %s", code, err, errOut)
			return
		}
		t.Logf("git steps in the VM, from the start of sampling:\n%s", out)
	})
	return began
}

func waitDiff(t *testing.T, diffs <-chan events.Event, path string, within time.Duration) {
	t.Helper()
	timeout := time.After(within)
	for {
		select {
		case ev := <-diffs:
			p := ev.Payload.(events.RunDiffPayload)
			for _, f := range p.Files {
				if f.Path == path && p.Tree != "" {
					return
				}
			}
		case <-timeout:
			t.Fatalf("no run.diff with %s", path)
		}
	}
}

func TestKVMPreparedCheckoutDiskOutlivesItsLastCheckout(t *testing.T) {
	h := newCheckoutHost(t)
	const files = 2000
	ws := domain.WorkspaceID("wskept" + strconv.Itoa(files))
	base := h.workspace(t, ws, files)
	prefix := fmt.Sprintf("run-vmkp-%x", time.Now().Unix())
	built := h.session(t, ws, prefix+"-a", base)
	prepared := filepath.Join(filepath.Dir(h.repos), "vm", "images", "prepared", "checkout-"+string(ws)+"-"+base+"-1000-1000.xfs", "disk.raw")
	before, err := os.Stat(prepared)
	if err != nil {
		t.Fatal(err)
	}
	// The session's final commit, as finalize makes it, lets its checkout go.
	if _, err = h.git.CommitAll(t.Context(), domain.RunID(prefix+"-a"), "cloudfield: a task", domain.GitIdentity{Name: "Member", Email: "member@localhost"}, nil); err != nil {
		t.Fatal(err)
	}
	if err = h.e.destroy(t.Context(), prefix+"-a"); err != nil {
		t.Fatal(err)
	}
	// A retained checkout links to the prepared disk too; only the kept
	// link is left once it is removed.
	if err = h.git.RemoveRunCheckout(t.Context(), domain.RunID(prefix+"-a")); err != nil {
		t.Fatal(err)
	}
	if err = h.e.cfg.Images.Sweep(); err != nil {
		t.Fatal(err)
	}
	kept := h.session(t, ws, prefix+"-b", base)
	after, err := os.Stat(prepared)
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("the prepared disk of the base was built again after its only checkout was removed: %v", err)
	}
	t.Logf("%d files: creating the VM took %s with the prepared checkout disk built in it, and %s for the next session after the first one's VM and checkout were removed", files, built, kept)
}

func hasEntry(entries []gitengine.TreeEntry, name string) bool {
	for _, e := range entries {
		if e.Name == name {
			return true
		}
	}
	return false
}

// TestKVMSnapshotNowRecordsBeforeItReturns has a real guest snapshot a change
// its watch saw when the server asks, as before a message, and the server
// record it before the call returns, sooner than the watch's own timer.
func TestKVMSnapshotNowRecordsBeforeItReturns(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wssnapnow")
	base := h.workspace(t, ws, 10)
	key := fmt.Sprintf("run-vmnow-%x", time.Now().Unix())
	run := domain.RunID(key)
	h.session(t, ws, key, base)
	h.sh(t, key, "echo one > first.txt")
	waitDiff(t, h.diffs, "first.txt", time.Minute)
	// Past half the guest's 10-second MinInterval an early snapshot may go;
	// the watch's own waits for all of it.
	time.Sleep(6 * time.Second)
	written := time.Now()
	h.sh(t, key, "echo two > before-message.txt")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if changed, ok := h.git.LastFileChange(run); ok && !changed.Before(written) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the guest never reported writing before-message.txt")
		}
	}
	h.git.SnapshotNow(t.Context(), run)
	store := filepath.Join(filepath.Dir(h.repos), "checkouts", key+".diffsnap")
	if got := hostGit(t, store, "ls-tree", "--name-only", "refs/cloudfield/published", "before-message.txt"); got != "before-message.txt" {
		t.Fatalf("SnapshotNow returned before the server recorded the change the guest's watch saw: %q", got)
	}
}
