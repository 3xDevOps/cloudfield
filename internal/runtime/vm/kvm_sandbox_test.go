//go:build kvm

package vm

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// capBounding is the CapBnd mask of process pid.
func capBounding(t *testing.T, pid int) uint64 {
	t.Helper()
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(data)) {
		if v, ok := strings.CutPrefix(line, "CapBnd:"); ok {
			mask, err := strconv.ParseUint(strings.TrimSpace(v), 16, 64)
			if err != nil {
				t.Fatal(err)
			}
			return mask
		}
	}
	t.Fatalf("no CapBnd for %d", pid)
	return 0
}

// TestKVMUnitSandboxHoldsAgainstRootInIt boots a VM with a virtio-fs share
// and a network, then checks that its monitor and Cloud Hypervisor gave up
// CAP_SYS_ADMIN, and that root in a unit with the VM's properties keeps
// to them: its kernel settings, devices, address families, paths, system
// call filter and private /run, /tmp and /var/tmp. The test binary must
// sit outside the data directory, and outside /home and /root unless the
// data directory is under one.
func TestKVMUnitSandboxHoldsAgainstRootInIt(t *testing.T) {
	e := kvmEngine(t)
	const key = "run-vmsandbox"
	t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
	share := filepath.Join(e.root, "..", "src-sandbox")
	if err := os.MkdirAll(share, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(share) })
	spec := runtime.Spec{
		Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
		Env: map[string]string{"AETHER_RUN_ID": key}, CPULimit: 1, MemoryLimitBytes: 512 << 20,
		WorktreeHostPath: share, WorktreeMountPath: "/workspace",
	}
	if _, err := e.create(t.Context(), key, spec, options{}); err != nil {
		t.Fatal(err)
	}
	if err := e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	st, err := e.units.State(t.Context(), unitName(key))
	if err != nil || st.MainPID == 0 {
		t.Fatalf("unit state %+v, %v", st, err)
	}
	out, err := exec.Command("pgrep", "-P", strconv.Itoa(st.MainPID), "-x", "cloud-hyperviso").Output()
	if err != nil {
		t.Fatalf("find Cloud Hypervisor under the monitor %d: %v", st.MainPID, err)
	}
	ch, _ := strconv.Atoi(strings.Fields(string(out))[0])
	const sysAdmin = 1 << 21
	for name, pid := range map[string]int{"monitor": st.MainPID, "cloud-hypervisor": ch} {
		if mask := capBounding(t, pid); mask&sysAdmin != 0 {
			t.Errorf("the %s kept CAP_SYS_ADMIN after the share was made: CapBnd %x", name, mask)
		}
	}

	rec, err := e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	booted, err := readLaunch(e.dir(key))
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"--quiet", "--wait", "--pipe", "--collect", "--unit=aether-vm-sandbox-probe"}
	for _, p := range sandbox(filepath.Dir(e.root), filepath.Dir(e.root), e.cfg.Monitor[0], rec, booted, ownPIDs(t)) {
		args = append(args, "--property="+p)
	}
	source, err := exec.Command("findmnt", "-no", "SOURCE", "-T", e.root).Output()
	if err != nil {
		t.Fatal(err)
	}
	disk, _, _ := strings.Cut(strings.TrimSpace(string(source)), "[")
	// The database and another VM's file, both under the data directory the
	// unit hides.
	db := filepath.Join(filepath.Dir(e.root), "aether.db")
	if err = os.WriteFile(db, []byte("secret database"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(db) })
	other := e.path("run-vmother", "root.img")
	if err = os.MkdirAll(filepath.Dir(other), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(other)) })
	if err = os.WriteFile(other, []byte("another VM"), 0o600); err != nil {
		t.Fatal(err)
	}
	pin := filepath.Join(e.dir(key), helperImage)
	// Each attempt is guarded by if, so a denial (a read-only-filesystem
	// error on a redirection, which would otherwise end a POSIX shell) never
	// aborts the probe; a marker prints only if the forbidden action worked.
	write := func(path string) string { return "if (echo x >> " + path + ") 2>/dev/null; then echo " }
	tmp, err := os.CreateTemp("/tmp", "cf-host-")
	if err != nil {
		t.Fatal(err)
	}
	hostTmp := tmp.Name()
	_ = tmp.Close()
	t.Cleanup(func() { _ = os.Remove(hostTmp) })
	probe := `disk=` + disk + `
if (cat /proc/sys/kernel/core_uses_pid > /proc/sys/kernel/core_uses_pid) 2>/dev/null; then echo sysctl-written; fi
if head -c 1 "$disk" >/dev/null 2>&1; then echo disk-opened; fi
if ip link show >/dev/null 2>&1; then echo netlink-used; fi
if ls -A /root 2>/dev/null | grep -q .; then echo root-seen; fi
if cat ` + db + ` >/dev/null 2>&1; then echo database-read; fi
if cat ` + other + ` >/dev/null 2>&1; then echo other-vm-read; fi
if (touch ` + filepath.Join(e.root, "escape") + `) 2>/dev/null; then echo outside-written; fi
` + write(pin) + `base-written; fi
` + write(e.path(key, recordFile)) + `record-written; fi
` + write(e.path(key, launchFile)) + `launch-written; fi
if touch ` + e.path(key, "inside") + `; then echo own-dir-written; fi
if [ -n "$(find /run -type s 2>/dev/null)" ]; then echo run-socket; fi
if [ -e ` + hostTmp + ` ]; then echo tmp-shared; fi
echo probe-done`
	out, err = exec.Command("systemd-run", append(append(args, "--"), "/bin/sh", "-c", probe)...).CombinedOutput()
	got := string(out)
	if err != nil || !strings.Contains(got, "probe-done") || !strings.Contains(got, "own-dir-written") {
		t.Fatalf("probe unit: %v: %s", err, got)
	}
	forbidden := []string{
		"sysctl-written", "disk-opened", "netlink-used", "database-read",
		"other-vm-read", "outside-written", "base-written", "record-written", "launch-written", "run-socket", "tmp-shared",
	}
	// Reading the host's home directories is only blocked when ProtectHome is
	// on, which it is unless the data directory is itself under one.
	if slices.Contains(args, "--property=ProtectHome=yes") {
		forbidden = append(forbidden, "root-seen")
	}
	for _, escaped := range forbidden {
		if strings.Contains(got, escaped) {
			t.Errorf("root in a unit with the VM's sandbox got %s:\n%s", escaped, got)
		}
	}
	_ = os.Remove(filepath.Join(e.root, "escape"))

	// The share still works with virtiofsd's file handles off.
	if out, code := vmRun(t, e, key, "echo from-guest > /workspace/written"); code != 0 {
		t.Fatalf("write into the share: %d %s", code, out)
	}
	if written, readErr := os.ReadFile(filepath.Join(share, "written")); readErr != nil || string(written) != "from-guest\n" {
		t.Errorf("the share's file on the host reads %q, %v", written, readErr)
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out, err = exec.Command("systemd-run", append(append(args, `--property=BindReadOnlyPaths="-`+self+`"`, "--"), self, "-test.run", "^TestKVMFilteredCallInUnit$", "--", "probe")...).CombinedOutput()
	if got := string(out); err != nil || !strings.Contains(got, "refused: operation not permitted") {
		t.Errorf("the unit's system call filter did not refuse a denied call, or the probe failed: %v:\n%s", err, got)
	}
}

