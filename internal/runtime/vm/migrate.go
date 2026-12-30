package vm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// errRecordRefused marks a record from an earlier release that names more
// than the VM's last launch gave its unit.
var errRecordRefused = errors.New("record refused")

// maxRecordBytes is far above any record the server writes.
const maxRecordBytes = 16 << 20

// migrate copies key's record from its directory, where releases before
// recordsDir kept it and the VM's unit could write it, to recordPath. A VM
// that launched copies only a record that names nothing its last launch did
// not give its unit: launch.json is written only while no unit runs, and
// its unit cannot change it. A cold VM's cache disk, which its unit could
// write, is left to the next cold boot to rebuild. A record stored meanwhile
// is not replaced.
func (e *engine) migrate(key string) (*record, error) {
	refuse := func(reason string) error {
		return fmt.Errorf("vm runtime: VM %s: the %s an earlier release kept in its directory is refused: %s; delete its session (cloudfield delete <session-id>) to remove the VM: %w", key, recordFile, reason, errRecordRefused)
	}
	// Opened without following a link or waiting on a pipe, and read only
	// as far as a record goes: the VM's unit may have put either there.
	f, err := os.OpenFile(e.path(key, recordFile), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("vm runtime: VM %q: %w", key, runtime.ErrNotFound)
	case errors.Is(err, syscall.ELOOP):
		return nil, refuse("it is a link")
	case err != nil:
		return nil, fmt.Errorf("vm runtime: read VM %q: %w", key, err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("vm runtime: read VM %q: %w", key, err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxRecordBytes {
		return nil, refuse(fmt.Sprintf("it is not a regular file of at most %d bytes", maxRecordBytes))
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRecordBytes))
	if err != nil {
		return nil, fmt.Errorf("vm runtime: read VM %q: %w", key, err)
	}
	l, launchErr := readLaunch(e.dir(key))
	if launchErr != nil && !errors.Is(launchErr, fs.ErrNotExist) {
		return nil, fmt.Errorf("vm runtime: VM %s: check its %s against its last launch: %w", key, recordFile, launchErr)
	}
	launched := launchErr == nil
	rec, err := decodeRecord(key, data)
	if err != nil {
		if launched {
			return nil, refuse("it does not decode")
		}
		return nil, err
	}
	if rec.Growth != nil {
		return nil, refuse("it claims a memory increase no earlier release could have requested")
	}
	dropCache := false
	if launched {
		if what := e.beyondLaunch(key, rec, l); what != "" {
			return nil, refuse("it names " + what + ", which its last launch (" + launchFile + ") did not")
		}
		// The cache mount is dropped from the migrated record so no cache
		// operation names a pool until the scheduler re-supplies the mount from
		// the session's own member; every cache operation skips a record with
		// no cache mount. A cold, powered-off VM also lets go of its cache disk,
		// which its unit could write where recordsDir did not yet keep it, so a
		// boot after the mount is re-supplied makes a fresh disk over the
		// member's pool. A saved or still-running VM keeps the disk its snapshot
		// names, so a wake reopens it.
		if _, ok := cacheMount(rec.Mounts); ok {
			if rec.Exited && !rec.Saved && rec.Cache.Path != "" {
				rec.Cache, rec.CacheRan, rec.CacheSeed = vmimage.Disk{}, false, guest.CacheUse{}
				dropCache = true
			}
			rec.Mounts = slices.DeleteFunc(rec.Mounts, func(m runtime.Mount) bool { return m.Kind == runtime.MountCache })
			data, err = json.Marshal(rec)
			if err != nil {
				return nil, fmt.Errorf("vm runtime: copy the record of VM %s: %w", key, err)
			}
		}
	}
	records := filepath.Dir(e.recordPath(key))
	if err = os.MkdirAll(records, 0o700); err != nil {
		return nil, fmt.Errorf("vm runtime: copy the record of VM %s: %w", key, err)
	}
	tmp, err := os.CreateTemp(records, "."+e.place(key).name+".*")
	if err != nil {
		return nil, fmt.Errorf("vm runtime: copy the record of VM %s: %w", key, err)
	}
	_, err = tmp.Write(data)
	err = errors.Join(err, tmp.Sync(), tmp.Close())
	if err == nil {
		err = os.Link(tmp.Name(), e.recordPath(key))
	}
	if removeErr := os.Remove(tmp.Name()); removeErr != nil && err == nil {
		err = removeErr
	}
	if errors.Is(err, fs.ErrExist) {
		return e.load(key)
	}
	if err != nil {
		return nil, fmt.Errorf("vm runtime: copy the record of VM %s: %w", key, err)
	}
	if dropCache {
		if err = vmimage.DropCacheDisk(e.path(key, cacheDisk)); err != nil {
			slog.Warn("vm runtime: remove the cache disk of a migrated VM", "vm", key, "error", err)
		}
	}
	return rec, nil
}

// beyondLaunch names the first thing rec gives VM key's unit, or the server
// acting for it, that launch l did not; "" when there is none. Image pins
// are left to the disks they come from. A launch that woke the VM holds no
// disks, processors, memory or network, which its saved state has.
func (e *engine) beyondLaunch(key string, rec *record, l launch) string {
	if rec.Key != key {
		return fmt.Sprintf("the key %q", rec.Key)
	}
	if rec.UnitID != 0 && rec.UnitID != l.UnitID {
		return fmt.Sprintf("unit id %d", rec.UnitID)
	}
	dir := e.dir(key)
	reveal := revealPaths(dir, "", rec, recordPlan(rec))
	for _, pin := range backingPins(dir, rec) {
		delete(reveal, pin)
	}
	for path, writable := range reveal {
		if bound, ok := l.Reveal[path]; !ok || writable && !bound {
			return "the host path " + path
		}
	}
	disks := []vmimage.Disk{rec.Root, rec.Data, rec.Cache, rec.State, rec.Browser}
	for _, d := range rec.ProgramDisks {
		disks = append(disks, d.Disk)
	}
	for _, c := range rec.CheckoutDisks {
		disks = append(disks, c.Disk)
	}
	for _, d := range disks {
		if d.Path != "" && !underReveal(l.Reveal, d.Path) {
			return "the disk " + d.Path
		}
	}
	if rec.Base.Path != "" {
		pin := vmimage.RootPin(rec.Root.Path, rec.Base.ID)
		pinInfo, pinErr := os.Lstat(pin)
		baseInfo, baseErr := os.Stat(rec.Base.Path)
		if pinErr != nil || baseErr != nil || !pinInfo.Mode().IsRegular() || !underReveal(l.Reveal, pin) || !os.SameFile(pinInfo, baseInfo) {
			return "the base image " + rec.Base.Path
		}
	}
	cpus, booted := argField(l.Args, "--cpus", "boot")
	if !booted {
		return ""
	}
	if cpus != strconv.Itoa(rec.CPUs) {
		return fmt.Sprintf("%d processors", rec.CPUs)
	}
	if size, _ := argField(l.Args, "--memory", "size"); size != fmt.Sprintf("%dM", guestMiB(rec.MemoryMiB)) {
		return fmt.Sprintf("%d MiB of memory", rec.MemoryMiB)
	}
	if tap, _ := argField(l.Args, "--net", "tap"); rec.Net != offline && tap != tapName(rec.Net, rec.Egress) {
		return fmt.Sprintf("network %d", rec.Net)
	}
	return ""
}

// underReveal reports whether path is one reveal binds or lies under one.
func underReveal(reveal map[string]bool, path string) bool {
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		if _, ok := reveal[p]; ok {
			return true
		}
		if p == filepath.Dir(p) {
			return false
		}
	}
}

// argField is field's value in the Cloud Hypervisor option that follows
// flag in args, as boot in --cpus boot=2,nested=off.
func argField(args []string, flag, field string) (string, bool) {
	for i := 0; i+1 < len(args); i++ {
		if args[i] != flag {
			continue
		}
		for _, kv := range strings.Split(args[i+1], ",") {
			if k, v, ok := strings.Cut(kv, "="); ok && k == field {
				return v, true
			}
		}
	}
	return "", false
}
