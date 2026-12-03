package spike

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The group is the slice that holds every VM unit (runtime.SessionSlice).
const (
	groupDir     = "/sys/fs/cgroup/aether.slice"
	fenceTable   = "spike_fence"
	freezeUnit   = "spike-freeze"
	confirmLimit = 5 * time.Second
)

// eventLog appends JSON lines to one file.
type eventLog struct {
	mu   sync.Mutex
	path string
}

func (l *eventLog) add(v map[string]any) {
	v["at"] = time.Now().UTC().Format(time.RFC3339Nano)
	data, _ := json.Marshal(v)
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		slog.Error("spike: event log", "path", l.path, "error", err)
		return
	}
	_, _ = f.Write(append(data, '\n'))
	_ = f.Sync()
	_ = f.Close()
}

func groupFrozen() (bool, error) {
	data, err := os.ReadFile(filepath.Join(groupDir, "cgroup.events"))
	if err != nil {
		return false, err
	}
	return strings.Contains(string(data), "frozen 1"), nil
}

// freezeGroup writes the group's freeze and waits up to confirmLimit for
// cgroup.events to say frozen 1. With fake it writes nothing: the stand-in
// for a freeze that cannot be confirmed.
func freezeGroup(fake bool) (wrote, confirmed time.Time, err error) {
	if _, statErr := os.Stat(groupDir); errors.Is(statErr, os.ErrNotExist) {
		return time.Time{}, time.Time{}, fmt.Errorf("no group %s: no VM has run", groupDir)
	}
	if !fake {
		if err = writeFile(filepath.Join(groupDir, "cgroup.freeze"), "1"); err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	wrote = time.Now()
	for time.Since(wrote) < confirmLimit {
		if ok, readErr := groupFrozen(); readErr == nil && ok && !fake {
			return wrote, time.Now(), nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	return wrote, time.Time{}, fmt.Errorf("frozen 1 not seen in %s", confirmLimit)
}

func thawGroup() error {
	if err := writeFile(filepath.Join(groupDir, "cgroup.freeze"), "0"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func writeFile(path, value string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(value)
	return errors.Join(err, f.Close())
}

// fence drops every packet to or from a VM tap in a table of its own, so
// the engine's own firewall, which replaces its table whole, leaves it.
func fence() error {
	rules := fmt.Sprintf(`table inet %[1]s
delete table inet %[1]s
table inet %[1]s {
  chain vmin { type filter hook prerouting priority -400; iifname "aethervm*" drop; }
  chain vmfwd { type filter hook forward priority -400; iifname "aethervm*" drop; oifname "aethervm*" drop; }
  chain vmout { type filter hook output priority -400; oifname "aethervm*" drop; }
}
`, fenceTable)
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(rules)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("nft: %w: %s", err, out)
	}
	return nil
}

func unfence() error {
	out, err := exec.Command("nft", "delete", "table", "inet", fenceTable).CombinedOutput()
	if err != nil && !strings.Contains(string(out), "No such file") {
		return fmt.Errorf("nft: %w: %s", err, out)
	}
	return nil
}

func fenced() bool {
	return exec.Command("nft", "list", "table", "inet", fenceTable).Run() == nil
}

// lastAnswer is the time of the last heartbeat answer, which the agent
// writes at each answer so the timer's freeze can measure from it.
func lastAnswer(dir string) time.Time {
	data, err := os.ReadFile(filepath.Join(dir, "last-answer"))
	if err != nil {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
	return t
}

// guardGroup freezes the group and confirms it; when it cannot confirm,
// it fences the VMs' network and keeps trying for up to keepTrying.
func guardGroup(dir, by string, fake bool, keepTrying time.Duration) error {
	log := &eventLog{path: filepath.Join(dir, "freeze.jsonl")}
	last := lastAnswer(dir)
	start := time.Now()
	wrote, confirmed, err := freezeGroup(fake)
	ev := map[string]any{"by": by, "fake_unconfirmed": fake, "last_answer": last.UTC().Format(time.RFC3339Nano),
		"started_ms_after_answer": ms(start.Sub(last)), "wrote_ms_after_answer": ms(wrote.Sub(last))}
	if err == nil {
		ev["event"], ev["frozen_ms_after_answer"] = "frozen", ms(confirmed.Sub(last))
		log.add(ev)
		return nil
	}
	ev["event"], ev["error"] = "unconfirmed", err.Error()
	log.add(ev)
	if fenceErr := fence(); fenceErr != nil {
		log.add(map[string]any{"event": "fence-failed", "by": by, "error": fenceErr.Error()})
	} else {
		log.add(map[string]any{"event": "fenced", "by": by, "ms_after_answer": ms(time.Since(last))})
	}
	for deadline := time.Now().Add(keepTrying); time.Now().Before(deadline); {
		time.Sleep(time.Second)
		if _, confirmed, err = freezeGroup(fake); err == nil {
			log.add(map[string]any{"event": "frozen", "by": by, "late": true, "frozen_ms_after_answer": ms(confirmed.Sub(last))})
			return nil
		}
	}
	return err
}

// FreezeGroupMain is `spike-host freeze-group`, which the systemd timer
// runs when the agent stopped pushing it back.
func FreezeGroupMain(args []string) error {
	fs := flag.NewFlagSet("freeze-group", flag.ExitOnError)
	dir := fs.String("dir", "/var/lib/aether/spike-host", "the agent's data directory")
	keep := fs.Duration("keep-trying", 10*time.Minute, "how long to retry a freeze that cannot be confirmed")
	_ = fs.Parse(args)
	_, fake := os.Stat(filepath.Join(*dir, "test-no-confirm"))
	return guardGroup(*dir, "timer", fake == nil, *keep)
}

// installTimer writes the timer and its service. The agent restarts the
// timer at each heartbeat answer, so it elapses grace after the last one.
func installTimer(dir, self string) error {
	timer := fmt.Sprintf("[Unit]\nDescription=spike: freeze the VMs' group when the host agent stops answering\n# Restarted every 2 s: the default start limit (5 in 10 s) would fail it.\nStartLimitIntervalSec=0\n\n[Timer]\nOnActiveSec=%ds\nAccuracySec=50ms\n", int(grace.Seconds()))
	service := fmt.Sprintf("[Unit]\nDescription=spike: freeze the VMs' group\n\n[Service]\nType=oneshot\nExecStart=%s freeze-group --dir %s\n", self, dir)
	// A daemon-reload re-arms the timer from now, so only when the files change.
	if old, err := os.ReadFile("/run/systemd/system/" + freezeUnit + ".timer"); err == nil && string(old) == timer {
		return nil
	}
	if err := os.WriteFile("/run/systemd/system/"+freezeUnit+".timer", []byte(timer), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile("/run/systemd/system/"+freezeUnit+".service", []byte(service), 0o644); err != nil {
		return err
	}
	return exec.Command("systemctl", "daemon-reload").Run()
}

func pushTimer() error {
	out, err := exec.Command("systemctl", "restart", freezeUnit+".timer").CombinedOutput()
	if err != nil {
		return fmt.Errorf("push the freeze timer: %w: %s", err, out)
	}
	return nil
}

// memInfo reads MemTotal and MemAvailable.
func memInfo() (total, available uint64, err error) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			total = v << 10
		case "MemAvailable:":
			available = v << 10
		}
	}
	return total, available, sc.Err()
}

// brake is the host's own memory brake, after the scheduler's
// (internal/scheduler/vm_freeze.go): every 500 ms, below the floor it
// freezes every VM the primary does not need; at twice the floor it thaws
// the longest frozen, one a check. It needs nothing from the primary.
func (h *host) brake(ctx context.Context) {
	log := &eventLog{path: filepath.Join(h.dir, "brake.jsonl")}
	frozenAt := map[string]time.Time{}
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	braked := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		total, available, err := memInfo()
		if err != nil {
			continue
		}
		floor := max(uint64(2<<30), total/10)
		if available < floor {
			keys, _ := h.eng.Keys()
			var froze []string
			for _, key := range keys {
				h.mu.Lock()
				needed := h.needs[key]
				h.mu.Unlock()
				if needed {
					continue
				}
				if ok, _ := h.eng.Freeze(key); ok {
					froze = append(froze, key)
					frozenAt[key] = time.Now()
				}
			}
			if len(froze) > 0 || !braked {
				log.add(map[string]any{"event": "froze", "available": available, "floor": floor, "vms": froze})
			}
			braked = true
			continue
		}
		if braked && available >= 2*floor && len(frozenAt) > 0 {
			keys := make([]string, 0, len(frozenAt))
			for k := range frozenAt {
				keys = append(keys, k)
			}
			slices.SortFunc(keys, func(a, b string) int { return frozenAt[a].Compare(frozenAt[b]) })
			if err := h.eng.Thaw(keys[0]); err == nil {
				delete(frozenAt, keys[0])
				log.add(map[string]any{"event": "thawed", "available": available, "floor": floor, "vm": keys[0]})
			}
			if len(frozenAt) == 0 {
				braked = false
			}
		}
	}
}
