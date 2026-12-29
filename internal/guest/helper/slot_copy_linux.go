package helper

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
)

// A slot's conversations (engineering/vm-guest.md#helpers) are directories
// of a layered one that its agent keeps its conversations in. The slot
// writes them in its layer; once it is quiesced PID 1 copies their files
// into the VM's own directory, where the session and the home's other
// readers find them.
const (
	maxConversations = 16
	// maxCopied bounds the entries one copy reads from a slot's layer, and
	// maxCopiedBytes what their paths and the reasons of those refused come
	// to, so that what a copy did always fits one reply
	// (guest.maxReply).
	maxCopied      = 4096
	maxCopiedBytes = 900 << 10
	copiedRoom     = 64
	copyBatch      = 256
)

// copiedMark is what the guest keeps of a slot's copies: the files it put
// in the VM's directories and the quiesce the last whole copy was made in. Dropped is a copy that
// left something behind because its caller said to.
type copiedMark struct {
	Quiesces uint64                `json:"quiesces,omitempty"`
	Dropped  bool                  `json:"dropped,omitempty"`
	Files    map[string]copiedFile `json:"files,omitempty"`
}

// copiedFile is a file a copy put in a VM's directory: the layer's file it
// was copied from, by its size and times, and the SHA-256 of what it held.
// A process can set a file's modification time back, not its change time.
// The content is what tells the copy's file from one that took its place:
// the home's file service numbers its files anew after a boot, and a file
// can be given another's times.
type copiedFile struct {
	Size        int64  `json:"size"`
	ModNanos    int64  `json:"mod_nanos"`
	ChangeNanos int64  `json:"change_nanos"`
	Sum         string `json:"sum"`
}

// from reports whether f was copied from the layer's file st describes.
func (f copiedFile) from(st *unix.Stat_t) bool {
	return f.Size == st.Size && f.ModNanos == st.Mtim.Nano() && f.ChangeNanos == st.Ctim.Nano()
}

// copyIntent is what a copy writes down, and syncs, before anything of a
// file reaches the VM's directory: the file's path there, the name beside
// it that the copy writes first, and the file it is about to be. A second
// line with Published set says the file reached its place by a link, or is
// about to by a rename over the slot's earlier copy.
type copyIntent struct {
	Path      string     `json:"path"`
	Temp      string     `json:"temp"`
	File      copiedFile `json:"file"`
	Published bool       `json:"published,omitempty"`
}

// removeBeside removes the file a copy wrote beside a place it then linked.
var removeBeside = unix.Unlinkat

func copiedPath(dir, run string) string { return filepath.Join(dir, run+".copied") }

// copyingPath holds the intents of a slot's copy from its first until the
// copied marker lists what it did.
func copyingPath(dir, run string) string { return filepath.Join(dir, run+".copying") }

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
	ctx         context.Context
	rec         slotRecord
	uid, gid    int
	mark        *copiedMark
	intents     *os.File
	out         copied
	seen, bytes int
}

func (c *homeCopy) refuse(path, reason string) {
	c.out.Refused = append(c.out.Refused, refusedFile{Path: path, Reason: reason})
}

// count takes an entry at path into what the copy may read and reply.
func (c *homeCopy) count(path string) error {
	if c.bytes += len(path) + copiedRoom; c.bytes > maxCopiedBytes {
		return fmt.Errorf("%w: the names in the helper's conversation directories are longer than a reply holds", errInvalid)
	}
	return nil
}

