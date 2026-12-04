//go:build kvm

package scheduler

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/evidence"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// countedVMs counts how often a saved VM is run again.
type countedVMs struct {
	*vm.Runtime
	restores, boots atomic.Int32
}

func (r *countedVMs) Restore(ctx context.Context, id runtime.ID) error {
	r.restores.Add(1)
	return r.Runtime.Restore(ctx, id)
}

func (r *countedVMs) BootForCapture(ctx context.Context, id runtime.ID) error {
	r.boots.Add(1)
	return r.Runtime.BootForCapture(ctx, id)
}

// kvmEnded is what a person or a lead reads of an ended session, and what
// ending it cost.
type kvmEnded struct {
	status     domain.RunStatus
	reason     string
	lastCommit string
	// tip is the run branch in the workspace's repository, tipSubject and
	// tipFiles its commit's subject and the files of its tree.
	tip, tipSubject, tipFiles string
	// evidence is the tree of the one evidence packet's retained revision,
	// with the packet's base, its changed files and its sources.
	evidence string
	// changes is the patch the Changes view shows: of the last diff
	// snapshot once the VM is down.
	changes string
	// took is from the kill or close to the evidence being captured, and
	// cpu what every session VM on the host used meanwhile.
	took, cpu time.Duration
}

func kvmVMCPU(t *testing.T) time.Duration {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", runtime.SessionSlice, "cpu.stat"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if usec, ok := strings.CutPrefix(line, "usage_usec "); ok {
			n, parseErr := strconv.ParseInt(usec, 10, 64)
			if parseErr != nil {
				t.Fatal(parseErr)
			}
			return time.Duration(n) * time.Microsecond
		}
	}
	t.Fatalf("no usage_usec in the session slice's cpu.stat: %q", data)
	return 0
}

// TestKVMEndingASavedSessionWithNothingUncommittedDoesNotRunItsVM ends, by
// kill and by close, three Enhanced sessions in real VMs whose checkouts
// live on the VMs' disks, each after its agent committed the same work: one
// awake, one saved to disk, and one saved to disk with an uncommitted file
// besides. Ending the saved session must not restore or boot its VM, and
// must leave the same status, reason, branch, last commit, evidence and
// Changes view as ending the awake one. The session with the uncommitted file is woken, and
// its file is in the commit the end makes. After a close the saved session
// is relaunched from its disks, which must hold the agent's commit. A
// fourth session, saved like the second, is woken by a prompt instead, and
// its agent must answer: the save froze its processes.
func TestKVMEndingASavedSessionWithNothingUncommittedDoesNotRunItsVM(t *testing.T) {
	for _, how := range []string{"close", "kill"} {
		t.Run(how, func(t *testing.T) { kvmEndSaved(t, how) })
	}
}

