//go:build kvm

package scheduler

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// TestKVMHelperFiles steers a subsession that runs as a helper in its
// session's real VM, which makes the server write the co-author list of
// the subsession's session directory. The helper reads the new list at
// both paths of the directory, in a process that ran before the write too,
// still writes nothing there and still reaches the host over the
// directory's socket. A second helper of the session and the session
// itself read the lists they had.
func TestKVMHelperFiles(t *testing.T) {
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

	const (
		list    = "cat " + coordtransport.MountDir + "/co-authors"
		renamed = "cat " + coordtransport.CloudfieldMountDir + "/co-authors"
		watch   = `nohup bash -c 'while :; do cat ` + coordtransport.MountDir + `/co-authors >/tmp/seen.new 2>/dev/null && mv /tmp/seen.new /tmp/seen; sleep 0.2; done' >/dev/null 2>&1 &`
		write   = `for f in ` + coordtransport.MountDir + `/co-authors ` + coordtransport.MountDir + `/new; do touch "$f" 2>/dev/null && echo "wrote $f"; done; true`
	)
	before := map[runtime.ID]string{}
	for _, id := range []runtime.ID{cid, hid, oid} {
		before[id] = kvmSh(t, vms, id, "/", list)
		if strings.Contains(before[id], "bob@example.com") {
			t.Fatalf("%s names the steerer before the steer: %q", id, before[id])
		}
	}
	kvmSh(t, vms, hid, "/", watch)
	waitFor(t, "the helper's process to read the list as it was", func() bool {
		return kvmSh(t, vms, hid, "/", "cat /tmp/seen 2>/dev/null || echo unread") == before[hid]
	})

	bob := newSteerer(t, e, "Bob", "Bob Steer", "bob@example.com")
	e.sched.RecordSteer(ctx, child.ID, bob.ID)
	for _, read := range []string{list, renamed, "cat /tmp/seen 2>/dev/null; true"} {
		waitFor(t, "the helper to read the steerer by "+read, func() bool {
			return strings.Contains(kvmSh(t, vms, hid, "/", read), "bob@example.com")
		})
	}
	for _, id := range []runtime.ID{cid, oid} {
		if got := kvmSh(t, vms, id, "/", list); got != before[id] {
			t.Errorf("after the steer of the subsession %s reads %q, want what it had, %q", id, got, before[id])
		}
	}
	if got := kvmSh(t, vms, hid, "/", write); got != "" {
		t.Errorf("the helper %s", got)
	}
	if got, want := kvmSh(t, vms, hid, "/", kvmSocketCall), string(child.ID)+" answered"; got != want {
		t.Errorf("after the write the helper's call over its session directory's socket was answered %q, want %q", got, want)
	}
}
