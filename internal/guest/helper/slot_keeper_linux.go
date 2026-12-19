package helper

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
)

// A slot's root directories (engineering/vm-guest.md#one-helper) are where
// a process it runs as root, such as an agent keeper, listens: the slot's
// user can neither enter nor replace one, and PID 1 dials a socket in one
// by the directory it keeps for the slot.
const maxRootPrivate = 4

// rootPrivate is the slot's own directory for the i-th of its record's
// RootPrivate.
func (s *slot) rootPrivate(i int) string {
	return filepath.Join(slotRecordsDir, s.rec.Run+".root", strconv.Itoa(i))
}

// slotShared are the directories every slot gets its own of in its view,
// which no directory a start names may cover: a bind over one would hide
// the slot's own from it.
var slotShared = []string{"/tmp", "/dev/shm"}

// recordRoot checks the root directories a start request names against the
// rest of rec and adds them. Each is a directory directly beneath /run,
// where nothing of the VM is the slot's to write, and overlaps no other
// directory the slot gets one of its own over.
func (t *slots) recordRoot(rec *slotRecord, req *guestpb.StartHelperRequest) error {
	taken := slices.Concat(rec.Private, rec.Overlay, t.socketDirs(*rec), slotShared,
		[]string{coordtransport.CloudfieldMountDir, privateDir, slotTreesDir, dockerSocket})
	for _, m := range t.checkouts {
		taken = append(taken, m.Target)
	}
	for _, dir := range req.GetRootPrivate() {
		switch {
		case !viewPath(dir) || filepath.Dir(dir) != "/run" || len(rec.RootPrivate) == maxRootPrivate:
			return fmt.Errorf("%w: root directory %q is no directory directly beneath /run", errInvalid, dir)
		case slices.ContainsFunc(taken, overlaps(dir)) || slices.ContainsFunc(rec.RootPrivate, overlaps(dir)):
			return fmt.Errorf("%w: root directory %q holds or lies in another directory of the helper", errInvalid, dir)
		}
		rec.RootPrivate = append(rec.RootPrivate, dir)
	}
	return nil
}

// overlaps reports whether a directory is dir, holds it or lies in it.
func overlaps(dir string) func(string) bool {
	return func(o string) bool { return beneath(dir, o) || beneath(o, dir) }
}

// checkCovered refuses a private or layered directory that is, holds or
// lies in one of the slot's root directories or of shared, its /tmp and
// /dev/shm in the VM: the bind of one would hide the other. It compares
// the directories the VM has once their links are followed, so a link such
// as /var/run cannot name a root directory by another path.
func checkCovered(rec slotRecord, shared []string) error {
	others := slices.Concat(shared, rec.RootPrivate)
	for _, dir := range slices.Concat(rec.Private, rec.Overlay) {
		at := resolved(dir)
		for _, other := range others {
			if overlaps(at)(resolved(other)) {
				return fmt.Errorf("%w: %q is, holds or lies in the helper's own %s", errInvalid, dir, other)
			}
		}
	}
	return nil
}

// resolved is dir with each link on its way followed, the part the VM
// lacks as named.
func resolved(dir string) string {
	if at, err := filepath.EvalSymlinks(dir); err == nil {
		return at
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return dir
	}
	return filepath.Join(resolved(parent), filepath.Base(dir))
}

// checkPlaced refuses a record whose private, layered or root directories
// the VM now has where the slot cannot be given them: a start checks it
// before it records the slot, and every placement before it changes
// anything.
func checkPlaced(rec slotRecord) error {
	return errors.Join(checkCovered(rec, slotShared), checkRoot(rec))
}

