package serversetup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallHostUnitsWritesTheWatchdogAndRetiresTheTimer(t *testing.T) {
	dir := t.TempDir()
	unitDir, hook := filepath.Join(dir, "system"), filepath.Join(dir, "system-sleep", "aether-host")
	if err := checkHostDataDir("/var/lib/aether host"); err == nil {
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
	changed, err := installHostUnits(unitDir, hook, "/var/lib/aether-host")
	if err != nil || !changed {
		t.Fatalf("changed %t, %v", changed, err)
	}
	if _, err = os.Stat(timer); !os.IsNotExist(err) {
		t.Fatalf("the retired timer is still there: %v", err)
	}
	for path, want := range map[string][]string{
		filepath.Join(unitDir, HostServiceName+".service"): {
			"OnFailure=aether-host-freeze.service\n",
			"ExecStart=/usr/local/bin/aether-server host serve --data-dir /var/lib/aether-host\n",
			"Restart=always\n", "WatchdogSec=30s\n", "WatchdogSignal=SIGKILL\n",
			"ExecStopPost=/usr/bin/systemctl start --no-block aether-host-freeze.service\n",
		},
		filepath.Join(unitDir, HostFreezeService): {"Type=oneshot", "ExecStart=/usr/local/bin/aether-server host freeze-group --data-dir /var/lib/aether-host\n"},
		hook: {"#!/bin/sh\n", `[ "$1" = pre ] || exit 0`, "host freeze-group --data-dir '/var/lib/aether-host' --reason sleep"},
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
	if changed, err = installHostUnits(unitDir, hook, "/var/lib/aether-host"); err != nil || changed {
		t.Fatalf("a second install changed %t, %v", changed, err)
	}
	if changed, err = installHostUnits(unitDir, hook, "/srv/host"); err != nil || !changed {
		t.Fatalf("a new data directory changed %t, %v", changed, err)
	}
}
