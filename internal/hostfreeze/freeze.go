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
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/runtime"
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
	// opWaitLimit bounds the wait for engine operations to end before a
	// freeze; the engine's longest timer, lingerTimeout, is 10 minutes.
	opWaitLimit = 10 * time.Minute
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
	// confirm and opWait are confirmLimit and opWaitLimit; tests shorten them.
	confirm, opWait time.Duration

	mu     sync.Mutex
	linked bool
	// thawed is set once the primary thawed the group on the current link.
	thawed bool
	holds  map[string]Hold
}

// New returns the freezer of the host whose data directory is dataDir. It
// refuses a Cloudfield server's machine: the server's environment
// terminals and assistant run in the same slice.
func New(dataDir string) (*Freezer, error) {
	return newFreezer(dataDir, serversetup.UnitPath, filepath.Join(cgroupRoot, runtime.SessionSlice))
}

func newFreezer(dataDir, serverUnit, group string) (*Freezer, error) {
	if err := hostlink.RefuseServerDataDir(dataDir); err != nil {
		return nil, err
	}
	if _, err := os.Stat(serverUnit); err == nil {
		return nil, fmt.Errorf("this machine runs a Cloudfield server (%s): a host freezes %s, which holds the server's sessions, so it cannot run here", serverUnit, runtime.SessionSlice)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if _, err := hostlink.ReadLink(dataDir); err != nil {
		return nil, err
	}
	f := &Freezer{dataDir: dataDir, group: group, command: runCommand, fenceTable: fenceTable, taps: tapPattern, confirm: confirmLimit, opWait: opWaitLimit}
	if err := f.loadHolds(); err != nil {
		return nil, err
	}
	return f, nil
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
// fences the VMs at once and the freeze waits for it to end. A freeze not
// confirmed in confirmLimit fences the VMs and is tried again each second
// for up to keepTrying. waitOps false freezes without waiting. A thaw by
// the primary while it waits or retries ends it: the primary is back.
// The retries do not hold the operations' lock, so a restarted agent and
// its engine are not held up by them.
func (f *Freezer) Freeze(ctx context.Context, by string, waitOps bool, keepTrying time.Duration) error {
	start := time.Now()
	unlock, err := f.exclusive(ctx, by, waitOps, start)
	if err != nil {
		return err
	}
	if f.thawedSince(start) {
		unlock()
		f.log(map[string]any{"event": "superseded", "by": by})
		return nil
	}
	if _, statErr := os.Stat(f.group); errors.Is(statErr, fs.ErrNotExist) {
		unlock()
		f.log(map[string]any{"event": "no-group", "by": by})
		return nil
	}
	err = f.freezeOnce(ctx)
	unlock()
	if err == nil {
		f.log(map[string]any{"event": "frozen", "by": by})
		return nil
	}
	f.log(map[string]any{"event": "unconfirmed", "by": by, "error": err.Error()})
	if fenceErr := f.fence(ctx, by); fenceErr != nil {
		return errors.Join(err, fenceErr)
	}
	for deadline := time.Now().Add(keepTrying); time.Now().Before(deadline); {
		if !sleep(ctx, time.Second) {
			return ctx.Err()
		}
		if f.thawedSince(start) {
			f.log(map[string]any{"event": "superseded", "by": by})
			return nil
		}
		if err = f.freezeOnce(ctx); err == nil {
			f.log(map[string]any{"event": "frozen", "by": by, "late": true})
			return nil
		}
	}
	return err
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

func (f *Freezer) thawedPath() string { return filepath.Join(f.hostDir(), "thawed") }

// thawedSince says whether the primary thawed the group after t. The
// stamp is a file so the timer's freeze-group, another process, sees it.
func (f *Freezer) thawedSince(t time.Time) bool {
	info, err := os.Stat(f.thawedPath())
	return err == nil && info.ModTime().After(t)
}

// thaw lets the group run and lifts the fence.
func (f *Freezer) thaw(ctx context.Context) error {
	if err := os.WriteFile(f.thawedPath(), nil, 0o600); err != nil {
		return err
	}
	if err := os.Chtimes(f.thawedPath(), time.Time{}, time.Now()); err != nil {
		return err
	}
	if err := writeCgroup(filepath.Join(f.group, "cgroup.freeze"), "0"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := f.command(ctx, "", "nft", "delete", "table", "inet", f.fenceTable); err != nil && f.fenced(ctx) {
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

// exclusive takes the operations' lock alone. While an operation holds it,
// the VMs are fenced at once, and the wait ends with the operations or
// after opWaitLimit. Without waitOps it fences and returns at once.
func (f *Freezer) exclusive(ctx context.Context, by string, waitOps bool, start time.Time) (func(), error) {
	file, err := f.lockFile()
	if err != nil {
		return nil, err
	}
	release := func() { _ = file.Close() }
	try := func() bool { return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil }
	if try() {
		return release, nil
	}
	f.log(map[string]any{"event": "operation-running", "by": by, "wait": waitOps})
	if err := f.fence(ctx, by); err != nil {
		release()
		return nil, err
	}
	if !waitOps {
		return release, nil
	}
	for deadline := time.Now().Add(f.opWait); time.Now().Before(deadline); {
		if !sleep(ctx, 50*time.Millisecond) {
			release()
			return nil, ctx.Err()
		}
		if try() || f.thawedSince(start) {
			return release, nil
		}
	}
	f.log(map[string]any{"event": "operation-outlived", "by": by, "limit": f.opWait.String()})
	return release, nil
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
