//go:build integration && linux

package server

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The systemd harness runs a released cloudfield-server, with the data
// directory it makes, under a real systemd: one privileged container per
// systemd version, booted with systemd as its init and Docker inside, so
// the release starts as its own install leaves it. It reaches what a
// container can hold; session containers, session VMs and data disks need
// a machine (docs/testing.md, "The systemd harness").
const (
	systemdFromEnv     = "CLOUDFIELD_SYSTEMD_FROM"
	systemdClientEnv   = "CLOUDFIELD_SYSTEMD_CLIENT"
	systemdPreviousEnv = "CLOUDFIELD_SYSTEMD_PREVIOUS"
	systemdVersionsEnv = "CLOUDFIELD_SYSTEMD_VERSIONS"
	systemdTreeEnv     = "CLOUDFIELD_SYSTEMD_TREE"
	systemdBaseEnv     = "CLOUDFIELD_SYSTEMD_BASE"
)

type systemdRelease struct {
	version int
	base    string
}

var systemdReleases = []systemdRelease{
	{249, "ubuntu:22.04"},
	{252, "debian:12"},
	{255, "ubuntu:24.04"},
}

// A privileged container shares the kernel, clock, devices and consoles of
// the machine running the harness, so units that would change those are
// masked (docs/testing.md, "The systemd harness"), and the init wrapper
// leaves only the container's own network keys of /proc/sys writable.
var systemdMaskedUnits = []string{
	"systemd-sysctl.service", "systemd-modules-load.service",
	"systemd-binfmt.service", "proc-sys-fs-binfmt_misc.automount", "proc-sys-fs-binfmt_misc.mount",
	"systemd-timesyncd.service", "systemd-timedated.service", "systemd-random-seed.service",
	"systemd-pstore.service", "systemd-udevd.service", "systemd-udev-trigger.service",
	"systemd-udev-settle.service", "systemd-rfkill.service", "systemd-backlight@.service",
	"apparmor.service", "dev-hugepages.mount", "sys-fs-fuse-connections.mount",
	"sys-kernel-config.mount", "sys-kernel-debug.mount", "sys-kernel-tracing.mount",
	"systemd-journald-audit.socket", "systemd-logind.service", "getty@.service", "autovt@.service", "console-getty.service",
	"serial-getty@.service", "e2scrub_reap.service", "e2scrub_all.timer", "fstrim.timer",
}

var systemdHostDockerfile = `ARG BASE
FROM ${BASE}
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends systemd systemd-sysv dbus docker.io git openssh-client sqlite3 procps ca-certificates curl && rm -rf /var/lib/apt/lists/*
RUN mkdir -p /etc/docker && printf '{"storage-driver":"vfs"}\n' > /etc/docker/daemon.json
RUN systemctl mask ` + strings.Join(systemdMaskedUnits, " ") + `
RUN printf '#!/bin/sh -e\nmount -o bind /proc/sys /proc/sys\nmount -o remount,bind,ro /proc/sys\nmount -o bind /proc/sys/net /proc/sys/net\nmount -o remount,bind,rw /proc/sys/net\nexec /sbin/init\n' > /usr/local/sbin/harness-init && chmod 755 /usr/local/sbin/harness-init
STOPSIGNAL SIGRTMIN+3
CMD ["/usr/local/sbin/harness-init"]
`

// Every harness container carries systemdLabel and, when the test has a
// deadline, systemdUntilLabel with it, so a later run can remove the
// containers of a killed one without touching a run still going.
const (
	systemdLabel      = "cloudfield.test=systemd-harness"
	systemdUntilLabel = "cloudfield.test.until"
)

type systemdBinaries struct {
	server, client, previous, tree, base string
}

type systemdHost struct {
	t       *testing.T
	name    string
	systemd int
}

func systemdReleasesToRun(t *testing.T) []systemdRelease {
	t.Helper()
	want := os.Getenv(systemdVersionsEnv)
	if want == "" {
		return systemdReleases
	}
	var out []systemdRelease
	for _, v := range strings.Fields(strings.ReplaceAll(want, ",", " ")) {
		n, err := strconv.Atoi(v)
		if err != nil {
			t.Fatalf("%s=%q: %v", systemdVersionsEnv, want, err)
		}
		found := false
		for _, r := range systemdReleases {
			if r.version == n {
				out = append(out, r)
				found = true
			}
		}
		if !found {
			t.Fatalf("%s names systemd %d; the harness has %v", systemdVersionsEnv, n, systemdReleases)
		}
	}
	return out
}

