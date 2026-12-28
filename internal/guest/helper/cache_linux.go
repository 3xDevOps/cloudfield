package helper

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const cacheTrimInterval = 10 * time.Minute

// trimCacheDisk keeps the cache disk mounted at root from filling: every
// cacheTrimInterval, while the disk is more than half full, it deletes the
// least recently used Go build cache entries until it is back to half. go
// test, go vet and a module download fail on a full disk, and Go's own trim
// goes by age alone.
func trimCacheDisk(root string) {
	for range time.Tick(cacheTrimInterval) {
		use, err := disk.Filesystem(root)
		if err == nil {
			err = trimCache(context.Background(), root, use.UsedBytes, use.TotalBytes/2)
		}
		if err != nil {
			slog.Warn("guest: trim the Go build cache", "error", err)
		}
	}
}

func (s *service) TrimCache(ctx context.Context, req *guestpb.TrimCacheRequest) (*guestpb.TrimCacheReply, error) {
	use, err := disk.Filesystem(cacheRoot)
	if err == nil {
		err = trimCache(ctx, cacheRoot, use.UsedBytes, req.GetKeepBytes())
	}
	if err != nil {
		return nil, status.Errorf(codes.Internal, "trim the Go build cache: %v", err)
	}
	return &guestpb.TrimCacheReply{}, nil
}

// trimCache brings the cache disk mounted at root, of which used bytes are
// in use, down to keep bytes.
func trimCache(ctx context.Context, root string, used, keep uint64) error {
	if used <= keep {
		return nil
	}
	volume, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = volume.Close() }()
	// The session's users write the volume, so go-build may be their symlink.
	cache, err := rootfs.OpenRoot(volume, "go-build")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = cache.Close() }()
	return disk.TrimGoBuildCache(ctx, []*os.Root{cache}, time.Now().Add(-disk.GoBuildInUseAge), used-keep)
}
