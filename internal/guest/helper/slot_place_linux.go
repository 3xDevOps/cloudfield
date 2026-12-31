package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"golang.org/x/sys/unix"
)

// vmSlots is how PID 1 places, freezes and clears a slot.
var vmSlots = slotSystem{
	place: placeSlot, freeze: freezeSlot, clear: clearSlot, check: checkSlot,
	upper:   func(s *slot, i int) string { return filepath.Join(dataRoot, s.layers(i), "upper") },
	dialDir: (*slot).dialDir,
	files:   writeSlotFiles,
	group:   func(s *slot) (*commandGroup, error) { return commandCgroup(s.cgroup, s) },
}

// commandSeq numbers the cgroups of commands, so no name is used twice in
// a boot.
var commandSeq atomic.Uint64

// commandCgroup makes exec-<n> in the slot's cgroup, beside procs and
// agent: the slot's freeze, limits, counters and removal cover it. It and
// its files are root's, so only a process that moves itself out, to agent,
// leaves it. Its files are read and written through the directory that
// was made, by its descriptor.
func commandCgroup(parent string, s *slot) (*commandGroup, error) {
	path := filepath.Join(parent, "exec-"+strconv.FormatUint(commandSeq.Add(1), 10))
	if err := os.Mkdir(path, 0o755); err != nil {
		return nil, err
	}
	dir, err := os.Open(path)
	if err != nil {
		return nil, errors.Join(err, os.Remove(path))
	}
	// A removed cgroup held nothing, and its descriptor's number may be
	// another directory's by now.
	var mu sync.Mutex
	removed := false
	read := func(name string) (string, error) {
		fd, openErr := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if openErr != nil {
			return "", openErr
		}
		f := os.NewFile(uintptr(fd), name)
		data, readErr := io.ReadAll(f)
		return string(data), errors.Join(readErr, f.Close())
	}
	return &commandGroup{
		owner: s, dir: dir,
		ask: func() {
			mu.Lock()
			defer mu.Unlock()
			if removed {
				return
			}
			listed, _ := read("cgroup.procs")
			for _, member := range strings.Fields(listed) {
				pid, _ := strconv.Atoi(member)
				fd, fdErr := unix.PidfdOpen(pid, 0)
				if fdErr != nil {
					continue
				}
				// The descriptor is the process that had the PID when it
				// was opened. The cgroup lists the PID at this second
				// read only if that process is in it then: one that took
				// the PID of a member that ended is in another cgroup and
				// not listed, and if it ended too the signal goes to
				// nothing. A member that moves itself out after the read
				// still gets the signal.
				if still, _ := read("cgroup.procs"); slices.Contains(strings.Fields(still), member) {
					_ = unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0)
				}
				_ = unix.Close(fd)
			}
		},
		frozen: func() bool {
			mu.Lock()
			defer mu.Unlock()
			if removed {
				return false
			}
			events, _ := read("cgroup.events")
			return slices.Contains(strings.Split(events, "\n"), "frozen 1")
		},
		kill: func() error {
			mu.Lock()
			defer mu.Unlock()
			if removed {
				return nil
			}
			fd, openErr := unix.Openat(int(dir.Fd()), "cgroup.kill", unix.O_WRONLY|unix.O_CLOEXEC, 0)
			if openErr != nil {
				return openErr
			}
			_, writeErr := unix.Write(fd, []byte("1"))
			return errors.Join(writeErr, unix.Close(fd))
		},
		populated: func() (bool, error) {
			mu.Lock()
			defer mu.Unlock()
			if removed {
				return false, nil
			}
			events, readErr := read("cgroup.events")
			return !slices.Contains(strings.Split(events, "\n"), "populated 0"), readErr
		},
		remove: func() error {
			mu.Lock()
			defer mu.Unlock()
			if rmErr := os.Remove(path); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
				return rmErr
			}
			removed = true
			return dir.Close()
		},
	}, nil
}

// holderID names a slot's holder in the process table.
func holderID(run string) string { return "helper-holder-" + run }