func kvmEndSaved(t *testing.T, how string) {
	var vms *countedVMs
	e := kvmEnhancedScheduler(t, true, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = 2*time.Second, 0
		vms = &countedVMs{Runtime: cfg.Runtime.(*vm.Runtime)}
		cfg.Runtime = vms
	})
	engine := e.cfg.Git.(*gitengine.Engine)
	service, err := evidence.New(evidence.Config{
		Store: e.db, Runs: e.db, Git: engine, Artifacts: e.sched, EvidenceDir: t.TempDir(), AuthorizationMu: &ctxlock.Mutex{},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.sched.UseEvidence(service)

	repos := filepath.Join(os.Getenv("AETHER_VM_TEST_DIR"), "repos")
	repo := filepath.Join(repos, string(e.ws.ID)+".git")
	git := func(dir string, args ...string) string {
		t.Helper()
		out, gitErr := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@localhost"}, args...)...).CombinedOutput()
		if gitErr != nil {
			t.Fatalf("git %v: %v: %s", args, gitErr, out)
		}
		return strings.TrimSpace(string(out))
	}
	seed := t.TempDir()
	git(seed, "init", "--quiet", "--initial-branch=main")
	if err = os.WriteFile(filepath.Join(seed, "README.md"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(seed, "add", ".")
	git(seed, "commit", "--quiet", "-m", "seed")
	if err = os.MkdirAll(repos, 0o755); err != nil {
		t.Fatal(err)
	}
	git(repos, "clone", "--quiet", "--bare", seed, repo)
	e.base.mu.Lock()
	e.base.result.Commit = git(repo, "rev-parse", "main")
	e.base.mu.Unlock()

	// The same commit in every session: same tree, parent, author and dates.
	const work = `set -e
echo done > result.txt
git add -A
GIT_AUTHOR_DATE=2026-01-01T00:00:00Z GIT_COMMITTER_DATE=2026-01-01T00:00:00Z git -c user.name=Agent -c user.email=agent@localhost commit -qm 'agent work'`
	guest := func(cid runtime.ID, script string) string {
		t.Helper()
		code, stdout, stderr, execErr := vms.Exec(t.Context(), cid, []string{"/bin/sh", "-c", script}, "/workspace")
		if execErr != nil || code != 0 {
			t.Fatalf("%s: exit %d, %v: %s%s", script, code, execErr, stdout, stderr)
		}
		return strings.TrimSpace(stdout)
	}
	save := func(run domain.RunID) {
		t.Helper()
		start := time.Now()
		for deadline := start.Add(3 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
			e.sched.sleepIdle(t.Context())
			if state := e.sched.Sleep(run); state.AsleepSince != nil && state.Saved && !state.InMemory {
				t.Logf("%s was saved to disk %s after its commit", run, time.Since(start).Round(time.Millisecond))
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s is %+v, want it saved to disk", run, e.sched.Sleep(run))
			}
		}
	}
	end := func(run domain.RunID) kvmEnded {
		t.Helper()
		cpu, start := kvmVMCPU(t), time.Now()
		if endErr := e.end(t, run, how); endErr != nil {
			t.Fatalf("%s: %v", how, endErr)
		}
		var packets []*store.EvidencePacket
		for deadline := start.Add(3 * time.Minute); len(packets) == 0; time.Sleep(20 * time.Millisecond) {
			page, listErr := e.db.ListEvidencePackets(t.Context(), e.ws.ID, run, "", 10)
			if listErr != nil {
				t.Fatal(listErr)
			}
			packets = page.Items
			if time.Now().After(deadline) {
				got, _ := e.db.GetRun(t.Context(), run)
				t.Fatalf("no evidence of %s, which is %s (%s)", run, got.Status, got.Reason)
			}
		}
		got := e.waitTerminal(t, run)
		ended := kvmEnded{status: got.Status, reason: got.Reason, lastCommit: got.LastCommit, took: time.Since(start), cpu: kvmVMCPU(t) - cpu}
		ended.tip = git(repo, "rev-parse", "refs/heads/"+got.Branch)
		ended.tipSubject = git(repo, "log", "-1", "--format=%s", ended.tip)
		ended.tipFiles = git(repo, "ls-tree", "-r", "--name-only", ended.tip)
		if len(packets) != 1 {
			t.Fatalf("%d evidence packets of %s, want one", len(packets), run)
		}
		p := packets[0]
		ended.evidence = strings.Join([]string{
			"tree " + git(repo, "rev-parse", p.RetainedRevision+"^{tree}"), "base " + p.BaseRevision, "availability " + string(p.Availability),
		}, "\n")
		for _, f := range p.ChangedFiles {
			ended.evidence += fmt.Sprintf("\nfile %+v", f)
		}
		for _, src := range p.Sources {
			ended.evidence += "\nsource " + src.Name + " " + strconv.FormatBool(src.Available)
		}
		patch, patchErr := engine.RunPatch(t.Context(), run, gitengine.PatchRequest{})
		if patchErr != nil {
			t.Fatalf("the Changes view of %s: %v", run, patchErr)
		}
		ended.changes = patch.Text
		return ended
	}

	run, cid := e.kvmLaunch(t)
	guest(cid, work)
	awake := end(run.ID)
	t.Logf("%s of the awake session: %s, %s of VM CPU", how, awake.took.Round(time.Millisecond), awake.cpu.Round(time.Millisecond))
	if awake.tipSubject != "agent work" || awake.lastCommit != awake.tip {
		t.Fatalf("the awake session ended with branch tip %q and last commit %s, tip %s; want the agent's commit as both", awake.tipSubject, awake.lastCommit, awake.tip)
	}
	if !strings.Contains(awake.changes, "+++ b/result.txt") {
		t.Fatalf("the Changes view of the awake session reads %q; want result.txt in it", awake.changes)
	}

	run, cid = e.kvmLaunch(t)
	guest(cid, work)
	save(run.ID)
	restores, boots := vms.restores.Load(), vms.boots.Load()
	saved := end(run.ID)
	t.Logf("%s of the session saved to disk: %s, %s of VM CPU, %d restores, %d capture boots",
		how, saved.took.Round(time.Millisecond), saved.cpu.Round(time.Millisecond), vms.restores.Load()-restores, vms.boots.Load()-boots)
	if vms.restores.Load() != restores || vms.boots.Load() != boots {
		t.Errorf("the %s restored the saved VM %d times and booted it %d times; want it left as it was", how, vms.restores.Load()-restores, vms.boots.Load()-boots)
	}
	saved.took, saved.cpu, awake.took, awake.cpu = 0, 0, 0, 0
	t.Logf("the session ended asleep reads %+v", saved)
	if saved != awake {
		t.Errorf("the session ended asleep differs from the one ended awake:\nasleep %+v\nawake  %+v", saved, awake)
	}
	if how == "close" {
		if _, err = e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatalf("relaunch the session closed asleep: %v", err)
		}
		if got := guest(cid, "git log -1 --format=%s; git status --porcelain"); got != "agent work" {
			t.Errorf("relaunched from its disks, the checkout's last commit and status read %q; want the agent's commit and nothing uncommitted", got)
		}
	}

	if how == "kill" {
		run, cid = e.kvmLaunch(t)
		guest(cid, work)
		save(run.ID)
		start := time.Now()
		if _, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "to the saved session"}, false, nil); err != nil {
			t.Fatalf("a prompt to the session saved with its processes frozen: %v", err)
		}
		waitItems(t, e.sched, run.ID, "the turn after the wake", turnEnded("end_turn", 2))
		t.Logf("a prompt woke the session saved with nothing uncommitted, and its turn had ended after %s", time.Since(start).Round(time.Millisecond))
		if got := guest(cid, "git log -1 --format=%s; git status --porcelain"); got != "agent work" {
			t.Errorf("woken, the checkout's last commit and status read %q; want the agent's commit and nothing uncommitted", got)
		}
	}

	run, cid = e.kvmLaunch(t)
	guest(cid, work)
	guest(cid, "echo draft > scratch.txt")
	save(run.ID)
	restores = vms.restores.Load()
	dirty := end(run.ID)
	t.Logf("%s of the session saved with an uncommitted file: %s, %s of VM CPU, %d restores",
		how, dirty.took.Round(time.Millisecond), dirty.cpu.Round(time.Millisecond), vms.restores.Load()-restores)
	if vms.restores.Load() != restores+1 {
		t.Errorf("the %s restored the VM that held uncommitted work %d times, want once", how, vms.restores.Load()-restores)
	}
	if !strings.HasPrefix(dirty.tipSubject, "wip: ") || !strings.Contains(dirty.tipFiles, "scratch.txt") || git(repo, "show", dirty.tip+":scratch.txt") != "draft" {
		t.Errorf("the branch of the session saved with an uncommitted file ends in %q with files %q; want a wip commit that holds scratch.txt", dirty.tipSubject, dirty.tipFiles)
	}
}
