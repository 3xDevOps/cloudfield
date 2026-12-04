//go:build integration && linux

package serversetup

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The freeze timer, restarted every 2 s as host serve does at each
// heartbeat answer, never hits systemd's start limit, and fires 30 s after
// the last restart (spike B8: without StartLimitIntervalSec=0 it failed and
// nothing froze).
func TestRootFreezeTimerFiresThirtySecondsAfterTheLastPush(t *testing.T) {
	if _, err := os.Stat("/run/systemd/system"); os.Geteuid() != 0 || err != nil {
		t.Skip("needs root and systemd")
	}
	const name = "cf-freezetest"
	fired := "/run/" + name + ".fired"
	unitDir := "/run/systemd/system/"
	service := "[Service]\nType=oneshot\nExecStart=/bin/sh -c 'date +%%s.%%N > " + fired + "'\n"
	for path, body := range map[string]string{unitDir + name + ".timer": hostFreezeTimer, unitDir + name + ".service": service} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(path) })
	}
	_ = os.Remove(fired)
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "stop", name+".timer").Run()
		_ = os.Remove(fired)
		_ = exec.Command("systemctl", "daemon-reload").Run()
	})
	systemctl := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("systemctl", args...).CombinedOutput(); err != nil {
			t.Fatalf("systemctl %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	systemctl("daemon-reload")
	var last time.Time
	for range 12 {
		systemctl("restart", name+".timer")
		last = time.Now()
		time.Sleep(2 * time.Second)
	}
	if _, err := os.Stat(fired); err == nil {
		t.Fatal("the timer fired while it was pushed back")
	}
	deadline := last.Add(40 * time.Second)
	for {
		b, err := os.ReadFile(fired)
		if err == nil && len(strings.TrimSpace(string(b))) > 0 {
			at, perr := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
			if perr != nil {
				t.Fatal(perr)
			}
			after := time.Unix(0, int64(at*1e9)).Sub(last)
			t.Logf("fired %s after the last push", after)
			if after < 29*time.Second || after > 32*time.Second {
				t.Fatalf("fired %s after the last push; want 30 s", after)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the timer did not fire within 40 s of the last push")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
