package vm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// hiddenDirs are what ProtectHome=yes hides from a VM's unit, even beneath
// a bind that reveals a path.
var hiddenDirs = []string{"/home", "/root", "/run/user"}

// fileCaps are what the file service uses to serve a home as its owner, and
// virtiofsd its shares.
var fileCaps = []string{"CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_FOWNER", "CAP_FSETID"}

// idCaps are what the monitor needs to take the unit's own uid and gid,
// and virtiofsd to serve a share as the guest's users; shareCaps what the
// monitor needs to compose the share and virtiofsd its namespace sandbox.
// The monitor drops both once virtiofsd runs (takeUnitID).
var (
	idCaps    = []string{"CAP_SETUID", "CAP_SETGID", "CAP_SETPCAP"}
	shareCaps = []string{"CAP_SYS_ADMIN"}
)

// Unit ids lie between systemd's container ids, which end at 0x6FFFFFFF,
// and its foreign ids, which start at 0x7FFE0000, neither of which systemd
// gives to a user or a DynamicUser; the allocator skips any the host's user
// and group databases name all the same.
const firstUnitID = 0x70000000

var lastUnitID = 0x7FFDFFFF

func validUnitID(id int) bool { return id >= firstUnitID && id <= lastUnitID }

// unitID checks rec's unit id before a launch: one in the range that no
// other VM's record holds and no user or group of the host has. A record
// without one, or whose id the host has come to name, is given the lowest
// id free of both, and stored. The host is asked outside unitIDMu;
// claimUnitID reads the records again under it.
func (e *engine) unitID(ctx context.Context, rec *record) error {
	named := map[int]bool{}
	for {
		id, err := e.unitIDCandidate(rec, named)
		if err != nil {
			return err
		}
		host, err := e.hostHasID(ctx, id)
		if err != nil {
			return err
		}
		if host {
			named[id] = true
			continue
		}
		if taken, err := e.claimUnitID(rec, id); taken || err != nil {
			return err
		}
	}
}

// unitIDCandidate gives rec's own id unless the host names it, else the
// lowest id no other record holds and the host was not found to name.
func (e *engine) unitIDCandidate(rec *record, named map[int]bool) (int, error) {
	e.unitIDMu.Lock()
	defer e.unitIDMu.Unlock()
	used, err := e.heldUnitIDs(rec.Key)
	if err != nil {
		return 0, err
	}
	if rec.UnitID != 0 && !named[rec.UnitID] {
		if !validUnitID(rec.UnitID) {
			return 0, fmt.Errorf("vm runtime: VM %s has unit id %d, outside %d-%d", rec.Key, rec.UnitID, firstUnitID, lastUnitID)
		}
		if other, ok := used[rec.UnitID]; ok {
			return 0, fmt.Errorf("vm runtime: VM %s has unit id %d, which VM %s holds too", rec.Key, rec.UnitID, other)
		}
		return rec.UnitID, nil
	}
	for id := firstUnitID; id <= lastUnitID; id++ {
		if _, ok := used[id]; !ok && !named[id] {
			return id, nil
		}
	}
	return 0, fmt.Errorf("vm runtime: every unit id from %d to %d is held by a VM or by a user or group of the host", firstUnitID, lastUnitID)
}

// claimUnitID stores id as rec's unless another VM's record took it while
// the host was asked, and reports whether it did.
func (e *engine) claimUnitID(rec *record, id int) (bool, error) {
	e.unitIDMu.Lock()
	defer e.unitIDMu.Unlock()
	used, err := e.heldUnitIDs(rec.Key)
	if err != nil {
		return false, err
	}
	if _, ok := used[id]; ok {
		return false, nil
	}
	if rec.UnitID == id {
		return true, nil
	}
	rec.UnitID = id
	return true, e.store(rec)
}

// hostHasID reports whether the host's user or group database names id.
// getent asks NSS, so it sees a directory service such as SSSD or LDAP,
// which Go's os/user does not in a server built without cgo; it exits 2
// for an id no database names.
func hostHasID(ctx context.Context, id int) (bool, error) {
	for _, db := range []string{"passwd", "group"} {
		var stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, "getent", db, strconv.Itoa(id))
		cmd.Stderr = &stderr
		err := cmd.Run()
		if err == nil {
			return true, nil
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 {
			return false, fmt.Errorf("vm runtime: getent %s %d: %w: %s", db, id, err, strings.TrimSpace(stderr.String()))
		}
	}
	return false, nil
}

