package scheduler

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

func (s *Scheduler) openNativeRoot(run domain.RunID) (*os.Root, error) {
	dir := s.cfg.NativeDir
	if dir == "" {
		// Deletion must still reach profiles after timed releases are disabled.
		if s.cfg.DataDir == "" {
			return nil, os.ErrNotExist
		}
		dir = filepath.Join(s.cfg.DataDir, "native")
	}
	if !guest.ValidCheckoutKey(string(run)) {
		return nil, os.ErrInvalid
	}
	parent, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return nil, err
	}
	defer func() { _ = parent.Close() }()
	return rootfs.OpenRoot(parent, filepath.Base(dir))
}

func (s *Scheduler) removeNativeProfiles(run domain.RunID) error {
	root, err := s.openNativeRoot(run)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return root.RemoveAll(string(run))
}
