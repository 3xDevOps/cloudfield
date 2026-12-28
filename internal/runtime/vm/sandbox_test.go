package vm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"golang.org/x/sys/unix"
)

func property(props []string, key string) []string {
	var values []string
	for _, p := range props {
		if v, ok := strings.CutPrefix(p, key+"="); ok {
			values = append(values, v)
		}
	}
	return values
}

func TestVMUnitsWriteOnlyTheirOwnPathsAndKeepFewCapabilities(t *testing.T) {
	h := newHarness(t)
	spec := sessionSpec("run-a")
	spec.WorktreeHostPath, spec.WorktreeMountPath = t.TempDir(), "/workspace"
	home, login, state := t.TempDir(), filepath.Join(t.TempDir(), "login.json"), t.TempDir()
	if err := os.WriteFile(login, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	spec.Mounts = []runtime.Mount{
		{HostPath: home, ContainerPath: "/root"},
		{HostPath: login, ContainerPath: "/root/.login.json", ReadOnly: true},
		{HostPath: state, Subpath: "0", ContainerPath: "/root/.codex/vm-sqlite", Kind: runtime.MountState},
	}
	h.createStarted("run-a", spec)
	session := h.units.last().properties
	if _, err := h.engine.create(t.Context(), "check-a", runtime.Spec{Image: "cloudfield/standard:1", Command: []string{"/bin/sh"}, MemoryLimitBytes: 1 << 30}, options{Kind: vmkind.ImageCheck, Offline: true}); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.start(t.Context(), "check-a"); err != nil {
		t.Fatal(err)
	}
	offline := h.units.last().properties

	dataDir := filepath.Dir(h.engine.root)
	for _, props := range [][]string{session, offline} {
		for _, want := range []string{
			"NoNewPrivileges=yes", "ProtectSystem=strict", "ProtectHome=yes", "ProtectKernelTunables=yes",
			"ProtectControlGroups=yes", "DevicePolicy=closed", "DeviceAllow=/dev/kvm rw",
			"RestrictAddressFamilies=AF_UNIX AF_INET", "TemporaryFileSystem=" + dataDir + ":ro",
			"SystemCallArchitectures=native", "SystemCallErrorNumber=EPERM",
			"PrivateIPC=yes", "ProtectProc=invisible", "TemporaryFileSystem=/dev/shm", "TemporaryFileSystem=/run:ro",
			"TemporaryFileSystem=/tmp:ro", "TemporaryFileSystem=/var/tmp:ro",
		} {
			if !slices.Contains(props, want) {
				t.Errorf("unit properties %v lack %s", props, want)
			}
		}
	}
	// Writable binds reveal the VM's directory, its state disk and its
	// writable shares; the read-only login is revealed read-only; the data
	// dir at large stays hidden.
	writable := property(session, "BindPaths")
	for _, want := range []string{`"-` + h.engine.dir("run-a") + `"`, `"-` + filepath.Join(state, stateDiskFile) + `"`, `"-` + home + `"`} {
		if !slices.Contains(writable, want) {
			t.Errorf("a session's unit writes %v, want it to include %s", writable, want)
		}
	}
	// The login, the record and launch the server trusts, and the helper
	// disk's base link are revealed read-only inside the writable directory.
	readonly := property(session, "BindReadOnlyPaths")
	for _, want := range []string{
		`"-` + login + `"`,
		`"-` + h.engine.path("run-a", recordFile) + `"`,
		`"-` + h.engine.path("run-a", launchFile) + `"`,
		`"-` + h.engine.path("run-a", helperImage) + `"`,
	} {
		if !slices.Contains(readonly, want) {
			t.Errorf("a session's read-only binds %v lack %s", readonly, want)
		}
		if slices.Contains(writable, want) {
			t.Errorf("%s is writable to the unit: %v", want, writable)
		}
	}
	if got := property(offline, "BindPaths"); !slices.Contains(got, `"-`+h.engine.dir("check-a")+`"`) {
		t.Errorf("an offline VM writes %v, want its directory", got)
	}
	if !slices.Contains(session, "ProtectHome=yes") {
		t.Errorf("a VM whose data directory is outside the home directories lacks ProtectHome=yes: %v", session)
	}
	caps := func(props []string) []string {
		return strings.Fields(strings.Join(property(props, "CapabilityBoundingSet"), " "))
	}
	files := []string{"CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_FOWNER", "CAP_FSETID", "CAP_SETUID", "CAP_SETGID", "CAP_SETPCAP"}
	if got, want := caps(session), slices.Concat(files, []string{"CAP_SYS_ADMIN", "CAP_NET_ADMIN"}); !slices.Equal(got, want) {
		t.Errorf("a session with a share and a network keeps %v, want %v", got, want)
	}
	if got := caps(offline); !slices.Equal(got, files) {
		t.Errorf("an offline VM without shares keeps %v, want %v", got, files)
	}
	if !slices.Contains(session, "LimitNOFILE=1000000") || slices.Contains(offline, "LimitNOFILE=1000000") {
		t.Errorf("only a VM with a share should hold 1000000 files: %v, %v", property(session, "LimitNOFILE"), property(offline, "LimitNOFILE"))
	}
	for _, props := range [][]string{session, offline} {
		filter := property(props, "SystemCallFilter")
		if len(filter) != 1 || !strings.HasPrefix(filter[0], "~") {
			t.Fatalf("unit properties %v lack one deny-list SystemCallFilter", props)
		}
		denied := strings.Fields(strings.TrimPrefix(filter[0], "~"))
		for _, call := range []string{"open_by_handle_at", "ptrace", "process_vm_readv", "process_vm_writev", "pidfd_getfd", "perf_event_open", "bpf"} {
			if !slices.Contains(denied, call) {
				t.Errorf("the unit's filter %v allows %s", denied, call)
			}
		}
	}
}

// TestVMUnitDropsProtectHomeWhenItWouldHideWhatTheVMNeeds checks that a data
// directory or a revealed path under a home directory, where ProtectHome
// would hide it past every bind, drops ProtectHome while the data-directory
// tmpfs and the binds stay.
func TestVMUnitDropsProtectHomeWhenItWouldHideWhatTheVMNeeds(t *testing.T) {
	rec := &record{Net: offline}
	under := sandbox("/home/runner/work/data", "/home/runner/work/data", "/usr/local/bin/cloudfield-server", rec, launch{Reveal: map[string]bool{"/home/runner/work/data/vm/run-a": true}}, false)
	if slices.Contains(under, "ProtectHome=yes") {
		t.Errorf("a data directory under /home kept ProtectHome=yes: %v", under)
	}
	for _, want := range []string{"TemporaryFileSystem=/home/runner/work/data:ro", `BindPaths="-/home/runner/work/data/vm/run-a"`} {
		if !slices.Contains(under, want) {
			t.Errorf("unit %v lacks %s; the tmpfs and binds must stay", under, want)
		}
	}
	out := sandbox("/var/lib/cloudfield", "/var/lib/cloudfield", "/usr/local/bin/cloudfield-server", rec, launch{Reveal: map[string]bool{"/root/.ssh": false}}, false)
	if slices.Contains(out, "ProtectHome=yes") {
		t.Errorf("a revealed path under /root kept ProtectHome=yes: %v", out)
	}
	home := sandbox("/var/lib/cloudfield", "/var/lib/cloudfield", "/home/me/cloudfield-server", rec, launch{Reveal: map[string]bool{"/var/lib/cloudfield/vm/run-a": true}}, false)
	if slices.Contains(home, "ProtectHome=yes") {
		t.Errorf("a monitor binary under /home kept ProtectHome=yes: %v", home)
	}
	ok := sandbox("/var/lib/cloudfield", "/var/lib/cloudfield", "/usr/local/bin/cloudfield-server", rec, launch{Reveal: map[string]bool{"/var/lib/cloudfield/vm/run-a": true}}, false)
	if !slices.Contains(ok, "ProtectHome=yes") {
		t.Errorf("a data directory, monitor and reveals outside the home directories lack ProtectHome=yes: %v", ok)
	}
}

// TestVMUnitHidesWhereALinkedDataDirectoryLeads checks that a data
// directory reached through a link under a tree the unit replaces gets a
// tmpfs over where the link leads too, and that no other one does.
func TestVMUnitHidesWhereALinkedDataDirectoryLeads(t *testing.T) {
	rec := &record{Net: offline}
	for _, c := range []struct {
		dataDir, realDataDir string
		reveal               string
		want                 bool
	}{
		{"/tmp/data", "/srv/data", "/tmp/data/vm/run-a", true},
		{"/run/cloudfield", "/var/lib/cloudfield", "/run/cloudfield/vm/run-a", true},
		{"/srv/link", "/srv/data", "/srv/link/vm/run-a", false},
		{"/tmp/data", "/var/tmp/data", "/tmp/data/vm/run-a", false},
		{"/tmp/data", "/home/me/data", "/tmp/data/vm/run-a", false},
	} {
		props := sandbox(c.dataDir, c.realDataDir, "/usr/local/bin/cloudfield-server", rec, launch{Reveal: map[string]bool{c.reveal: true}}, false)
		if !slices.Contains(props, "TemporaryFileSystem="+c.dataDir+":ro") {
			t.Errorf("unit %v lacks the tmpfs over %s", props, c.dataDir)
		}
		if got := slices.Contains(props, "TemporaryFileSystem="+c.realDataDir+":ro"); got != c.want {
			t.Errorf("a data directory %s leading to %s: tmpfs over the target %v, want %v: %v", c.dataDir, c.realDataDir, got, c.want, props)
		}
	}
}

// TestVMUnitGetsItsOwnPIDsWhereTheManagerCanGiveThem checks that the
// running manager's version decides PrivatePIDs.
func TestVMUnitGetsItsOwnPIDsWhereTheManagerCanGiveThem(t *testing.T) {
	for out, want := range map[string]int{
		"255.4-1ubuntu8\n":   255,
		"257.13-1~deb13u1\n": 257,
		"258\n":              258,
	} {
		if got, err := managerVersion(out); err != nil || got != want {
			t.Errorf("managerVersion(%q) = %d, %v, want %d", out, got, err, want)
		}
	}
	if _, err := managerVersion("\n"); err == nil {
		t.Error("an empty version read as a number")
	}
	rec := &record{Net: offline}
	l := launch{Reveal: map[string]bool{"/var/lib/cloudfield/vm/run-a": true}}
	if props := sandbox("/var/lib/cloudfield", "/var/lib/cloudfield", "/usr/local/bin/cloudfield-server", rec, l, true); !slices.Contains(props, "PrivatePIDs=yes") {
		t.Errorf("a unit whose manager has PrivatePIDs lacks it: %v", props)
	}
	if props := sandbox("/var/lib/cloudfield", "/var/lib/cloudfield", "/usr/local/bin/cloudfield-server", rec, l, false); slices.Contains(props, "PrivatePIDs=yes") {
		t.Errorf("a unit whose manager lacks PrivatePIDs has it: %v", props)
	}
}

// TestVMUnitPinsOnlyTheServersRegularFiles checks that only regular files
// named as the server names its pins become pins, and that checkReveal
// refuses a revealed path through a symbolic link.
func TestVMUnitPinsOnlyTheServersRegularFiles(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	rec := &record{Net: offline, Root: vmimage.Disk{Path: filepath.Join(dir, rootDisk)}}
	for _, name := range []string{"program-0.img", rootDisk + ".sha256-ab.base", "program-x", "other.img.sha256-ab.base", `program-1.img"`, rootDisk + "..base"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(other, filepath.Join(dir, "program-2.img")); err != nil {
		t.Fatal(err)
	}
	reveal := revealPaths(dir, "", rec, plan{})
	for name, pinned := range map[string]bool{
		"program-0.img": true, rootDisk + ".sha256-ab.base": true,
		"program-x": false, "other.img.sha256-ab.base": false, `program-1.img"`: false, rootDisk + "..base": false, "program-2.img": false,
	} {
		if writable, ok := reveal[filepath.Join(dir, name)]; ok != pinned || writable {
			t.Errorf("%s is pinned %v (writable %v), want pinned %v", name, ok, writable, pinned)
		}
	}
	if err := checkReveal(reveal); err != nil {
		t.Errorf("a VM directory of the server's pins fails the check: %v", err)
	}
	if err := os.Symlink(other, filepath.Join(dir, "sub")); err != nil {
		t.Fatal(err)
	}
	reveal[filepath.Join(dir, "sub", "file")] = false
	if err := checkReveal(reveal); err == nil || !strings.Contains(err.Error(), filepath.Join(dir, "sub")) {
		t.Errorf("a path through the symbolic link %s passed the check: %v", filepath.Join(dir, "sub"), err)
	}
}

// unquoteBind reads a BindPaths= value as systemd-run does
// (bus_append_bind_paths: extract_first_word with ":" and whitespace as
// separators and EXTRACT_UNQUOTE): inside double quotes a backslash takes
// the next character as it is, and separators are part of the word.
func unquoteBind(value string) (string, bool) {
	rest, ok := strings.CutPrefix(value, `"`)
	if !ok {
		return "", false
	}
	var word strings.Builder
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '\\':
			i++
			if i == len(rest) {
				return "", false
			}
			word.WriteByte(rest[i])
		case '"':
			return word.String(), i == len(rest)-1
		default:
			word.WriteByte(rest[i])
		}
	}
	return "", false
}