// heldUnitIDs maps the unit id of each VM but except to its key. Unlike
// keys, it fails on a record it cannot read. A VM whose record holds no id,
// as a release older than unit ids rewrites one, whose directory has no
// record, or whose record was refused, holds the id its launch.json names:
// its unit may still run as it, and cannot change that file.
func (e *engine) heldUnitIDs(except string) (map[int]string, error) {
	folders, err := e.folders()
	if err != nil {
		return nil, err
	}
	used := map[int]string{}
	for _, key := range folders {
		if key == except {
			continue
		}
		id := 0
		other, err := e.load(key)
		switch {
		case err == nil:
			id = other.UnitID
		case !errors.Is(err, runtime.ErrNotFound) && !errors.Is(err, errRecordRefused):
			return nil, fmt.Errorf("vm runtime: read the unit ids of the other VMs: %w", err)
		}
		if id == 0 {
			l, err := readLaunch(e.dir(key))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("vm runtime: read the unit id VM %s last launched with: %w", key, err)
			}
			id = l.UnitID
		}
		if id != 0 {
			used[id] = key
		}
	}
	return used, nil
}

// deniedCalls are system calls none of the unit's processes make. Cloud
// Hypervisor and virtiofsd are outside programs whose calls vary by version,
// so the unit denies these rather than allowing a list.
const deniedCalls = "open_by_handle_at ptrace process_vm_readv process_vm_writev pidfd_getfd perf_event_open bpf"

// revealPaths lists each host path a VM's unit needs, by whether its
// processes write it. The disks are reached through the VM's own directory
// and each checkout's directory, so the image store never shows; the shares,
// the home and the forwarded sockets are named where they live; a forwarded
// socket by its directory, which CH reaches by following a link in the VM
// directory. The files the server trusts across boots and the base images
// the disks are built from are revealed read-only inside those writable
// directories, so a compromised unit cannot rewrite its own record, its
// launch, or a shared base: systemd binds the deeper read-only path after
// the directory.
func revealPaths(dir, kernel string, rec *record, p plan) map[string]bool {
	reveal := map[string]bool{dir: true}
	readOnly := func(path string) {
		reveal[path] = false
	}
	readOnly(filepath.Join(dir, recordFile))
	readOnly(filepath.Join(dir, launchFile))
	if rec.State.Path != "" {
		reveal[rec.State.Path] = true
	}
	for _, c := range rec.CheckoutDisks {
		reveal[filepath.Dir(c.Disk.Path)] = true
	}
	for _, pin := range backingPins(dir, rec) {
		readOnly(pin)
	}
	for _, s := range p.shares {
		reveal[s.Source] = reveal[s.Source] || !s.ReadOnly
	}
	for _, s := range p.home {
		reveal[s.Source] = reveal[s.Source] || !s.ReadOnly
	}
	for _, target := range p.links {
		d := filepath.Dir(target)
		if _, ok := reveal[d]; !ok {
			readOnly(d)
		}
	}
	if kernel != "" {
		if _, ok := reveal[kernel]; !ok {
			readOnly(kernel)
		}
	}
	return reveal
}

// recordPlan is what of a cold boot's plan the paths bound into the unit
// come from, read from the record without needing the paths to exist: a
// woken VM finds a path that has gone missing, as its file service reports.
// A mount's directory is listed for a socket forwarded from it only while
// the socket is there in a directory only root writes, as planMounts has it.
func recordPlan(rec *record) plan {
	p := plan{links: map[string]string{}}
	for _, m := range rec.Checkouts {
		p.shares = append(p.shares, share{Source: m.HostPath, ReadOnly: m.ReadOnly})
	}
	for _, m := range rec.Mounts {
		switch m.Kind {
		case runtime.MountScratch, runtime.MountCache, runtime.MountState, runtime.MountSeed, runtime.MountServerBinary, runtime.MountRootFile:
			continue
		case runtime.MountRemoteHome, runtime.MountRemoteOverlay, runtime.MountRemotePinned:
			p.links[m.HostPath] = m.HostPath
			continue
		}
		p.home = append(p.home, home.Share{Source: m.HostPath, ReadOnly: m.ReadOnly || m.Overlay != ""})
		if info, err := os.Lstat(m.HostPath); m.Subpath == "" && err == nil && info.Mode()&fs.ModeSocket != 0 && rootOnly(filepath.Dir(m.HostPath)) {
			p.links[m.HostPath] = m.HostPath
		}
	}
	return p
}