func buildSystemdImage(t *testing.T, rel systemdRelease) string {
	t.Helper()
	tag := fmt.Sprintf("cloudfield-systemd-harness:%d", rel.version)
	cmd := exec.Command("docker", "build", "-q", "--build-arg", "BASE="+rel.base, "-t", tag, "-")
	cmd.Stdin = strings.NewReader(systemdHostDockerfile)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the systemd %d image from %s: %v\n%s", rel.version, rel.base, err, out)
	}
	return tag
}

func startSystemdHost(t *testing.T, rel systemdRelease, image string) *systemdHost {
	t.Helper()
	name := fmt.Sprintf("cloudfield-systemd-%d-%d", rel.version, time.Now().UnixNano())
	args := []string{"run", "-d", "--name", name, "--label", systemdLabel}
	if d, ok := t.Deadline(); ok {
		args = append(args, "--label", fmt.Sprintf("%s=%d", systemdUntilLabel, d.Unix()))
	}
	args = append(args, "--privileged", "--cgroupns=private", "--tmpfs", "/run", "--tmpfs", "/run/lock", image)
	if out, err := dockerOut(args...); err != nil {
		t.Fatalf("start %s: %v\n%s", name, err, out)
	}
	t.Cleanup(func() { _, _ = dockerOut("rm", "-f", name) })
	h := &systemdHost{t: t, name: name, systemd: rel.version}
	h.waitShell(2*time.Minute, "systemd and Docker to start", "systemctl is-active -q docker")
	h.requireIsolated()
	got := h.must("systemctl --version | head -n 1")
	if !strings.HasPrefix(got, fmt.Sprintf("systemd %d ", rel.version)) {
		t.Fatalf("%s runs %q, want systemd %d", rel.base, got, rel.version)
	}
	return h
}

// requireIsolated fails the case unless every unit of systemdMaskedUnits
// is masked and none of them runs, and the kernel refuses a sysctl write
// outside the container's network namespace.
func (h *systemdHost) requireIsolated() {
	h.t.Helper()
	states := strings.Fields(h.must("systemctl is-enabled " + strings.Join(systemdMaskedUnits, " ") + " || true"))
	if len(states) != len(systemdMaskedUnits) {
		h.t.Fatalf("systemctl is-enabled printed %v for %v", states, systemdMaskedUnits)
	}
	patterns := make([]string, len(systemdMaskedUnits))
	for i, u := range systemdMaskedUnits {
		if states[i] != "masked" {
			h.t.Fatalf("%s is %s, want masked", u, states[i])
		}
		patterns[i] = "'" + strings.Replace(u, "@.", "@*.", 1) + "'"
	}
	if running := h.must("systemctl list-units --all --plain --no-legend --state=active,activating,deactivating,reloading " +
		strings.Join(patterns, " ")); running != "" {
		h.t.Fatalf("masked units run:\n%s", running)
	}
	// The probe writes back the value it read, so it changes nothing when
	// the write gets through.
	out := h.fails("v=$(cat /proc/sys/kernel/kptr_restrict) && echo \"$v\" > /proc/sys/kernel/kptr_restrict")
	if !strings.Contains(out, "Read-only file system") {
		h.t.Fatalf("a write to kernel.kptr_restrict failed with %q, want Read-only file system", out)
	}
}

var hostKernelSettings = []string{
	"kernel.yama.ptrace_scope", "kernel.kptr_restrict", "kernel.printk", "kernel.sysrq",
	"kernel.dmesg_restrict", "kernel.core_pattern", "kernel.randomize_va_space",
	"vm.max_map_count", "vm.swappiness", "vm.overcommit_memory",
	"fs.protected_symlinks", "fs.protected_hardlinks", "fs.protected_fifos", "fs.protected_regular",
	"fs.suid_dumpable", "fs.inotify.max_user_watches", "fs.inotify.max_user_instances",
	"net.ipv4.ip_forward", // per network namespace: the inner Docker sets the container's, not the machine's
}

