//go:build kvm

package vm

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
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
		Env: map[string]string{"CLOUDFIELD_RUN_ID": key}, CPULimit: 1, MemoryLimitBytes: 512 << 20,
		WorktreeHostPath: share, WorktreeMountPath: "/workspace",
	}
	if _, err := e.create(t.Context(), key, spec, options{Kind: vmkind.Session}); err != nil {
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
	checkUnitID(t, e, key, rec.UnitID)
	booted, err := readLaunch(e.dir(key))
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"--quiet", "--wait", "--pipe", "--collect", "--unit=cloudfield-vm-sandbox-probe"}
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
	db := filepath.Join(filepath.Dir(e.root), "cloudfield.db")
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
	args := []string{"--quiet", "--wait", "--pipe", "--collect", "--unit=cloudfield-vm-pids-probe"}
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

// checkUnitID checks that key's monitor and Cloud Hypervisor run as the
// unit id id, every one of their uids and gids, and can take no other.
func checkUnitID(t *testing.T, e *engine, key string, id int) {
	t.Helper()
	if id < firstUnitID || id > lastUnitID {
		t.Fatalf("%s has unit id %d, outside %d-%d", key, id, firstUnitID, lastUnitID)
	}
	st, err := e.units.State(t.Context(), unitName(key))
	if err != nil || st.MainPID == 0 {
		t.Fatalf("unit state %+v, %v", st, err)
	}
	ch, err := e.hypervisor(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	ids := fmt.Sprintf("\t%d\t%d\t%d\t%d\n", id, id, id, id)
	const idCapMask = 1<<unix.CAP_SETUID | 1<<unix.CAP_SETGID | 1<<unix.CAP_SETPCAP | 1<<unix.CAP_SYS_ADMIN
	for name, pid := range map[string]int{"monitor": st.MainPID, "cloud-hypervisor": ch} {
		data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
		if err != nil {
			t.Fatal(err)
		}
		if status := string(data); !strings.Contains(status, "\nUid:"+ids) || !strings.Contains(status, "\nGid:"+ids) {
			t.Errorf("the %s of %s does not run as %d:\n%s", name, key, id, status)
		}
		if mask := capBounding(t, pid); mask&idCapMask != 0 {
			t.Errorf("the %s of %s can still change its ids or mounts: CapBnd %x", name, key, mask)
		}
	}
}

// statusField is the value of field in a /proc/<pid>/status.
func statusField(t *testing.T, status, field string) string {
	t.Helper()
	for line := range strings.Lines(status) {
		if v, ok := strings.CutPrefix(line, field+":"); ok {
			return strings.TrimSpace(v)
		}
	}
	t.Fatalf("no %s in %s", field, status)
	return ""
}

// TestKVMMonitorTakesItsUnitID runs takeUnitID in a child of the test as
// root, then has it start cat as the monitor starts Cloud Hypervisor, and
// checks that both run as the id with none of the dropped capabilities,
// and that cat holds what the child kept. It needs root, not a VM.
func TestKVMMonitorTakesItsUnitID(t *testing.T) {
	if id := os.Getenv("CLOUDFIELD_VM_TEST_TAKE_UNIT_ID"); id != "" {
		n, err := strconv.Atoi(id)
		if err != nil {
			t.Fatal(err)
		}
		ambient, err := takeUnitID(n)
		if err != nil {
			t.Fatal(err)
		}
		own, err := os.ReadFile("/proc/self/status")
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("cat", "/proc/self/status")
		cmd.SysProcAttr = &syscall.SysProcAttr{AmbientCaps: ambient}
		started, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("%s\x00%s\x00", own, started)
		return
	}
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-test.run", "^TestKVMMonitorTakesItsUnitID$")
	cmd.Env = append(os.Environ(), fmt.Sprintf("CLOUDFIELD_VM_TEST_TAKE_UNIT_ID=%d", firstUnitID))
	out, err := cmd.CombinedOutput()
	parts := strings.Split(string(out), "\x00")
	if err != nil || len(parts) != 3 {
		t.Fatalf("child: %v:\n%s", err, out)
	}
	ids := fmt.Sprintf("%d\t%d\t%d\t%d", firstUnitID, firstUnitID, firstUnitID, firstUnitID)
	const dropped = 1<<unix.CAP_SETUID | 1<<unix.CAP_SETGID | 1<<unix.CAP_SETPCAP | 1<<unix.CAP_SYS_ADMIN
	for name, status := range map[string]string{"monitor": parts[0], "started": parts[1]} {
		if statusField(t, status, "Uid") != ids || statusField(t, status, "Gid") != ids || statusField(t, status, "Groups") != "" {
			t.Errorf("the %s does not run as %d alone:\n%s", name, firstUnitID, status)
		}
		for _, field := range []string{"CapBnd", "CapPrm", "CapEff"} {
			if mask, err := strconv.ParseUint(statusField(t, status, field), 16, 64); err != nil || mask&dropped != 0 {
				t.Errorf("the %s holds %s %x, %v", name, field, mask, err)
			}
		}
	}
	if kept, got := statusField(t, parts[0], "CapPrm"), statusField(t, parts[1], "CapEff"); kept != got || kept == "0000000000000000" {
		t.Errorf("the started process holds %s, want the monitor's %s", got, kept)
	}
}

// TestKVMUnitsRunAsTheirRecordsIDs boots two VMs and checks that each
// unit runs as the unit id its record holds, then that a VM saved with no
// unit id, in a directory root owns, as a server before unit ids left it,
// wakes as one and answers.
func TestKVMUnitsRunAsTheirRecordsIDs(t *testing.T) {
	e := kvmEngine(t)
	keys := []string{"run-vmids-a", "run-vmids-b"}
	holders := map[int]string{}
	for _, key := range keys {
		kvmSession(t, e, key)
		if out, code := vmRun(t, e, key, "echo up"); code != 0 || strings.TrimSpace(out) != "up" {
			t.Fatalf("exec in %s: %d %q", key, code, out)
		}
		rec, err := e.load(key)
		if err != nil {
			t.Fatal(err)
		}
		if other := holders[rec.UnitID]; other != "" {
			t.Errorf("%s and %s share unit id %d", key, other, rec.UnitID)
		}
		holders[rec.UnitID] = key
		checkUnitID(t, e, key, rec.UnitID)
	}

	key := keys[0]
	if out, code := vmRun(t, e, key, "echo kept > /root/kept"); code != 0 {
		t.Fatalf("write in %s: %d %s", key, code, out)
	}
	if err := e.save(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	withoutUnitID(t, e, key)
	err := filepath.WalkDir(e.dir(key), func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(path, 0, 0)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.restore(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if out, code := vmRun(t, e, key, "cat /root/kept"); code != 0 || strings.TrimSpace(out) != "kept" {
		t.Errorf("the woken VM reads %d %q, want kept", code, out)
	}
	rec, err := e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	checkUnitID(t, e, key, rec.UnitID)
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

// TestKVMBootsTakeTheRecordKeptOutsideTheVMsDirectory checks that after the
// first boot a cold boot and a wake take the VM's mounts from the record
// kept in recordsDir, not from the copy in the VM's directory, which its
// unit can write.
func TestKVMBootsTakeTheRecordKeptOutsideTheVMsDirectory(t *testing.T) {
	e := kvmEngine(t)
	key := "run-vmrecord"
	kvmSession(t, e, key)
	if out, code := vmRun(t, e, key, "echo up"); code != 0 {
		t.Fatalf("exec: %d %s", code, out)
	}
	extra := t.TempDir()
	if err := os.WriteFile(filepath.Join(extra, "marker"), []byte("present"), 0o644); err != nil {
		t.Fatal(err)
	}
	changeCopy := func() {
		t.Helper()
		rec, err := e.load(key)
		if err != nil {
			t.Fatal(err)
		}
		rec.Mounts = append(rec.Mounts, runtime.Mount{HostPath: extra, ContainerPath: "/mnt/extra"})
		data, err := json.Marshal(rec)
		if err == nil {
			err = os.WriteFile(e.path(key, recordFile), data, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(after string) {
		t.Helper()
		if out, code := vmRun(t, e, key, "cat /mnt/extra/marker"); code == 0 {
			t.Errorf("after %s the guest reads %q from a mount only the copy in the VM's directory names", after, out)
		}
		l, err := readLaunch(e.dir(key))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := l.Reveal[extra]; ok {
			t.Errorf("after %s the unit binds %s, which only the copy in the VM's directory names", after, extra)
		}
	}

	changeCopy()
	if err := e.stop(t.Context(), key, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	check("a cold boot")

	changeCopy()
	if err := e.save(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	changeCopy()
	if err := e.restore(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	check("a wake")
}
