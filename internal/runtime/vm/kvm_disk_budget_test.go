//go:build kvm

package vm

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// TestKVMDiskBudgetFailsWritesAndGivesThemBack gives a session a disk
// budget 768 MiB above what its disks hold, renewed every second with what
// the host measures, as the server's guard does. Its user fills /tmp until
// the write fails with the guest's No space left on device at the limit:
// the session runs on, and its checkout, which takes 512 MiB past the
// limit, still takes a write and a commit until it too is full. A delete
// gives /tmp room again, and a limit of 0 lifts the budget. Every write
// asks for a GiB more than its room, so one the guest lets through ends by
// itself.
func TestKVMDiskBudgetFailsWritesAndGivesThemBack(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wsbudget")
	base := h.workspace(t, ws, 20)
	key := fmt.Sprintf("run-vmbudget-%x", time.Now().Unix())
	h.session(t, ws, key, base, runtime.Mount{HostPath: t.TempDir(), ContainerPath: "/tmp", Kind: runtime.MountScratch})
	r := &Runtime{vms: h.e}
	id := runtime.ID(idPrefix + key)
	all, err := h.e.diskUse()
	if err != nil {
		t.Fatal(err)
	}
	const room = 768 << 20
	limit := all[id].Own() + room
	// The guest drops a budget nobody renewed for 30 seconds, and the server
	// renews it with what the host measures.
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			held, useErr := h.e.diskUse()
			if useErr == nil {
				useErr = r.SetDiskBudget(t.Context(), id, limit, held[id].Own())
			}
			if useErr != nil {
				t.Errorf("renew the budget: %v", useErr)
			}
			select {
			case <-stop:
				return
			case <-time.After(time.Second):
			}
		}
	}()
	stopRenewing := sync.OnceFunc(func() {
		close(stop)
		<-stopped
	})
	defer stopRenewing()
	eventually(t, h.e, key, fmt.Sprintf("[ $(( $(stat -f -c %%a /tmp) * $(stat -f -c %%S /tmp) )) -le %d ] && echo held", room), "held")

	fill := func(path string) int64 {
		t.Helper()
		code, out, errOut, execErr := h.e.exec(t.Context(), key, []string{"/bin/sh", "-c", "dd if=/dev/zero of=" + path + " bs=1M count=1792"}, "/workspace")
		if execErr != nil || code == 0 || !strings.Contains(errOut, "No space left on device") {
			t.Fatalf("a write to %s past its room: exit %d, %v: %s%s; want the guest's No space left on device", path, code, execErr, out, errOut)
		}
		wrote, statErr := strconv.ParseInt(h.sh(t, key, "stat -c %s "+path), 10, 64)
		if statErr != nil {
			t.Fatal(statErr)
		}
		return wrote
	}
	// The host measures a write once the guest flushed it, so a renewal can
	// give a writer what its page cache still holds.
	if wrote := fill("/tmp/fill"); wrote < room-64<<20 || wrote >= 1792<<20 {
		t.Errorf("/tmp took %d MiB before the write failed; want about %d", wrote>>20, room>>20)
	} else {
		t.Logf("/tmp took %d MiB of the %d MiB budget", wrote>>20, room>>20)
	}
	if info, inspectErr := h.e.inspect(t.Context(), key); inspectErr != nil || info.Exited {
		t.Fatalf("at the limit the VM reports %+v, %v; want its main process running", info, inspectErr)
	}

	h.sh(t, key, "head -c 134217728 /dev/urandom > room.bin && rm room.bin && echo edit >> src/0/f0.txt && "+
		"git add src && git -c user.name=Agent -c user.email=agent@localhost commit -qm 'at the limit'")
	if wrote := fill("fill"); wrote >= 1792<<20 {
		t.Errorf("the checkout took %d MiB past the limit; want its 512 MiB commit room and no more", wrote>>20)
	} else {
		t.Logf("the checkout took %d MiB past the limit", wrote>>20)
	}
	h.sh(t, key, "rm fill /tmp/fill && head -c 1048576 /dev/zero > /tmp/again")

	stopRenewing()
	if err = r.SetDiskBudget(t.Context(), id, 0, 0); err != nil {
		t.Fatal(err)
	}
	h.sh(t, key, "head -c 1073741824 /dev/zero > /tmp/large && rm /tmp/large")
}
