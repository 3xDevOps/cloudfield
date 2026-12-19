//go:build kvm

package vm

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// TestKVMDiskBudgetFailsWritesAndGivesThemBack gives a session a disk
// budget 768 MiB above what its disks hold. Its user fills /tmp until the
// write fails with the guest's No space left on device, 512 MiB short of
// the limit, which the helper keeps for the checkouts: the session runs on,
// and its checkout still takes a write and a commit. A delete gives /tmp
// room again, and a limit of 0 lifts the budget.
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
	used := all[id].Own()
	const room, tmpRoom = 768 << 20, 256 << 20
	if err = r.SetDiskBudget(t.Context(), id, used+room, used); err != nil {
		t.Fatal(err)
	}

	code, out, errOut, err := h.e.exec(t.Context(), key, []string{"/bin/sh", "-c", "dd if=/dev/zero of=/tmp/fill bs=1M"}, "/workspace")
	if err != nil || code == 0 || !strings.Contains(errOut, "No space left on device") {
		t.Fatalf("a write to /tmp past the budget: exit %d, %v: %s%s; want the guest's No space left on device", code, err, out, errOut)
	}
	wrote, err := strconv.ParseInt(h.sh(t, key, "stat -c %s /tmp/fill"), 10, 64)
	if err != nil || wrote > tmpRoom+8<<20 || wrote < tmpRoom-64<<20 {
		t.Errorf("/tmp took %d bytes before the write failed, %v; want about %d", wrote, err, tmpRoom)
	}
	t.Logf("/tmp took %d MiB of the %d MiB budget", wrote>>20, room>>20)
	avail, err := strconv.ParseInt(h.sh(t, key, "echo $(( $(stat -f -c %a /tmp) * $(stat -f -c %S /tmp) ))"), 10, 64)
	if err != nil || avail >= 1<<20 {
		t.Errorf("at the limit df shows %d bytes available in /tmp, %v; want under 1 MiB", avail, err)
	}
	if info, inspectErr := h.e.inspect(t.Context(), key); inspectErr != nil || info.Exited {
		t.Fatalf("at the limit the VM reports %+v, %v; want its main process running", info, inspectErr)
	}

	h.sh(t, key, "head -c 134217728 /dev/urandom > room.bin && rm room.bin && echo edit >> src/0/f0.txt && "+
		"git add src && git -c user.name=Agent -c user.email=agent@localhost commit -qm 'at the limit'")
	h.sh(t, key, "rm /tmp/fill && head -c 1048576 /dev/zero > /tmp/again")

	if err = r.SetDiskBudget(t.Context(), id, 0, 0); err != nil {
		t.Fatal(err)
	}
	h.sh(t, key, "head -c 1073741824 /dev/zero > /tmp/large && rm /tmp/large")
}