// readHostKernelSettings reads hostKernelSettings from the machine running
// the test; a key this kernel lacks reads as "absent".
func readHostKernelSettings(t *testing.T) map[string]string {
	t.Helper()
	out := make(map[string]string, len(hostKernelSettings))
	for _, k := range hostKernelSettings {
		b, err := os.ReadFile("/proc/sys/" + strings.ReplaceAll(k, ".", "/"))
		switch {
		case errors.Is(err, os.ErrNotExist):
			out[k] = "absent"
		case err != nil:
			t.Fatalf("read %s: %v", k, err)
		default:
			out[k] = strings.TrimSpace(string(b))
		}
	}
	return out
}

// requireHostKernelUnchanged logs the machine's kernel settings now and
// fails the test, when it ends, for each one that has changed.
func requireHostKernelUnchanged(t *testing.T) {
	t.Helper()
	before := readHostKernelSettings(t)
	t.Logf("machine kernel settings before the run: %v", before)
	t.Log("kernel audit state is not a /proc/sys file, so it is not compared")
	t.Cleanup(func() {
		after := readHostKernelSettings(t)
		for _, k := range hostKernelSettings {
			if was, now := before[k], after[k]; now != was {
				t.Errorf("the run changed the machine's %s: before %q, after %q", k, was, now)
			}
		}
	})
}

// removeExpiredSystemdHosts removes the harness containers whose run's
// deadline has passed: those a killed run left behind.
func removeExpiredSystemdHosts(t *testing.T) {
	t.Helper()
	out, err := dockerOut("ps", "-a", "--filter", "label="+systemdLabel,
		"--format", `{{.ID}} {{.Label "`+systemdUntilLabel+`"}}`)
	if err != nil {
		t.Fatalf("list harness containers: %v\n%s", err, out)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		until, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil || time.Now().Unix() <= until {
			continue
		}
		if out, err := dockerOut("rm", "-f", f[0]); err != nil {
			t.Fatalf("remove the expired harness container %s: %v\n%s", f[0], err, out)
		}
	}
}

// in returns h reporting to t, for a subtest on the same host.
func (h *systemdHost) in(t *testing.T) *systemdHost {
	c := *h
	c.t = t
	return &c
}

// run runs script with sh -e, so a failed setup line fails the script.
func (h *systemdHost) run(user, script string) (string, error) {
	h.t.Helper()
	args := []string{"exec"}
	if user != "" {
		args = append(args, "-u", user, "-w", "/home/"+user)
	}
	args = append(args, h.name, "sh", "-ec", script)
	raw, err := exec.Command("docker", args...).CombinedOutput()
	out := strings.TrimSpace(string(raw))
	prompt := "#"
	if user != "" {
		prompt = "$"
	}
	h.t.Logf("%s %s\n%s", prompt, strings.ReplaceAll(script, "\n", "\n  "), out)
	return out, err
}

func (h *systemdHost) sh(script string) (string, error) {
	h.t.Helper()
	return h.run("", script)
}

func (h *systemdHost) must(script string) string {
	h.t.Helper()
	out, err := h.sh(script)
	if err != nil {
		h.t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return out
}

// fails runs script, which must exit non-zero, and returns its output.
func (h *systemdHost) fails(script string) string {
	h.t.Helper()
	out, err := h.sh(script)
	if err == nil {
		h.t.Fatalf("%s exited 0, want a failure\n%s", script, out)
	}
	return out
}

func (h *systemdHost) waitShell(d time.Duration, what, script string) {
	h.t.Helper()
	deadline := time.Now().Add(d)
	for {
		out, err := exec.Command("docker", "exec", h.name, "sh", "-c", script).CombinedOutput()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out after %s waiting for %s: %s: %v\n%s", d, what, script, err, out)
		}
		time.Sleep(time.Second)
	}
}

func (h *systemdHost) copyIn(src, dst string) {
	h.t.Helper()
	if out, err := dockerOut("cp", src, h.name+":"+dst); err != nil {
		h.t.Fatalf("copy %s to %s: %v\n%s", src, dst, err, out)
	}
}

// installRelease lays the release out as install.sh and `cloudfield-server
// install` do, and starts it the way install's next step prints.
func (h *systemdHost) installRelease(bin systemdBinaries) {
	h.t.Helper()
	h.copyIn(bin.server, "/usr/local/bin/cloudfield-server")
	h.copyIn(bin.client, "/usr/local/bin/cloudfield")
	h.must(`ln -s cloudfield-server /usr/local/bin/cloudfield-server
ln -s cloudfield /usr/local/bin/cloudfield
cloudfield-server install >/dev/null
echo CLOUDFIELD_NO_UPDATE_CHECK=1 > /etc/cloudfield/cloudfield-server.env
systemctl daemon-reload && systemctl enable --now cloudfield-server`)
	h.waitServing("cloudfield-server")
}

