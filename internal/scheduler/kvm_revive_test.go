//go:build kvm

package scheduler

import (
	"context"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
)

// TestKVMASessionWhoseVMDiedIsStartedAgain ends the real VM of an awake
// session, by a kill of its unit and by a panic of its guest. The session
// comes back in the same VM on its disks, with its conversation, a changed
// tracked file and a file git ignores, and its agent takes a turn for the
// one message that tells it the cause. The second death ends the session,
// with its work published.
func TestKVMASessionWhoseVMDiedIsStartedAgain(t *testing.T) {
	kill := func(t *testing.T, _ *vm.Runtime, cid runtime.ID) {
		if out, err := exec.Command("systemctl", "kill", "--signal=SIGKILL", "cloudfield-"+string(cid)+".service").CombinedOutput(); err != nil {
			t.Fatalf("kill the session's VM: %v: %s", err, out)
		}
	}
	for _, death := range []struct {
		name, cause string
		end         func(*testing.T, *vm.Runtime, runtime.ID)
	}{
		{"killed", "killed by signal 9", kill},
		{"panic", "Guest kernel panic", func(t *testing.T, vms *vm.Runtime, cid runtime.ID) {
			// The guest's kernel panics when its init, the helper, exits.
			// The helper passes most other signals to the agent.
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			_, err := vms.ExecAttached(ctx, cid, runtime.AttachedExec{Argv: []string{"/bin/sh", "-c", "kill -ABRT 1"}, User: "0:0", WorkingDir: "/"})
			t.Logf("the exec that ends the guest's init: %v", err)
		}},
	} {
		t.Run(death.name, func(t *testing.T) {
			e, vms := kvmGitEnv(t, func(*vm.Config) {}, func(*Config) {})
			e.mail(t, e.sched, &atomic.Bool{})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
			defer cancel()
			run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
			if err != nil {
				t.Fatal(err)
			}
			sc, err := e.sched.readSidecar(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			cid := runtime.ID(sc.ContainerID)
			t.Cleanup(func() {
				cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
				defer ccancel()
				_ = vms.Destroy(cctx, cid)
			})
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			conversation := e.sched.acp.session(run.ID).SessionID()
			const read = "cat README kept.log && git status --short"
			kvmSh(t, vms, cid, e.cfg.WorktreeMount, "echo changed >> README && echo '*.log' >> .git/info/exclude && echo ignored > kept.log && sync")
			want := kvmSh(t, vms, cid, e.cfg.WorktreeMount, read)

			died := time.Now()
			death.end(t, vms, cid)
			for {
				page, historyErr := e.sched.ACPHistory(run.ID, 0, 0)
				if historyErr == nil && turnEnded("end_turn", 2)(page.Items) {
					break
				}
				if time.Since(died) > 4*time.Minute {
					row, getErr := e.db.GetRun(ctx, run.ID)
					t.Fatalf("the session whose VM died took no turn: %+v, %v, sleep %+v", row, getErr, e.sched.Sleep(run.ID))
				}
				time.Sleep(100 * time.Millisecond)
			}
			t.Logf("the agent had answered the notice %s after its VM's death", time.Since(died).Round(time.Millisecond))
			if got := e.inbox(t, run.ID); len(got) != 1 || !strings.Contains(got[0].Body, death.cause) {
				t.Fatalf("inbox = %+v, want one notice with the cause %q", got, death.cause)
			}
			if got := e.sched.acp.session(run.ID).SessionID(); got != conversation {
				t.Fatalf("the agent runs conversation %s, want %s", got, conversation)
			}
			if got := kvmSh(t, vms, cid, e.cfg.WorktreeMount, read); got != want || !strings.Contains(got, "M README") {
				t.Fatalf("the checkout holds %q, want %q", got, want)
			}
			if said, ended := kvmTurn(t, e, run.ID, 3, "after the revive"); !ended {
				t.Fatalf("the prompt after the revive was not answered: %q", said)
			}

			kill(t, vms, cid)
			var row *domain.Run
			for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(time.Second) {
				if row, err = e.db.GetRun(t.Context(), run.ID); err == nil && row.Status.Terminal() {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the session whose VM died again = %+v, %v; want it ended", row, err)
				}
			}
			if row.Status != domain.RunFailed || !strings.Contains(row.Reason, "killed by signal 9") {
				t.Fatalf("the session whose VM died again ended %s, %q; want failed with the cause", row.Status, row.Reason)
			}
			repo, err := e.cfg.Git.(*gitengine.Engine).InitWorkspaceRepo(t.Context(), e.ws.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got := kvmHostGit(t, repo, "show", "refs/heads/"+row.Branch+":README"); !strings.Contains(got, "changed") {
				t.Fatalf("the session's branch has README %q, want the change its agent made", got)
			}
		})
	}
}