// recordReveal keeps of the paths a VM booted with those the record still
// names, each writable only if both say so.
func recordReveal(booted, record map[string]bool) map[string]bool {
	reveal := map[string]bool{}
	for path, writable := range booted {
		if allowed, ok := record[path]; ok {
			reveal[path] = writable && allowed
		}
	}
	return reveal
}

// backingPins are the read-only files in a VM's directory and its checkouts'
// directories that are hard links to the image store - the helper disk, the
// agent programs' disks and every base a qcow2 disk is built over - which
// other VMs share. Only regular files with the names the server gives them
// count: program-<n>.img (programSerial) in the VM's directory, and
// <disk>.<base id>.base (vmimage.RootPin) beside each of the record's
// disks.
func backingPins(dir string, rec *record) []string {
	pins := []string{filepath.Join(dir, helperImage)}
	disks := map[string][]string{}
	for _, d := range []vmimage.Disk{rec.Root, rec.Cache, rec.Browser} {
		if d.Path != "" {
			disks[filepath.Dir(d.Path)] = append(disks[filepath.Dir(d.Path)], filepath.Base(d.Path))
		}
	}
	for _, c := range rec.CheckoutDisks {
		disks[filepath.Dir(c.Disk.Path)] = append(disks[filepath.Dir(c.Disk.Path)], filepath.Base(c.Disk.Path))
	}
	roots := []string{dir}
	for _, c := range rec.CheckoutDisks {
		roots = append(roots, filepath.Dir(c.Disk.Path))
	}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.Type().IsRegular() && (root == dir && programPin(e.Name()) || basePin(e.Name(), disks[root])) {
				pins = append(pins, filepath.Join(root, e.Name()))
			}
		}
	}
	return pins
}

func programPin(name string) bool {
	n, ok := strings.CutPrefix(name, "program-")
	n, img := strings.CutSuffix(n, ".img")
	_, err := strconv.ParseUint(n, 10, 32)
	return ok && img && err == nil
}

func basePin(name string, disks []string) bool {
	for _, disk := range disks {
		rest, ok := strings.CutPrefix(name, disk+".")
		if id, base := strings.CutSuffix(rest, ".base"); ok && base && id != "" {
			return true
		}
	}
	return false
}

// sandbox confines a VM's unit: a tmpfs hides the whole data directory, so
// the database and every other VM's files are gone, and only the host paths
// this VM needs are bound back, writable only where it writes. The unit
// gains no privilege by exec, cannot touch the kernel, control groups, clock
// or any device but /dev/kvm and /dev/net/tun, runs under a system call
// filter, and keeps only the capabilities its processes use. Cloud
// Hypervisor makes the VM's tap, which takes CAP_NET_ADMIN; without netlink
// it cannot touch the host's firewall or routes through it. It has its own
// IPC objects, /dev/shm, /run, /tmp and /var/tmp, and, with pids, its own
// PID namespace; its /proc lists only the processes it may trace. The
// monitor binary systemd execs is bound back wherever it lives.
func sandbox(dataDir, realDataDir, monitor string, rec *record, l launch, pids bool) []string {
	caps := slices.Concat(fileCaps, idCaps)
	if len(l.Shares) > 0 {
		caps = append(caps, shareCaps...)
	}
	if rec.Net != offline {
		caps = append(caps, "CAP_NET_ADMIN")
	}
	props := []string{
		"NoNewPrivileges=yes", "ProtectSystem=strict",
		"ProtectKernelTunables=yes", "ProtectKernelModules=yes", "ProtectKernelLogs=yes",
		"ProtectControlGroups=yes", "ProtectClock=yes",
		"DevicePolicy=closed", "DeviceAllow=/dev/kvm rw", "DeviceAllow=/dev/net/tun rw",
		"RestrictAddressFamilies=AF_UNIX AF_INET",
		"SystemCallArchitectures=native", "SystemCallFilter=~" + deniedCalls, "SystemCallErrorNumber=EPERM",
		"TemporaryFileSystem=" + dataDir + ":ro",
		"PrivateIPC=yes", "ProtectProc=invisible", "TemporaryFileSystem=/dev/shm", "TemporaryFileSystem=/run:ro",
		"TemporaryFileSystem=/tmp:ro", "TemporaryFileSystem=/var/tmp:ro",
		`BindReadOnlyPaths="-` + bindQuoting.Replace(monitor) + `"`,
		"CapabilityBoundingSet=" + strings.Join(caps, " "),
	}
	if pids {
		props = append(props, "PrivatePIDs=yes")
	}
	// virtiofsd holds a descriptor for each file the guest has looked up in
	// a share, and raises its own limit only as far as this one.
	if len(l.Shares) > 0 {
		props = append(props, "LimitNOFILE=1000000")
	}
	// ProtectHome hides the host's home directories from a monitor escape,
	// but it hides them past every bind, so it is left off when the data
	// directory, the monitor binary systemd execs, or anything the VM needs
	// lives under one (a server run from a home directory); the
	// data-directory tmpfs still hides Cloudfield's own data either way.
	protectHome := hideHome(dataDir, monitor, l.Reveal)
	if protectHome {
		props = append(props, "ProtectHome=yes")
	}
	// Inside the unit a link under a replaced tree is gone, so the
	// data-directory tmpfs lands in that tree, not over where the link
	// leads. Under ProtectHome a home directory is hidden already.
	if realDataDir != dataDir && under(dataDir, replacedDirs) && !under(realDataDir, replacedDirs) && (!protectHome || !underHidden(realDataDir)) {
		props = append(props, "TemporaryFileSystem="+realDataDir+":ro")
	}
	// A path that is gone is skipped rather than failing the unit, as the
	// file service reports a missing share to the guest. Sorted so the unit
	// is the same across boots.
	for _, path := range slices.Sorted(maps.Keys(l.Reveal)) {
		key := "BindReadOnlyPaths"
		if l.Reveal[path] {
			key = "BindPaths"
		}
		props = append(props, key+`="-`+bindQuoting.Replace(path)+`"`)
	}
	return props
}

