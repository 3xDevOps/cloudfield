package helper

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	cacheTrimInterval = 10 * time.Minute
	// cacheOwnKeep is what a trim leaves of the files the session added.
	cacheOwnKeep = 8 << 30
)

// trimCacheDisk trims the cache disk mounted at root every
// cacheTrimInterval.
func trimCacheDisk(root string, since int64) {
	for range time.Tick(cacheTrimInterval) {
		if err := trimCache(context.Background(), root, since, cacheOwnKeep); err != nil {
			slog.Warn("guest: trim the Go build cache", "error", err)
		}
	}
}

func (s *service) TrimCache(ctx context.Context, req *guestpb.TrimCacheRequest) (*guestpb.TrimCacheReply, error) {
	if err := trimCache(ctx, cacheRoot, s.cacheSince, req.GetKeepBytes()); err != nil {
		return nil, status.Errorf(codes.Internal, "trim the Go build cache: %v", err)
	}
	return &guestpb.TrimCacheReply{}, nil
}

// trimCache brings what the session added to the cache disk mounted at root
// down to keep bytes, then the whole disk down to half. A disk over
// vmimage's cacheLimit never becomes the member's newest cache: the rest up
// to that limit is for ext4's metadata and what a session adds after its
// last trim.
func trimCache(ctx context.Context, root string, since int64, keep uint64) error {
	use, err := disk.Filesystem(root)
	if err != nil || use.UsedBytes <= keep {
		return err
	}
	volume, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = volume.Close() }()
	if err = trimOwn(ctx, volume, since, keep); err != nil {
		return err
	}
	if use, err = disk.Filesystem(root); err != nil || use.UsedBytes <= use.TotalBytes/2 {
		return err
	}
	return trimGoBuild(ctx, volume, use.UsedBytes-use.TotalBytes/2, nil)
}

// trimOwn deletes the session's own Go build cache entries, those born at
// or after since, until all it added to volume, by any tool, is down to
// keep bytes. Deleting an inherited entry would free nothing on the host.
func trimOwn(ctx context.Context, volume *os.Root, since int64, keep uint64) error {
	added, err := addedBytes(ctx, volume, since)
	if err != nil || added <= keep {
		return err
	}
	return trimGoBuild(ctx, volume, added-keep, func(cache *os.Root, name string) (bool, error) {
		dir, err := cache.Open(path.Dir(name))
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		defer func() { _ = dir.Close() }()
		st, err := statxAt(dir, path.Base(name))
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		return st.Btime.Sec < since, err
	})
}

func trimGoBuild(ctx context.Context, volume *os.Root, excess uint64, spare func(*os.Root, string) (bool, error)) error {
	// The session's users write the volume, so go-build may be their symlink.
	cache, err := rootfs.OpenRoot(volume, "go-build")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = cache.Close() }()
	return disk.TrimGoBuildCache(ctx, []*os.Root{cache}, time.Now().Add(-disk.GoBuildInUseAge), excess, spare)
}

// addedBytes is what the files and directories in volume born at or after
// since take, by birth time, which no process can set.
func addedBytes(ctx context.Context, volume *os.Root, since int64) (uint64, error) {
	var added uint64
	linked := map[uint64]bool{}
	dirs := []string{"."}
	count := func(name string) error {
		dir, err := volume.OpenFile(name, unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
			return nil
		}
		if err != nil {
			return err
		}
		defer func() { _ = dir.Close() }()
		for {
			entries, readErr := dir.ReadDir(1024)
			for _, e := range entries {
				st, err := statxAt(dir, e.Name())
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					return err
				}
				if e.IsDir() {
					dirs = append(dirs, path.Join(name, e.Name()))
				} else if st.Nlink > 1 {
					if linked[st.Ino] {
						continue
					}
					linked[st.Ino] = true
				}
				if st.Btime.Sec >= since {
					added += st.Blocks * 512
				}
			}
			// A directory removed since it was opened reads as ErrNotExist.
			if errors.Is(readErr, io.EOF) || errors.Is(readErr, fs.ErrNotExist) {
				return nil
			}
			if readErr != nil {
				return readErr
			}
		}
	}
	for len(dirs) > 0 {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		name := dirs[len(dirs)-1]
		dirs = dirs[:len(dirs)-1]
		if err := count(name); err != nil {
			return 0, err
		}
	}
	return added, nil
}

func statxAt(dir *os.File, name string) (unix.Statx_t, error) {
	var st unix.Statx_t
	err := unix.Statx(int(dir.Fd()), name, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BASIC_STATS|unix.STATX_BTIME, &st)
	return st, err
}
