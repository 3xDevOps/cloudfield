//go:build kvm

package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// kvmStopTree is a command that never ends: a shell that starts a child
// that starts a grandchild, and a process that leaves the shell's session.
// Each writes its PID, as its helper sees it, to /tmp/stop.
const kvmStopTree = `mkdir -p /tmp/stop && cd /tmp/stop && rm -f shell child grandchild left && echo $$ > shell
(echo $BASHPID > child; (echo $BASHPID > grandchild; exec sleep 600) & wait) &
setsid bash -c 'echo $$ > left; exec sleep 600' &
wait`

// TestKVMHelperCommandStop runs a command with that process tree in a
// helper of a real VM and has its caller stop waiting, once in a running
// helper and once in a frozen one, which is not thawed for the stop. When
// the call returns none of the four processes is left. A process an
// earlier command of the same helper left running, one of a second helper
// and one of the session run on, the subsession answers a prompt, and its
// end removes the helper with the cgroups of its commands.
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
		if frozen {
			if err = client.FreezeHelper(ctx, ref, true); err != nil {
				t.Fatalf("freeze the helper: %v", err)
			}
		}
		asked := time.Now()
		stopWaiting()
		err = <-done
		t.Logf("frozen %v: the call returned %s after its caller stopped waiting: %v", frozen, time.Since(asked).Round(time.Millisecond), err)
		if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "not confirmed stopped") {
			t.Errorf("frozen %v: the command whose caller stopped waiting = %v, want the caller's own reason and a confirmed stop", frozen, err)
		}
		if frozen {
			if err = client.FreezeHelper(ctx, ref, false); err != nil {
				t.Fatalf("thaw the helper: %v", err)
			}
		}
		for i, name := range []string{"shell", "child", "grandchild", "process that left the session"} {
			if runs(hid, pids[i]) {
				t.Errorf("frozen %v: the command's %s, PID %s, still runs after the stop", frozen, name, pids[i])
			}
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
