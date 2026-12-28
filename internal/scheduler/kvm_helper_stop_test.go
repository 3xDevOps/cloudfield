//go:build kvm

package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// kvmStopTree is a command that never ends: a shell that starts a child
// that starts a grandchild, and a process that leaves the shell's session.
// Each writes its PID, as its helper sees it, to /tmp/stop. None handles
// SIGTERM.
const kvmStopTree = `mkdir -p /tmp/stop && cd /tmp/stop && rm -f shell child grandchild left && echo $$ > shell
(echo $BASHPID > child; (echo $BASHPID > grandchild; exec sleep 611) & wait) &
setsid bash -c 'echo $$ > left; exec sleep 611' &
wait`

// kvmStopTreeRuns counts, from the session, the processes of kvmStopTree
// that run: a shell or a sleep whose command line names the tree's sleep.
// One that ended and is not collected has no command line.
const kvmStopTreeRuns = `n=0; for p in /proc/[0-9]*; do c=$(cat $p/comm 2>/dev/null); [ "$c" = bash ] || [ "$c" = sleep ] || continue; if tr '\0' ' ' 2>/dev/null < $p/cmdline | grep -q 'sleep 61[1]'; then n=$((n+1)); fi; done; echo $n`

// TestKVMHelperCommandStop runs a command with that process tree in a
// helper of a real VM and has its caller stop waiting, once in a running
// helper and once in a frozen one, which is not thawed for the stop. When
// the call returns none of the four processes runs. In the frozen helper
// the stop is not confirmed: the process of the guest that carries the
// command handles SIGTERM, so it ends at the thaw. A process an earlier
// command of the same helper left running, one of a second helper and one
// of the session run on, the subsession answers a prompt, and its end
// removes the helper with the cgroups of its commands.
func TestKVMHelperCommandStop(t *testing.T) {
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
	slot := kvmSlot(t, e, child.ID)
	ref := guest.HelperRef{Run: string(child.ID), Generation: slot.Generation, Incarnation: slot.Incarnation}
	client, err := vms.HelperClient(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	runs := func(id runtime.ID, pid string) bool {
		t.Helper()
		return kvmSh(t, vms, id, "/", "test -d /proc/"+pid+" && echo yes || echo no") == "yes"
	}
	const beside = `nohup sleep 600 >/dev/null 2>&1 & echo $!`
	left := map[runtime.ID]string{cid: kvmSh(t, vms, cid, "/", beside), hid: kvmSh(t, vms, hid, "/", beside), oid: kvmSh(t, vms, oid, "/", beside)}

	for _, frozen := range []bool{false, true} {
		kvmSh(t, vms, hid, "/", "rm -rf /tmp/stop")
		commandCtx, stopWaiting := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			_, _, _, execErr := vms.Exec(commandCtx, hid, []string{"/bin/bash", "-c", kvmStopTree}, "/")
			done <- execErr
		}()
		var pids []string
		for deadline := time.Now().Add(30 * time.Second); len(pids) != 4; time.Sleep(200 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("frozen %v: the command's processes wrote %v, want four PIDs", frozen, pids)
			}
			pids = strings.Fields(kvmSh(t, vms, hid, "/", "cat /tmp/stop/shell /tmp/stop/child /tmp/stop/grandchild /tmp/stop/left 2>/dev/null; true"))
		}
		if n := kvmSh(t, vms, cid, "/", kvmStopTreeRuns); n != "4" {
			t.Fatalf("frozen %v: the session counts %s processes of the command, want four", frozen, n)
		}
		if frozen {
			if err = client.FreezeHelper(ctx, ref, true); err != nil {
				t.Fatalf("freeze the helper: %v", err)
			}
		}
		asked := time.Now()
		stopWaiting()
		err = <-done
		t.Logf("frozen %v: the call returned %s after its caller stopped waiting: %v", frozen, time.Since(asked).Round(time.Millisecond), err)
		if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "not confirmed stopped") != frozen {
			t.Errorf("frozen %v: the command whose caller stopped waiting = %v, want the caller's own reason, and a confirmed stop only in the running helper", frozen, err)
		}
		if n := kvmSh(t, vms, cid, "/", kvmStopTreeRuns); n != "0" {
			t.Errorf("frozen %v: %s processes of the command run after the stop", frozen, n)
		}
		if frozen {
			if err = client.FreezeHelper(ctx, ref, false); err != nil {
				t.Fatalf("thaw the helper: %v", err)
			}
		}
		for i, name := range []string{"shell", "child", "grandchild", "process that left the session"} {
			waitFor(t, "the command's "+name+", PID "+pids[i]+", to be gone", func() bool { return !runs(hid, pids[i]) })
		}
		for id, pid := range left {
			if !runs(id, pid) {
				t.Errorf("frozen %v: the stop ended PID %s of %s, which was no part of the command", frozen, pid, id)
			}
		}
	}

	if said, ended := kvmTurn(t, e, child.ID, 2, "after the stop"); !ended {
		t.Fatalf("the subsession's turn after the stop did not end: %s", said)
	}
	if err = e.sched.Kill(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatalf("end the subsession: %v", err)
	}
	if slot = kvmSlot(t, e, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the end = %+v, want removed", slot)
	}
	for _, id := range []runtime.ID{cid, oid} {
		if !runs(id, left[id]) {
			t.Errorf("the helper's removal ended PID %s of %s", left[id], id)
		}
	}
}