// TestVMUnitBindPathsReadBackAsTheirPaths checks that a path holding a
// quote, a colon, a space or a backslash reads back as the same one path.
func TestVMUnitBindPathsReadBackAsTheirPaths(t *testing.T) {
	paths := []string{`/srv/a"b`, "/srv/a:b", "/srv/a b", `/srv/a\b`, `/srv/q\"r:s t`}
	reveal := map[string]bool{}
	for _, path := range paths {
		reveal[path] = false
	}
	props := sandbox("/var/lib/cloudfield", "/var/lib/cloudfield", "/usr/local/bin/cloudfield-server", &record{Net: offline}, launch{Reveal: reveal}, false)
	var got []string
	for _, value := range property(props, "BindReadOnlyPaths") {
		word, ok := unquoteBind(value)
		if !ok {
			t.Errorf("the property value %s is not one quoted word", value)
			continue
		}
		got = append(got, strings.TrimPrefix(word, "-"))
	}
	want := append(paths, "/usr/local/bin/cloudfield-server")
	slices.Sort(want)
	if slices.Sort(got); !slices.Equal(got, want) {
		t.Errorf("the bind properties read back as %q, want %q", got, want)
	}
}

// TestVMUnitWakesWithTheRecordsPaths checks that a wake binds the paths its
// record names.
func TestVMUnitWakesWithTheRecordsPaths(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	l, err := readLaunch(h.engine.dir("run-a"))
	if err != nil {
		t.Fatal(err)
	}
	extra := t.TempDir()
	l.Reveal[extra] = true
	data, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(h.engine.path("run-a", launchFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.restore(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	reveal := h.units.last().launch.Reveal
	for _, path := range []string{extra} {
		if _, ok := reveal[path]; ok {
			t.Errorf("a woken VM binds %s, which its record does not name: %v", path, reveal)
		}
	}
	if !reveal[h.engine.dir("run-a")] {
		t.Errorf("a woken VM does not write its own directory: %v", reveal)
	}
}

// TestVMUnitWakesWithoutItsKernel checks that a saved VM wakes after the
// guest kernel is gone, since the restore does not boot it.
func TestVMUnitWakesWithoutItsKernel(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	h.images.mu.Lock()
	h.images.kernelErr = os.ErrNotExist
	h.images.mu.Unlock()
	if err := h.engine.restore(t.Context(), "run-a"); err != nil {
		t.Fatalf("a VM whose kernel is gone does not wake: %v", err)
	}
	if _, ok := h.units.last().launch.Reveal["/k/vmlinux"]; ok {
		t.Errorf("a woken VM binds a kernel that is gone: %v", h.units.last().launch.Reveal)
	}
}

// TestVMRecordIsWrittenWithoutATemporaryFileInTheVMsDirectory checks that
// storing a record makes no file in the VM's directory but the record.
func TestVMRecordIsWrittenWithoutATemporaryFileInTheVMsDirectory(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if _, err = unix.InotifyAddWatch(fd, h.engine.dir("run-a"), unix.IN_CREATE|unix.IN_MOVED_TO); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64*unix.SizeofInotifyEvent)
	n, err := unix.Read(fd, buf)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for off := 0; off+unix.SizeofInotifyEvent <= n; {
		ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[off]))
		name := buf[off+unix.SizeofInotifyEvent : off+unix.SizeofInotifyEvent+int(ev.Len)]
		names = append(names, strings.TrimRight(string(name), "\x00"))
		off += unix.SizeofInotifyEvent + int(ev.Len)
	}
	if !slices.Equal(names, []string{recordFile}) {
		t.Errorf("storing a record made %q in the VM's directory, want only %s", names, recordFile)
	}
}