// copyUntil is io.Copy that stops once ctx ended.
func copyUntil(ctx context.Context, to io.Writer, from io.Reader) error {
	buf := make([]byte, 256<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := from.Read(buf)
		if n > 0 {
			if _, writeErr := to.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func contentSum(ctx context.Context, from io.Reader) (string, error) {
	sum := sha256.New()
	err := copyUntil(ctx, sum, from)
	return hex.EncodeToString(sum.Sum(nil)), err
}

// holds reports whether name in the directory dir is a regular file with
// the content of want, reached by no link.
func (c *homeCopy) holds(dir int, name string, want copiedFile) (bool, error) {
	fd, err := openIn(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK)
	if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENXIO) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size != want.Size {
		_ = unix.Close(fd)
		return false, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { _ = f.Close() }()
	sum, err := contentSum(c.ctx, f)
	return err == nil && sum == want.Sum, err
}

// settle ends what a copy that stopped left: it removes the files that
// copy wrote beside their places, and takes a place as the slot's when
// that copy put its file there. Content alone does not say so: the VM can
// write the same bytes to a place the copy never reached.
func (c *homeCopy) settle(intents string) error {
	data, err := os.ReadFile(intents)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var left []copyIntent
	published := map[string]bool{}
	for line := range bytes.Lines(data) {
		var in copyIntent
		// Nothing of a file reached the VM before its line was whole.
		if json.Unmarshal(line, &in) != nil {
			continue
		}
		if in.Published {
			published[in.Temp] = true
		} else {
			left = append(left, in)
		}
	}
	for _, in := range left {
		if err = c.settleFile(in, published[in.Temp]); err != nil {
			return fmt.Errorf("%s: %w", in.Path, err)
		}
	}
	return nil
}

func (c *homeCopy) settleFile(in copyIntent, published bool) error {
	i := slices.IndexFunc(c.rec.Overlay, func(o string) bool { return beneath(in.Path, o) })
	if i < 0 {
		return nil
	}
	home, err := unix.Open(c.rec.Overlay[i], unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(home) }()
	dir, err := openIn(home, strings.TrimPrefix(filepath.Dir(in.Path), c.rec.Overlay[i]+"/"), unix.O_PATH|unix.O_DIRECTORY)
	if errors.Is(err, unix.ENOENT) || notADirectory(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(dir) }()
	name := filepath.Base(in.Path)
	// linked is a place that is the file the copy wrote beside it.
	linked := false
	var beside, place unix.Stat_t
	if err = unix.Fstatat(dir, in.Temp, &beside, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		if err = unix.Fstatat(dir, name, &place, unix.AT_SYMLINK_NOFOLLOW); err == nil {
			linked = beside.Mode&unix.S_IFMT == unix.S_IFREG && beside.Dev == place.Dev && beside.Ino == place.Ino
		} else if !errors.Is(err, unix.ENOENT) {
			return err
		}
		err = unix.Unlinkat(dir, in.Temp, 0)
	}
	if err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	held := linked
	if !held && published {
		if held, err = c.holds(dir, name, in.File); err != nil {
			return err
		}
	}
	if held {
		c.mark.Files[in.Path] = in.File
	}
	return nil
}

// intend writes in down before the copy acts on it, on a line of its own
// whatever the last write left.
func (c *homeCopy) intend(in copyIntent) error {
	line, err := json.Marshal(in)
	if err == nil {
		_, err = c.intents.Write(append(append([]byte{'\n'}, line...), '\n'))
	}
	if err == nil {
		err = c.intents.Sync()
	}
	return err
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
		switch err = unix.Mkdirat(parent, d.name, d.mode); {
		case err == nil:
			// Owner and mode go to the directory that was opened, not to
			// what its name leads to by then.
			if fd, err = openIn(parent, d.name, unix.O_RDONLY|unix.O_DIRECTORY); err == nil {
				if err = errors.Join(unix.Fchown(fd, c.uid, c.gid), unix.Fchmod(fd, d.mode)); err != nil {
					_ = unix.Close(fd)
				}
			}
		case errors.Is(err, unix.EEXIST):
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
// none, or where it still has the one mark lists as this slot's from an
// earlier copy; mark then lists it. The file intents holds what the copy is
// about to do, for the next one to settle should this one stop.
func copyConversations(ctx context.Context, rec slotRecord, upper func(int) string, mark *copiedMark, intents string) (copied, error) {
	c := &homeCopy{ctx: ctx, rec: rec, mark: mark}
	if err := c.settle(intents); err != nil {
		return c.out, err
	}
	var err error
	if c.intents, err = os.OpenFile(intents, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); err != nil {
		return c.out, err
	}
	defer func() { _ = c.intents.Close() }()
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
	if err := c.count(dir); err != nil {
		return err
	}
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
// into to. It reads no more names at a time than the copy may still take.
func (c *homeCopy) walk(from *os.File, to *homeDir) error {
	defer func() { _ = from.Close() }()
	for {
		names, err := from.Readdirnames(min(copyBatch, maxCopied-c.seen+1))
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		for _, name := range names {
			if err = c.entry(int(from.Fd()), name, to); err != nil {
				return err
			}
		}
	}
}

// entry copies name of the layer's directory src into to.
func (c *homeCopy) entry(src int, name string, to *homeDir) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if c.seen++; c.seen > maxCopied {
		return fmt.Errorf("%w: the helper's conversation directories hold more than %d entries", errInvalid, maxCopied)
	}
	if !utf8.ValidString(name) {
		// A reply holds no such name, and neither does a path the copy
		// names in one.
		quoted := fmt.Sprintf("%s/%q", to.path, name)
		c.refuse(quoted, "a name that is not UTF-8 in the helper's layer")
		return c.count(quoted)
	}
	at := filepath.Join(to.path, name)
	if err := c.count(at); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Fstatat(src, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Errorf("%s in the helper's layer: %w", at, err)
	}
	kind := st.Mode & unix.S_IFMT
	// The copy takes only what the home's owner owns; a hard link in the
	// layer can name a file of any owner.
	if (kind == unix.S_IFDIR || kind == unix.S_IFREG) && int(st.Uid) != c.uid {
		c.refuse(at, "not the helper's file")
		return nil
	}
	switch kind {
	case unix.S_IFDIR:
		sub, err := openIn(src, name, unix.O_RDONLY|unix.O_DIRECTORY)
		if err != nil {
			return fmt.Errorf("%s in the helper's layer: %w", at, err)
		}
		child := &homeDir{parent: to, name: name, path: at, mode: st.Mode & 0o777}
		defer child.close()
		return c.walk(os.NewFile(uintptr(sub), at), child)
	case unix.S_IFREG:
		return c.file(src, name, to, at, &st)
	case unix.S_IFLNK:
		c.refuse(at, "a link in the helper's layer")
	default:
		// An overlay marks a file its layer removed with a device 0.
		if st.Mode&unix.S_IFMT != unix.S_IFCHR || st.Rdev != 0 {
			c.refuse(at, "no regular file in the helper's layer")
		}
	}
	return nil
}

// file copies the layer's regular file name of the directory src to the
// same name in to. It replaces nothing but the file an earlier copy of the
// slot's put there, as long as the place still holds that file's content.
// It writes a file of a name of its own beside the place first, then links
// it there, which fails when the VM got a file there meanwhile, or renames
// it over the slot's earlier copy. It removes no file it did not make: the
// name beside the place has a part nobody else knows, and the intent names
// it before the file exists.
func (c *homeCopy) file(src int, name string, to *homeDir, at string, st *unix.Stat_t) error {
	dir, ok, err := to.open(c)
	if err != nil || !ok {
		return err
	}
	earlier, ours := c.mark.Files[at]
	var have unix.Stat_t
	err = unix.Fstatat(dir, name, &have, unix.AT_SYMLINK_NOFOLLOW)
	exists := err == nil
	switch {
	case err != nil && !errors.Is(err, unix.ENOENT):
		return fmt.Errorf("%s: %w", at, err)
	case exists && have.Mode&unix.S_IFMT != unix.S_IFREG:
		c.refuse(at, "no regular file in the VM")
		return nil
	case exists && ours:
		if ours, err = c.holds(dir, name, earlier); err != nil {
			return fmt.Errorf("%s: %w", at, err)
		}
		if !ours {
			delete(c.mark.Files, at)
		}
	}
	switch {
	case exists && !ours:
		c.out.Kept = append(c.out.Kept, at)
		return nil
	case exists && earlier.from(st):
		c.out.Copied = append(c.out.Copied, at)
		return nil
	}
	in, err := openIn(src, name, unix.O_RDONLY|unix.O_NOFOLLOW)
	if err != nil {
		return fmt.Errorf("%s in the helper's layer: %w", at, err)
	}
	from := os.NewFile(uintptr(in), at)
	defer func() { _ = from.Close() }()
	next := copiedFile{Size: st.Size, ModNanos: st.Mtim.Nano(), ChangeNanos: st.Ctim.Nano()}
	if next.Sum, err = contentSum(c.ctx, from); err == nil {
		_, err = from.Seek(0, io.SeekStart)
	}
	if err != nil {
		return fmt.Errorf("%s in the helper's layer: %w", at, err)
	}
	own := "." + name + ".helper-" + c.rec.Run + "-" + rand.Text()
	if len(own) > unix.NAME_MAX {
		c.refuse(at, "its name is too long to copy")
		return nil
	}
	if err = c.intend(copyIntent{Path: at, Temp: own, File: next}); err != nil {
		return err
	}
	out, err := unix.Openat(dir, own, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return fmt.Errorf("%s: %w", at, err)
	}
	into, written := os.NewFile(uintptr(out), at), sha256.New()
	if err = copyUntil(c.ctx, io.MultiWriter(into, written), from); err == nil && hex.EncodeToString(written.Sum(nil)) != next.Sum {
		err = errors.New("the helper's layer changed under the copy")
	}
	if err == nil {
		err = errors.Join(into.Chown(c.uid, c.gid), into.Chmod(os.FileMode(st.Mode&0o777)))
	}
	if closeErr := into.Close(); err == nil {
		err = closeErr
	}
	// taken is a place the VM got a regular file at since this copy
	// looked, and other one it got anything else at.
	taken, other := false, false
	done := copyIntent{Path: at, Temp: own, File: next, Published: true}
	switch {
	case err != nil:
	case exists:
		// The read of the layer's file gave the VM time to write the place.
		if ours, err = c.holds(dir, name, earlier); err == nil && ours {
			if err = c.intend(done); err == nil {
				err = unix.Renameat(dir, own, dir, name)
			}
		} else if taken = err == nil; taken {
			delete(c.mark.Files, at)
		}
	default:
		if err = unix.Linkat(dir, own, dir, name, 0); err == nil {
			// The place is the slot's from here, whatever follows.
			c.mark.Files[at] = next
			c.out.Copied = append(c.out.Copied, at)
			if err = c.intend(done); err == nil {
				err = removeBeside(dir, own, 0)
			}
			if err != nil {
				return fmt.Errorf("%s: %w", at, err)
			}
			return nil
		}
		if errors.Is(err, unix.EEXIST) {
			var now unix.Stat_t
			if err = unix.Fstatat(dir, name, &now, unix.AT_SYMLINK_NOFOLLOW); err == nil {
				taken = now.Mode&unix.S_IFMT == unix.S_IFREG
				other = !taken
			}
		}
	}
	if errors.Is(err, unix.EISDIR) || errors.Is(err, unix.ENOTEMPTY) {
		other, err = true, nil
	}
	if err == nil && !taken && !other {
		c.mark.Files[at] = next
		c.out.Copied = append(c.out.Copied, at)
		return nil
	}
	if unlinkErr := unix.Unlinkat(dir, own, 0); err == nil && !errors.Is(unlinkErr, unix.ENOENT) {
		err = unlinkErr
	}
	switch {
	case err != nil:
		return fmt.Errorf("%s: %w", at, err)
	case taken:
		c.out.Kept = append(c.out.Kept, at)
	default:
		c.refuse(at, "no regular file in the VM")
	}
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
	// A quiesced slot that a boot placed and could not freeze is not
	// frozen: a quiesce freezes it.
	if s.state != slotQuiesced || s.ready && !s.frozen {
		return copied{}, fmt.Errorf("%w: quiesce helper %s first", errPaused, s.rec.Run)
	}
	path, intents := copiedPath(t.records, s.rec.Run), copyingPath(t.records, s.rec.Run)
	mark, err := readCopied(path)
	if err != nil {
		return copied{}, fmt.Errorf("read %s: %w", path, err)
	}
	got, err := copyConversations(ctx, s.rec, func(i int) string { return t.system.upper(s, i) }, &mark, intents)
	failed := err != nil
	if failed {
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
	// The marker lists what the intents were for, unless the copy failed.
	if marshalErr == nil && !failed {
		if marshalErr = os.Remove(intents); errors.Is(marshalErr, fs.ErrNotExist) {
			marshalErr = nil
		}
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
