// Package hostfreeze stops a host's session VMs when the host loses its
// primary: it freezes the slice that holds every VM unit, fences the VMs'
// network when a freeze cannot be confirmed, and keeps the holds that stop
// one VM.
package hostfreeze

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
)

const (
	cgroupRoot = "/sys/fs/cgroup"
	vmUnit     = "cloudfield-vm-"
	// fenceTable is a table of its own: the engine replaces its cloudfield_vm
	// table whole and would drop rules added there.
	fenceTable = "cloudfield_host_fence"
	tapPattern = "cfdvm*"
	// confirmLimit is how long a freeze may take to show before the fence.
	confirmLimit = 5 * time.Second
)

// GroupState is what the group's files say now.
type GroupState struct {
	Frozen bool `json:"frozen"`
	Fenced bool `json:"fenced"`
}

// Freezer is the host's hold on its VMs: the group freeze, the fence, the
// watchdog of the host's unit and the holds per VM.
type Freezer struct {
	dataDir string
	group   string
	// command runs nft; notify tells systemd the agent's state. Tests
	// replace both.
	command func(ctx context.Context, stdin string, name string, args ...string) error
	notify  func(state string) error
	// fenceTable and taps name the fence and the devices it cuts; root
	// tests give their own so they never cut a real VM.
	fenceTable, taps string
	// confirm is confirmLimit; tests shorten it.
	confirm time.Duration
	// feedEvery is feedInterval; tests shorten it.
	feedEvery time.Duration
	// heldLimit is heldRestart; tests shorten it.
	heldLimit time.Duration

	mu sync.Mutex
	// link counts the links; linked says the current one is up.
	link   uint64
	linked bool
	// thawed is set once the primary thawed the group on the current link.
	thawed bool
	holds  map[string]Hold
	// heldSince is when FeedLifted first read the group held.
	heldSince time.Time
	// holdsRead is set once LoadHolds read holds.json.
	holdsRead bool
	// faulting is set while a fault's freeze runs.
	faulting atomic.Bool
}

// New returns the freezer of the host whose data directory is dataDir. It
// refuses a Cloudfield server's machine: the server's environment
// terminals and assistant run in the same slice.
func New(dataDir string) (*Freezer, error) {
	return newFreezer(dataDir, serversetup.UnitPath, "/proc", filepath.Join(cgroupRoot, runtime.SessionSlice))
}

func newFreezer(dataDir, serverUnit, proc, group string) (*Freezer, error) {
	if err := hostlink.RefuseServerDataDir(dataDir); err != nil {
		return nil, err
	}
	if pid, ok := serverProcess(proc); ok {
		return nil, fmt.Errorf("this machine runs a Cloudfield server (process %d): a host freezes %s, which holds the server's sessions, so it cannot run here", pid, runtime.SessionSlice)
	}
	if _, err := os.Stat(serverUnit); err == nil {
		return nil, fmt.Errorf("this machine runs a Cloudfield server (%s): a host freezes %s, which holds the server's sessions, so it cannot run here", serverUnit, runtime.SessionSlice)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	// The machine joined a server or a fleet. A registration that is there
	// and cannot be read is an error, never a machine that joined nothing.
	if _, err := hostlink.ReadLink(dataDir); errors.Is(err, hostlink.ErrNotJoined) {
		if _, fleetErr := fleetlink.ReadJoined(dataDir); errors.Is(fleetErr, fleetlink.ErrNotJoined) {
			return nil, err
		} else if fleetErr != nil {
			return nil, fleetErr
		}
	} else if err != nil {
		return nil, err
	}
	notifySocket()
	return &Freezer{dataDir: dataDir, group: group, command: runCommand, notify: sdNotify, fenceTable: fenceTable, taps: tapPattern, confirm: confirmLimit, feedEvery: feedInterval, heldLimit: heldRestart}, nil
}

// serverProcess finds a running `cloudfield-server serve`: a server started
// by hand has no unit file. Only root's processes count, so a user who
// names a process cloudfield-server cannot stop the freeze.
func serverProcess(proc string) (int, bool) {
	entries, err := os.ReadDir(proc)
	if err != nil {
		return 0, false
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(proc, e.Name(), "cmdline"))
		if err != nil {
			continue
		}
		args := strings.Split(string(b), "\x00")
		if len(args) > 1 && rootProcess(filepath.Join(proc, e.Name(), "status")) && args[1] == "serve" && slices.Contains([]string{"cloudfield-server", "cfd-server"}, filepath.Base(args[0])) {
			return pid, true
		}
	}
	return 0, false
}

