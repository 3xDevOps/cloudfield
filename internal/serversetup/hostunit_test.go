package serversetup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallHostUnitsWritesTheWatchdogAndRetiresTheTimer(t *testing.T) {
	dir := t.TempDir()
	unitDir, hook := filepath.Join(dir, "system"), filepath.Join(dir, "system-sleep", "cloudfield-host")
	if err := checkHostDataDir("/var/lib/cloudfield host"); err == nil {
		t.Fatal("took a data directory with a space")
	}
	// A host joined by an earlier release has its freeze timer.
	timer := filepath.Join(unitDir, RetiredHostFreezeTimer)
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(timer, []byte("[Timer]\nOnActiveSec=30s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stops := 0
	stop := func() error { stops++; return nil }
	changed, err := installHostUnits(unitDir, hook, "/var/lib/cloudfield-host", stop)
	if err != nil || !changed || stops != 1 {
		t.Fatalf("changed %t, %v, the timer stopped %d times", changed, err, stops)
	}
	if _, err = os.Stat(timer); !os.IsNotExist(err) {
		t.Fatalf("the retired timer is still there: %v", err)
	}
	for path, want := range map[string][]string{
		filepath.Join(unitDir, HostServiceName+".service"): {
			"OnFailure=cloudfield-host-freeze.service\n",
			"ExecStart=/usr/local/bin/cloudfield-server host serve --data-dir /var/lib/cloudfield-host\n",
			"Restart=always\n", "TimeoutStopSec=5s\n", "WatchdogSec=30s\n", "WatchdogSignal=SIGKILL\n",
			"ExecStopPost=/usr/bin/systemctl start --no-block cloudfield-host-freeze.service\n",
		},
		filepath.Join(unitDir, HostFreezeService): {"Type=oneshot", "ExecStart=/usr/local/bin/cloudfield-server host freeze-group --data-dir /var/lib/cloudfield-host\n"},
		hook: {"#!/bin/sh\n", `[ "$1" = pre ] || exit 0`, "host freeze-group --data-dir '/var/lib/cloudfield-host' --reason sleep"},
	} {
		b, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		for _, w := range want {
			if !strings.Contains(string(b), w) {
				t.Errorf("%s lacks %q:\n%s", path, w, b)
			}
		}
	}
	if info, statErr := os.Stat(hook); statErr != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("hook mode: %v %v", info, statErr)
	}
	if changed, err = installHostUnits(unitDir, hook, "/var/lib/cloudfield-host", stop); err != nil || changed || stops != 1 {
		t.Fatalf("a second install changed %t, %v", changed, err)
	}
	if changed, err = installHostUnits(unitDir, hook, "/srv/host", stop); err != nil || !changed {
		t.Fatalf("a new data directory changed %t, %v", changed, err)
	}
}

// The old timer stays, running, until the new units are written: a host
// whose write fails keeps a backstop.
func TestAFailedInstallKeepsTheRetiredTimer(t *testing.T) {
	dir := t.TempDir()
	unitDir := filepath.Join(dir, "system")
	timer := filepath.Join(unitDir, RetiredHostFreezeTimer)
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(timer, []byte("[Timer]\nOnActiveSec=30s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The hook's directory is a file, so the hook cannot be written.
	notADir := filepath.Join(dir, "system-sleep")
	if err := os.WriteFile(notADir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	stopped := false
	if _, err := installHostUnits(unitDir, filepath.Join(notADir, "cloudfield-host"), "/var/lib/cloudfield-host", func() error { stopped = true; return nil }); err == nil {
		t.Fatal("installed with a hook it cannot write")
	}
	if _, err := os.Stat(timer); err != nil || stopped {
		t.Fatalf("a failed install retired the timer: stopped %t, %v", stopped, err)
	}
	stopErr := errors.New("systemctl stop cloudfield-host-freeze.timer: exit status 1")
	if _, err := installHostUnits(unitDir, filepath.Join(dir, "hook"), "/var/lib/cloudfield-host", func() error { return stopErr }); !errors.Is(err, stopErr) {
		t.Fatalf("a failed stop: %v", err)
	}
	if _, err := os.Stat(timer); err != nil {
		t.Fatalf("deleted a timer it could not stop: %v", err)
	}
}
