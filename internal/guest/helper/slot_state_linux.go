package helper

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
)

// A slot's agent state (engineering/vm-guest.md#helpers): directories of
// the VM it sees through a layer of its own, files copied once into its
// private directories, and ports of its own loopback relayed to its own
// sockets.
const (
	maxOverlay   = 4
	maxSeed      = 64
	maxLoopbacks = 8
	maxThrough   = 32
)

// viewPath accepts a path of the VM a slot may get something of its own
// over: absolute, clean, not the root and not the guest's own.
func viewPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/" &&
		!beneath(path, privateDir) && !beneath(path, slotTreesDir)
}

// beneath reports whether path is dir or beneath it.
func beneath(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+"/")
}

// recordState checks the agent state a start request names against the
// rest of rec, which holds the request's sockets and private directories,
// and adds it.
func recordState(rec *slotRecord, req *guestpb.StartHelperRequest) error {
	for _, dir := range req.GetOverlay() {
		switch {
		case !viewPath(dir) || beneath(privateDir, dir) || beneath(slotTreesDir, dir) || len(rec.Overlay) == maxOverlay:
			return fmt.Errorf("%w: layered directory %q", errInvalid, dir)
		case slices.ContainsFunc(rec.Overlay, func(o string) bool { return beneath(dir, o) || beneath(o, dir) }):
			return fmt.Errorf("%w: layered directory %q lies in another", errInvalid, dir)
		case slices.ContainsFunc(rec.Private, func(p string) bool { return beneath(dir, p) }):
			return fmt.Errorf("%w: layered directory %q lies in a private one", errInvalid, dir)
		}
		rec.Overlay = append(rec.Overlay, dir)
	}
	for _, path := range req.GetThrough() {
		switch {
		case !viewPath(path) || len(rec.Through) == maxThrough || !slices.ContainsFunc(rec.Overlay, func(o string) bool { return path != o && beneath(path, o) }):
			return fmt.Errorf("%w: %q is beneath no layered directory of the helper", errInvalid, path)
		case slices.ContainsFunc(rec.Private, func(p string) bool { return beneath(path, p) }):
			return fmt.Errorf("%w: %q lies in a private directory", errInvalid, path)
		case slices.Contains(rec.Through, path):
			return fmt.Errorf("%w: %q is named twice", errInvalid, path)
		}
		rec.Through = append(rec.Through, path)
	}
	for _, dir := range req.GetConversations() {
		switch {
		case !viewPath(dir) || len(rec.Conversations) == maxConversations || !slices.ContainsFunc(rec.Overlay, func(o string) bool { return dir != o && beneath(dir, o) }):
			return fmt.Errorf("%w: conversation directory %q is beneath no layered directory of the helper", errInvalid, dir)
		case slices.ContainsFunc(rec.Private, func(p string) bool { return beneath(dir, p) || beneath(p, dir) }):
			return fmt.Errorf("%w: conversation directory %q holds or lies in a private one", errInvalid, dir)
		case slices.ContainsFunc(rec.Conversations, func(o string) bool { return beneath(dir, o) || beneath(o, dir) }):
			return fmt.Errorf("%w: conversation directory %q lies in another", errInvalid, dir)
		case slices.ContainsFunc(rec.Through, func(f string) bool { return beneath(f, dir) }):
			return fmt.Errorf("%w: conversation directory %q holds a file the helper writes through", errInvalid, dir)
		}
		rec.Conversations = append(rec.Conversations, dir)
	}
	for _, file := range req.GetSeed() {
		if !viewPath(file) || len(rec.Seed) == maxSeed || !slices.ContainsFunc(rec.Private, func(p string) bool { return file != p && beneath(file, p) }) {
			return fmt.Errorf("%w: seed file %q is in no private directory of the helper", errInvalid, file)
		}
		rec.Seed = append(rec.Seed, file)
	}
	for _, l := range req.GetLoopbacks() {
		switch {
		case l.GetPort() == 0 || l.GetPort() > 65535 || len(rec.Loopbacks) == maxLoopbacks:
			return fmt.Errorf("%w: loopback port %d", errInvalid, l.GetPort())
		case slices.ContainsFunc(rec.Loopbacks, func(o guest.Loopback) bool { return uint32(o.Port) == l.GetPort() }):
			return fmt.Errorf("%w: loopback port %d is named twice", errInvalid, l.GetPort())
		case !slices.ContainsFunc(rec.Sockets, func(s guest.Socket) bool { return s.Path == l.GetPath() }):
			return fmt.Errorf("%w: loopback port %d names %q, which is no socket of the helper", errInvalid, l.GetPort(), l.GetPath())
		}
		rec.Loopbacks = append(rec.Loopbacks, guest.Loopback{Port: uint16(l.GetPort()), Path: l.GetPath()})
	}
	return nil
}

