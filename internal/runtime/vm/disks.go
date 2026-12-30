package vm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func (r *Runtime) DiskUse(context.Context) (map[runtime.ID]runtime.DiskParts, error) {
	return r.vms.diskUse()
}

// SessionDiskReading measures a session without migrating its record.
// Unlike DiskUse, it reports whether every file could be counted.
func (r *Runtime) SessionDiskReading(id runtime.ID) (runtime.DiskParts, bool) {
	key, ok := vmKey(id)
	if !ok || checkKey(key) != nil {
		return runtime.DiskParts{}, false
	}
	rec, err := r.vms.meterRecord(key)
	if err != nil || !rec.session() {
		return runtime.DiskParts{}, false
	}
	return r.vms.diskParts(key, rec)
}

func (r *Runtime) HoldDisks(ctx context.Context, id runtime.ID) error {
	if v, ok := r.onHost(id); ok {
		return v.notHere("hold the disks of")
	}
	key, ok := vmKey(id)
	if !ok {
		return fmt.Errorf("vm runtime: %s is not a VM", id)
	}
	return r.vms.holdDisks(ctx, key)
}

// holdDisks stops the vCPUs of a VM whose session Pause froze: root in the
// guest can leave the frozen cgroup. resume starts them again first.
func (e *engine) holdDisks(ctx context.Context, key string) error {
	unlock := e.lock(key)
	defer unlock()
	if _, err := e.requireRunning(ctx, key, "hold the disks of"); err != nil {
		return err
	}
	if e.halted(ctx, key) {
		return nil
	}
	if err := newCHAPI(e.path(key, apiSocket)).pause(ctx); err != nil {
		return fmt.Errorf("vm runtime: hold the disks of VM %s: %w", key, err)
	}
	return nil
}

func (e *engine) diskUse() (map[runtime.ID]runtime.DiskParts, error) {
	keys, err := e.keys()
	if err != nil {
		return nil, err
	}
	use := make(map[runtime.ID]runtime.DiskParts, len(keys))
	for _, key := range keys {
		// One VM the server cannot read is skipped, not left to blind the
		// disk guard to every other VM.
		rec, err := e.load(key)
		if err != nil {
			if !errors.Is(err, runtime.ErrNotFound) {
				slog.Warn("vm runtime: disk use: read VM record", "vm", key, "error", err)
			}
			continue
		}
		use[runtime.ID(idPrefix+key)], _ = e.diskParts(key, rec)
	}
	return use, nil
}

// diskParts also reports whether the count is whole. DiskUse keeps the
// parts it could read, but a resource observation needs the whole count.
func (e *engine) diskParts(key string, rec *record) (runtime.DiskParts, bool) {
	whole := rec.Root.Path != "" && rec.Data.Path != ""
	stat := func(path string) *syscall.Stat_t {
		st := diskStat(key, path)
		if path != "" && st == nil {
			whole = false
		}
		return st
	}
	blocks := func(path string) int64 {
		if st := stat(path); st != nil {
			return st.Blocks * 512
		}
		return 0
	}
	parts := runtime.DiskParts{
		Root: blocks(rec.Root.Path), Data: blocks(rec.Data.Path),
		Cache: blocks(rec.Cache.Path), State: blocks(rec.State.Path),
	}
	for _, c := range rec.CheckoutDisks {
		parts.Checkouts += blocks(c.Disk.Path)
		base, counted := onlyPinned(key, c.Disk.Path, stat)
		parts.Base += base
		whole = whole && counted && c.Disk.Path != ""
	}
	snapshot := e.path(key, snapshotDir)
	entries, err := os.ReadDir(snapshot)
	if rec.Saved && len(entries) == 0 {
		whole = false
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		whole = false
		slog.Warn("vm runtime: disk use: list saved memory", "vm", key, "error", err)
	}
	for _, entry := range entries {
		parts.Memory += blocks(filepath.Join(snapshot, entry.Name()))
	}
	return parts, whole
}

// onlyPinned is what the bases of the disk at path take while nothing else
// links them: only the store's file and the pin beside the disk, which
// vmimage names path.<base id>.base.
func onlyPinned(key, path string, stat func(string) *syscall.Stat_t) (int64, bool) {
	dir, name := filepath.Split(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("vm runtime: disk use: list the bases of a disk", "vm", key, "disk", path, "error", err)
		}
		return 0, false
	}
	var n int64
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), name+".") || !strings.HasSuffix(entry.Name(), ".base") {
			continue
		}
		if st := stat(filepath.Join(dir, entry.Name())); st != nil && st.Nlink <= 2 {
			n += st.Blocks * 512
		}
	}
	return n, true
}

// diskStat is nil for a file that is not there, or that the server cannot
// read, which it logs.
func diskStat(key, path string) *syscall.Stat_t {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("vm runtime: disk use: measure disk", "vm", key, "disk", path, "error", err)
		}
		return nil
	}
	return info.Sys().(*syscall.Stat_t)
}