// TestVMUnitRefusesToStartWhileItsLastUnitHasProcesses checks the refusal
// names the VM and says what is wrong.
func TestVMUnitRefusesToStartWhileItsLastUnitHasProcesses(t *testing.T) {
	h := newHarness(t)
	h.engine.cgroupRoot = t.TempDir()
	if err := os.MkdirAll(filepath.Join(h.engine.cgroupRoot, runtime.SessionSlice, unitName("run-a")), 0o755); err != nil {
		t.Fatal(err)
	}
	err := h.engine.stopUnit(t.Context(), "run-a")
	if err == nil || err.Error() != "vm runtime: the last unit of VM run-a still has processes after it stopped" {
		t.Errorf("stopUnit with the unit's cgroup left = %v", err)
	}
}

// TestVMUnitsRunAsIDsOfTheirOwn checks that each VM's unit is given a unit
// id no other VM holds, that a VM keeps it across boots, and that a
// destroyed VM's id is given again.
func TestVMUnitsRunAsIDsOfTheirOwn(t *testing.T) {
	h := newHarness(t)
	ids := map[string]int{}
	for _, key := range []string{"run-a", "run-b"} {
		h.createStarted(key, sessionSpec(key))
		ids[key] = h.units.last().launch.UnitID
		if rec, err := h.engine.load(key); err != nil || rec.UnitID != ids[key] {
			t.Fatalf("the record of %s holds unit id %v, its launch %d", key, rec, ids[key])
		}
	}
	if ids["run-a"] != firstUnitID || ids["run-b"] != firstUnitID+1 {
		t.Errorf("unit ids %v, want %d and %d", ids, firstUnitID, firstUnitID+1)
	}
	if err := h.engine.stop(t.Context(), "run-a", time.Second); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.start(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if got := h.units.last().launch.UnitID; got != ids["run-a"] {
		t.Errorf("run-a booted again with unit id %d, want %d", got, ids["run-a"])
	}
	if err := h.engine.destroy(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	h.createStarted("run-c", sessionSpec("run-c"))
	if got := h.units.last().launch.UnitID; got != ids["run-a"] {
		t.Errorf("run-c got unit id %d, want the destroyed run-a's %d", got, ids["run-a"])
	}
}

// withoutUnitID leaves key's record and launch file as a server that gave
// no unit ids wrote them.
func withoutUnitID(t *testing.T, e *engine, key string) {
	t.Helper()
	rec, err := e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	rec.UnitID = 0
	l, err := readLaunch(e.dir(key))
	if err != nil {
		t.Fatal(err)
	}
	l.UnitID = 0
	data, err := json.Marshal(l)
	if err == nil {
		err = os.WriteFile(e.path(key, launchFile), data, 0o600)
	}
	if err = errors.Join(err, e.store(rec)); err != nil {
		t.Fatal(err)
	}
}

// TestVMRecordedWithoutAUnitIDWakesWithOne checks that a VM saved by a
// server that gave no unit ids wakes with one, stored in its record.
func TestVMRecordedWithoutAUnitIDWakesWithOne(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	withoutUnitID(t, h.engine, "run-a")
	if err := h.engine.restore(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	if got := h.units.last().launch.UnitID; got != firstUnitID || rec.UnitID != got {
		t.Errorf("the woken VM's unit runs as %d, its record holds %d, want %d", got, rec.UnitID, firstUnitID)
	}
}

// TestVMRecordedWithoutAUnitIDIsDrivenAsItRuns checks that a server finds
// and drives a VM whose unit a server that gave no unit ids started,
// without starting it again or giving it an id.
func TestVMRecordedWithoutAUnitIDIsDrivenAsItRuns(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	withoutUnitID(t, h.engine, "run-a")
	starts := len(h.units.started)
	after := h.newEngine(filepath.Dir(h.engine.root))
	if info, err := after.inspect(t.Context(), "run-a"); err != nil || info.Exited {
		t.Fatalf("inspect after restart = %+v, %v", info, err)
	}
	h.guest("run-a").output = map[string]string{"echo": "hi\n"}
	if code, out, _, err := after.exec(t.Context(), "run-a", []string{"echo", "hi"}, ""); err != nil || code != 0 || out != "hi\n" {
		t.Errorf("exec after restart = %d %q %v", code, out, err)
	}
	if len(h.units.started) != starts {
		t.Errorf("the running VM's unit was started again: %d starts, want %d", len(h.units.started), starts)
	}
	if rec, err := after.load("run-a"); err != nil || rec.UnitID != 0 {
		t.Errorf("the running VM's record = %+v, %v, want no unit id", rec, err)
	}
}

// TestVMLaunchTakesOnlyAUnitIDOfItsOwn checks that a launch whose record
// holds a unit id outside the range, or another VM's, fails and starts no
// unit, and that one in the range no other VM holds starts.
func TestVMLaunchTakesOnlyAUnitIDOfItsOwn(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	h.createStarted("run-b", sessionSpec("run-b"))
	if err := h.engine.stop(t.Context(), "run-b", time.Second); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int]string{
		-1: "outside", 1000: "outside", lastUnitID + 1: "outside", firstUnitID: "run-a holds too",
	} {
		rec, err := h.engine.load("run-b")
		if err != nil {
			t.Fatal(err)
		}
		rec.UnitID = id
		if err = h.engine.store(rec); err != nil {
			t.Fatal(err)
		}
		starts := len(h.units.started)
		if err = h.engine.start(t.Context(), "run-b"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a launch with unit id %d = %v, want an error naming %q", id, err, want)
		}
		if len(h.units.started) != starts {
			t.Errorf("a launch with unit id %d started a unit", id)
		}
	}
	rec, err := h.engine.load("run-b")
	if err != nil {
		t.Fatal(err)
	}
	rec.UnitID = lastUnitID
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.start(t.Context(), "run-b"); err != nil {
		t.Fatal(err)
	}
	if got := h.units.last().launch.UnitID; got != lastUnitID {
		t.Errorf("run-b launched with unit id %d, want its record's %d", got, lastUnitID)
	}
}

// TestVMLaunchNeedsEveryRecordToGiveAUnitID checks that a VM is given no
// unit id while another VM's record cannot be read.
func TestVMLaunchNeedsEveryRecordToGiveAUnitID(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if _, err := h.engine.create(t.Context(), "run-b", sessionSpec("run-b"), options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.engine.recordPath("run-a"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := h.engine.start(t.Context(), "run-b")
	if err == nil || !strings.Contains(err.Error(), "run-a") {
		t.Errorf("a launch beside an unreadable record = %v, want an error naming it", err)
	}
	if rec, loadErr := h.engine.load("run-b"); loadErr != nil || rec.UnitID != 0 {
		t.Errorf("run-b's record = %+v, %v, want no unit id", rec, loadErr)
	}
}

// TestVMUnitIDSkipsTheHostsUsersAndGroups checks that a VM is given no id
// the host's user or group database names, that a failed lookup fails the
// launch, and that a launch with every id taken names the range.
func TestVMUnitIDSkipsTheHostsUsersAndGroups(t *testing.T) {
	h := newHarness(t)
	h.engine.hostHasID = func(_ context.Context, id int) (bool, error) { return id == firstUnitID, nil }
	h.createStarted("run-a", sessionSpec("run-a"))
	if got := h.units.last().launch.UnitID; got != firstUnitID+1 {
		t.Errorf("run-a got unit id %d, want %d past the host's %d", got, firstUnitID+1, firstUnitID)
	}
	lookup := errors.New("getent passwd: exit status 1")
	h.engine.hostHasID = func(context.Context, int) (bool, error) { return false, lookup }
	if _, err := h.engine.create(t.Context(), "run-b", sessionSpec("run-b"), options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.start(t.Context(), "run-b"); !errors.Is(err, lookup) {
		t.Errorf("a launch whose lookup failed = %v, want %v", err, lookup)
	}
	last := lastUnitID
	t.Cleanup(func() { lastUnitID = last })
	lastUnitID = firstUnitID + 2
	h.engine.hostHasID = func(context.Context, int) (bool, error) { return true, nil }
	if err := h.engine.start(t.Context(), "run-b"); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("every unit id from %d to %d", firstUnitID, lastUnitID)) {
		t.Errorf("a launch with every id taken = %v, want the range named", err)
	}
}

// TestVMWakeMovesOffAUnitIDTheHostCameToName checks that a VM whose
// stored id a user or group of the host has taken since wakes with a new
// one, stored in its record.
func TestVMWakeMovesOffAUnitIDTheHostCameToName(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.stop(t.Context(), "run-a", time.Second); err != nil {
		t.Fatal(err)
	}
	h.engine.hostHasID = func(_ context.Context, id int) (bool, error) { return id == firstUnitID, nil }
	if err := h.engine.start(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	if got := h.units.last().launch.UnitID; got != firstUnitID+1 || rec.UnitID != got {
		t.Errorf("run-a woke as %d, its record holds %d, want %d past the host's %d", got, rec.UnitID, firstUnitID+1, firstUnitID)
	}
}

// TestVMUnitIDLookupHoldsUpOnlyItsOwnLaunch checks that a launch whose
// host lookup has not returned does not keep another VM from its id.
func TestVMUnitIDLookupHoldsUpOnlyItsOwnLaunch(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if _, err := h.engine.create(t.Context(), "run-b", sessionSpec("run-b"), options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	asked, release := make(chan struct{}), make(chan struct{})
	h.engine.hostHasID = func(_ context.Context, id int) (bool, error) {
		if id != firstUnitID {
			close(asked)
			<-release
		}
		return false, nil
	}
	recA, errA := h.engine.load("run-a")
	recB, errB := h.engine.load("run-b")
	if err := errors.Join(errA, errB); err != nil {
		t.Fatal(err)
	}
	stalled := make(chan error, 1)
	go func() { stalled <- h.engine.unitID(t.Context(), recB) }()
	<-asked
	done := make(chan error, 1)
	go func() { done <- h.engine.unitID(t.Context(), recA) }()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Error("run-a's unit id waited on run-b's host lookup")
	}
	close(release)
	if err := <-stalled; err != nil {
		t.Error(err)
	}
}

// TestVMUnitIDsCountAnIDTheRecordLost checks that a running VM whose record
// a server without unit ids rewrote keeps its id from the next VM.
func TestVMUnitIDsCountAnIDTheRecordLost(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	rec.UnitID = 0
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	h.createStarted("run-b", sessionSpec("run-b"))
	if got := h.units.last().launch.UnitID; got != firstUnitID+1 {
		t.Errorf("run-b got unit id %d, want %d past run-a's running %d", got, firstUnitID+1, firstUnitID)
	}
}

// TestVMUnitIDNeedsEveryRecordToBeListed checks that a VM is given no unit
// id while another VM's record cannot be looked up, and that the other
// listings of VMs still leave that VM out and go on.
func TestVMUnitIDNeedsEveryRecordToBeListed(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	h.createStarted("run-c", sessionSpec("run-c"))
	if _, err := h.engine.create(t.Context(), "run-b", sessionSpec("run-b"), options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	path := h.engine.recordPath("run-a")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(path), path); err != nil {
		t.Fatal(err)
	}
	cgroup := h.units.cgroup(unitName("run-c"))
	if err := errors.Join(
		os.WriteFile(filepath.Join(cgroup, "memory.current"), []byte("1048576\n"), 0o644),
		os.WriteFile(filepath.Join(cgroup, "memory.stat"), []byte("inactive_file 0\n"), 0o644),
	); err != nil {
		t.Fatal(err)
	}
	if use, err := h.engine.memoryUse(); err != nil || len(use) != 1 || use["vm-run-c"] != 1<<20 {
		t.Errorf("memory use beside a record that cannot be looked up = %v, %v, want run-c's alone", use, err)
	}
	err := h.engine.start(t.Context(), "run-b")
	if err == nil || !strings.Contains(err.Error(), "run-a") {
		t.Errorf("a launch beside a record that cannot be looked up = %v, want an error naming it", err)
	}
	if rec, loadErr := h.engine.load("run-b"); loadErr != nil || rec.UnitID != 0 {
		t.Errorf("run-b's record = %+v, %v, want no unit id", rec, loadErr)
	}
}

// TestHostHasIDAsksTheUserAndGroupDatabases checks hostHasID against root,
// which every host names, and that it finds an id in the unit range that
// neither database names.
func TestHostHasIDAsksTheUserAndGroupDatabases(t *testing.T) {
	if root, err := hostHasID(t.Context(), 0); err != nil || !root {
		t.Errorf("hostHasID(0) = %v, %v, want root found", root, err)
	}
	for id := firstUnitID; id < firstUnitID+100; id++ {
		named, err := hostHasID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if !named {
			return
		}
	}
	t.Errorf("hostHasID named every id from %d to %d", firstUnitID, firstUnitID+99)
}

// TestVMUnitIDsSkipARecordDestroyedMeanwhile checks that a VM directory
// whose record a destroy already removed holds no id, while a record that
// cannot be decoded still fails.
func TestVMUnitIDsSkipARecordDestroyedMeanwhile(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := os.Mkdir(h.engine.dir("run-gone"), 0o700); err != nil {
		t.Fatal(err)
	}
	used, err := h.engine.heldUnitIDs("run-b")
	if err != nil || len(used) != 1 || used[firstUnitID] != "run-a" {
		t.Errorf("held unit ids = %v, %v, want run-a's alone", used, err)
	}
	if err = os.WriteFile(h.engine.recordPath("run-a"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = h.engine.heldUnitIDs("run-b"); err == nil {
		t.Error("an undecodable record was skipped")
	}
}

// TestVMDestroyKeepsTheRecordWhileItsUnitHasProcesses checks that a
// destroy whose unit's cgroup outlives the stop fails and keeps the VM's
// directory, and with it the unit id.
func TestVMDestroyKeepsTheRecordWhileItsUnitHasProcesses(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	h.units.mu.Lock()
	h.units.lingers = true
	h.units.mu.Unlock()
	if err := h.engine.destroy(t.Context(), "run-a"); err == nil || !strings.Contains(err.Error(), "still has processes") {
		t.Errorf("destroy of a unit with processes left = %v", err)
	}
	if _, err := h.engine.load("run-a"); err != nil {
		t.Errorf("the record went with processes left: %v", err)
	}
	h.units.mu.Lock()
	h.units.lingers = false
	h.units.mu.Unlock()
}
