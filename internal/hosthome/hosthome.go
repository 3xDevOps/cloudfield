// Package hosthome serves the member home of a session VM that runs on a
// host, another machine: on the primary, one systemd unit per such VM runs
// the file service (internal/guest/home) on a socket the tunnel joins to
// the VM's file service port.
package hosthome

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
)

// Command is the cloudfield-server subcommand a home unit runs.
const Command = "vm-home"

// fileCaps are what the file service uses to serve a home as its owner.
const fileCaps = "CAP_CHOWN CAP_DAC_OVERRIDE CAP_DAC_READ_SEARCH CAP_FOWNER CAP_FSETID"

const (
	socketFile = "home.sock"
	// memoryMax bounds one unit; the spike measured about 30 MiB for a home
	// a busy session uses.
	memoryMax = 256 << 20
)

var runPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// Units runs each home in a transient systemd unit, outside the server's
// process tree, so it outlives a server restart as the VM it serves does.
// vm.SystemdUnits is one.
type Units interface {
	Property(ctx context.Context, name, property string) (string, error)
	Start(ctx context.Context, name string, argv, properties []string) error
	Stop(ctx context.Context, name string) error
}

// Manager starts and stops the home units of one primary.
type Manager struct {
	dataDir string
	server  string
	units   Units
	minFree int64
}

// New returns a Manager whose units run server (this binary) and leave
// minFree bytes free on the data filesystem, as the server's
// --min-free-disk.
func New(dataDir, server string, units Units, minFree int64) *Manager {
	return &Manager{dataDir: dataDir, server: server, units: units, minFree: minFree}
}

type config struct {
	Home    home.Config `json:"home"`
	MinFree int64       `json:"min_free"`
}

func dir(dataDir, runID string) string { return filepath.Join(dataDir, "hosts", "homes", runID) }

// Socket is where the home unit of runID serves.
func Socket(dataDir, runID string) string { return filepath.Join(dir(dataDir, runID), socketFile) }

func unitName(runID string) string { return "cloudfield-home-" + runID + ".service" }

func checkRun(runID string) error {
	if !runPattern.MatchString(runID) {
		return fmt.Errorf("hosthome: %q is not a session id", runID)
	}
	return nil
}

// Restore starts a stored home only if its transient unit is gone. A
// server update leaves the unit running, including its open files and locks.
func (m *Manager) Restore(ctx context.Context, runID string, cfg home.Config) error {
	if err := checkRun(runID); err != nil {
		return err
	}
	state, err := m.units.Property(ctx, unitName(runID), "LoadState")
	if err != nil {
		return fmt.Errorf("hosthome: check the home of %s: %w", runID, err)
	}
	switch state {
	case "loaded":
		return nil
	case "not-found":
		return m.Start(ctx, runID, cfg)
	default:
		return fmt.Errorf("hosthome: the home of %s has load state %q", runID, state)
	}
}

// Start serves cfg to the VM of runID from a unit of its own. A unit that
// already runs for runID is an error from systemd. Each Start writes a
// config file of its own, so a refused Start leaves the one a running unit
// restarts with as it was. A refused Start's file stays until Stop: systemd
// may have started the unit though systemd-run failed, as when ctx ends.
func (m *Manager) Start(ctx context.Context, runID string, cfg home.Config) error {
	if err := checkRun(runID); err != nil {
		return err
	}
	d := dir(m.dataDir, runID)
	if err := os.MkdirAll(d, 0o700); err != nil {
		return fmt.Errorf("hosthome: %w", err)
	}
	data, err := json.Marshal(config{Home: cfg, MinFree: m.minFree})
	if err != nil {
		return fmt.Errorf("hosthome: encode the home of %s: %w", runID, err)
	}
	path, err := writeConfig(d, data)
	if err != nil {
		return fmt.Errorf("hosthome: %w", err)
	}
	if err = m.units.Start(ctx, unitName(runID), []string{m.server, Command, path}, m.properties(d, path, cfg)); err != nil {
		return fmt.Errorf("hosthome: start the home of %s: %w", runID, err)
	}
	return nil
}

