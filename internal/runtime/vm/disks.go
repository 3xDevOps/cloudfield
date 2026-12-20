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

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

func (r *Runtime) DiskUse(context.Context) (map[runtime.ID]runtime.DiskParts, error) {
	return r.vms.diskUse()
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
		parts := runtime.DiskParts{
			Root: diskBlocks(key, rec.Root.Path), Data: diskBlocks(key, rec.Data.Path),
			Cache: diskBlocks(key, rec.Cache.Path), State: diskBlocks(key, rec.State.Path),
		}
		for _, c := range rec.CheckoutDisks {
			parts.Checkouts += diskBlocks(key, c.Disk.Path)
			parts.Base += onlyPinned(key, c.Disk.Path)
		}
		snapshot := e.path(key, snapshotDir)
		entries, err := os.ReadDir(snapshot)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("vm runtime: disk use: list saved memory", "vm", key, "error", err)
		}
		for _, entry := range entries {
			parts.Memory += diskBlocks(key, filepath.Join(snapshot, entry.Name()))
		}
		use[runtime.ID(idPrefix+key)] = parts
	}
	return use, nil
}

// onlyPinned is what the bases of the disk at path take while nothing else
// links them: only the store's file and the pin beside the disk, which
// vmimage names path.<base id>.base.
func onlyPinned(key, path string) int64 {
	dir, name := filepath.Split(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("vm runtime: disk use: list the bases of a disk", "vm", key, "disk", path, "error", err)
		}
		return 0
	}
	var n int64
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), name+".") || !strings.HasSuffix(entry.Name(), ".base") {
			continue
		}
		if st := diskStat(key, filepath.Join(dir, entry.Name())); st != nil && st.Nlink <= 2 {
			n += st.Blocks * 512
		}
	}
	return n
}

func diskBlocks(key, path string) int64 {
	if st := diskStat(key, path); st != nil {
		return st.Blocks * 512
	}
	return 0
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
