package serversetup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// HostServiceName is the unit a host, a machine that runs session VMs for
// a Cloudfield server, keeps its link to that server under.
const HostServiceName = "cloudfield-host"

// HostUnitPath is where the host's unit belongs.
const HostUnitPath = "/etc/systemd/system/" + HostServiceName + ".service"

// HostFreezeService freezes the host's session VMs. The host's unit starts
// it whenever `host serve` stops, and systemd stops `host serve` when its
// watchdog was not fed for 30 s.
const HostFreezeService = "cloudfield-host-freeze.service"

// RetiredHostFreezeTimer is the freeze timer of earlier releases: a
// daemon-reload or daemon-reexec restarts its 30 s count, so a host loses
// it as `host serve` starts.
const RetiredHostFreezeTimer = "cloudfield-host-freeze.timer"

// hostSleepHook freezes the host's session VMs before the machine sleeps:
// the watchdog counts monotonic time, which a suspend stops.
const hostSleepHook = "/usr/lib/systemd/system-sleep/cloudfield-host"

// HostUnit returns the host's unit for dataDir. A host runs no container,
// so the unit does not require Docker. The watchdog keeps its count across
// a daemon-reload and a daemon-reexec. SIGKILL ends the process at once:
// the freeze runs only once it has ended, and a process that does not end
// on systemd's default SIGABRT holds it until the stop timeout.
// ExecStopPost freezes after a clean stop too; its systemctl fails while
// systemd re-executes, which fails the unit, and OnFailure, which needs no
// connection to systemd, freezes then. systemd does not watch a unit it
// is stopping, so TimeoutStopSec bounds how long a hung process that
// ignores SIGTERM holds the freeze back on a stop or restart; the
// default is 90 s.
func HostUnit(dataDir string) string {
	return `[Unit]
Description=Cloudfield host: this machine's link to its Cloudfield server
Documentation=https://github.com/cloudfield-ai/cloudfield/blob/main/docs/machines.md
Wants=network-online.target
After=network-online.target
OnFailure=` + HostFreezeService + `

[Service]
Type=simple
ExecStart=/usr/local/bin/cloudfield-server host serve --data-dir ` + dataDir + `
Restart=always
RestartSec=5s
TimeoutStopSec=5s
WatchdogSec=30s
WatchdogSignal=SIGKILL
ExecStopPost=/usr/bin/systemctl start --no-block ` + HostFreezeService + `

[Install]
WantedBy=multi-user.target
`
}

func hostFreezeService(dataDir string) string {
	return `[Unit]
Description=Cloudfield host: freeze the session VMs
Documentation=https://github.com/cloudfield-ai/cloudfield/blob/main/docs/machines.md

[Service]
Type=oneshot
TimeoutStartSec=infinity
ExecStart=/usr/local/bin/cloudfield-server host freeze-group --data-dir ` + dataDir + `
`
}

func hostSleepHookScript(dataDir string) string {
	return `#!/bin/sh
# Cloudfield host: freeze the session VMs before this machine sleeps.
[ "$1" = pre ] || exit 0
exec /usr/local/bin/cloudfield-server host freeze-group --data-dir '` + dataDir + `' --reason sleep
`
}

// InstallHostUnits writes the host's unit for dataDir, the freeze service
// and the sleep hook where they differ, as `host join` and `host serve`
// start: a host joined by an earlier release has older units. Only once
// they are written does it retire that release's freeze timer, with
// stopTimer and then by deleting its file, so a write that fails leaves
// the old backstop running. It says whether it changed a file. dataDir
// must be absolute and hold nothing systemd would read as more than a
// path.
func InstallHostUnits(dataDir string, stopTimer func() error) (bool, error) {
	if err := checkHostDataDir(dataDir); err != nil {
		return false, err
	}
	return installHostUnits(filepath.Dir(HostUnitPath), hostSleepHook, dataDir, stopTimer)
}

func checkHostDataDir(dataDir string) error {
	if !filepath.IsAbs(dataDir) || strings.ContainsAny(dataDir, " \t\n\"'\\%$;") {
		return fmt.Errorf("serversetup: the data directory %q must be an absolute path without spaces, quotes, backslashes, %%, $ or ;", dataDir)
	}
	return nil
}

func installHostUnits(unitDir, hook, dataDir string, stopTimer func() error) (bool, error) {
	changed := false
	for _, f := range []struct {
		path, body string
		mode       os.FileMode
	}{
		{filepath.Join(unitDir, HostServiceName+".service"), HostUnit(dataDir), 0o644},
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
	timer := filepath.Join(unitDir, RetiredHostFreezeTimer)
	if _, err := os.Stat(timer); errors.Is(err, fs.ErrNotExist) {
		return changed, nil
	} else if err != nil {
		return changed, fmt.Errorf("serversetup: %w", err)
	}
	// systemd stops a timer only while it loads it, which it does from
	// its file.
	if err := stopTimer(); err != nil {
		return changed, err
	}
	if err := os.Remove(timer); err != nil {
		return changed, fmt.Errorf("serversetup: %w", err)
	}
	return true, nil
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