// bindQuoting puts a backslash before each double quote and backslash of a
// path inside the double quotes of a BindPaths= value, where systemd takes
// the character after a backslash as it is, and a colon or a space as part
// of the path.
var bindQuoting = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// privatePIDsSince is the systemd release that brought PrivatePIDs=.
const privatePIDsSince = 257

// managerVersion reads the running manager's version, such as
// "257.13-1~deb13u1", whose leading number is its release.
func managerVersion(out string) (int, error) {
	value := strings.TrimSpace(out)
	end := strings.IndexFunc(value, func(r rune) bool { return r < '0' || r > '9' })
	if end < 0 {
		end = len(value)
	}
	v, err := strconv.Atoi(value[:end])
	if err != nil {
		return 0, fmt.Errorf("vm runtime: read systemd's version from %q: %w", value, err)
	}
	return v, nil
}

// checkReveal refuses a revealed path that passes through a symbolic link
// below a writable revealed directory.
func checkReveal(reveal map[string]bool) error {
	for path := range reveal {
		for dir, writable := range reveal {
			rel, err := filepath.Rel(dir, path)
			if !writable || dir == path || err != nil || !filepath.IsLocal(rel) {
				continue
			}
			at := dir
			for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
				at = filepath.Join(at, part)
				info, err := os.Lstat(at)
				if errors.Is(err, fs.ErrNotExist) {
					break
				}
				if err != nil {
					return fmt.Errorf("vm runtime: %w", err)
				}
				if info.Mode()&fs.ModeSymlink != 0 {
					return fmt.Errorf("vm runtime: %s passes through the symbolic link %s", path, at)
				}
			}
		}
	}
	return nil
}

// hideHome reports whether ProtectHome=yes is safe: no path the VM needs,
// nor the data directory a tmpfs covers, sits under a directory it hides,
// since a bind cannot reveal one that does.
func hideHome(dataDir, monitor string, reveal map[string]bool) bool {
	if underHidden(dataDir) || underHidden(monitor) {
		return false
	}
	for path := range reveal {
		if underHidden(path) {
			return false
		}
	}
	return true
}

func underHidden(path string) bool {
	return under(path, hiddenDirs)
}

func under(path string, dirs []string) bool {
	for _, dir := range dirs {
		if path == dir || strings.HasPrefix(path, dir+"/") {
			return true
		}
	}
	return false
}

// replacedDirs are the trees the unit gets an empty tmpfs over.
var replacedDirs = []string{"/dev/shm", "/run", "/tmp", "/var/tmp"}
