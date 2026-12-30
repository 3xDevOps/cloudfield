//go:build unix

package disk

import (
	"context"
	"io/fs"
	"os"
	"syscall"
)

// inodeKey identifies one filesystem object across every hardlink to it.
type inodeKey struct {
	dev int64
	ino uint64
}

// seen is the set of filesystem objects one measurement has already
// charged to a component.
type seen map[inodeKey]struct{}

func newSeen(_ *os.Root) seen { return make(seen) }

// claim charges each device/inode once, without opening the file again.
func (s seen) claim(_ string, info fs.FileInfo) (bool, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, fs.ErrInvalid
	}
	return s.claimInode(inodeKey{int64(st.Dev), st.Ino}), nil
}

func (s seen) claimInode(key inodeKey) bool {
	if _, dup := s[key]; dup {
		return false
	}
	s[key] = struct{}{}
	return true
}

// Claim reports whether this is the first name counted for an inode.
func (s *FileSet) Claim(dev, ino uint64) bool {
	if s.counted == nil {
		s.counted = make(seen)
	}
	return s.counted.claimInode(inodeKey{int64(dev), ino})
}

// MeasureStoredTree is MeasureStoredTreeContext with files claimed by
// earlier walks left out. The zero FileSet starts a new measurement.
func (s *FileSet) MeasureStoredTree(ctx context.Context, parent, name, except string) (map[string]int64, bool, error) {
	if s.counted == nil {
		s.counted = make(seen)
	}
	return measureTree(ctx, parent, name, "vm", except, s)
}

// MeasureStoredFS measures a stored tree through the caller's filesystem.
func (s *FileSet) MeasureStoredFS(ctx context.Context, tree fs.FS, name, except string) (map[string]int64, bool, error) {
	if s.counted == nil {
		s.counted = make(seen)
	}
	return s.measureFS(ctx, tree, name, "vm", except)
}
