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
	"strings"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
)

// A slot's conversations (engineering/vm-guest.md#helpers) are directories
// of a layered one that its agent keeps its conversations in. The slot
// writes them in its layer; once it is quiesced PID 1 copies their files
// into the VM's own directory, where the session and the home's other
// readers find them.
const (
	maxConversations = 16
	// maxCopied bounds the entries one copy reads from a slot's layer.
	maxCopied = 4096
)

// copiedMark is what the guest keeps of a slot's copies: the files it put
// in the VM's directories, each as the layer's file it was copied from,
// and the quiesce the last whole copy was made in. Dropped is a copy that
// left something behind because its caller said to.
type copiedMark struct {
	Quiesces uint64                `json:"quiesces,omitempty"`
	Dropped  bool                  `json:"dropped,omitempty"`
	Files    map[string]copiedFile `json:"files,omitempty"`
}

type copiedFile struct {
	Size     int64 `json:"size"`
	ModNanos int64 `json:"mod_nanos"`
}

func copiedPath(dir, run string) string { return filepath.Join(dir, run+".copied") }

func readCopied(path string) (copiedMark, error) {
	mark := copiedMark{}
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &mark)
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if mark.Files == nil {
		mark.Files = map[string]copiedFile{}
	}
	return mark, err
}

// copied is what one copy did, by path in the VM: the files the VM's
// directory holds from this slot, those it holds from someone else and
// kept, and what was refused.
type copied struct {
	Copied, Kept []string
	Refused      []refusedFile
	Dropped      bool
}

type refusedFile struct{ Path, Reason string }

// openIn opens name beneath dir and follows no link on the way or at the
// end.
func openIn(dir int, name string, flags int) (int, error) {
	return unix.Openat2(dir, name, &unix.OpenHow{
		Flags: uint64(flags | unix.O_CLOEXEC), Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	})
}

func notADirectory(err error) bool {
	return errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR)
}

type homeCopy struct {
	ctx      context.Context
	rec      slotRecord
	uid, gid int
	mark     *copiedMark
	out      copied
	seen     int
}

func (c *homeCopy) refuse(path, reason string) {
	c.out.Refused = append(c.out.Refused, refusedFile{Path: path, Reason: reason})
}

// homeDir is a directory of the VM a copy writes into, opened, and made
// when missing, once a file needs it.
type homeDir struct {
	parent     *homeDir
	name, path string
	mode       uint32
	fd         int
	opened     bool
	refused    bool
}

func (d *homeDir) open(c *homeCopy) (fd int, ok bool, err error) {
	if d.opened || d.refused {
		return d.fd, d.opened, nil
	}
	parent, ok, err := d.parent.open(c)
	if err != nil || !ok {
		d.refused = true
		return -1, false, err
	}
	fd, err = openIn(parent, d.name, unix.O_PATH|unix.O_DIRECTORY)
	if errors.Is(err, unix.ENOENT) {
		if err = unix.Mkdirat(parent, d.name, d.mode); err == nil {
			err = unix.Fchownat(parent, d.name, c.uid, c.gid, unix.AT_SYMLINK_NOFOLLOW)
		}
		if err == nil || errors.Is(err, unix.EEXIST) {
			fd, err = openIn(parent, d.name, unix.O_PATH|unix.O_DIRECTORY)
		}
	}
	if notADirectory(err) {
		d.refused = true
		c.refuse(d.path, "a link or no directory in the VM")
		return -1, false, nil
	}
	if err != nil {
		return -1, false, fmt.Errorf("%s: %w", d.path, err)
	}
	d.fd, d.opened = fd, true
	return fd, true, nil
}

func (d *homeDir) close() {
	if d.opened {
		_ = unix.Close(d.fd)
	}
}

// copyConversations copies the regular files of rec's conversation
// directories from the slot's layers, upper(i) being the upper directory of
// the i-th of rec.Overlay, into the VM's own directories. It follows no
// link on either side and writes nowhere else. A file goes where the VM has
// none, or where mark lists one of this slot's from an earlier copy; mark
// then lists it.
func copyConversations(ctx context.Context, rec slotRecord, upper func(int) string, mark *copiedMark) (copied, error) {
	c := &homeCopy{ctx: ctx, rec: rec, mark: mark}
	for _, dir := range rec.Conversations {
		if err := c.conversations(dir, upper); err != nil {
			return c.out, err
		}
	}
	slices.Sort(c.out.Copied)
	slices.Sort(c.out.Kept)
	slices.SortFunc(c.out.Refused, func(a, b refusedFile) int { return strings.Compare(a.Path, b.Path) })
	return c.out, nil
}

