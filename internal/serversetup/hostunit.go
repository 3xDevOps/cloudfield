package serversetup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// HostServiceName is the unit a host, a machine that runs session VMs for
// a Cloudfield server, keeps its link to that server under.
const HostServiceName = "aether-host"

// HostUnitPath is where the host's unit belongs.
const HostUnitPath = "/etc/systemd/system/" + HostServiceName + ".service"

// HostFreezeTimer elapses when `host serve` stopped pushing it back at
// each heartbeat answer, and starts HostFreezeService, which freezes the
// host's session VMs.
const (
	HostFreezeTimer   = "aether-host-freeze.timer"
	HostFreezeService = "aether-host-freeze.service"
)

// hostSleepHook freezes the host's session VMs before the machine sleeps:
// the timer counts monotonic time, which a suspend stops.
const hostSleepHook = "/usr/lib/systemd/system-sleep/aether-host"

// HostUnit returns the host's unit for dataDir. A host runs no container,
// so the unit does not require Docker.
func HostUnit(dataDir string) string {
	return `[Unit]
Description=Cloudfield host: this machine's link to its Cloudfield server
Documentation=https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/aether-server host serve --data-dir ` + dataDir + `
Restart=always
RestartSec=5s

[Install]
WantedBy=multi-user.target
`
}

// The timer is restarted at every heartbeat answer, every 2 s: systemd's
// default start limit, 5 starts in 10 s, would fail it and nothing would
// freeze.
const hostFreezeTimer = `[Unit]
Description=Cloudfield host: freeze the session VMs when host serve stops answering
Documentation=https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md
StartLimitIntervalSec=0

[Timer]
OnActiveSec=30s
AccuracySec=50ms
`

func hostFreezeService(dataDir string) string {
	return `[Unit]
Description=Cloudfield host: freeze the session VMs
Documentation=https://github.com/3xDevOps/cloudfield/blob/main/docs/machines.md

[Service]
Type=oneshot
TimeoutStartSec=infinity
ExecStart=/usr/local/bin/aether-server host freeze-group --data-dir ` + dataDir + `
`
}

func hostSleepHookScript(dataDir string) string {
	return `#!/bin/sh
# Cloudfield host: freeze the session VMs before this machine sleeps.
[ "$1" = pre ] || exit 0
exec /usr/local/bin/aether-server host freeze-group --data-dir '` + dataDir + `' --reason sleep
`
}

// InstallHostUnit writes the host's unit for dataDir at path, with the
// freeze units beside it and the sleep hook. dataDir must be absolute and
// hold nothing systemd would read as more than a path.
func InstallHostUnit(path, dataDir string) error {
	if err := checkHostDataDir(dataDir); err != nil {
		return err
	}
	if _, err := installFreezeUnits(filepath.Dir(path), hostSleepHook, dataDir); err != nil {
		return err
	}
	return writeUnitFile(path, HostUnit(dataDir), 0o644)
}

// InstallHostFreezeUnits writes the freeze timer, its service and the
// sleep hook where they differ, as `host serve` starts: a host joined
// before they existed has none. It says whether it changed a file.
func InstallHostFreezeUnits(dataDir string) (bool, error) {
	if err := checkHostDataDir(dataDir); err != nil {
		return false, err
	}
	return installFreezeUnits(filepath.Dir(HostUnitPath), hostSleepHook, dataDir)
}

func checkHostDataDir(dataDir string) error {
	if !filepath.IsAbs(dataDir) || strings.ContainsAny(dataDir, " \t\n\"'\\%$;") {
		return fmt.Errorf("serversetup: the data directory %q must be an absolute path without spaces, quotes, backslashes, %%, $ or ;", dataDir)
	}
	return nil
}

func installFreezeUnits(unitDir, hook, dataDir string) (bool, error) {
	changed := false
	for _, f := range []struct {
		path, body string
		mode       os.FileMode
	}{
		{filepath.Join(unitDir, HostFreezeTimer), hostFreezeTimer, 0o644},
		{filepath.Join(unitDir, HostFreezeService), hostFreezeService(dataDir), 0o644},
		{hook, hostSleepHookScript(dataDir), 0o755},
	} {
		if old, err := os.ReadFile(f.path); err == nil && string(old) == f.body {
			continue
		}
		if err := writeUnitFile(f.path, f.body, f.mode); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

func writeUnitFile(path, body string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("serversetup: %w", err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		return fmt.Errorf("serversetup: write %s: %w", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		return fmt.Errorf("serversetup: %w", err)
	}
	return nil
}
