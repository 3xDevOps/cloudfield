package localgw

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/localops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/version"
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
	since   time.Time
	// unsent is each tab's last word on whether it has unsent work.
	unsent map[string]unsentReport
}

type unsentReport struct {
	// until is when the work no longer counts unless the tab says so again.
	until time.Time
	seq   int64
}

const (
	// unsentRenew is how often a page with unsent work says so again; the
	// answer to each report tells it.
	unsentRenew = 2 * time.Second
	// unsentSettle is how long after an install no restart comes by itself:
	// time for every page to report, and for a lost report to be repeated.
	unsentSettle = 2*unsentRenew + time.Second
	// unsentFor outlasts the minute a browser can leave a hidden tab's
	// timers.
	unsentFor = 90 * time.Second
)

// mayRestart is the gateway's one decision whether an update ends this
// process now: when a person asks or nobody holds it, else only for the tab
// that holds it, once no other tab has unsent work.
func (h *restartHold) mayRestart(asked bool, tab string) bool {
	if asked || h.tab == "" {
		return true
	}
	if h.tab != tab || time.Since(h.since) < unsentSettle {
		return false
	}
	for other, report := range h.unsent {
		if other != tab && time.Now().Before(report.until) {
			return false
		}
	}
	return true
}

// heldUpdate is how a page finds an update it did not start: reloaded, or
// another tab.
type heldUpdate struct {
	Version string `json:"version"`
	Tab     string `json:"tab"`
	// Rebuilding is false once only the restart is left.
	Rebuilding bool `json:"rebuilding"`
}

// endUpdate runs step, which ends this process, unless a tab holds the
// restart: a build that worked then keeps step for update.restart, and one
// that failed ends the hold, because the page shows its error instead. It
// reports whether a restart comes. step runs under the hold's lock.
func (g *Gateway) endUpdate(built bool, step func()) bool {
	g.hold.mu.Lock()
	defer g.hold.mu.Unlock()
	switch {
	case g.hold.mayRestart(false, ""):
		step()
	case built:
		g.hold.step = step
	default:
		g.hold.tab, g.hold.release = "", ""
		g.endTry("")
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
	g.hold.tab, g.hold.release, g.hold.step, g.hold.since = tab, release, nil, time.Now()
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

// localUpdateUnsent keeps an automatic restart waiting for a tab. Reports
// can arrive out of order: one that the work is gone counts only when it is
// the tab's newest, while work always counts.
func (g *Gateway) localUpdateUnsent(_ *http.Request, body []byte) (any, *protocol.Error) {
	var params struct {
		Tab    string `json:"tab"`
		Unsent bool   `json:"unsent"`
		Seq    int64  `json:"seq"`
	}
	if perr := decodeParams(body, &params); perr != nil {
		return nil, perr
	}
	g.hold.mu.Lock()
	defer g.hold.mu.Unlock()
	if g.hold.unsent == nil {
		g.hold.unsent = make(map[string]unsentReport)
	}
	last := g.hold.unsent[params.Tab]
	if params.Unsent {
		g.hold.unsent[params.Tab] = unsentReport{until: time.Now().Add(unsentFor), seq: max(last.seq, params.Seq)}
	} else if params.Seq >= last.seq {
		g.hold.unsent[params.Tab] = unsentReport{seq: params.Seq}
	}
	return struct {
		RenewMS int64 `json:"renew_ms"`
	}{unsentRenew.Milliseconds()}, nil
}

// localUpdateRestart ends the hold. While the desktop app is still being
// rebuilt, the restart then follows the build. With auto, no person asked,
// and the answer can be no.
func (g *Gateway) localUpdateRestart(_ *http.Request, body []byte) (any, *protocol.Error) {
	var params struct {
		Auto bool   `json:"auto"`
		Tab  string `json:"tab"`
	}
	if perr := decodeParams(body, &params); perr != nil {
		return nil, perr
	}
	type answer struct {
		Restarting bool `json:"restarting"`
	}
	g.hold.mu.Lock()
	defer g.hold.mu.Unlock()
	if !g.hold.mayRestart(!params.Auto, params.Tab) {
		return answer{}, nil
	}
	step := g.hold.step
	g.hold.tab, g.hold.release, g.hold.step = "", "", nil
	if step != nil {
		step()
	}
	return answer{Restarting: true}, nil
}

// updateRecord outlives the gateway that updates: the next one listens on
// another port, so the page's own storage starts empty.
type updateRecord struct {
	// Tried is the release last installed automatically, or tried to be.
	Tried   string    `json:"tried,omitempty"`
	TriedAt time.Time `json:"tried_at,omitzero"`
	// Got is what that try left on disk, and Failed says it left nothing or
	// an app that did not build. With neither it is under way, or its
	// gateway is gone.
	Got    string `json:"got,omitempty"`
	Failed bool   `json:"failed,omitempty"`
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

// endTry records how the automatic update ended: with got on disk, or with
// nothing as failed. An update a person asked for keeps no record.
func (g *Gateway) endTry(got string) {
	if err := g.changeUpdateRecord(func(rec *updateRecord) { rec.Got, rec.Failed = got, got == "" }); err != nil {
		slog.Warn("could not record how the automatic update ended", "error", err)
	}
}

// automaticUpdate is where an update without a click stands on this
// computer, whichever of its gateways runs it. At most one field is set.
type automaticUpdate struct {
	Offer      bool
	Installing bool
	// Installed is on disk for the next start of this client.
	Installed string
	// Blocked is a fault the person can mend, or a try that failed.
	Blocked string
}

// claimGrace covers the moment between a claim and the install's own lock.
const claimGrace = time.Minute

func (g *Gateway) automaticUpdate(target string, access selfupdate.Access) automaticUpdate {
	if target == "" || access.Method != selfupdate.MethodDirect {
		return automaticUpdate{}
	}
	if _, err := autoUpdateAllowed(); errors.Is(err, cli.ErrAutoUpdateOff) {
		return automaticUpdate{}
	} else if err != nil {
		return automaticUpdate{Blocked: err.Error()}
	}
	// Read before the record: an update.apply that ended by now has written
	// both the record and the hold.
	updating := g.updating.Load()
	rec, err := readUpdateRecord()
	switch {
	case err != nil:
		return automaticUpdate{}
	case updating:
		return automaticUpdate{Installing: true}
	case rec.Tried != target:
		return automaticUpdate{Offer: true}
	case rec.Failed:
		return automaticUpdate{Blocked: alreadyTried(target)}
	case rec.Got != "":
		// The record is shared by every copy of the CLI with this config,
		// and an old build can have been put back.
		if got, rerr := reportedVersion(access.Path); rerr == nil && got == rec.Got {
			return automaticUpdate{Installed: got}
		}
		return automaticUpdate{Blocked: alreadyTried(target)}
	}
	// A clock set back can leave the claim in the future.
	if since := time.Since(rec.TriedAt); since >= 0 && since < claimGrace {
		return automaticUpdate{Installing: true}
	}
	unlock, err := tryLockBinary(access.Path)
	if errors.Is(err, selfupdate.ErrLocked) {
		return automaticUpdate{Installing: true}
	}
	if err == nil {
		unlock()
	}
	return automaticUpdate{Blocked: alreadyTried(target)}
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
	if err = g.changeUpdateRecord(func(rec *updateRecord) {
		if tried = rec.Tried == target; !tried {
			rec.Tried, rec.TriedAt, rec.Got, rec.Failed = target, time.Now(), "", false
		}
	}); err != nil {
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
