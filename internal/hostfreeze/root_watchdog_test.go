//go:build integration && linux

package hostfreeze

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
)

// TestRootWatchdogHelperAgent is the agent of the units the watchdog test
// starts, not a test: every 2 s, while /run/<name>.link exists, it feeds
// the watchdog as host serve does after an answered heartbeat and writes
// the time of that feed to /run/<name>.fed.
func TestRootWatchdogHelperAgent(t *testing.T) {
	name := os.Getenv("CF_WATCHDOG_AGENT")
	if name == "" {
		t.Skip("run by the watchdog test's units")
	}
	for {
		if _, err := os.Stat("/run/" + name + ".link"); err == nil {
			if err := sdNotify("WATCHDOG=1"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile("/run/"+name+".fed", []byte(strconv.FormatInt(time.Now().UnixNano(), 10)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(2 * time.Second)
	}
}

// The host's unit, as written, runs the freeze 30 s after the last feed
// of its watchdog when the link is cut or the agent is stopped with
// SIGSTOP, through a daemon-reload 15 s and a daemon-reexec 25 s after
// that feed; at once when the agent is stopped; and never while the feeds
// go on.
func TestRootWatchdogFreezesThirtySecondsAfterTheLastFeed(t *testing.T) {
	if _, err := os.Stat("/run/systemd/system"); os.Geteuid() != 0 || err != nil {
		t.Skip("needs root and systemd")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	systemctl := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("systemctl", args...).CombinedOutput(); err != nil {
			t.Fatalf("systemctl %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	const dataDir = "/var/lib/cf-wdtest"
	names := []string{"cf-wdtest-cut", "cf-wdtest-sigstop", "cf-wdtest-stop", "cf-wdtest-steady"}
	for _, name := range names {
		unit := serversetup.HostUnit(dataDir)
		for old, repl := range map[string]string{
			"ExecStart=/usr/local/bin/cloudfield-server host serve --data-dir " + dataDir + "\n": "ExecStart=" + exe + " -test.run=^TestRootWatchdogHelperAgent$\nEnvironment=CF_WATCHDOG_AGENT=" + name + "\n",
			serversetup.HostFreezeService: name + "-freeze.service",
		} {
			if !strings.Contains(unit, old) {
				t.Fatalf("the host's unit has no %q:\n%s", old, unit)
			}
			unit = strings.ReplaceAll(unit, old, repl)
		}
		freeze := fmt.Sprintf("[Service]\nType=oneshot\nExecStart=/bin/sh -c 'date +%%%%s%%%%N >> /run/%s.fired'\n", name)
		for path, body := range map[string]string{"/run/systemd/system/" + name + ".service": unit, "/run/systemd/system/" + name + "-freeze.service": freeze, "/run/" + name + ".link": ""} {
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(path) })
		}
		t.Cleanup(func() {
			_ = exec.Command("systemctl", "kill", "--signal=CONT", name+".service").Run()
			_ = exec.Command("systemctl", "stop", name+".service", name+"-freeze.service").Run()
			_ = exec.Command("systemctl", "reset-failed", name+".service", name+"-freeze.service").Run()
			_ = os.Remove("/run/" + name + ".fed")
			_ = os.Remove("/run/" + name + ".fired")
		})
		_ = os.Remove("/run/" + name + ".fired")
	}
	t.Cleanup(func() { _ = exec.Command("systemctl", "daemon-reload").Run() })
	systemctl("daemon-reload")
	for _, name := range names {
		systemctl("start", name+".service")
	}
	// A file read while its writer has opened it but not yet written is
	// not there yet.
	read := func(path string) (time.Time, bool) {
		b, err := os.ReadFile(path)
		if err != nil || len(b) == 0 {
			return time.Time{}, false
		}
		ns, err := strconv.ParseInt(strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0]), 10, 64)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return time.Unix(0, ns), true
	}
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		fed := 0
		for _, name := range names {
			if _, ok := read("/run/" + name + ".fed"); ok {
				fed++
			}
		}
		if fed == len(names) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not every agent fed its watchdog within 15 s")
		}
	}
	// One feed after the last one each agent made already.
	time.Sleep(3 * time.Second)

	// Each agent's last feed is read as it stops feeding: an agent systemd
	// starts again feeds once more.
	if err := os.Remove("/run/cf-wdtest-cut.link"); err != nil {
		t.Fatal(err)
	}
	systemctl("kill", "--signal=STOP", "--kill-whom=main", "cf-wdtest-sigstop.service")
	if err := os.Remove("/run/cf-wdtest-sigstop.link"); err != nil {
		t.Fatal(err)
	}
	systemctl("stop", "cf-wdtest-stop.service")
	cut := time.Now()
	lastFeed := map[string]time.Time{}
	for _, name := range names {
		lastFeed[name], _ = read("/run/" + name + ".fed")
	}
	time.Sleep(time.Until(cut.Add(15 * time.Second)))
	systemctl("daemon-reload")
	time.Sleep(time.Until(cut.Add(25 * time.Second)))
	systemctl("daemon-reexec")

	for deadline := cut.Add(50 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		_, a := read("/run/cf-wdtest-cut.fired")
		_, b := read("/run/cf-wdtest-sigstop.fired")
		if a && b {
			break
		}
	}
	for name, want := range map[string][2]time.Duration{
		"cf-wdtest-cut":     {29500 * time.Millisecond, 44 * time.Second},
		"cf-wdtest-sigstop": {29500 * time.Millisecond, 44 * time.Second},
		"cf-wdtest-stop":    {0, 10 * time.Second},
	} {
		fed := lastFeed[name]
		fired, ok := read("/run/" + name + ".fired")
		if !ok {
			t.Errorf("%s: no freeze %s after the last feed", name, time.Since(fed).Round(time.Millisecond))
			continue
		}
		after := fired.Sub(fed)
		t.Logf("%s: the freeze ran %s after the last feed", name, after)
		if after < want[0] || after > want[1] {
			t.Errorf("%s: the freeze ran %s after the last feed; want %s to %s", name, after, want[0], want[1])
		}
	}
	if fired, ok := read("/run/cf-wdtest-steady.fired"); ok {
		t.Errorf("the freeze ran at %s while the agent fed its watchdog", fired)
	}
}
