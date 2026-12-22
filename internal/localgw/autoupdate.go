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
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// restartHold keeps the step that ends a supervised gateway after an update
// until the dashboard has no unsent work, which only the dashboard can see.
type restartHold struct {
	mu   sync.Mutex
	on   bool
	step func()
}

// finishUpdate runs step, which ends this process, or keeps it for
// update.restart while the hold is on. step runs under the hold's lock.
func (g *Gateway) finishUpdate(step func()) {
	g.hold.mu.Lock()
	defer g.hold.mu.Unlock()
	if g.hold.on {
		g.hold.step = step
		return
	}
	step()
}

func (g *Gateway) holdRestart() {
	g.hold.mu.Lock()
	defer g.hold.mu.Unlock()
	g.hold.on = true
}

func (g *Gateway) restartHeld() bool {
	g.hold.mu.Lock()
	defer g.hold.mu.Unlock()
	return g.hold.step != nil
}

// localUpdateRestart ends the hold. While the desktop app is still being
// rebuilt, the restart then follows the build.
func (g *Gateway) localUpdateRestart(*http.Request, []byte) (any, *protocol.Error) {
	g.hold.mu.Lock()
	defer g.hold.mu.Unlock()
	step := g.hold.step
	g.hold.on, g.hold.step = false, nil
	if step != nil {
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
	if err = json.Unmarshal(raw, &rec); err != nil {
		return rec, fmt.Errorf("parse %s: %w", path, err)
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
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

// takeUpdatedTo answers once with the release this gateway runs when
// update.apply installed it.
func (g *Gateway) takeUpdatedTo() string {
	if rec, err := readUpdateRecord(); err != nil || rec.Installed != version.Version {
		return ""
	}
	took := ""
	if err := g.changeUpdateRecord(func(rec *updateRecord) { took, rec.Installed = rec.Installed, "" }); err != nil {
		return ""
	}
	return took
}

// mayAutoApply reports whether the dashboard may install target without a
// click: automatic updates are on, no password or command is needed, the
// binary is this user's alone, and target was not tried before. A restart
// still held from this process's own update is picked up again.
func (g *Gateway) mayAutoApply(target string, access selfupdate.Access) bool {
	if target == "" || access.Method != selfupdate.MethodDirect || cli.AutoUpdateOffEnv() != "" {
		return false
	}
	if cfg, err := cli.Saved(); err != nil || !cfg.AutoUpdates() {
		return false
	}
	if selfupdate.ServerBeside(access.Path) || selfupdate.CheckSoleOwner(access.Path) != nil {
		return false
	}
	rec, err := readUpdateRecord()
	return g.restartHeld() || err == nil && rec.Tried != target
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