func (c *homeCopy) conversations(dir string, upper func(int) string) error {
	i := slices.IndexFunc(c.rec.Overlay, func(o string) bool { return beneath(dir, o) })
	rel := strings.TrimPrefix(dir, c.rec.Overlay[i]+"/")
	layer, err := unix.Open(upper(i), unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("the helper's layer over %s: %w", c.rec.Overlay[i], err)
	}
	src, err := openIn(layer, rel, unix.O_RDONLY|unix.O_DIRECTORY)
	_ = unix.Close(layer)
	switch {
	case errors.Is(err, unix.ENOENT):
		return nil
	case notADirectory(err):
		c.refuse(dir, "a link or no directory in the helper's layer")
		return nil
	case err != nil:
		return fmt.Errorf("%s in the helper's layer: %w", dir, err)
	}
	from := os.NewFile(uintptr(src), dir)
	home, err := unix.Open(c.rec.Overlay[i], unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		_ = from.Close()
		return fmt.Errorf("%s: %w", c.rec.Overlay[i], err)
	}
	chain := []*homeDir{{path: c.rec.Overlay[i], fd: home, opened: true}}
	defer func() {
		for _, d := range chain {
			d.close()
		}
	}()
	var owner unix.Stat_t
	if err = unix.Fstat(home, &owner); err != nil {
		_ = from.Close()
		return err
	}
	c.uid, c.gid = int(owner.Uid), int(owner.Gid)
	for _, name := range strings.Split(rel, "/") {
		parent := chain[len(chain)-1]
		chain = append(chain, &homeDir{parent: parent, name: name, path: filepath.Join(parent.path, name), mode: 0o700})
	}
	return c.walk(from, chain[len(chain)-1])
}