// overlay is where the slot's layer over the i-th of its record's Overlay
// is mounted, and layers where its upper and work directories are, beneath
// the data disk.
func (s *slot) overlay(i int) string {
	return filepath.Join(s.dir(), "overlay", strconv.Itoa(i))
}

func (s *slot) layers(i int) string {
	return filepath.Join(filepath.Base(slotRecordsDir), s.rec.Run+".overlay", strconv.Itoa(i))
}

// placeOverlays mounts each layer that is not mounted yet.
func (s *slot) placeOverlays() error {
	for i, dir := range s.rec.Overlay {
		target := s.overlay(i)
		mounted, err := isMountPoint(target)
		if err != nil {
			return err
		}
		if mounted {
			continue
		}
		lower, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("layered directory %s: %w", dir, err)
		}
		var st unix.Stat_t
		if err = unix.Fstat(lower, &st); err == nil {
			err = os.MkdirAll(target, 0o755)
		}
		if err == nil {
			err = overlayAt(lower, &st, s.layers(i), target)
		}
		_ = unix.Close(lower)
		if err != nil {
			return fmt.Errorf("layer over %s: %w", dir, err)
		}
	}
	return nil
}

// through is where PID 1 binds the i-th file of the slot's record's Through
// for the slot's processes to take.
func (s *slot) through(i int) string {
	return filepath.Join(s.dir(), "through", strconv.Itoa(i))
}

// checkSlot refuses a record that names, as a file its slot writes through,
// anything but a regular file the VM has, reached by no link.
func checkSlot(rec slotRecord) error {
	for _, path := range rec.Through {
		fd, err := openThrough(rec, path)
		if err != nil {
			return err
		}
		_ = unix.Close(fd)
	}
	return nil
}

