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
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/serversetup"
)

const (
	cgroupRoot = "/sys/fs/cgroup"
	vmUnit     = "aether-vm-"
	// fenceTable is a table of its own: the engine replaces its aether_vm
	// table whole and would drop rules added there.
	fenceTable = "aether_host_fence"
	tapPattern = "aethervm*"
	// confirmLimit is how long a freeze may take to show before the fence.
	confirmLimit = 5 * time.Second
)

// GroupState is what the group's files say now.
type GroupState struct {
	Frozen bool `json:"frozen"`
	Fenced bool `json:"fenced"`
}

// Freezer is the host's hold on its VMs: the group freeze, the fence, the
// freeze timer and the holds per VM.
type Freezer struct {
	dataDir string
	group   string
	// command runs systemctl and nft; tests replace it.
	command func(ctx context.Context, stdin string, name string, args ...string) error
	// fenceTable and taps name the fence and the devices it cuts; root
	// tests give their own so they never cut a real VM.
	fenceTable, taps string
	// confirm is confirmLimit; tests shorten it.
	confirm time.Duration

	mu sync.Mutex
	// link counts the links; linked says the current one is up.
	link   uint64
	linked bool
	// thawed is set once the primary thawed the group on the current link.
	thawed bool
	holds  map[string]Hold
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
	if _, err := hostlink.ReadLink(dataDir); err != nil {
		return nil, err
	}
	return &Freezer{dataDir: dataDir, group: group, command: runCommand, fenceTable: fenceTable, taps: tapPattern, confirm: confirmLimit}, nil
}

// serverProcess finds a running `aether-server serve`: a server started
// by hand has no unit file.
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
		if len(args) > 1 && args[1] == "serve" && slices.Contains([]string{"aether-server", "cloudfield-server"}, filepath.Base(args[0])) {
			return pid, true
		}
	}
	return 0, false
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
	if _, err := os.Stat(f.group); errors.Is(err, fs.ErrNotExist) {
		f.log(map[string]any{"event": "no-group", "by": by})
		return nil
	}
	unlock := f.exclusive(ctx, by, waitOps, superseded)
	if superseded() {
		unlock()
		f.log(map[string]any{"event": "superseded", "by": by})
		return nil
	}
	err := f.freezeOnce(ctx)
	unlock()
	if err == nil {
		f.log(map[string]any{"event": "frozen", "by": by})
		return nil
	}
	f.log(map[string]any{"event": "unconfirmed", "by": by, "error": err.Error()})
	fenceErr := f.fence(ctx, by)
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
			continue
		}
		err = f.freezeOnce(ctx)
		unlock()
		if err == nil {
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

// thaws counts the primary's thaws. It is a file so the timer's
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

// thaw lets the group run and lifts the fence.
func (f *Freezer) thaw(ctx context.Context) error {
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
	f.log(map[string]any{"event": "thawed", "by": "primary"})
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

// Operation marks an engine operation, one that holds a VM's lock and
// needs its monitor to answer, until end is called. A group freeze waits
// for every open operation; the lock is a file so the timer's freeze-group
// sees it, and the kernel drops it when the agent dies.
func (f *Freezer) Operation() (end func(), err error) {
	file, err := f.lockFile()
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_SH); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("hostfreeze: lock %s: %w", file.Name(), err)
	}
	return func() { _ = file.Close() }, nil
}

func (f *Freezer) lockFile() (*os.File, error) {
	if err := os.MkdirAll(f.hostDir(), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(f.hostDir(), "freeze.lock"), os.O_CREATE|os.O_RDWR, 0o600)
}

// exclusive takes the operations' lock alone. While an operation holds
// it, the VMs are fenced at once and, with waitOps, the wait lasts until
// the operations end (each is bounded by its own timer), ctx ends or the
// freeze is superseded. Without the lock file it goes on without it.
func (f *Freezer) exclusive(ctx context.Context, by string, waitOps bool, superseded func() bool) func() {
	unlock, ok := f.tryExclusive()
	if ok {
		return unlock
	}
	f.log(map[string]any{"event": "operation-running", "by": by, "wait": waitOps})
	_ = f.fence(ctx, by)
	for waitOps && !superseded() {
		if !sleep(ctx, 50*time.Millisecond) {
			break
		}
		if unlock, ok = f.tryExclusive(); ok {
			return unlock
		}
	}
	return func() {}
}

// tryExclusive takes the operations' lock alone if no operation holds it.
// A lock file that cannot be opened stops no freeze.
func (f *Freezer) tryExclusive() (func(), bool) {
	file, err := f.lockFile()
	if err != nil {
		slog.Warn("hostfreeze: open the operations' lock; freezing without it", "error", err)
		return func() {}, true
	}
	if syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		_ = file.Close()
		return nil, false
	}
	return func() { _ = file.Close() }, true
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
