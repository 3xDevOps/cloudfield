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

// InstallHostUnit writes the host's unit for dataDir at path. dataDir must
// be absolute and hold nothing systemd would read as more than a path.
func InstallHostUnit(path, dataDir string) error {
	if !filepath.IsAbs(dataDir) || strings.ContainsAny(dataDir, " \t\n\"'\\%$;") {
		return fmt.Errorf("serversetup: the data directory %q must be an absolute path without spaces, quotes, backslashes, %%, $ or ;", dataDir)
	}
	if err := os.WriteFile(path, []byte(HostUnit(dataDir)), 0o644); err != nil {
		return fmt.Errorf("serversetup: write %s: %w", path, err)
	}
	return nil
}