// waitServing waits until unit is active and the server answers on its
// SSH port, and requires that systemd did not restart it on the way.
func (h *systemdHost) waitServing(unit string) {
	h.t.Helper()
	h.waitShell(time.Minute, unit+" to serve",
		"systemctl is-active -q "+unit+" && bash -c 'exec 3<>/dev/tcp/127.0.0.1/2222'")
	if got := h.unit(unit, "NRestarts"); got != "0" {
		h.t.Fatalf("%s serves after %s restarts, want none", unit, got)
	}
}

// startFails starts unit and waits for its main process to exit with
// status, counted in the journal so an earlier exit does not answer.
func (h *systemdHost) startFails(unit string, status int) {
	h.t.Helper()
	count := fmt.Sprintf("journalctl -u %s -o cat | grep -cF 'Main process exited, code=exited, status=%d/'", unit, status)
	before := h.must(count + " || true")
	h.must("systemctl start " + unit + " || true")
	h.waitShell(time.Minute, fmt.Sprintf("%s to exit with status %d", unit, status),
		fmt.Sprintf("test \"$(%s)\" -gt %s", count, before))
}

func (h *systemdHost) unit(unit, property string) string {
	h.t.Helper()
	return h.must("systemctl show -p " + property + " --value " + unit)
}

// hostKey is the fingerprint of the host key under dir, the one every
// member's client pins.
func (h *systemdHost) hostKey(dir string) string {
	h.t.Helper()
	return h.must("ssh-keygen -lf " + dir + "/ssh/host_ed25519_key | cut -d' ' -f2")
}

func (h *systemdHost) requireLink(path, target string) {
	h.t.Helper()
	if got := h.must("readlink " + path + " || true"); got != target {
		h.t.Fatalf("%s links to %q, want %q", path, got, target)
	}
}

// linkClient links the release's client as the member trial, whose first
// link makes it the super admin, and adds the workspace demo: the row the
// cases read back through the server.
func (h *systemdHost) linkClient() {
	h.t.Helper()
	h.must("useradd -m trial")
	if out, err := h.run("trial", `ssh-keygen -q -t ed25519 -N "" -f ~/.ssh/id_ed25519
cloudfield link localhost:2222 </dev/null
cloudfield workspace add demo </dev/null`); err != nil {
		h.t.Fatalf("link the client: %v\n%s", err, out)
	}
}

// clientWorkspaces lists the workspaces through the client, which checks
// the host key it pinned at link. A server built from this tree signs in
// no SSH key, so on its refusal trial's key becomes a signed-in device
// first, and the list is asked again.
func (h *systemdHost) clientWorkspaces() (string, error) {
	h.t.Helper()
	out, err := h.run("trial", "cloudfield workspace list </dev/null")
	if err == nil || !strings.Contains(out, "this server signs people in with GitHub") {
		return out, err
	}
	h.seedTrialDevice()
	return h.run("trial", "cloudfield workspace list </dev/null")
}

// seedTrialDevice makes trial's SSH key the approved device of a super
// admin who signs in with GitHub, as signing in on trial's machine leaves
// it once an admin linked the account: the released client offers that
// key at the server's address, where a device key signs in. The server's
// data directory is the one its options name.
func (h *systemdHost) seedTrialDevice() {
	h.t.Helper()
	seed := filepath.Join(h.t.TempDir(), "seedmember")
	build := exec.Command("go", "build", "-o", seed, "./internal/store/storetest/seedmember")
	build.Dir = repoRoot(h.t)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		h.t.Fatalf("build seedmember: %v\n%s", err, out)
	}
	h.copyIn(seed, "/root/seedmember")
	h.must(`dir=$(mktemp -d) && mkdir -m 700 "$dir/cloudfield" && install -m 600 ~trial/.ssh/id_ed25519 "$dir/cloudfield/edge-device-key"
data=$(cloudfield-server config show | awk '$1 == "data-dir" {print $2}')
CLOUDFIELD_CONFIG_DIR="$dir" /root/seedmember --data-dir "$data" --name trial --role super_admin >/dev/null`)
}

func (h *systemdHost) rows(db string) string {
	h.t.Helper()
	return h.must("sqlite3 -readonly " + db + " 'select count(*) from workspaces'")
}