// openThrough opens the file at path, which the record says lies beneath a
// layered directory, without reading or writing it. It follows no link
// beneath that directory, so a path a process of the VM made cannot lead
// out of it, and refuses whatever is no regular file.
func openThrough(rec slotRecord, path string) (int, error) {
	i := slices.IndexFunc(rec.Overlay, func(o string) bool { return beneath(path, o) })
	dir, err := unix.Open(rec.Overlay[i], unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("%w: layered directory %s: %v", errInvalid, rec.Overlay[i], err)
	}
	defer func() { _ = unix.Close(dir) }()
	fd, err := unix.Openat2(dir, strings.TrimPrefix(path, rec.Overlay[i]+"/"), &unix.OpenHow{
		Flags: unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	})
	switch {
	case errors.Is(err, unix.ELOOP):
		return -1, fmt.Errorf("%w: %s is reached through a link", errInvalid, path)
	case err != nil:
		return -1, fmt.Errorf("%w: the VM has no file %s: %v", errInvalid, path, err)
	}
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err == nil && st.Mode&unix.S_IFMT != unix.S_IFREG {
		err = fmt.Errorf("%w: %s is no regular file", errInvalid, path)
	}
	if err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

// placeThrough binds each file the slot writes through, as openThrough
// opened it, where the slot's processes take it: what they get is the file
// that was checked, whatever the path names later.
func (s *slot) placeThrough() error {
	for i, path := range s.rec.Through {
		target := s.through(i)
		mounted, err := isMountPoint(target)
		if err != nil {
			return err
		}
		if mounted {
			continue
		}
		fd, err := openThrough(s.rec, path)
		if err != nil {
			return err
		}
		if err = ensureTarget(target, false); err == nil {
			err = unix.Mount("/proc/self/fd/"+strconv.Itoa(fd), target, "", unix.MS_BIND, "")
		}
		_ = unix.Close(fd)
		if err != nil {
			return fmt.Errorf("bind %s: %w", path, err)
		}
	}
	return nil
}

// seedPrivate copies each seed file of rec that its private directory does
// not have yet from what the VM shows at the file's path. private is where
// the slot's own directory for the i-th of rec.Private is. A source that is
// missing or no regular file is passed over, and nothing is written through
// a link the slot left in its directory.
func seedPrivate(rec slotRecord, private func(int) string) error {
	for _, file := range rec.Seed {
		i := slices.IndexFunc(rec.Private, func(p string) bool { return beneath(file, p) })
		rel := strings.TrimPrefix(file, rec.Private[i]+"/")
		own, err := os.OpenRoot(private(i))
		if err != nil {
			return err
		}
		err = seedFile(own, file, rel)
		_ = own.Close()
		if err != nil {
			return fmt.Errorf("seed %s: %w", file, err)
		}
	}
	return nil
}

func seedFile(own *os.Root, file, rel string) error {
	if _, err := own.Lstat(rel); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	fd, err := unix.Open(file, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ELOOP) {
		return nil
	}
	if err != nil {
		return err
	}
	src := os.NewFile(uintptr(fd), file)
	defer func() { _ = src.Close() }()
	if info, statErr := src.Stat(); statErr != nil || !info.Mode().IsRegular() {
		return statErr
	}
	return copySeed(own, src, rel)
}

// localSocket is where PID 1 finds the slot's socket that the slot sees at
// path.
func (t *slots) localSocket(s *slot, path string) string {
	return filepath.Join(s.dir(), "sock", strconv.Itoa(slices.Index(t.socketDirs(s.rec), filepath.Dir(path))), filepath.Base(path))
}

// listenLoopbacks listens on each of the slot's loopback ports inside its
// holder's network namespace and relays every connection to the slot's own
// socket the port names.
func (t *slots) listenLoopbacks(s *slot) error {
	for _, l := range s.rec.Loopbacks {
		listener, err := listenIn(s.holder.pid, l.Port)
		if err != nil {
			s.closeLoopbacks()
			return fmt.Errorf("loopback %d: %w", l.Port, err)
		}
		s.loopbacks = append(s.loopbacks, listener)
		go serveLoopback(listener, t.localSocket(s, l.Path))
	}
	return nil
}

func (s *slot) closeLoopbacks() {
	for _, l := range s.loopbacks {
		_ = l.Close()
	}
	s.loopbacks = nil
}

// listenIn listens on 127.0.0.1:port in the network namespace of process
// pid. The socket stays in that namespace; the thread that made it returns
// to its own, or ends with the goroutine when it cannot.
func listenIn(pid int, port uint16) (net.Listener, error) {
	type listened struct {
		listener net.Listener
		err      error
	}
	done := make(chan listened, 1)
	go func() {
		runtime.LockOSThread()
		own, err := unix.Open("/proc/thread-self/ns/net", unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			runtime.UnlockOSThread()
			done <- listened{err: err}
			return
		}
		defer func() { _ = unix.Close(own) }()
		theirs, err := unix.Open(fmt.Sprintf("/proc/%d/ns/net", pid), unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			runtime.UnlockOSThread()
			done <- listened{err: err}
			return
		}
		defer func() { _ = unix.Close(theirs) }()
		var listener net.Listener
		if err = unix.Setns(theirs, unix.CLONE_NEWNET); err == nil {
			listener, err = net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
			if unix.Setns(own, unix.CLONE_NEWNET) == nil {
				runtime.UnlockOSThread()
			}
		} else {
			runtime.UnlockOSThread()
		}
		done <- listened{listener, err}
	}()
	got := <-done
	return got.listener, got.err
}

// boundAgain are the VM's mounts beneath the slot's layered directories,
// each bound again read-only: a layer shows its directory's own files, not
// what is mounted beneath it. A mount that binds already cover, or that
// lies beneath one of them that is no layer, such as a private directory or
// a tree, stays out, as does the guest's own.
func boundAgain(binds []viewBind, layered []string, mounts map[string]bool) []viewBind {
	var again []viewBind
	for _, point := range slices.Sorted(maps.Keys(mounts)) {
		if beneath(point, privateDir) || beneath(point, slotTreesDir) {
			continue
		}
		cover := ""
		for _, b := range binds {
			if beneath(point, b.Target) && len(b.Target) > len(cover) {
				cover = b.Target
			}
		}
		if cover != point && slices.Contains(layered, cover) {
			again = append(again, viewBind{Source: point, Target: point, ReadOnly: true})
		}
	}
	return again
}

// shallowFirst orders binds so that one beneath another comes after it.
func shallowFirst(binds []viewBind) {
	slices.SortStableFunc(binds, func(a, b viewBind) int {
		return strings.Count(a.Target, "/") - strings.Count(b.Target, "/")
	})
}
