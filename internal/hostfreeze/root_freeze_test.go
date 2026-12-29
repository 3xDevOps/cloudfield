//go:build integration && linux

package hostfreeze

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testSlice stands in for cloudfield.slice, so the test never freezes the
// sessions of a machine it runs on.
const testSlice = "cffreezetest.slice"

func rootHost(t *testing.T) (*Freezer, string) {
	t.Helper()
	if _, err := os.Stat("/run/systemd/system"); os.Geteuid() != 0 || err != nil {
		t.Skip("needs root and systemd")
	}
	for _, tool := range []string{"systemd-run", "systemctl", "nft"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("needs %s: %v", tool, err)
		}
	}
	dataDir, _ := joinedHost(t)
	group := filepath.Join(cgroupRoot, testSlice)
	f, err := newFreezer(dataDir, filepath.Join(t.TempDir(), "cloudfield-server.service"), t.TempDir(), group)
	if err != nil {
		t.Fatal(err)
	}
	f.fenceTable, f.taps = "cffreezetest_fence", "cffreezetest*"
	t.Cleanup(func() {
		_ = f.thaw(context.Background())
		_ = exec.Command("systemctl", "stop", testSlice).Run()
	})
	return f, group
}

func startUnit(t *testing.T, name string) {
	t.Helper()
	out, err := exec.Command("systemd-run", "--unit="+name, "--slice="+testSlice, "--quiet", "--", "/bin/sh", "-c", "while :; do date +%s.%N >/run/"+name+".tick; sleep 0.1; done").CombinedOutput()
	if err != nil {
		t.Fatalf("systemd-run %s: %v: %s", name, err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "kill", "--signal=KILL", name+".service").Run()
		_ = exec.Command("systemctl", "reset-failed", name+".service").Run()
		_ = os.Remove("/run/" + name + ".tick")
	})
}

func unitEventsFrozen(group, unit string) bool {
	return eventsFrozen(filepath.Join(group, unit+".service"))
}

// The group freeze holds every VM unit, and a cgroup.kill of one unit ends
// it without thawing the rest; the freezer still reads the group frozen
// when cgroup.events says frozen 0 after the kill (spike B7, T14).
func TestRootGroupFreezeHoldsThroughAUnitKill(t *testing.T) {
	f, group := rootHost(t)
	startUnit(t, "cloudfield-vm-ftest-a")
	startUnit(t, "cloudfield-vm-ftest-b")
	time.Sleep(300 * time.Millisecond)

	start := time.Now()
	if err := f.Freeze(t.Context(), "stopped", true, 0); err != nil {
		t.Fatal(err)
	}
	t.Logf("frozen in %s", time.Since(start))
	for _, u := range []string{"cloudfield-vm-ftest-a", "cloudfield-vm-ftest-b"} {
		if !unitEventsFrozen(group, u) {
			t.Fatalf("%s not frozen", u)
		}
	}
	tick, _ := os.ReadFile("/run/cloudfield-vm-ftest-b.tick")
	time.Sleep(500 * time.Millisecond)
	if again, _ := os.ReadFile("/run/cloudfield-vm-ftest-b.tick"); string(again) != string(tick) {
		t.Fatal("a frozen unit ran")
	}

	if err := writeCgroup(filepath.Join(group, "cloudfield-vm-ftest-a.service", "cgroup.kill"), "1"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for exec.Command("systemctl", "is-active", "--quiet", "cloudfield-vm-ftest-a.service").Run() == nil {
		if time.Now().After(deadline) {
			t.Fatal("the killed unit is still active")
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("after the kill: group cgroup.events frozen 1 = %t", eventsFrozen(group))
	if !f.State(t.Context()).Frozen {
		t.Fatal("the freezer does not read the group frozen after a unit kill")
	}
	if !unitEventsFrozen(group, "cloudfield-vm-ftest-b") {
		t.Fatal("the kill thawed the other unit")
	}

	if err := f.thaw(t.Context()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if again, _ := os.ReadFile("/run/cloudfield-vm-ftest-b.tick"); string(again) == string(tick) {
		t.Fatal("the unit did not run after the thaw")
	}
}

// The fence is a table nft takes, and the thaw removes it. It uses a
// table and a device pattern of its own, so it cuts no real VM.
func TestRootFenceLoadsAndLifts(t *testing.T) {
	f, _ := rootHost(t)
	if err := f.fence(t.Context(), "test"); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("nft", "list", "table", "inet", f.fenceTable).CombinedOutput()
	if err != nil || !strings.Contains(string(out), `iifname "cffreezetest*" drop`) {
		t.Fatalf("fence: %v: %s", err, out)
	}
	if !f.State(t.Context()).Fenced {
		t.Fatal("not read as fenced")
	}
	if err := f.thaw(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.State(t.Context()).Fenced {
		t.Fatal("the thaw left the fence")
	}
}
