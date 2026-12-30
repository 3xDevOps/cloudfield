//go:build kvm

package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
)

// TestKVMASizeChangeRestartsTheVMOnItsDisks has the agent's session take
// mem-2 in a real VM: the guest boots again with twice the memory, a file
// git ignores in the checkout and a file in the home are as they were, the
// agent answers the next prompt with its conversation, and an ask right
// after is too soon. It logs how long the restart and the next answer took
// from the ask.
func TestKVMASizeChangeRestartsTheVMOnItsDisks(t *testing.T) {
	kvmResizeCheckout(t, false)
}

func TestKVMResizeRollback(t *testing.T) {
	kvmResizeCheckout(t, true)
}

type failLargerBoot struct{ *vm.Runtime }

func (r failLargerBoot) Start(ctx context.Context, id runtime.ID) error {
	limit, err := r.MemoryLimit(ctx, id)
	if err != nil {
		return err
	}
	if limit == 2<<30 {
		return errors.New("injected failure at mem-2")
	}
	return r.Runtime.Start(ctx, id)
}

func kvmResizeCheckout(t *testing.T, rollback bool) {
	t.Helper()
	sizes, err := ParseSizes("mem-2")
	if err != nil {
		t.Fatal(err)
	}
	e, vms := kvmGitEnv(t, func(*vm.Config) {}, func(cfg *Config) {
		cfg.Sizes = sizes
		if rollback {
			cfg.Runtime = failLargerBoot{cfg.Runtime.(*vm.Runtime)}
		}
		// The mock agent restores its conversation in a new process.
		cfg.sleepAnyAgent = true
		// The tests' /proc stand-in has no meminfo; the restart is
		// admitted against this host's memory.
		cfg.hostMemory = func() (total, available uint64, err error) { return sysstats.HostMemory("/proc") }
	})
	run, cid := kvmLaunchEnhanced(t, e, vms)
	ctx := t.Context()
	limits, ok := e.cfg.Runtime.(runtime.MemoryLimitRuntime)
	if !ok {
		t.Fatal("the VM runtime changes no memory limit")
	}
	guest := func(script string) string {
		t.Helper()
		code, stdout, stderr, execErr := e.cfg.Runtime.Exec(ctx, cid, []string{"/bin/sh", "-c", script}, "")
		if execErr != nil || code != 0 {
			t.Fatalf("%s: exit %d, %v: %s", script, code, execErr, stderr)
		}
		return strings.TrimSpace(stdout)
	}
	// boot is the guest's boot, its session's memory limit and its memory.
	boot := func() (id string, limit, total int64) {
		t.Helper()
		fields := strings.Fields(guest("cat /proc/sys/kernel/random/boot_id /sys/fs/cgroup/session/memory.max; awk '/^MemTotal:/ {print $2}' /proc/meminfo"))
		if len(fields) == 3 {
			limit, _ = strconv.ParseInt(fields[1], 10, 64)
			total, _ = strconv.ParseInt(fields[2], 10, 64)
		}
		if len(fields) != 3 || limit <= 0 || total <= 0 {
			t.Fatalf("the guest's boot, memory limit and memory read %q", fields)
		}
		return fields[0], limit, total << 10
	}
	// ask has the agent run a command, in the turn after those that ended.
	ask := func(command string) string {
		t.Helper()
		page, histErr := e.sched.ACPHistory(run.ID, 0, 0)
		if histErr != nil {
			t.Fatal(histErr)
		}
		n := 1
		for turnEnded("end_turn", n)(page.Items) {
			n++
		}
		said, ended := kvmTurn(t, e, run.ID, n, acpmock.PromptRun+command)
		if !ended {
			t.Fatalf("the turn that ran %q did not end: %s", command, said)
		}
		return said
	}
	conversation := e.sched.acp.session(run.ID).SessionID()
	mark := fmt.Sprintf("kept-%d", time.Now().UnixNano())
	const read = `git -C /workspace check-ignore -q ignored.bin && cat /workspace/ignored.bin "$HOME/size-proof"`
	ask(`printf 'ignored.bin\n' > /workspace/.gitignore && echo ` + mark + `-checkout > /workspace/ignored.bin && echo ` + mark + `-home > "$HOME/size-proof" && sync`)
	if said := ask(read); !strings.Contains(said, mark+"-checkout") || !strings.Contains(said, mark+"-home") {
		t.Fatalf("the files before the restart read %q", said)
	}
	bootBefore, limitBefore, totalBefore := boot()

	asked := time.Now()
	got, err := e.sched.SetRunSize(ctx, run.ID, "", "mem-2", "the build needs it")
	if err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("the ask = %+v, %v", got, err)
	}
	e.allowSize(t, run.ID)
	var op *store.SizeOp
	for deadline := asked.Add(5 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
		ops, opsErr := e.db.SizeOpsSince(ctx, run.ID, asked.Add(-time.Minute))
		if opsErr != nil {
			t.Fatal(opsErr)
		}
		if len(ops) == 1 && ops[0].State.Ended() {
			op = ops[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("5 minutes after the ask the size operations are %+v", ops)
		}
	}
	restarted := time.Since(asked)
	wantLimit := int64(2 << 30)
	if rollback {
		wantLimit = limitBefore
		if op.State != store.SizeOpUndone || !strings.Contains(op.Detail, "injected failure at mem-2") {
			t.Fatalf("the operation ended as %+v, want rollback after the failed start", op)
		}
	} else if op.State != store.SizeOpDone {
		t.Fatalf("the operation ended as %+v, want done", op)
	}
	if said := ask(read); !strings.Contains(said, mark+"-checkout") || !strings.Contains(said, mark+"-home") {
		t.Fatalf("the files after the restart read %q, want both as written", said)
	}
	answered := time.Since(asked)
	if limit, limitErr := limits.MemoryLimit(ctx, cid); limitErr != nil || limit != wantLimit {
		t.Fatalf("the VM's memory limit = %d, %v, want %d", limit, limitErr, wantLimit)
	}
	bootAfter, limitAfter, totalAfter := boot()
	if bootAfter == bootBefore || limitBefore != 1<<30 || limitAfter != wantLimit || (!rollback && totalAfter <= totalBefore) {
		t.Fatalf("boot %s then %s, session limit %d then %d, guest memory %d then %d, want a new boot at %d",
			bootBefore, bootAfter, limitBefore, limitAfter, totalBefore, totalAfter, wantLimit)
	}
	if !rollback {
		if again, againErr := e.sched.SetRunSize(ctx, run.ID, "", launchSize, "done with it"); againErr != nil || again.Outcome != SizeTooSoon || again.Until == "" {
			t.Fatalf("an ask right after the change = %+v, %v; want too_soon with when to ask again", again, againErr)
		}
	}
	if now := e.sched.acp.session(run.ID).SessionID(); now != conversation {
		t.Fatalf("the agent runs conversation %s after the restart, not %s", now, conversation)
	}
	t.Logf("size change base to mem-2: asked to %s %s, asked to the next prompt answered %s; guest memory %d to %d bytes, session limit %d to %d",
		op.State, restarted.Round(time.Millisecond), answered.Round(time.Millisecond), totalBefore, totalAfter, limitBefore, limitAfter)
}