// TestKVMHelperStopFreesGitLock cuts short the scheduler's own commit in a
// real helper while its git holds the index's lock: git takes the lock
// before it runs a file's clean filter, and the filter here waits on a
// FIFO nobody writes. The stop asks git to end, so the lock is gone when
// the commit's call returns, the next commit succeeds, and the helper's
// end parks a commit with the file.
func TestKVMHelperStopFreesGitLock(t *testing.T) {
	e, vms, _, child, cid, hid := kvmHelperPair(t)
	tree := e.cfg.WorktreeMount
	kvmSh(t, vms, hid, tree, `mkfifo /tmp/held && git config filter.held.clean 'cat /tmp/held >/dev/null; cat' && echo '*.held filter=held' > .gitattributes && echo kept > work.held`)
	const lock = `test -e "$(git rev-parse --git-dir)/index.lock" && echo locked || echo free`
	ctx, stopWaiting := context.WithCancel(t.Context())
	defer stopWaiting()
	done := make(chan error, 1)
	go func() { done <- e.sched.commitInHelper(ctx, hid, "cut short") }()
	for deadline := time.Now().Add(30 * time.Second); kvmSh(t, vms, hid, tree, lock) != "locked"; time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the commit never held the index's lock")
		}
	}
	stopWaiting()
	err := <-done
	t.Logf("the commit whose caller stopped waiting: %v", err)
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "not confirmed stopped") {
		t.Errorf("the commit whose caller stopped waiting = %v, want the caller's own reason and a confirmed stop", err)
	}
	if state := kvmSh(t, vms, hid, tree, lock); state != "free" {
		t.Fatalf("the index after the stop is %s, want its lock removed", state)
	}
	kvmSh(t, vms, hid, tree, `git config filter.held.clean cat`)
	if err = e.sched.commitInHelper(t.Context(), hid, "second try"); err != nil {
		t.Fatalf("the commit after the one that was cut short: %v", err)
	}
	if err = e.sched.Kill(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatalf("end the subsession: %v", err)
	}
	slot := kvmSlot(t, e, child.ID)
	if slot.State != store.HelperRemoved || slot.Head == "" {
		t.Fatalf("slot after the end = %+v, want removed with the commit its park left", slot)
	}
	if kept := kvmSh(t, vms, cid, tree, "git -c safe.directory='*' show "+slot.Head+":work.held"); kept != "kept" {
		t.Errorf("the parked commit holds %q for the file, want it as written", kept)
	}
}

// TestKVMHelperStopFrozenGit cuts the same commit short while the session
// is paused, by the scheduler's own Pause, which freezes the helper with
// it. The stop asks git and kills nothing, so the call says the stop is
// not confirmed. Once the session is resumed git removes the lock, the
// next commit succeeds, and the helper's end parks a commit with the file.
// Nothing runs in a paused session, so the lock is read only after the
// resume.
func TestKVMHelperStopFrozenGit(t *testing.T) {
	e, vms, parent, child, cid, hid := kvmHelperPair(t)
	tree := e.cfg.WorktreeMount
	kvmSh(t, vms, hid, tree, `mkfifo /tmp/held && git config filter.held.clean 'cat /tmp/held >/dev/null; cat' && echo '*.held filter=held' > .gitattributes && echo kept > work.held`)
	const lock = `test -e "$(git rev-parse --git-dir)/index.lock" && echo locked || echo free`
	ctx, stopWaiting := context.WithCancel(t.Context())
	defer stopWaiting()
	done := make(chan error, 1)
	go func() { done <- e.sched.commitInHelper(ctx, hid, "cut short") }()
	for deadline := time.Now().Add(30 * time.Second); kvmSh(t, vms, hid, tree, lock) != "locked"; time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the commit never held the index's lock")
		}
	}
	if err := e.sched.Pause(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatalf("pause the session: %v", err)
	}
	stopWaiting()
	err := <-done
	t.Logf("the commit whose caller stopped waiting in the paused session: %v", err)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "not confirmed stopped") {
		t.Errorf("the commit whose caller stopped waiting in the paused session = %v, want the caller's own reason and a stop that is not confirmed", err)
	}
	if err = e.sched.Resume(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatalf("resume the session: %v", err)
	}
	waitFor(t, "git to remove the index's lock once it runs again", func() bool { return kvmSh(t, vms, hid, tree, lock) == "free" })
	kvmSh(t, vms, hid, tree, `git config filter.held.clean cat`)
	if err = e.sched.commitInHelper(t.Context(), hid, "second try"); err != nil {
		t.Fatalf("the commit after the one that was cut short: %v", err)
	}
	if err = e.sched.Kill(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatalf("end the subsession: %v", err)
	}
	slot := kvmSlot(t, e, child.ID)
	if slot.State != store.HelperRemoved || slot.Head == "" {
		t.Fatalf("slot after the end = %+v, want removed with the commit its park left", slot)
	}
	if kept := kvmSh(t, vms, cid, tree, "git -c safe.directory='*' show "+slot.Head+":work.held"); kept != "kept" {
		t.Errorf("the parked commit holds %q for the file, want it as written", kept)
	}
}
