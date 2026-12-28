//go:build kvm

package vm

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"golang.org/x/sys/unix"
)

// TestKVMDiskBudgetFailsWritesAndGivesThemBack gives a session a disk
// budget 256 MiB above what its disks hold, renewed every second with what
// the host measures, as the server's guard does. Its user fills /tmp until
// the write fails with the guest's No space left on device at the limit:
// the session runs on, and its checkout, which takes 512 MiB past the
// limit, still takes a write and a commit until it too is full. A delete
// gives /tmp room again, and once /tmp is full again a limit of 0 lets the
// write through that it refused. On an XFS checkout a working copy made at
// the limit fails as a write does, leaving nothing, and is made once files
// are deleted. Every write is bounded in size and time, so one the guest
// lets through or that stalls ends the test, which then logs the guest's
// disks and the host's room.
func TestKVMDiskBudgetFailsWritesAndGivesThemBack(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wsbudget")
	base := h.workspace(t, ws, 20)
	key := fmt.Sprintf("run-vmbudget-%x", time.Now().Unix())
	h.session(t, ws, key, base, runtime.Mount{HostPath: t.TempDir(), ContainerPath: "/tmp", Kind: runtime.MountScratch})
	r := &Runtime{vms: h.e}
	id := runtime.ID(idPrefix + key)
	// run runs script in the guest for at most two minutes, the guest's own
	// timeout one under the host's, also from a cleanup, whose test's
	// context has ended.
	run := func(script string) (int, string, string, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 2*time.Minute)
		defer cancel()
		return h.e.exec(ctx, key, []string{"timeout", "110", "/bin/sh", "-c", script}, "/workspace")
	}
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		code, out, errOut, err := run("df -k / /tmp /workspace 2>&1; stat -f /workspace 2>&1; grep -H . /sys/fs/ext4/*/reserved_clusters 2>&1; dmesg 2>&1 | tail -40")
		t.Logf("the guest's disks: exit %d, error %v, stdout %q, stderr %q", code, err, out, errOut)
		for _, dir := range []string{filepath.Dir(h.e.path(key, consoleLog)), filepath.Dir(os.Getenv("TMPDIR"))} {
			var st unix.Statfs_t
			err := unix.Statfs(dir, &st)
			t.Logf("the host has %d MiB free under %s: %v", int64(st.Bavail)*st.Bsize>>20, dir, err)
		}
		console, _ := os.ReadFile(h.e.path(key, consoleLog))
		t.Logf("the console's tail:\n%s", console[max(len(console)-4096, 0):])
	})
	sh := func(script string) string {
		t.Helper()
		code, out, errOut, err := run(script)
		if err != nil || code != 0 {
			t.Fatalf("%s: %d %v: %s%s", script, code, err, out, errOut)
		}
		return strings.TrimSpace(out)
	}
	all, err := h.e.diskUse()
	if err != nil {
		t.Fatal(err)
	}
	const room = 256 << 20
	limit := all[id].Own() + room
	// The guest drops a budget nobody renewed for 30 seconds, and the server
	// renews it with what the host measures. renew returns what it left of
	// the limit, and renewing is held from a measure until its budget
	// arrived.
	var renewing sync.Mutex
	renew := func() (int64, error) {
		held, useErr := h.e.diskUse()
		if useErr != nil {
			return 0, useErr
		}
		return limit - held[id].Own(), r.SetDiskBudget(t.Context(), id, limit, held[id].Own())
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			renewing.Lock()
			_, useErr := renew()
			renewing.Unlock()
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

	// fill writes to path until the guest refuses, asking for a GiB more
	// than any room it has, and returns what it took.
	fill := func(path string) int64 {
		t.Helper()
		code, out, errOut, execErr := run("dd if=/dev/zero of=" + path + " bs=1M count=1792")
		if execErr != nil || code == 0 || !strings.Contains(errOut, "No space left on device") {
			t.Fatalf("a write to %s past its room: exit %d, %v: %s%s; want the guest's No space left on device", path, code, execErr, out, errOut)
		}
		wrote, statErr := strconv.ParseInt(sh("stat -c %s "+path), 10, 64)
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

	sh("head -c 33554432 /dev/urandom > room.bin && rm room.bin && echo edit >> src/0/f0.txt && " +
		"git add src && git -c user.name=Agent -c user.email=agent@localhost commit -qm 'at the limit'")
	// The checkout is XFS where the runner has mkfs.xfs, held by its
	// reserved block pool, and ext4 elsewhere.
	checkoutFS := sh("stat -f -c %T .")
	// A renewal gives a writer back what the host does not measure yet: the
	// page cache's dirty data, the blocks XFS reserved past a growing file's
	// end, and what is written between the measure and the budget's arrival.
	// None has a bound a test can hold a fill to. So every disk is flushed
	// first, and the checkout is filled past the page cache, a second at a
	// time and each under a budget sent while nothing writes: each budget
	// counts all the file holds, and gives it the commit room and what is
	// left of the limit, past the blocks it holds.
	const commitRoom, slack = 512 << 20, 16 << 20
	sh("sync")
	wrote, want := func() (int64, int64) {
		renewing.Lock()
		defer renewing.Unlock()
		number := func(script string) int64 {
			n, parseErr := strconv.ParseInt(sh(script), 10, 64)
			if parseErr != nil {
				t.Fatal(parseErr)
			}
			return n
		}
		for deadline := time.Now().Add(2 * time.Minute); ; {
			held := number("touch fill && echo $(( $(stat -c %b fill) * $(stat -c %B fill) ))")
			left, renewErr := renew()
			if renewErr != nil {
				t.Fatal(renewErr)
			}
			code, out, errOut, execErr := run("timeout 1 dd if=/dev/zero of=fill bs=1M count=1792 oflag=append,direct conv=notrunc")
			if execErr == nil && code != 0 && strings.Contains(errOut, "No space left on device") {
				return number("stat -c %s fill"), held + commitRoom + left
			}
			if execErr != nil || code != 124 || time.Now().After(deadline) {
				t.Fatalf("a second's write to the checkout: exit %d, %v: %s%s; want the guest's No space left on device within two minutes", code, execErr, out, errOut)
			}
		}
	}()
	if wrote >= 1792<<20 || checkoutFS == "xfs" && (wrote > want+slack || wrote < want-slack) {
		t.Errorf("the %s checkout took %d MiB; want %d MiB, its 512 MiB commit room and what its budget left of the limit", checkoutFS, wrote>>20, want>>20)
	} else {
		t.Logf("the %s checkout took %d MiB of the %d MiB its budget gave it", checkoutFS, wrote>>20, want>>20)
	}
	if checkoutFS == "xfs" {
		copyAtTheLimit(t, r, id, key, sh)
	}
	checkoutDisk := func() int64 {
		held, useErr := h.e.diskUse()
		if useErr != nil {
			t.Fatal(useErr)
		}
		return held[id].Checkouts
	}
	before := checkoutDisk()
	sh("rm -rf fill small /tmp/fill")
	if checkoutFS == "xfs" {
		// The guest syncs a filesystem that freed 16 MiB or more, so the
		// host has the fill's blocks back within a second or two; XFS on its
		// own discards them 10 to 35 seconds after the delete.
		deleted := time.Now()
		for checkoutDisk() > before-(wrote-64<<20) {
			if time.Since(deleted) > 8*time.Second {
				t.Fatalf("the host measures the checkout disk at %d MiB 8 seconds after the delete of %d MiB, %d MiB before it", checkoutDisk()>>20, wrote>>20, before>>20)
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Logf("the host had the checkout's %d MiB back %v after the delete", wrote>>20, time.Since(deleted).Round(100*time.Millisecond))
	}
	if checkoutFS == "xfs" {
		// The guest's budget loop gives the room back within a renewal.
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(time.Second) {
			if _, err = r.AddCopy(t.Context(), id, "full", ""); err == nil || time.Now().After(deadline) {
				break
			}
		}
		if err != nil {
			t.Fatalf("a copy once files were deleted: %v", err)
		}
		if _, err = r.RemoveCopy(t.Context(), id, "full", true); err != nil {
			t.Fatal(err)
		}
	}
	// The next write needs its megabyte, and a new file's metadata, under
	// the limit the host measures, which the guest's flush of the freed
	// blocks makes true within seconds rather than at the filesystem's own
	// discard.
	for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(time.Second) {
		held, useErr := h.e.diskUse()
		if useErr != nil {
			t.Fatal(useErr)
		}
		if limit-held[id].Own() >= 2<<20 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the host still measures %d bytes of a %d byte limit 3 minutes after the delete", held[id].Own(), limit)
		}
	}
	// A renewal the host measured before the deletes reached it holds the
	// session at its limit until the next one, a second later here, five
	// seconds on a server: the write waits for the guest to give /tmp the
	// room it needs.
	eventually(t, h.e, key, "timeout 10 /bin/sh -c '[ $(( $(stat -f -c %a /tmp) * $(stat -f -c %S /tmp) )) -ge 2097152 ] && echo room'", "room")
	sh("head -c 1048576 /dev/zero > /tmp/again")

	// With /tmp full again and the budget told what the host then holds, a
	// 64 MiB write is refused, and the lift alone lets it through. Blocks
	// the deletes freed can reach the host after the renewal the fill ended
	// on, which leaves this measure under the limit and room in /tmp, so the
	// last budget's limit is no higher than the measure.
	fill("/tmp/fill")
	stopRenewing()
	sh("sync")
	held, err := h.e.diskUse()
	if err != nil {
		t.Fatal(err)
	}
	used := held[id].Own()
	if used <= 0 {
		t.Fatalf("the host measures %d bytes held by the session; a limit of 0 would lift the budget", used)
	}
	if err = r.SetDiskBudget(t.Context(), id, min(limit, used), used); err != nil {
		t.Fatal(err)
	}
	const more = "dd if=/dev/zero of=/tmp/lifted bs=1M count=64"
	if code, _, errOut, execErr := run(more); execErr != nil || code == 0 || !strings.Contains(errOut, "No space left on device") {
		t.Fatalf("64 MiB more at the limit: exit %d, %v: %s; want the guest's No space left on device", code, execErr, errOut)
	}
	if err = r.SetDiskBudget(t.Context(), id, 0, 0); err != nil {
		t.Fatal(err)
	}
	sh(more + " && rm /tmp/lifted /tmp/fill")
}

// copyAtTheLimit asks for a working copy of the session key's XFS checkout
// once nothing more fits: it fails with the guest's no space left on device
// and leaves nothing in the copies, in the copy being made or out of sight.
// The checkout is first synced and renewed, so its budget no longer gives
// back what the page cache held, then filled with empty files until one
// cannot be made, which a copy's first folder needs too.
func copyAtTheLimit(t *testing.T, r *Runtime, id runtime.ID, key string, sh func(string) string) {
	t.Helper()
	sh("sync")
	time.Sleep(3 * time.Second)
	// A fill may leave no room even for the folder, which is the state
	// wanted too.
	sh("mkdir -p small 2>/dev/null; i=0; while touch small/$i 2>/dev/null; do i=$((i+1)); done; echo $i")
	if _, err := r.AddCopy(t.Context(), id, "full", ""); err == nil || !strings.Contains(err.Error(), "no space left on device") {
		t.Errorf("a copy at the limit: %v; want no space left on device", err)
	}
	disk := "/run/cloudfield-guest/checkouts/" + key
	if out, errOut, err := asRoot(t, r.vms, key, "find "+disk+"/copies "+disk+"/copying -mindepth 1 -maxdepth 2 2>/dev/null; true"); err != nil || out != "" {
		t.Errorf("after the refused copy the checkout disk holds %q (%v, %q); want nothing in copies/ or copying/", out, err, errOut)
	}
}

// asRoot runs script as root in the VM key, which only the guest's own
// processes reach the checkout disks as, for at most two minutes, and
// returns its output.
func asRoot(t *testing.T, e *engine, key, script string) (string, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	p, att, err := e.spawn(ctx, key, guest.ProcessSpec{ID: processID("root"), Argv: []string{"timeout", "110", "/bin/sh", "-c", script}, User: "0:0", Lossless: true})
	if err != nil {
		return "", "", err
	}
	defer func() { _ = att.Close() }()
	if err = p.CloseStdin(ctx); err != nil {
		return "", "", err
	}
	out, errOut, err := readLimited(ctx, att)
	if err != nil {
		return out, errOut, err
	}
	if code, waitErr := p.Wait(ctx); waitErr != nil || code != 0 {
		return out, errOut, fmt.Errorf("exit %d: %v", code, waitErr)
	}
	return strings.TrimSpace(out), errOut, nil
}