// placeSlot makes what the slot's record names and is not there yet, so a
// repeat after a failure, and a boot after a power-off, go on from what
// stands.
func placeSlot(ctx context.Context, t *slots, s *slot) error {
	err := checkPlaced(s.rec)
	if err != nil {
		return err
	}
	// Recovery runs even if mounting /run failed. On disk, targets would outlive their records.
	var fsys unix.Statfs_t
	if err = unix.Statfs("/run", &fsys); err != nil {
		return fmt.Errorf("check /run: %w", err)
	}
	if fsys.Type != unix.TMPFS_MAGIC {
		return errors.New("the helper needs /run on tmpfs")
	}
	for _, dir := range []string{slotTreesDir, slotRunDir} {
		if err = t.takeTarget(s, "/run", dir, 0o755); err != nil {
			return err
		}
	}
	if s.cgroup == "" {
		dir := filepath.Join(slotCgroups, strconv.Itoa(s.rec.Index))
		procs, cgroupErr := slotCgroup(dir)
		if cgroupErr != nil {
			return fmt.Errorf("make the cgroup: %w", cgroupErr)
		}
		s.cgroup, s.procs = dir, procs
	}
	for _, tree := range s.rec.Trees {
		if err = placeTree(tree, s.rec.UID, s.rec.GID); err != nil {
			return fmt.Errorf("tree %s: %w", tree.Key, err)
		}
	}
	for i, dir := range s.rec.Private {
		if info, statErr := os.Stat(dir); statErr != nil || !info.IsDir() {
			return fmt.Errorf("private directory %s: the VM has no such directory", dir)
		}
		if err = os.MkdirAll(s.private(i), 0o755); err == nil {
			err = os.Chown(s.private(i), s.rec.UID, s.rec.GID)
		}
		if err != nil {
			return err
		}
	}
	if err = s.placeRoot(); err != nil {
		return err
	}
	if err = s.placeOverlays(); err != nil {
		return err
	}
	if err = s.placeThrough(); err != nil {
		return err
	}
	if err = seedPrivate(s.rec, s.private); err != nil {
		return err
	}
	if err = s.placeShown(); err != nil {
		return err
	}
	if err = os.MkdirAll(s.tmp(), 0o755); err == nil {
		err = os.Chmod(s.tmp(), 0o1777)
	}
	if err == nil {
		err = mountOnce(mountSpec{"tmpfs", filepath.Join(s.dir(), "shm"), "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=1777"})
	}
	if err != nil {
		return err
	}
	if s.holder == nil || s.holder.exited() {
		if err = t.startHolder(ctx, s); err != nil {
			return fmt.Errorf("start the holder: %w", err)
		}
		// A new holder has a network namespace of its own.
		s.closeLoopbacks()
	}
	if len(s.loopbacks) < len(s.rec.Loopbacks) {
		if err = t.listenLoopbacks(s); err != nil {
			return err
		}
	}
	if s.forwards == nil {
		if err = t.listenSlot(s); err != nil {
			return err
		}
	}
	mounts, err := mountPoints("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	view := t.viewOf(s, s.holder.pid, func(path string) bool {
		_, statErr := os.Lstat(path)
		return statErr == nil
	}, mounts, func(path string) bool {
		info, statErr := os.Lstat(path)
		return statErr == nil && info.Mode().IsRegular()
	})
	if err = t.placeTargets(s, "/run", view); err != nil {
		return err
	}
	if err = s.placeFiles(view.Binds); err != nil {
		return err
	}
	data, err := json.Marshal(view)
	if err == nil {
		err = replaceAtomically(s.view(), data)
	}
	if err != nil {
		return err
	}
	if s.stop == nil {
		sampling, stop := context.WithCancel(context.Background())
		s.stop = stop
		go s.measureTrees(sampling)
		// A helper's agent has no process room of its own.
		go rankAgent(sampling, s.cgroup, func() {})
	}
	return nil
}