// rootProcess says whether the process whose /proc/<pid>/status is at
// path has real and effective uid 0.
func rootProcess(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) >= 3 && f[0] == "Uid:" {
			return f[1] == "0" && f[2] == "0"
		}
	}
	return false
}

func runCommand(ctx context.Context, stdin string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (f *Freezer) hostDir() string { return filepath.Join(f.dataDir, "host") }

// Freeze freezes the group and confirms it. An engine operation in flight
// fences the VMs at once and the freeze waits for every operation to end.
// A freeze not confirmed in confirmLimit fences the VMs and is tried again
// each second for up to keepTrying, never during an operation. waitOps
// false freezes at once. A freeze that waits is superseded by a thaw from
// the primary meanwhile: the primary is back and has seen the VMs. A
// freeze needs neither the lock file nor the fence to work.
func (f *Freezer) Freeze(ctx context.Context, by string, waitOps bool, keepTrying time.Duration) error {
	thaws := f.thaws()
	superseded := func() bool { return waitOps && f.thaws() != thaws }
	unlock := f.exclusive(ctx, by, waitOps, superseded)
	if err := ctx.Err(); err != nil {
		unlock()
		return err
	}
	if superseded() {
		unlock()
		f.log(map[string]any{"event": "superseded", "by": by})
		return nil
	}
	// systemd makes the slice with its first VM unit, so a create that
	// was running may have made it.
	if _, err := os.Stat(f.group); errors.Is(err, fs.ErrNotExist) {
		unlock()
		f.log(map[string]any{"event": "no-group", "by": by})
		return nil
	}
	err := f.freezeOnce(ctx)
	unlock()
	if err == nil {
		f.setUnconfirmed(nil)
		f.log(map[string]any{"event": "frozen", "by": by})
		return nil
	}
	f.log(map[string]any{"event": "unconfirmed", "by": by, "error": err.Error()})
	fenceErr := f.fence(ctx, by)
	f.setUnconfirmed(errors.Join(err, fenceErr))
	for deadline := time.Now().Add(keepTrying); time.Now().Before(deadline); {
		if !sleep(ctx, time.Second) {
			return errors.Join(err, fenceErr, ctx.Err())
		}
		if superseded() {
			f.log(map[string]any{"event": "superseded", "by": by})
			return nil
		}
		unlock, ok := f.tryExclusive()
		if !ok {
			if _, due := f.outlived(); !due {
				continue
			}
			unlock = func() {}
		}
		err = f.freezeOnce(ctx)
		unlock()
		if err == nil {
			f.setUnconfirmed(nil)
			f.log(map[string]any{"event": "frozen", "by": by, "late": true})
			return nil
		}
	}
	return errors.Join(err, fenceErr)
}

func (f *Freezer) freezeOnce(ctx context.Context) error {
	if err := writeCgroup(filepath.Join(f.group, "cgroup.freeze"), "1"); err != nil {
		return err
	}
	for start := time.Now(); time.Since(start) < f.confirm; {
		if f.frozen() {
			return nil
		}
		if !sleep(ctx, 5*time.Millisecond) {
			return ctx.Err()
		}
	}
	return fmt.Errorf("%s did not read frozen within %s", f.group, f.confirm)
}

// frozen is cgroup.events' frozen 1, or cgroup.freeze 1 with every VM unit
// frozen: after a cgroup.kill of one unit the group's events read frozen 0
// while every remaining VM stays frozen.
func (f *Freezer) frozen() bool {
	if eventsFrozen(f.group) {
		return true
	}
	if b, err := os.ReadFile(filepath.Join(f.group, "cgroup.freeze")); err != nil || strings.TrimSpace(string(b)) != "1" {
		return false
	}
	entries, err := os.ReadDir(f.group)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), vmUnit) && !eventsFrozen(filepath.Join(f.group, e.Name())) {
			return false
		}
	}
	return true
}

func eventsFrozen(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, "cgroup.events"))
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(b)) {
		if strings.TrimSpace(line) == "frozen 1" {
			return true
		}
	}
	return false
}

func (f *Freezer) thawsPath() string { return filepath.Join(f.hostDir(), "thaws") }

// thaws counts the primary's thaws. It is a file so the freeze service's
// freeze-group, another process, sees a thaw; a count, not a time, so a
// clock step cannot fake one.
func (f *Freezer) thaws() uint64 {
	b, err := os.ReadFile(f.thawsPath())
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	return n
}