// walk copies the files of the layer's directory from, which it closes,
// into to.
func (c *homeCopy) walk(from *os.File, to *homeDir) error {
	defer func() { _ = from.Close() }()
	names, err := from.Readdirnames(-1)
	if err != nil {
		return err
	}
	src := int(from.Fd())
	for _, name := range names {
		if err = c.ctx.Err(); err != nil {
			return err
		}
		if c.seen++; c.seen > maxCopied {
			return fmt.Errorf("%w: the helper's conversation directories hold more than %d entries", errInvalid, maxCopied)
		}
		at := filepath.Join(to.path, name)
		var st unix.Stat_t
		if err = unix.Fstatat(src, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return fmt.Errorf("%s in the helper's layer: %w", at, err)
		}
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFDIR:
			sub, openErr := openIn(src, name, unix.O_RDONLY|unix.O_DIRECTORY)
			if openErr != nil {
				return fmt.Errorf("%s in the helper's layer: %w", at, openErr)
			}
			child := &homeDir{parent: to, name: name, path: at, mode: st.Mode & 0o777}
			err = c.walk(os.NewFile(uintptr(sub), at), child)
			child.close()
		case unix.S_IFREG:
			err = c.file(src, name, to, at, &st)
		case unix.S_IFLNK:
			c.refuse(at, "a link in the helper's layer")
		default:
			// An overlay marks a file its layer removed with a device 0.
			if st.Mode&unix.S_IFMT != unix.S_IFCHR || st.Rdev != 0 {
				c.refuse(at, "no regular file in the helper's layer")
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// file copies the layer's regular file name of the directory src to the
// same name in to. It writes a file of the slot's own name beside the
// place first, then links it there, which fails when the VM got a file
// there meanwhile, or renames it over the slot's earlier copy.
func (c *homeCopy) file(src int, name string, to *homeDir, at string, st *unix.Stat_t) error {
	dir, ok, err := to.open(c)
	if err != nil || !ok {
		return err
	}
	stamp := copiedFile{Size: st.Size, ModNanos: st.Mtim.Nano()}
	earlier, ours := c.mark.Files[at]
	var have unix.Stat_t
	err = unix.Fstatat(dir, name, &have, unix.AT_SYMLINK_NOFOLLOW)
	exists := err == nil
	switch {
	case err != nil && !errors.Is(err, unix.ENOENT):
		return fmt.Errorf("%s: %w", at, err)
	case exists && !ours:
		c.out.Kept = append(c.out.Kept, at)
		return nil
	case exists && earlier == stamp && have.Mode&unix.S_IFMT == unix.S_IFREG:
		c.out.Copied = append(c.out.Copied, at)
		return nil
	}
	own := "." + name + ".helper-" + c.rec.Run + "-" + c.rec.Incarnation
	if len(own) > unix.NAME_MAX {
		c.refuse(at, "its name is too long to copy")
		return nil
	}
	in, err := openIn(src, name, unix.O_RDONLY|unix.O_NOFOLLOW)
	if err != nil {
		return fmt.Errorf("%s in the helper's layer: %w", at, err)
	}
	from := os.NewFile(uintptr(in), at)
	defer func() { _ = from.Close() }()
	_ = unix.Unlinkat(dir, own, 0)
	out, err := unix.Openat(dir, own, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return fmt.Errorf("%s: %w", at, err)
	}
	into := os.NewFile(uintptr(out), at)
	if _, err = io.Copy(into, from); err == nil {
		err = errors.Join(into.Chown(c.uid, c.gid), into.Chmod(os.FileMode(st.Mode&0o777)))
	}
	if closeErr := into.Close(); err == nil {
		err = closeErr
	}
	// taken is a place the VM got a file at since this copy looked.
	taken := false
	if err == nil {
		if exists {
			err = unix.Renameat(dir, own, dir, name)
		} else {
			err = unix.Linkat(dir, own, dir, name, 0)
			if taken = errors.Is(err, unix.EEXIST); err == nil || taken {
				err = unix.Unlinkat(dir, own, 0)
			}
		}
	}
	switch {
	case err == nil && taken:
		c.out.Kept = append(c.out.Kept, at)
		return nil
	case errors.Is(err, unix.EISDIR) || errors.Is(err, unix.ENOTEMPTY):
		_ = unix.Unlinkat(dir, own, 0)
		c.refuse(at, "the VM holds a directory there")
		return nil
	case err != nil:
		_ = unix.Unlinkat(dir, own, 0)
		return fmt.Errorf("%s: %w", at, err)
	}
	c.mark.Files[at] = stamp
	c.out.Copied = append(c.out.Copied, at)
	return nil
}

// copyHome copies a quiesced slot's conversations into the VM's
// directories. A copy that refused something, or failed, does not stand
// for the quiesce unless discard says to leave that behind.
func (t *slots) copyHome(ctx context.Context, ref *guestpb.HelperRef, discard bool) (copied, error) {
	s, err := t.lock(ref)
	if err != nil {
		return copied{}, err
	}
	defer s.op.Unlock()
	if s.state != slotQuiesced {
		return copied{}, fmt.Errorf("%w: quiesce helper %s first", errPaused, s.rec.Run)
	}
	path := copiedPath(t.records, s.rec.Run)
	mark, err := readCopied(path)
	if err != nil {
		return copied{}, fmt.Errorf("read %s: %w", path, err)
	}
	got, err := copyConversations(ctx, s.rec, func(i int) string { return t.system.upper(s, i) }, &mark)
	if err != nil {
		if !discard {
			err = fmt.Errorf("copy the conversations of helper %s: %w", s.rec.Run, err)
		} else {
			got.Refused, err = append(got.Refused, refusedFile{Path: s.rec.Run, Reason: err.Error()}), nil
		}
	}
	whole := err == nil && len(got.Refused) == 0
	if whole || discard {
		mark.Quiesces, mark.Dropped = s.quiesces, !whole
		got.Dropped = !whole
	}
	data, marshalErr := json.Marshal(mark)
	if marshalErr == nil {
		marshalErr = replaceAtomically(path, data)
	}
	return got, errors.Join(err, marshalErr)
}

func (s *service) CopyHelperHome(ctx context.Context, req *guestpb.CopyHelperHomeRequest) (*guestpb.CopyHelperHomeReply, error) {
	t, err := s.helperCall()
	var got copied
	if err == nil {
		got, err = t.copyHome(ctx, req.GetHelper(), req.GetDiscard())
	}
	if err != nil {
		return nil, rpcError(err)
	}
	reply := &guestpb.CopyHelperHomeReply{Copied: got.Copied, Kept: got.Kept, Dropped: got.Dropped}
	for _, r := range got.Refused {
		reply.Refused = append(reply.Refused, &guestpb.HelperRefusedFile{Path: r.Path, Reason: r.Reason})
	}
	return reply, nil
}
