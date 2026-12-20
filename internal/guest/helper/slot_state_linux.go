package helper

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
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
	maxShown     = 8
	// wholeFiles has a layer hold all of every file it holds anything of,
	// and each under the name the slot sees: the copy of a slot's
	// conversations reads the layer's files, not the slot's view.
	wholeFiles = ",metacopy=off,redirect_dir=off"
)

// slotShown is a directory of a slot's layer, Dir, that the slot also finds
// at At, directly beneath one of its private directories: its agent writes
// there what a copy takes from the layer at Dir.
type slotShown struct {
	Dir string `json:"dir"`
	At  string `json:"at"`
}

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
	for _, sh := range req.GetShown() {
		dir, at := sh.GetDir(), sh.GetAt()
		switch {
		case !viewPath(dir) || len(rec.Shown) == maxShown || !slices.ContainsFunc(rec.Overlay, func(o string) bool { return dir != o && beneath(dir, o) }):
			return fmt.Errorf("%w: shown directory %q is beneath no layered directory of the helper", errInvalid, dir)
		case slices.ContainsFunc(rec.Private, func(p string) bool { return beneath(dir, p) || beneath(p, dir) }):
			return fmt.Errorf("%w: shown directory %q holds or lies in a private one", errInvalid, dir)
		// A process of the helper mounts it at this path, so the path has
		// no part beneath the private directory but its last.
		case !viewPath(at) || slices.Contains(rec.Private, at) || !slices.Contains(rec.Private, filepath.Dir(at)):
			return fmt.Errorf("%w: %q, where %q is shown, is not directly beneath a private directory of the helper", errInvalid, at, dir)
		case slices.ContainsFunc(rec.Shown, func(o slotShown) bool { return o.At == at || beneath(dir, o.Dir) || beneath(o.Dir, dir) }):
			return fmt.Errorf("%w: shown directory %q, or %q where it is shown, is named twice or lies in another", errInvalid, dir, at)
		}
		rec.Shown = append(rec.Shown, slotShown{Dir: dir, At: at})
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
			err = overlayAt(lower, &st, s.layers(i), target, wholeFiles)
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
// anything but a regular file the VM has, reached by no link, and what
// checkPlaced refuses. Tests, whose directories are in /tmp, replace it.
func checkSlot(rec slotRecord) error {
	if err := checkPlaced(rec); err != nil {
		return err
	}
	for _, path := range rec.Through {
		fd, err := openThrough(rec, path)
		if err != nil {
			return err
		}
		_ = unix.Close(fd)
	}
	for _, sh := range rec.Shown {
		if err := checkShown(rec, sh.Dir); err != nil {
			return err
		}
	}
	return nil
}

// checkShown refuses a directory to show that the VM has as anything but a
// directory reached by no link beneath its layered directory. One the VM
// lacks the placement makes in the slot's layer.
func checkShown(rec slotRecord, dir string) error {
	i := slices.IndexFunc(rec.Overlay, func(o string) bool { return beneath(dir, o) })
	root, err := unix.Open(rec.Overlay[i], unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("%w: layered directory %s: %v", errInvalid, rec.Overlay[i], err)
	}
	fd, err := openIn(root, strings.TrimPrefix(dir, rec.Overlay[i]+"/"), unix.O_PATH|unix.O_DIRECTORY)
	_ = unix.Close(root)
	switch {
	case err == nil:
		_ = unix.Close(fd)
	case notADirectory(err):
		return fmt.Errorf("%w: %s is reached through a link or is no directory", errInvalid, dir)
	case !errors.Is(err, unix.ENOENT):
		return err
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

// shown is where PID 1 binds the i-th directory of the slot's record's Shown
// for the slot's processes to take.
func (s *slot) shown(i int) string {
	return filepath.Join(s.dir(), "shown", strconv.Itoa(i))
}

// ownDir opens the directory rel beneath root and follows no link on the
// way or at the end. A part that is missing it makes, with root's owner and
// the mode a copy gives a conversation directory it makes.
func ownDir(root, rel string) (int, error) {
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	var owner unix.Stat_t
	if err = unix.Fstat(fd, &owner); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	for _, name := range strings.Split(rel, "/") {
		next, openErr := openIn(fd, name, unix.O_PATH|unix.O_DIRECTORY)
		if errors.Is(openErr, unix.ENOENT) {
			if openErr = unix.Mkdirat(fd, name, 0o700); openErr == nil {
				// The owner goes to the directory that was opened, not to
				// what its name leads to by then.
				if next, openErr = openIn(fd, name, unix.O_RDONLY|unix.O_DIRECTORY); openErr == nil {
					if openErr = unix.Fchown(next, int(owner.Uid), int(owner.Gid)); openErr != nil {
						_ = unix.Close(next)
					}
				}
			}
		}
		_ = unix.Close(fd)
		if notADirectory(openErr) {
			return -1, fmt.Errorf("%w: %s beneath %s is a link or no directory", errInvalid, name, root)
		}
		if openErr != nil {
			return -1, fmt.Errorf("%s beneath %s: %w", name, root, openErr)
		}
		fd = next
	}
	return fd, nil
}

// placeShown makes, in the slot's private directory, each directory the
// slot is shown something at, and binds what it is shown there, a directory
// of the slot's layer as ownDir opened it, where the slot's processes take
// it. A link the slot left at either refuses the placement.
func (s *slot) placeShown() error {
	for i, sh := range s.rec.Shown {
		at, err := ownDir(s.private(slices.Index(s.rec.Private, filepath.Dir(sh.At))), filepath.Base(sh.At))
		if err != nil {
			return fmt.Errorf("%s: %w", sh.At, err)
		}
		_ = unix.Close(at)
		target := s.shown(i)
		mounted, err := isMountPoint(target)
		if err != nil {
			return err
		}
		if mounted {
			continue
		}
		layer := slices.IndexFunc(s.rec.Overlay, func(o string) bool { return beneath(sh.Dir, o) })
		dir, err := ownDir(s.overlay(layer), strings.TrimPrefix(sh.Dir, s.rec.Overlay[layer]+"/"))
		if err != nil {
			return fmt.Errorf("%s: %w", sh.Dir, err)
		}
		if err = ensureTarget(target, true); err == nil {
			err = unix.Mount("/proc/self/fd/"+strconv.Itoa(dir), target, "", unix.MS_BIND, "")
		}
		_ = unix.Close(dir)
		if err != nil {
			return fmt.Errorf("bind %s: %w", sh.Dir, err)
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
		err = seedFile(own, private(i), file, rel)
		_ = own.Close()
		if err != nil {
			return fmt.Errorf("seed %s: %w", file, err)
		}
	}
	return nil
}

// seedFile copies file to rel beneath own, the slot's directory at dir. It
// writes beside that directory, where no process of the slot reaches.
func seedFile(own *os.Root, dir, file, rel string) error {
	if _, err := own.Lstat(rel); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	src, err := openRegular(file)
	if err != nil || src == nil {
		return err
	}
	defer func() { _ = src.Close() }()
	var st unix.Stat_t
	if err = unix.Fstat(int(src.Fd()), &st); err == nil {
		err = mkdirOwned(own, filepath.Dir(rel), int(st.Uid), int(st.Gid))
	}
	if err != nil {
		return err
	}
	return copyOnce(src, dir+".seed", func(temp string) error {
		base, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		defer func() { _ = unix.Close(base) }()
		parent, err := openIn(base, filepath.Dir(rel), unix.O_PATH|unix.O_DIRECTORY)
		if err != nil {
			return err
		}
		defer func() { _ = unix.Close(parent) }()
		return unix.Linkat(unix.AT_FDCWD, temp, parent, filepath.Base(rel), 0)
	})
}

// openRegular opens the VM's file at path to read, or returns nil when it
// is missing, a link or no regular file.
func openRegular(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ELOOP) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	src := os.NewFile(uintptr(fd), path)
	if info, statErr := src.Stat(); statErr != nil || !info.Mode().IsRegular() {
		_ = src.Close()
		return nil, statErr
	}
	return src, nil
}

// copyOnce gives a slot a copy of src, with src's owner and mode. It writes
// the whole file at temp, in a directory only the guest writes, and has
// publish link it to its name, which replaces nothing: a guest that stops
// leaves no part of a file under the name, and a name that is taken stays
// as it is.
func copyOnce(src *os.File, temp string, publish func(temp string) error) error {
	var st unix.Stat_t
	if err := unix.Fstat(int(src.Fd()), &st); err != nil {
		return err
	}
	if err := os.Remove(temp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	out, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp) }()
	if _, err = io.Copy(out, src); err == nil {
		err = errors.Join(out.Chown(int(st.Uid), int(st.Gid)), out.Chmod(os.FileMode(st.Mode&0o777)), out.Sync())
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		if err = publish(temp); errors.Is(err, fs.ErrExist) {
			err = nil
		}
	}
	return err
}

// file is the slot's own copy of the file the VM has mounted at point, on
// the data disk.
func (s *slot) file(point string) string {
	sum := sha256.Sum256([]byte(point))
	return filepath.Join(slotRecordsDir, s.rec.Run+".files", hex.EncodeToString(sum[:8]))
}

// placeFiles makes each of the slot's own files that binds name and the
// slot does not have yet.
func (s *slot) placeFiles(binds []viewBind) error {
	dir := filepath.Dir(s.file(""))
	for _, b := range binds {
		if filepath.Dir(b.Source) != dir {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := ownFile(b.Target, b.Source); err != nil {
			return fmt.Errorf("the helper's own %s: %w", b.Target, err)
		}
	}
	return nil
}

// ownFile copies the VM's file at from to to, once.
func ownFile(from, to string) error {
	if _, err := os.Lstat(to); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	src, err := openRegular(from)
	if err != nil {
		return err
	}
	if src == nil {
		return errors.New("the VM has no regular file there")
	}
	defer func() { _ = src.Close() }()
	return copyOnce(src, to+".new", func(temp string) error { return os.Link(temp, to) })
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
// each bound again: a layer shows its directory's own files, not what is
// mounted beneath it. A directory is bound read-only. A file is one the
// session's agent rewrites in place, so the slot gets a copy of its own to
// write, which own names; own returns "" for a directory, and for
// a file the slot gets no copy of. A mount that
// binds already cover, such as a file the slot writes through, or that lies
// beneath one of them that is no layer, such as a private directory or a
// tree, stays out, as does the guest's own.
func boundAgain(binds []viewBind, layered []string, mounts map[string]bool, own func(point string) string) []viewBind {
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
		if cover == point || !slices.Contains(layered, cover) {
			continue
		}
		if file := own(point); file != "" {
			again = append(again, viewBind{Source: file, Target: point})
		} else {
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