// slotCgroup makes a slot's cgroup with the session's two leaves, procs
// for its commands and agent for its agent, and returns procs.
func slotCgroup(dir string) (*os.File, error) {
	procs := filepath.Join(dir, "procs")
	if _, err := os.Stat(filepath.Join(dir, "agent")); errors.Is(err, fs.ErrNotExist) {
		if err = os.MkdirAll(procs, 0o755); err != nil {
			return nil, err
		}
		if err = os.WriteFile(filepath.Join(slotCgroups, "cgroup.subtree_control"), []byte("+pids +memory"), 0); err != nil {
			return nil, err
		}
		if err = newAgentCgroup(dir); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return os.Open(procs)
}

// placeTree binds the tree's directory where the git service and the
// slot find it.
func placeTree(tree slotTree, uid, gid int) error {
	dir, err := treeDir(tree, uid, gid)
	if err != nil {
		return err
	}
	return bindOnce(dir, tree.shown(slotTreesDir))
}

// bindOnce binds the directory source at target unless something is
// mounted there.
func bindOnce(source, target string) error {
	mounted, err := isMountPoint(target)
	if err != nil || mounted {
		return err
	}
	if err = os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	if err = unix.Mount(source, target, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind %s at %s: %w", source, target, err)
	}
	return nil
}

// startHolder starts the slot's holder in new PID, network and IPC
// namespaces, gives its network namespace a link to the VM's, and waits
// for the holder to bring its end up.
func (t *slots) startHolder(ctx context.Context, s *slot) error {
	id := holderID(s.rec.Run)
	if old, err := t.procs.get(id); err == nil {
		t.procs.forget(old)
	}
	host, peer := slotAddresses(s.rec.Index)
	p, err := t.procs.spawn(spawnSpec{
		ProcessSpec: guest.ProcessSpec{ID: id, Argv: []string{"/proc/self/exe", "guest", slotHolderArg, peer.String(), host.Addr().String()}},
		cgroup:      s.procs, namespaces: unix.CLONE_NEWPID | unix.CLONE_NEWNET | unix.CLONE_NEWIPC,
	})
	if err != nil {
		return err
	}
	s.holder = p
	if err = linkSlot(s.rec.Index, p.pid, s.rec.Source); err == nil {
		ready, cancel := context.WithTimeout(ctx, startupTimeout)
		defer cancel()
		var said []byte
		_, said, _, err = p.stdout.readAt(ready, 0, 64)
		if err == nil && !strings.HasPrefix(string(said), holderReady) {
			err = fmt.Errorf("the holder said %q", said)
		}
	}
	if err != nil {
		_ = unix.Kill(p.pid, unix.SIGKILL)
		return err
	}
	return nil
}

// listenSlot writes the slot's files and listens on its sockets, each in
// the directory the slot finds over the one its path names.
func (t *slots) listenSlot(s *slot) error {
	local := func(path string) string { return t.localSocket(s, path) }
	for i := range t.socketDirs(s.rec) {
		if err := os.MkdirAll(filepath.Join(s.dir(), "sock", strconv.Itoa(i)), 0o755); err != nil {
			return err
		}
	}
	for _, f := range s.rec.Files {
		if err := os.WriteFile(local(f.Path), f.Data, 0o644); err != nil {
			return err
		}
	}
	forwards := []*forward{}
	for _, socket := range s.rec.Sockets {
		f := &forward{Socket: guest.Socket{Port: socket.Port, Path: local(socket.Path)}}
		if err := f.listen(); err != nil {
			for _, open := range forwards {
				open.stop()
			}
			return fmt.Errorf("socket %s: %w", socket.Path, err)
		}
		forwards = append(forwards, f)
	}
	s.forwards = forwards
	return nil
}

func freezeSlot(ctx context.Context, s *slot, frozen bool) error {
	return freezeCgroup(ctx, s.cgroup, frozen)
}

// clearSlot kills everything in the slot's cgroup and its holder, which
// ends every process of its PID namespace, also one that left the cgroup,
// waits for the cgroup to empty, then closes the slot's sockets and
// removes its mounts, trees and directories. Each step passes over what is
// already gone.
func clearSlot(ctx context.Context, t *slots, s *slot) error {
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
	cgroup := filepath.Join(slotCgroups, strconv.Itoa(s.rec.Index))
	if s.holder != nil && !s.holder.exited() {
		_ = unix.Kill(s.holder.pid, unix.SIGKILL)
	}
	if _, err := os.Stat(cgroup); err == nil {
		if err = os.WriteFile(filepath.Join(cgroup, "cgroup.kill"), []byte("1"), 0); err != nil {
			return fmt.Errorf("kill the helper's processes: %w", err)
		}
		if err = os.WriteFile(filepath.Join(cgroup, "cgroup.freeze"), []byte("0"), 0); err != nil {
			return err
		}
		if err = cgroupEmpty(ctx, cgroup); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, f := range s.forwards {
		f.stop()
	}
	s.forwards = nil
	s.closeLoopbacks()
	unlinkSlot(s.rec.Index)
	targets := []string{filepath.Join(s.dir(), "shm")}
	for i := range s.rec.Overlay {
		targets = append(targets, s.overlay(i))
	}
	for i := range s.rec.Through {
		targets = append(targets, s.through(i))
	}
	for i := range s.rec.Shown {
		targets = append(targets, s.shown(i))
	}
	for _, tree := range s.rec.Trees {
		targets = append(targets, tree.shown(slotTreesDir))
	}
	for _, target := range targets {
		mounted, err := isMountPoint(target)
		if err != nil {
			return err
		}
		if mounted {
			if err = unix.Unmount(target, unix.MNT_DETACH); err != nil {
				return fmt.Errorf("unmount %s: %w", target, err)
			}
		}
		if err = os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	remove := []string{s.dir(), s.tmp(), filepath.Dir(s.private(0)), filepath.Dir(s.rootPrivate(0)), filepath.Join(dataRoot, filepath.Dir(s.layers(0))), filepath.Dir(s.file(""))}
	for _, tree := range s.rec.Trees {
		remove = append(remove, tree.disk(disksDir))
	}
	for _, dir := range remove {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	if s.procs != nil {
		_ = s.procs.Close()
		s.procs = nil
	}
	commands, _ := filepath.Glob(filepath.Join(cgroup, "exec-*"))
	for _, dir := range append(commands, filepath.Join(cgroup, "agent"), filepath.Join(cgroup, "procs"), cgroup) {
		if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove the helper's cgroup: %w", err)
		}
	}
	s.cgroup, s.holder = "", nil
	return t.releaseTargets(s, "/run")
}

// cgroupEmpty waits until the kernel reports no process in dir or beneath
// it.
func cgroupEmpty(ctx context.Context, dir string) error {
	ctx, cancel := context.WithTimeout(ctx, slotDrained)
	defer cancel()
	for {
		events, err := os.ReadFile(filepath.Join(dir, "cgroup.events"))
		if err != nil {
			return err
		}
		if slices.Contains(strings.Split(string(events), "\n"), "populated 0") {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the helper's processes did not end within %s of being killed", slotDrained)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// slotGroups is cred's groups as the slot's processes are told them.
func slotGroups(cred *syscall.Credential) string {
	if cred == nil {
		return ""
	}
	groups := make([]string, len(cred.Groups))
	for i, g := range cred.Groups {
		groups[i] = strconv.FormatUint(uint64(g), 10)
	}
	return strings.Join(groups, ",")
}