func writeConfig(d string, data []byte) (string, error) {
	f, err := os.CreateTemp(d, "home-*.json")
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", errors.Join(err, os.Remove(f.Name()))
	}
	return f.Name(), nil
}

// Stop ends the unit of runID and removes its directory.
func (m *Manager) Stop(ctx context.Context, runID string) error {
	if err := checkRun(runID); err != nil {
		return err
	}
	if err := m.units.Stop(ctx, unitName(runID)); err != nil {
		return fmt.Errorf("hosthome: stop the home of %s: %w", runID, err)
	}
	if err := os.RemoveAll(dir(m.dataDir, runID)); err != nil {
		return fmt.Errorf("hosthome: %w", err)
	}
	return nil
}

// hidden are what ProtectHome=yes hides, even beneath a bind.
var hidden = []string{"/home", "/root", "/run/user"}

func underHidden(path string) bool {
	return slices.ContainsFunc(hidden, func(h string) bool { return path == h || strings.HasPrefix(path, h+"/") })
}

// properties confine a unit as a VM's monitor is confined, without what
// only a VM needs: a tmpfs hides the data directory, and only the unit's
// own directory and the shares come back, the shares writable only where
// the VM writes them. It reaches no device and no network, connects to no
// socket and opens no file by handle, and runs as a user of its own with
// only the capabilities that serve files as their owner.
func (m *Manager) properties(d, configPath string, cfg home.Config) []string {
	reveal := map[string]bool{d: true}
	for _, s := range cfg.Shares {
		reveal[s.Source] = reveal[s.Source] || !s.ReadOnly
	}
	props := []string{
		"Type=exec", "Restart=on-failure", "KillMode=control-group", "TimeoutStopSec=15",
		fmt.Sprintf("MemoryMax=%d", memoryMax), "MemorySwapMax=0",
		"DynamicUser=yes", "AmbientCapabilities=" + fileCaps, "CapabilityBoundingSet=" + fileCaps,
		"NoNewPrivileges=yes", "ProtectSystem=strict",
		"ProtectKernelTunables=yes", "ProtectKernelModules=yes", "ProtectKernelLogs=yes",
		"ProtectControlGroups=yes", "ProtectClock=yes", "PrivateDevices=yes",
		"RestrictAddressFamilies=AF_UNIX", "SystemCallArchitectures=native", "SystemCallFilter=~connect io_uring_setup io_uring_enter io_uring_register open_by_handle_at",
		"TemporaryFileSystem=" + m.dataDir + ":ro",
	}
	hide := !underHidden(m.dataDir) && !underHidden(m.server)
	for path := range reveal {
		hide = hide && !underHidden(path)
	}
	if hide {
		props = append(props, "ProtectHome=yes")
	}
	// Sorted, so the unit is the same each time; a share that is gone is
	// skipped, and the guest sees it missing.
	for _, path := range slices.Sorted(maps.Keys(reveal)) {
		key := "BindReadOnlyPaths"
		if reveal[path] {
			key = "BindPaths"
		}
		props = append(props, key+`="-`+path+`"`)
	}
	return append(props, `BindReadOnlyPaths="`+configPath+`"`)
}

// Serve is the vm-home command: it serves the home its config file names
// on a socket beside that file until the service fails.
func Serve(args []string) error {
	if len(args) != 1 || !filepath.IsAbs(args[0]) {
		return errors.New("usage: cloudfield-server vm-home <config file>")
	}
	d := filepath.Dir(args[0])
	data, err := os.ReadFile(args[0])
	if err != nil {
		return fmt.Errorf("vm home: %w", err)
	}
	var cfg config
	if err = json.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("vm home: decode %s: %w", args[0], err)
	}
	if err = os.Remove(filepath.Join(d, socketFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("vm home: remove stale %s: %w", socketFile, err)
	}
	return serve(filepath.Join(d, socketFile), cfg.Home, home.Reserve{Dir: d, MinFree: cfg.MinFree})
}
