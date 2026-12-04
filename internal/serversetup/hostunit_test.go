package serversetup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallHostUnitWritesTheFreezeUnits(t *testing.T) {
	dir := t.TempDir()
	unitDir, hook := filepath.Join(dir, "system"), filepath.Join(dir, "system-sleep", "aether-host")
	if err := checkHostDataDir("/var/lib/aether host"); err == nil {
		t.Fatal("took a data directory with a space")
	}
	changed, err := installFreezeUnits(unitDir, hook, "/var/lib/aether-host")
	if err != nil || !changed {
		t.Fatalf("changed %t, %v", changed, err)
	}
	for path, want := range map[string][]string{
		filepath.Join(unitDir, HostFreezeTimer):   {"StartLimitIntervalSec=0", "OnActiveSec=30s", "AccuracySec=50ms"},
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
	if changed, err = installFreezeUnits(unitDir, hook, "/var/lib/aether-host"); err != nil || changed {
		t.Fatalf("a second install changed %t, %v", changed, err)
	}
	if changed, err = installFreezeUnits(unitDir, hook, "/srv/host"); err != nil || !changed {
		t.Fatalf("a new data directory changed %t, %v", changed, err)
	}
}
