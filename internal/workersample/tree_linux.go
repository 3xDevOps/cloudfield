package workersample

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

type mountOpen func(int, string, *unix.OpenHow) (int, error)

func (open mountOpen) child(parent *os.File, name string, flags int) (*os.File, error) {
	// Linux directory entries need not be UTF-8.
	if !filepath.IsLocal(name) || filepath.Clean(name) != name {
		return nil, fs.ErrInvalid
	}
	fd, err := open(int(parent.Fd()), name, &unix.OpenHow{
		Flags:   uint64(flags | unix.O_CLOEXEC),
		Resolve: unix.RESOLVE_NO_XDEV | unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return nil, &os.PathError{Op: "openat2", Path: filepath.Join(parent.Name(), name), Err: err}
	}
	return os.NewFile(uintptr(fd), filepath.Join(parent.Name(), name)), nil
}

const directory = unix.O_DIRECTORY | unix.O_RDONLY

// teamTree presents just the pinned team under a virtual parent.
type teamTree struct {
	open mountOpen
	root *os.File
}

func (t teamTree) Open(name string) (fs.File, error) {
	if name == "." {
		return &teamListing{File: t.root}, nil
	}
	rel, ok := strings.CutPrefix(name, filepath.Base(t.root.Name())+"/")
	if name == filepath.Base(t.root.Name()) {
		rel = "."
	} else if !ok {
		return nil, fs.ErrInvalid
	}
	f, err := t.open.child(t.root, rel, directory)
	if err != nil {
		return nil, err
	}
	return teamDirectory{File: f, open: t.open}, nil
}

type teamListing struct {
	*os.File
	done bool
}

func (l *teamListing) Close() error { return nil }
func (l *teamListing) ReadDir(n int) ([]fs.DirEntry, error) {
	if l.done {
		return nil, io.EOF
	}
	l.done = true
	info, err := l.Stat()
	if err != nil {
		return nil, err
	}
	return []fs.DirEntry{fs.FileInfoToDirEntry(info)}, nil
}

type teamDirectory struct {
	*os.File
	open mountOpen
}

func (d teamDirectory) ReadDir(n int) ([]fs.DirEntry, error) {
	var entries []fs.DirEntry
	for {
		names, err := d.Readdirnames(n)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			f, err := d.open.child(d.File, name, unix.O_PATH|unix.O_NOFOLLOW)
			if errors.Is(err, unix.EXDEV) {
				continue
			}
			if err != nil {
				return nil, err
			}
			info, err := f.Stat()
			_ = f.Close()
			if err != nil {
				return nil, err
			}
			entries = append(entries, fs.FileInfoToDirEntry(info))
		}
		if n <= 0 || len(entries) > 0 {
			return entries, nil
		}
	}
}
