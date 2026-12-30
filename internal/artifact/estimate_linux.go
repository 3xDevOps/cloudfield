package artifact

import (
	"context"
	"os"
	"syscall"
)

// RecoverySizes estimates the allocated bytes of each object reachable from
// a recovery manifest. Collection can only reclaim an object's last link.
func (s *Folder) RecoverySizes(ctx context.Context, manifest Digest) (map[Digest]int64, error) {
	blocks, err := s.recoveryBlocks(ctx, manifest)
	if err != nil {
		return nil, err
	}
	sizes := make(map[Digest]int64)
	for _, id := range append(blocks, manifest) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, seen := sizes[id]; seen {
			continue
		}
		info, err := os.Lstat(s.path(id))
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() <= int64(s.aead.Overhead()) || info.Size() > BlockSize+int64(s.aead.Overhead()) {
			return nil, ErrCorrupt
		}
		st := info.Sys().(*syscall.Stat_t)
		sizes[id] = 0
		if st.Nlink == 1 {
			sizes[id] = st.Blocks * 512
		}
	}
	return sizes, nil
}