// thaw lets the group run and lifts the fence, for the primary.
func (f *Freezer) thaw(ctx context.Context) error { return f.lift(ctx, "primary") }

// lift lets the group run and lifts the fence, for by.
func (f *Freezer) lift(ctx context.Context, by string) error {
	if err := selfupdate.WriteFileAtomic(f.thawsPath(), []byte(strconv.FormatUint(f.thaws()+1, 10)+"\n")); err != nil {
		return err
	}
	if err := writeCgroup(filepath.Join(f.group, "cgroup.freeze"), "0"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// nft says No such file or directory for a table that is not there.
	if err := f.command(ctx, "", "nft", "delete", "table", "inet", f.fenceTable); err != nil && !strings.Contains(err.Error(), "No such file or directory") {
		return err
	}
	f.setUnconfirmed(nil)
	f.log(map[string]any{"event": "thawed", "by": by})
	return nil
}

// State reads the group's freeze and the fence.
func (f *Freezer) State(ctx context.Context) GroupState {
	return GroupState{Frozen: f.frozen(), Fenced: f.fenced(ctx)}
}

// fence drops every packet to or from a VM tap.
func (f *Freezer) fence(ctx context.Context, by string) error {
	rules := fmt.Sprintf(`table inet %[1]s
delete table inet %[1]s
table inet %[1]s {
	chain prerouting { type filter hook prerouting priority -400; iifname "%[2]s" drop; }
	chain forward { type filter hook forward priority -400; iifname "%[2]s" drop; oifname "%[2]s" drop; }
	chain output { type filter hook output priority -400; oifname "%[2]s" drop; }
}
`, f.fenceTable, f.taps)
	if err := f.command(ctx, rules, "nft", "-f", "-"); err != nil {
		f.log(map[string]any{"event": "fence-failed", "by": by, "error": err.Error()})
		return err
	}
	f.log(map[string]any{"event": "fenced", "by": by})
	return nil
}

func (f *Freezer) fenced(ctx context.Context) bool {
	return f.command(ctx, "", "nft", "list", "table", "inet", f.fenceTable) == nil
}

func (f *Freezer) log(v map[string]any) {
	v["at"] = time.Now().UTC().Format(time.RFC3339Nano)
	b, _ := json.Marshal(v)
	path := filepath.Join(f.hostDir(), "freeze.jsonl")
	err := os.MkdirAll(f.hostDir(), 0o700)
	if err == nil {
		var file *os.File
		if file, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			_, err = file.Write(append(b, '\n'))
			err = errors.Join(err, file.Sync(), file.Close())
		}
	}
	if err != nil {
		slog.Warn("hostfreeze: write the freeze log", "path", path, "error", err)
	}
	slog.Info("hostfreeze: "+fmt.Sprint(v["event"]), "detail", string(b))
}

func writeCgroup(path, value string) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = file.WriteString(value)
	return errors.Join(err, file.Close())
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// unconfirmed is what <data-dir>/host/fence.json holds while the VMs'
// freeze is not confirmed: they are fenced, or the error says why not.
type unconfirmed struct {
	Since time.Time `json:"since"`
	Error string    `json:"error"`
}

func fencePath(dataDir string) string { return filepath.Join(dataDir, "host", "fence.json") }

// setUnconfirmed records a freeze not confirmed, or with nil that there
// is none.
func (f *Freezer) setUnconfirmed(cause error) {
	var err error
	if cause == nil {
		err = os.Remove(fencePath(f.dataDir))
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	} else {
		b, _ := json.Marshal(unconfirmed{Since: time.Now().UTC(), Error: cause.Error()})
		err = selfupdate.WriteFileAtomic(fencePath(f.dataDir), append(b, '\n'))
	}
	if err != nil {
		slog.Warn("hostfreeze: record the fence", "error", err)
	}
}

// Unconfirmed says, for host status and the host's report, whether the
// VMs' freeze is not confirmed: "since <RFC3339>: <error>", or "" when it
// is.
func Unconfirmed(dataDir string) string {
	b, err := os.ReadFile(fencePath(dataDir))
	if err != nil {
		return ""
	}
	var u unconfirmed
	if json.Unmarshal(b, &u) != nil {
		return "since an unknown time: " + fencePath(dataDir) + " cannot be read"
	}
	return "since " + u.Since.Format(time.RFC3339) + ": " + u.Error
}

// Unconfirmed is Unconfirmed for this host, which its link reports.
func (f *Freezer) Unconfirmed() string {
	return Unconfirmed(f.dataDir)
}
