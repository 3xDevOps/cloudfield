package helper

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
)

// homeWrite writes files beneath a home directory as its owner, following
// no link and replacing nothing.
type homeWrite struct {
	home          int
	uid, gid      int
	written, kept []string
	seen, bytes   int
	// file is the file the chunks that follow go to, nil for one that was
	// kept.
	file *os.File
}

// dirIn opens the directory name of dir, which it makes as the home's
// owner's when it is not there.
func (w *homeWrite) dirIn(dir int, name string) (int, error) {
	fd, err := openIn(dir, name, unix.O_RDONLY|unix.O_DIRECTORY)
	if !errors.Is(err, unix.ENOENT) {
		return fd, err
	}
	if err = unix.Mkdirat(dir, name, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
		return -1, err
	}
	made := err == nil
	if fd, err = openIn(dir, name, unix.O_RDONLY|unix.O_DIRECTORY); err == nil && made {
		if err = unix.Fchown(fd, w.uid, w.gid); err != nil {
			_ = unix.Close(fd)
		}
	}
	return fd, err
}

// parent opens the directory rel is in, beneath the home.
func (w *homeWrite) parent(rel string, create bool) (int, error) {
	dir, err := unix.Dup(w.home)
	if err != nil {
		return -1, err
	}
	names := strings.Split(rel, "/")
	for _, name := range names[:len(names)-1] {
		var next int
		if create {
			next, err = w.dirIn(dir, name)
		} else {
			next, err = openIn(dir, name, unix.O_RDONLY|unix.O_DIRECTORY)
		}
		_ = unix.Close(dir)
		if err != nil {
			return -1, err
		}
		dir = next
	}
	return dir, nil
}

// start ends the file before and begins the one at rel.
func (w *homeWrite) start(rel string) error {
	if err := w.end(); err != nil {
		return err
	}
	if w.seen++; w.seen > maxCopied {
		return fmt.Errorf("%w: more than %d files", errInvalid, maxCopied)
	}
	if !utf8.ValidString(rel) || !filepath.IsLocal(rel) || path.Clean(rel) != rel {
		return fmt.Errorf("%w: %q is no clean path beneath the home", errInvalid, rel)
	}
	dir, err := w.parent(rel, true)
	if err != nil {
		return fmt.Errorf("%s: %w", path.Dir(rel), err)
	}
	defer func() { _ = unix.Close(dir) }()
	fd, err := unix.Openat2(dir, path.Base(rel), &unix.OpenHow{
		Flags: unix.O_WRONLY | unix.O_CREAT | unix.O_EXCL | unix.O_NOFOLLOW | unix.O_CLOEXEC, Mode: 0o600,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	})
	if errors.Is(err, unix.EEXIST) {
		w.kept = append(w.kept, rel)
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	w.file = os.NewFile(uintptr(fd), rel)
	w.written = append(w.written, rel)
	if err = unix.Fchown(fd, w.uid, w.gid); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	return nil
}

func (w *homeWrite) end() error {
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

func (w *homeWrite) data(data []byte) error {
	if w.bytes += len(data); w.bytes > guest.MaxConversationBytes {
		return fmt.Errorf("%w: the files are larger than %d bytes", errInvalid, guest.MaxConversationBytes)
	}
	if w.file == nil {
		return nil
	}
	_, err := w.file.Write(data)
	return err
}

// undo removes the files this write made, after it failed: none of them is
// left half written.
func (w *homeWrite) undo() {
	_ = w.end()
	for _, rel := range w.written {
		if dir, err := w.parent(rel, false); err == nil {
			_ = unix.Unlinkat(dir, path.Base(rel), 0)
			_ = unix.Close(dir)
		}
	}
}

func (s *service) WriteHomeFiles(stream grpc.ClientStreamingServer[guestpb.WriteHomeFilesChunk, guestpb.WriteHomeFilesReply]) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	home := first.GetHome()
	if !filepath.IsAbs(home) || filepath.Clean(home) != home {
		return rpcError(fmt.Errorf("%w: %q is no clean absolute path", errInvalid, home))
	}
	fd, err := unix.Open(home, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return rpcError(fmt.Errorf("%s: %w", home, err))
	}
	defer func() { _ = unix.Close(fd) }()
	var owner unix.Stat_t
	if err = unix.Fstat(fd, &owner); err != nil {
		return rpcError(fmt.Errorf("%s: %w", home, err))
	}
	w := &homeWrite{home: fd, uid: int(owner.Uid), gid: int(owner.Gid)}
	for chunk := first; ; {
		file := chunk.GetFile()
		if rel := file.GetPath(); rel != "" {
			err = w.start(rel)
		} else if file != nil && w.seen == 0 {
			err = fmt.Errorf("%w: data before a file's path", errInvalid)
		}
		if err == nil {
			err = w.data(file.GetData())
		}
		if err == nil {
			if chunk, err = stream.Recv(); errors.Is(err, io.EOF) {
				err = w.end()
				break
			}
		}
		if err != nil {
			break
		}
	}
	if err != nil {
		w.undo()
		return rpcError(fmt.Errorf("write files beneath %s: %w", home, err))
	}
	return stream.SendAndClose(&guestpb.WriteHomeFilesReply{Written: w.written, Kept: w.kept})
}
