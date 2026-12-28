package helper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
)

// layerRead sends the files of a slot's layer that match its patterns. It
// writes nothing in the VM.
type layerRead struct {
	ctx         context.Context
	patterns    [][]string
	send        func(*guestpb.HomeFileChunk) error
	uid         int
	seen, bytes int
}

func homePatterns(patterns []string) ([][]string, error) {
	if len(patterns) == 0 || len(patterns) > maxConversations {
		return nil, fmt.Errorf("%w: a read names between one and %d patterns", errInvalid, maxConversations)
	}
	out := make([][]string, 0, len(patterns))
	for _, p := range patterns {
		if !utf8.ValidString(p) || !filepath.IsLocal(p) || path.Clean(p) != p {
			return nil, fmt.Errorf("%w: %q is no clean path beneath the home", errInvalid, p)
		}
		if _, err := path.Match(p, ""); err != nil {
			return nil, fmt.Errorf("%w: pattern %q: %w", errInvalid, p, err)
		}
		out = append(out, strings.Split(p, "/"))
	}
	return out, nil
}

// wants reports whether a pattern matches rel or a directory above it, and
// whether one may match beneath rel.
func (r *layerRead) wants(rel string) (matched, above bool) {
	parts := strings.Split(rel, "/")
	for _, pattern := range r.patterns {
		n := min(len(parts), len(pattern))
		fits := true
		for i := 0; i < n && fits; i++ {
			fits, _ = path.Match(pattern[i], parts[i])
		}
		switch {
		case !fits:
		case len(parts) >= len(pattern):
			matched = true
		default:
			above = true
		}
	}
	return matched, above
}

// conversations reads what matches beneath dir, a conversation directory
// of rec, from the slot's layer over the directory it is in.
func (r *layerRead) conversations(rec slotRecord, dir string, upper func(int) string) error {
	i := slices.IndexFunc(rec.Overlay, func(o string) bool { return beneath(dir, o) })
	rel := strings.TrimPrefix(dir, rec.Overlay[i]+"/")
	if matched, above := r.wants(rel); !matched && !above {
		return nil
	}
	var owner unix.Stat_t
	if err := unix.Lstat(rec.Overlay[i], &owner); err != nil {
		return fmt.Errorf("%s: %w", rec.Overlay[i], err)
	}
	r.uid = int(owner.Uid)
	layer, err := unix.Open(upper(i), unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("the helper's layer over %s: %w", rec.Overlay[i], err)
	}
	src, err := openIn(layer, rel, unix.O_RDONLY|unix.O_DIRECTORY)
	_ = unix.Close(layer)
	switch {
	case errors.Is(err, unix.ENOENT):
		return nil
	case notADirectory(err):
		return fmt.Errorf("%w: %s is a link or no directory in the helper's layer", errInvalid, dir)
	case err != nil:
		return fmt.Errorf("%s in the helper's layer: %w", dir, err)
	}
	return r.walk(os.NewFile(uintptr(src), dir), rel)
}

// walk reads the directory from, which it closes, at rel beneath the home.
func (r *layerRead) walk(from *os.File, rel string) error {
	defer func() { _ = from.Close() }()
	for {
		names, err := from.Readdirnames(min(copyBatch, maxCopied-r.seen+1))
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		for _, name := range names {
			if err = r.entry(int(from.Fd()), name, rel+"/"+name); err != nil {
				return err
			}
		}
	}
}

func (r *layerRead) entry(dir int, name, rel string) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if r.seen++; r.seen > maxCopied {
		return fmt.Errorf("%w: the helper's conversation directories hold more than %d entries", errInvalid, maxCopied)
	}
	if !utf8.ValidString(name) {
		return fmt.Errorf("%w: a name that is not UTF-8 in the helper's layer beneath %s", errInvalid, path.Dir(rel))
	}
	matched, above := r.wants(rel)
	if !matched && !above {
		return nil
	}
	var st unix.Stat_t
	if err := unix.Fstatat(dir, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Errorf("%s in the helper's layer: %w", rel, err)
	}
	kind := st.Mode & unix.S_IFMT
	if kind != unix.S_IFDIR && (kind != unix.S_IFREG || !matched) {
		return nil
	}
	// A hard link in the layer can name a file of any owner.
	if int(st.Uid) != r.uid {
		return fmt.Errorf("%w: %s in the helper's layer is not the home's owner's", errInvalid, rel)
	}
	fd, err := openIn(dir, name, unix.O_RDONLY|unix.O_NONBLOCK)
	if err != nil {
		return fmt.Errorf("%s in the helper's layer: %w", rel, err)
	}
	file := os.NewFile(uintptr(fd), rel)
	// The entry can have been replaced since it was looked at.
	if err = unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != kind || int(st.Uid) != r.uid {
		_ = file.Close()
		return errors.Join(err, fmt.Errorf("%w: %s in the helper's layer changed while it was read", errInvalid, rel))
	}
	if kind == unix.S_IFDIR {
		return r.walk(file, rel)
	}
	defer func() { _ = file.Close() }()
	buf := make([]byte, guest.ObjectsChunk)
	chunk := &guestpb.HomeFileChunk{Path: rel}
	for {
		n, readErr := io.ReadFull(file, buf)
		if r.bytes += n; r.bytes > guest.MaxConversationBytes {
			return fmt.Errorf("%w: the conversation's files are larger than %d bytes", errInvalid, guest.MaxConversationBytes)
		}
		chunk.Data = buf[:n]
		if err = r.send(chunk); err != nil {
			return err
		}
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("%s in the helper's layer: %w", rel, readErr)
		}
		chunk = &guestpb.HomeFileChunk{}
	}
}

// readConversation sends the files of a quiesced slot's layer that match
// patterns, paths relative to the directory the layer is over.
func (t *slots) readConversation(ctx context.Context, ref *guestpb.HelperRef, patterns []string, send func(*guestpb.HomeFileChunk) error) error {
	r := &layerRead{ctx: ctx, send: send}
	var err error
	if r.patterns, err = homePatterns(patterns); err != nil {
		return err
	}
	s, err := t.lock(ref)
	if err != nil {
		return err
	}
	defer s.op.Unlock()
	if s.state != slotQuiesced || s.ready && !s.frozen {
		return fmt.Errorf("%w: quiesce helper %s first", errPaused, s.rec.Run)
	}
	for _, dir := range s.rec.Conversations {
		if err = r.conversations(s.rec, dir, func(i int) string { return t.system.upper(s, i) }); err != nil {
			return fmt.Errorf("read the conversation of helper %s: %w", s.rec.Run, err)
		}
	}
	return nil
}

func (s *service) ReadHelperConversation(req *guestpb.ReadHelperConversationRequest, stream grpc.ServerStreamingServer[guestpb.HomeFileChunk]) error {
	t, err := s.helperCall()
	if err == nil {
		err = t.readConversation(stream.Context(), req.GetHelper(), req.GetPatterns(), stream.Send)
	}
	if err != nil {
		return rpcError(err)
	}
	return nil
}
