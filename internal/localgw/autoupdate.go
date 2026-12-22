package localgw

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/localops"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// restartHold keeps the step that ends a supervised gateway after an update
// until the dashboard has no unsent work, which only the dashboard can see.
type restartHold struct {
	mu sync.Mutex
	// tab is the dashboard tab whose unsent work the restart waits for,
	// empty when nothing is held.
	tab string
	// release is what was installed.
	release string
	step    func()
}

// heldUpdate is how a page finds an update it did not start: reloaded, or
// another tab.
type heldUpdate struct {
	Version string `json:"version"`
	Tab     string `json:"tab"`
	// Rebuilding is false once only the restart is left.
	Rebuilding bool `json:"rebuilding"`
}

// endUpdate is the gateway's one decision whether an update restarts it
// now. With no tab holding, step runs and ends this process. Otherwise the
// page decides: a build that worked keeps step for update.restart, and one
// that failed ends the hold, because the page shows its error instead. It
// reports whether a restart comes. step runs under the hold's lock.
func (g *Gateway) endUpdate(built bool, step func()) bool {
	g.hold.mu.Lock()
	defer g.hold.mu.Unlock()
	switch {
	case g.hold.tab == "":
		step()
	case built:
		g.hold.step = step
	default:
		g.hold.tab, g.hold.release = "", ""
		return false
	}
	return true
}

// setHold holds the restart of release for tab, or with no tab ends the
// hold, and takes the step an earlier one left, for the caller to finish or
// drop.
func (g *Gateway) setHold(tab, release string) func() {
	g.hold.mu.Lock()
	defer g.hold.mu.Unlock()
	step := g.hold.step
	g.hold.tab, g.hold.release, g.hold.step = tab, release, nil
	return step
}

func (g *Gateway) heldUpdate() *heldUpdate {
	g.hold.mu.Lock()
	defer g.hold.mu.Unlock()
	if g.hold.tab == "" {
		return nil
	}
	return &heldUpdate{Version: g.hold.release, Tab: g.hold.tab, Rebuilding: g.hold.step == nil}
}

// localUpdateRestart ends the hold. While the desktop app is still being
// rebuilt, the restart then follows the build.
func (g *Gateway) localUpdateRestart(*http.Request, []byte) (any, *protocol.Error) {
	if step := g.setHold("", ""); step != nil {
		step()
	}
	return struct{}{}, nil
}

// updateRecord outlives the gateway that updates: the next one listens on
// another port, so the page's own storage starts empty.
type updateRecord struct {
	// Tried is the release last installed automatically, or tried to be.
	Tried string `json:"tried,omitempty"`
	// Installed is the release update.apply installed, until the dashboard
	// of that release has said so.
	Installed string `json:"installed,omitempty"`
}

func updateRecordPath() (string, error) {
	dir, err := cli.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "auto-update.json"), nil
}

// readUpdateRecord reads a file that does not parse as empty. That cannot
// repeat an automatic update: update.apply replaces the file with a whole one
// before it downloads, and installs nothing when it cannot.
func readUpdateRecord() (updateRecord, error) {
	var rec updateRecord
	path, err := updateRecordPath()
	if err != nil {
		return rec, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return rec, nil
	}
	if err != nil {
		return rec, err
	}
	if json.Unmarshal(raw, &rec) != nil {
		return updateRecord{}, nil
	}
	return rec, nil
}

func (g *Gateway) changeUpdateRecord(change func(*updateRecord)) error {
	g.recordMu.Lock()
	defer g.recordMu.Unlock()
	rec, err := readUpdateRecord()
	if err != nil {
		return err
	}
	change(&rec)
	path, err := updateRecordPath()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return selfupdate.WriteFileAtomic(path, raw)
}