// TestKVMFilteredCallInUnit runs inside a unit with a VM's sandbox only: it
// reads its own memory with process_vm_readv, which the unit's filter
// denies, and says whether it was refused.
func TestKVMFilteredCallInUnit(t *testing.T) {
	if flag.NArg() != 1 {
		t.Skip("runs inside a probe unit only")
	}
	src, dst := []byte("probe"), make([]byte, 5)
	local := []unix.Iovec{{Base: &dst[0]}}
	local[0].SetLen(len(dst))
	remote := []unix.RemoteIovec{{Base: uintptr(unsafe.Pointer(&src[0])), Len: len(src)}}
	if _, err := unix.ProcessVMReadv(os.Getpid(), local, remote, 0); err != nil {
		fmt.Println("refused:", err)
		return
	}
	fmt.Println("allowed")
}

// TestKVMUnitSeesOnlyItsOwnProcesses boots a VM, then checks that a second
// unit with the VM's properties has a PID namespace of its own, with none
// of the VM's processes in it, while the server still finds the VM's Cloud
// Hypervisor.
func TestKVMUnitSeesOnlyItsOwnProcesses(t *testing.T) {
	e := kvmEngine(t)
	if !ownPIDs(t) {
		t.Skip("runs where units get a PID namespace of their own")
	}
	const key = "run-vmpids"
	kvmSession(t, e, key)
	if out, code := vmRun(t, e, key, "echo up"); code != 0 || strings.TrimSpace(out) != "up" {
		t.Fatalf("exec in the VM: %d %q", code, out)
	}
	st, err := e.units.State(t.Context(), unitName(key))
	if err != nil || st.MainPID == 0 {
		t.Fatalf("unit state %+v, %v", st, err)
	}
	if _, err = e.hypervisor(t.Context(), key); err != nil {
		t.Errorf("find Cloud Hypervisor in a unit with its own PIDs: %v", err)
	}
	vmNS, err := os.Readlink("/proc/" + strconv.Itoa(st.MainPID) + "/ns/pid")
	if err != nil {
		t.Fatal(err)
	}
	hostNS, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		t.Fatal(err)
	}
	if vmNS == hostNS {
		t.Errorf("the VM's unit runs in the host's PID namespace %s", hostNS)
	}
	rec, err := e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	booted, err := readLaunch(e.dir(key))
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"--quiet", "--wait", "--pipe", "--collect", "--unit=aether-vm-pids-probe"}
	for _, p := range sandbox(filepath.Dir(e.root), filepath.Dir(e.root), e.cfg.Monitor[0], rec, booted, true) {
		args = append(args, "--property="+p)
	}
	probe := `echo "ns=$(readlink /proc/self/ns/pid)"
echo "init=$(cat /proc/1/comm)"
for p in /proc/[0-9]*; do cat $p/comm 2>/dev/null; done | grep -qx cloud-hyperviso && echo hypervisor-listed
echo probe-done`
	out, err := exec.Command("systemd-run", append(append(args, "--"), "/bin/sh", "-c", probe)...).CombinedOutput()
	got := string(out)
	if err != nil || !strings.Contains(got, "probe-done") {
		t.Fatalf("probe unit: %v: %s", err, got)
	}
	if !strings.Contains(got, "init=sh") || strings.Contains(got, "ns="+vmNS+"\n") {
		t.Errorf("the probe unit shares the VM's PID namespace %s, or is not its own namespace's first process:\n%s", vmNS, got)
	}
	if strings.Contains(got, "hypervisor-listed") {
		t.Errorf("the probe unit's PID namespace lists the VM's Cloud Hypervisor:\n%s", got)
	}
}

// ownPIDs reports whether this host's systemd gives a unit its own PID
// namespace.
func ownPIDs(t *testing.T) bool {
	t.Helper()
	v, err := SystemdUnits{}.ManagerVersion(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return v >= privatePIDsSince
}
