package vm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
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
	if _, err := h.engine.create(t.Context(), "check-a", runtime.Spec{Image: "aether/standard:1", Command: []string{"/bin/sh"}, MemoryLimitBytes: 1 << 30}, options{Offline: true}); err != nil {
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
			"PrivateIPC=yes", "TemporaryFileSystem=/dev/shm", "TemporaryFileSystem=/run:ro",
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
	files := []string{"CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_FOWNER", "CAP_FSETID"}
	if got, want := caps(session), slices.Concat(files, []string{"CAP_SYS_ADMIN", "CAP_SETUID", "CAP_SETGID", "CAP_SETPCAP", "CAP_NET_ADMIN"}); !slices.Equal(got, want) {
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
		for _, call := range []string{"open_by_handle_at", "ptrace", "process_vm_readv", "process_vm_writev", "pidfd_getfd"} {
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
	under := sandbox("/home/runner/work/data", "/usr/local/bin/aether-server", rec, launch{Reveal: map[string]bool{"/home/runner/work/data/vm/run-a": true}}, false)
	if slices.Contains(under, "ProtectHome=yes") {
		t.Errorf("a data directory under /home kept ProtectHome=yes: %v", under)
	}
	for _, want := range []string{"TemporaryFileSystem=/home/runner/work/data:ro", `BindPaths="-/home/runner/work/data/vm/run-a"`} {
		if !slices.Contains(under, want) {
			t.Errorf("unit %v lacks %s; the tmpfs and binds must stay", under, want)
		}
	}
	out := sandbox("/var/lib/aether", "/usr/local/bin/aether-server", rec, launch{Reveal: map[string]bool{"/root/.ssh": false}}, false)
	if slices.Contains(out, "ProtectHome=yes") {
		t.Errorf("a revealed path under /root kept ProtectHome=yes: %v", out)
	}
	home := sandbox("/var/lib/aether", "/home/me/aether-server", rec, launch{Reveal: map[string]bool{"/var/lib/aether/vm/run-a": true}}, false)
	if slices.Contains(home, "ProtectHome=yes") {
		t.Errorf("a monitor binary under /home kept ProtectHome=yes: %v", home)
	}
	ok := sandbox("/var/lib/aether", "/usr/local/bin/aether-server", rec, launch{Reveal: map[string]bool{"/var/lib/aether/vm/run-a": true}}, false)
	if !slices.Contains(ok, "ProtectHome=yes") {
		t.Errorf("a data directory, monitor and reveals outside the home directories lack ProtectHome=yes: %v", ok)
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
	l := launch{Reveal: map[string]bool{"/var/lib/aether/vm/run-a": true}}
	if props := sandbox("/var/lib/aether", "/usr/local/bin/aether-server", rec, l, true); !slices.Contains(props, "PrivatePIDs=yes") {
		t.Errorf("a unit whose manager has PrivatePIDs lacks it: %v", props)
	}
	if props := sandbox("/var/lib/aether", "/usr/local/bin/aether-server", rec, l, false); slices.Contains(props, "PrivatePIDs=yes") {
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
	props := sandbox("/var/lib/aether", "/usr/local/bin/aether-server", &record{Net: offline}, launch{Reveal: reveal}, false)
	var got []string
	for _, value := range property(props, "BindReadOnlyPaths") {
		word, ok := unquoteBind(value)
		if !ok {
			t.Errorf("the property value %s is not one quoted word", value)
			continue
		}
		got = append(got, strings.TrimPrefix(word, "-"))
	}
	want := append(paths, "/usr/local/bin/aether-server")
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
