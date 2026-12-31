package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/store"
	"golang.org/x/sys/unix"
)

// OpenCutRoot pins the data directory of an independently supplied,
// immutable volume. Its parent may itself be an open descriptor.
func OpenCutRoot(dataDir string) (*os.File, error) {
	if raw, ok := strings.CutPrefix(dataDir, "/proc/self/fd/"); ok {
		n, ok := strings.CutSuffix(raw, "/data")
		fd, err := strconv.Atoi(n)
		if !ok || err != nil || fd < 0 || strconv.Itoa(fd) != n {
			return nil, os.ErrInvalid
		}
		return openCutAt(fd, "data", unix.O_DIRECTORY)
	}
	fd, err := unix.Open(dataDir, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("open controller cut: %w", err)
	}
	return os.NewFile(uintptr(fd), dataDir), nil
}

// OpenCutFile opens only directories and regular files on the pinned volume.
func OpenCutFile(root *os.File, rel string) (*os.File, error) {
	if root == nil || !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
		return nil, os.ErrInvalid
	}
	return openCutAt(int(root.Fd()), rel, 0)
}

func openCutAt(dir int, rel string, flags uint64) (*os.File, error) {
	fd, err := unix.Openat2(dir, rel, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_NOCTTY | flags,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, fmt.Errorf("open cut file %q: %w", rel, err)
	}
	f := os.NewFile(uintptr(fd), rel)
	info, err := f.Stat()
	if err != nil || !info.IsDir() && !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("invalid cut file %q: %w", rel, errors.Join(err, os.ErrInvalid))
	}
	return f, nil
}

// OpenCutDB lets SQLite reconstruct its own shared memory beside a private
// copy of the database and WAL. It never opens the volume with SQLite.
func OpenCutDB(ctx context.Context, root *os.File) (*store.DB, func(), error) {
	dir, err := os.MkdirTemp("", "controller-cut-")
	if err != nil {
		return nil, nil, err
	}
	var db *store.DB
	closeDB := func() {
		if db != nil {
			_ = db.Close()
		}
		_ = os.RemoveAll(dir)
	}
	copyFile := func(name string) error {
		src, openErr := OpenCutFile(root, name)
		if openErr != nil {
			if name == databaseName+"-wal" && errors.Is(openErr, os.ErrNotExist) {
				return nil
			}
			return openErr
		}
		defer func() { _ = src.Close() }()
		dst, openErr := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if openErr != nil {
			return openErr
		}
		n, copyErr := io.Copy(dst, src)
		if copyErr = errors.Join(copyErr, dst.Close()); copyErr != nil {
			return copyErr
		}
		if n == 0 && name == databaseName {
			return io.ErrUnexpectedEOF
		}
		return ctx.Err()
	}
	for _, name := range []string{databaseName, databaseName + "-wal"} {
		if err = copyFile(name); err != nil {
			closeDB()
			return nil, nil, fmt.Errorf("copy cut database: %w", err)
		}
	}
	db, err = store.OpenReadOnly(filepath.Join(dir, databaseName))
	if err == nil {
		err = db.CheckIntegrity(ctx)
	}
	if err != nil {
		closeDB()
		return nil, nil, fmt.Errorf("open cut database: %w", err)
	}
	return db, closeDB, nil
}