// checkRoot refuses a root directory the VM has as anything but a
// directory, a link to one too.
func checkRoot(rec slotRecord) error {
	for _, dir := range rec.RootPrivate {
		if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
			return fmt.Errorf("%w: root directory %q: the VM has it as %v", errInvalid, dir, info.Mode().Type())
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// placeRoot makes the slot's root directories, root's with mode 0700. A
// placement after a boot checks each again, as a record holds it.
func (s *slot) placeRoot() error {
	for i, dir := range s.rec.RootPrivate {
		if filepath.Dir(dir) != "/run" {
			return fmt.Errorf("%w: root directory %q is not directly beneath /run", errInvalid, dir)
		}
		if err := ensureRootDir("/run", filepath.Base(dir)); err != nil {
			return err
		}
		if err := ownRootDir(s.rootPrivate(i), 0, 0); err != nil {
			return err
		}
	}
	return nil
}

// ownRootDir makes the slot's own directory own and its parent, owned by
// uid and gid with mode 0700, or gives what an earlier placement left that
// owner and mode again.
func ownRootDir(own string, uid, gid int) error {
	for _, path := range []string{filepath.Dir(own), own} {
		err := os.MkdirAll(path, 0o700)
		if err == nil {
			err = os.Chown(path, uid, gid)
		}
		if err == nil {
			err = os.Chmod(path, 0o700)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ensureRootDir makes name in the directory parent, root's with mode 0700,
// when parent lacks it: a slot's process would make it 0755, and an agent
// keeper of the session refuses a socket root others can enter. A directory
// parent has keeps its owner and mode, which a keeper of the session may
// have set. It follows a link neither to parent nor at name.
func ensureRootDir(parent, name string) error {
	fd, err := unix.Open(parent, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", parent, err)
	}
	defer func() { _ = unix.Close(fd) }()
	if err = unix.Mkdirat(fd, name, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
		return fmt.Errorf("root directory %s/%s: %w", parent, name, err)
	}
	var st unix.Stat_t
	if err = unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fmt.Errorf("%w: root directory %s/%s: the VM has no such directory: %v", errInvalid, parent, name, err)
	}
	return nil
}

// dialDir is the directory PID 1 keeps for dir of the slot's view, one of
// its root directories or its /tmp.
func (s *slot) dialDir(dir string) string {
	if dir == "/tmp" {
		return s.tmp()
	}
	return s.rootPrivate(slices.Index(s.rec.RootPrivate, dir))
}

// connectHelper dials the socket at path as the slot ref names sees it.
// The path lies inside one of the slot's root directories, where its agent
// keeper listens, or inside its /tmp, where a managed command's supervisor
// does as the slot's user. PID 1 resolves the rest beneath the directory it
// keeps for the slot, following no link, and enters none of the slot's
// mount namespaces, so nothing a process of the slot mounts in its own
// changes what is dialled. The last check of the call's context is the one
// under connMu, right before the call records the connection: a call whose
// context ended by then answers the context's error and leaves no
// connection, and one past it succeeds even if its caller no longer waits.
func (t *slots) connectHelper(ctx context.Context, ref *guestpb.HelperRef, id, path string) error {
	s, err := t.held(ref)
	if err != nil {
		if errors.Is(err, errUnknown) {
			// NOT_FOUND from Connect is a socket nobody listens on.
			err = fmt.Errorf("%w: %v", errStale, err)
		}
		return err
	}
	s.op.RLock()
	defer s.op.RUnlock()
	if err = ctx.Err(); err != nil {
		return err
	}
	if s.gone || s.state == slotRemoving {
		return fmt.Errorf("%w: helper %s was removed", errStale, s.rec.Run)
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return fmt.Errorf("%w: socket path %q", errInvalid, path)
	}
	base := "/tmp"
	if i := slices.IndexFunc(s.rec.RootPrivate, func(dir string) bool { return path != dir && beneath(path, dir) }); i >= 0 {
		base = s.rec.RootPrivate[i]
	} else if path == base || !beneath(path, base) {
		return fmt.Errorf("%w: %q is in no root directory of helper %s and not in its /tmp", errInvalid, path, s.rec.Run)
	}
	fd, err := openBeneath(t.system.dialDir(s, base), strings.TrimPrefix(path, base+"/"))
	if err != nil {
		return cmp.Or(ctx.Err(), fmt.Errorf("socket %s of helper %s: %w", path, s.rec.Run, err))
	}
	defer func() { _ = unix.Close(fd) }()
	p, err := t.procs.connect(ctx, id, path, "/proc/self/fd/"+strconv.Itoa(fd))
	if err != nil {
		return cmp.Or(ctx.Err(), err)
	}
	s.connMu.Lock()
	s.conns = slices.DeleteFunc(s.conns, (*process).exited)
	if err = ctx.Err(); err != nil {
		s.connMu.Unlock()
		p.hangUp()
		<-p.done
		t.procs.forget(p)
		return err
	}
	s.conns = append(s.conns, p)
	s.connMu.Unlock()
	return nil
}

// hangUp ends every connection ConnectHelper made to the slot's sockets.
// The slot's processes end with its removal, but a connection whose reader
// is gone waits for room in its stream and would never see that.
func (s *slot) hangUp() {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	for _, p := range s.conns {
		p.hangUp()
	}
	s.conns = nil
}

// openBeneath opens rel beneath dir as a path only, refusing a link in any
// component and anything that would leave dir.
func openBeneath(dir, rel string) (int, error) {
	dirFD, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	defer func() { _ = unix.Close(dirFD) }()
	fd, err := unix.Openat2(dirFD, rel, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_NO_XDEV,
	})
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EXDEV) {
		return -1, fmt.Errorf("%w: the path holds a link or leaves its directory: %w", errInvalid, err)
	}
	return fd, err
}