// takeUpdatedTo answers once with the release this gateway runs when
// update.apply installed it, and not while the desktop app of that release
// failed to build. This gateway started, so the build it replaced can go.
func (g *Gateway) takeUpdatedTo() string {
	if rec, err := readUpdateRecord(); err != nil || rec.Installed != version.Version {
		return ""
	}
	if access, err := probeAccess(); err == nil {
		selfupdate.RemoveKept(access.Path)
	}
	if localops.LastDesktopBuildError() != "" {
		return ""
	}
	took := ""
	if err := g.changeUpdateRecord(func(rec *updateRecord) { took, rec.Installed = rec.Installed, "" }); err != nil {
		return ""
	}
	return took
}

// The rule for an update nobody asked for and its install, both the command
// line's, behind variables because they act on the running executable.
var (
	autoUpdateAllowed = cli.AutoUpdateAllowed
	installAutomatic  = selfupdate.InstallAutomatic
)

// automaticTarget is the release an update nobody asked for installs: the
// linked server's, while that server refuses this client.
func automaticTarget(info protocol.ServerInfoResult) string {
	if cli.UpgradeRequired(info) == nil {
		return ""
	}
	return cli.MatchServer(selfupdate.Running(), cli.ServerRelease(info))
}

// offerAutomatic reports whether the dashboard may call update.apply
// without a click, and why not where this client could but for a fault the
// person can mend or an attempt already made.
func offerAutomatic(target string, access selfupdate.Access) (offer bool, reason string) {
	if target == "" || access.Method != selfupdate.MethodDirect {
		return false, ""
	}
	if _, err := autoUpdateAllowed(); errors.Is(err, cli.ErrAutoUpdateOff) {
		return false, ""
	} else if err != nil {
		return false, err.Error()
	}
	rec, err := readUpdateRecord()
	if err == nil && rec.Tried == target {
		return false, alreadyTried(target)
	}
	return err == nil, ""
}

func alreadyTried(target string) string {
	return "an automatic update to " + target + " was already tried on this computer"
}

// claimAutomatic records target as tried, under the binary's update lock so
// that of two gateways only one installs it.
func (g *Gateway) claimAutomatic(target string) (self string, err error) {
	if self, err = autoUpdateAllowed(); err != nil {
		return "", err
	}
	unlock, err := lockBinary(self, selfupdate.LockWait)
	if err != nil {
		return "", err
	}
	defer unlock()
	// The setting can have changed during the wait.
	if self, err = autoUpdateAllowed(); err != nil {
		return "", err
	}
	tried := false
	if err = g.changeUpdateRecord(func(rec *updateRecord) { tried, rec.Tried = rec.Tried == target, target }); err != nil {
		return "", fmt.Errorf("record the automatic update: %w", err)
	}
	if tried {
		return "", errors.New(alreadyTried(target))
	}
	return self, nil
}

// localUpdateAuto reads the automatic-updates setting, and saves it first
// when enabled is given.
func (g *Gateway) localUpdateAuto(_ *http.Request, body []byte) (any, *protocol.Error) {
	var params struct {
		Enabled *bool `json:"enabled"`
	}
	if perr := decodeParams(body, &params); perr != nil {
		return nil, perr
	}
	g.local.switching.Lock()
	defer g.local.switching.Unlock()
	cfg, err := cli.Saved()
	if err != nil {
		return nil, localError(err)
	}
	if params.Enabled != nil {
		// Load, unlike Saved, refuses a computer with no link: a config
		// file without one would read as broken.
		if cfg, err = cli.Load(); err != nil {
			return nil, localError(err)
		}
		cfg.AutoUpdate = "off"
		if *params.Enabled {
			cfg.AutoUpdate = "on"
		}
		if err = cli.Save(cfg); err != nil {
			return nil, localError(err)
		}
	}
	off := cli.AutoUpdateOffEnv()
	return struct {
		Enabled bool `json:"enabled"`
		// ForcedOffBy is the set variable that turns the updates off.
		ForcedOffBy string `json:"forced_off_by,omitempty"`
	}{Enabled: off == "" && cfg.AutoUpdates(), ForcedOffBy: off}, nil
}
