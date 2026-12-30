package vmimage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
)

// NewCheckoutDisk creates a qcow2 disk at path over the prepared disk
// cached under key. With nil fill it returns "", nil if the disk is not
// ready. Otherwise it builds it on first use: a filesystem of size bytes
// holding what fill puts in an empty directory, about as many bytes as need
// gives. It returns the ID of that prepared disk, for the caller to record.
// The filesystem is XFS with reflink where the server can make one, else
// ext4; a prepared disk of either kind serves until it is swept. Concurrent
// first uses share one build, which a cancelled caller leaves running for
// the others: need and fill get the build's context. A prepared disk is
// swept once no disk backs onto it and KeepCheckoutDisk does not keep it.
func (s *Store) NewCheckoutDisk(ctx context.Context, key string, size int64, need func(ctx context.Context) (uint64, error), fill func(ctx context.Context, dir string) error, path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("vmimage: checkout disk: %w", err)
	}
	base, err := s.pinPrepared(ctx, disk.Growth, key, size, need, fill, func(id string) string { return RootPin(path, id) })
	if err != nil || base.ID == "" {
		return "", err
	}
	_, err = s.NewRootDisk(ctx, base, path)
	return base.ID, err
}

// KeepCheckoutDisk builds the prepared disk under key as NewCheckoutDisk
// does and keeps it from the sweep, in place of the disk kept before under
// the same group and slot. No session waits for it, so it is built only
// with the room an optional write needs.
func (s *Store) KeepCheckoutDisk(ctx context.Context, group, slot, key string, size int64, need func(ctx context.Context) (uint64, error), fill func(ctx context.Context, dir string) error) error {
	if !validPreparedKey(group) || !validPreparedKey(slot) {
		return fmt.Errorf("vmimage: kept disk %q of %q must be letters, digits, - or _", slot, group)
	}
	_, err := s.pinPrepared(ctx, disk.Optional, key, size, need, fill, func(string) string { return filepath.Join(s.keptDir(), group, slot) })
	return err
}

// KeptCheckoutDisks lists the slots of group that keep a prepared disk.
func (s *Store) KeptCheckoutDisks(group string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.keptDir(), group))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("vmimage: kept prepared disks of %s: %w", group, err)
	}
	slots := make([]string, 0, len(entries))
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".tmp" {
			slots = append(slots, e.Name())
		}
	}
	return slots, nil
}

// ForgetCheckoutDisks stops keeping the prepared disks of group, which the
// next sweep then deletes unless a disk backs onto them.
func (s *Store) ForgetCheckoutDisks(group string) error {
	if !validPreparedKey(group) {
		return fmt.Errorf("vmimage: kept disk group %q must be letters, digits, - or _", group)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.RemoveAll(filepath.Join(s.keptDir(), group)); err != nil {
		return fmt.Errorf("vmimage: forget prepared disks of %s: %w", group, err)
	}
	return nil
}

// DropKeptCheckoutDisks stops keeping every prepared disk and deletes those
// no disk backs onto.
func (s *Store) DropKeptCheckoutDisks() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.RemoveAll(s.keptDir()); err != nil {
		return fmt.Errorf("vmimage: drop kept prepared disks: %w", err)
	}
	return s.sweepLocked()
}

// pinPrepared hard-links the prepared disk under key to the path pin
// gives for its ID, building the disk first, as a write of class, when it
// is missing.
func (s *Store) pinPrepared(ctx context.Context, class disk.Class, key string, size int64, need func(ctx context.Context) (uint64, error), fill func(ctx context.Context, dir string) error, pin func(id string) string) (Base, error) {
	if !validPreparedKey(key) {
		return Base{}, fmt.Errorf("vmimage: prepared disk key %q must be letters, digits, - or _", key)
	}
	// fellBack is a build of this disk that could not make XFS this once.
	fellBack := false
	for {
		// Pinned under the store lock as soon as it exists, so a sweep
		// cannot remove it first.
		s.mu.Lock()
		xfs, id := s.xfsOff == nil && !fellBack, key
		if xfs {
			id += xfsSuffix
		}
		base := Base{ID: preparedPrefix + id, Path: filepath.Join(s.preparedDir(), id, "disk.raw")}
		_, statErr := os.Stat(base.Path)
		var err error
		if statErr == nil {
			// Made under the lock: dropping the kept disks removes it.
			link := pin(base.ID)
			if err = os.MkdirAll(filepath.Dir(link), 0o755); err == nil {
				err = s.pinLocked(base.Path, link)
			}
		}
		s.mu.Unlock()
		if statErr == nil {
			return base, err
		}
		if !errors.Is(statErr, fs.ErrNotExist) {
			return Base{}, fmt.Errorf("vmimage: prepared disk %s: %w", id, statErr)
		}
		if fill == nil {
			return Base{}, nil
		}
		built := s.builds.DoChan(base.ID, func() (any, error) {
			buildCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), buildTimeout)
			defer cancel()
			return nil, s.buildPrepared(buildCtx, class, id, xfs, size, need, fill)
		})
		select {
		case <-ctx.Done():
			return Base{}, fmt.Errorf("vmimage: prepared disk %s: %w", id, ctx.Err())
		case res := <-built:
			// A build another caller started was refused at that caller's
			// line, so this one builds again at its own.
			var short *disk.Shortage
			if errors.As(res.Err, &short) && short.Class != class {
				continue
			}
			var noXFS noXFSError
			if errors.As(res.Err, &noXFS) {
				s.mu.Lock()
				switch {
				case !noXFS.durable:
					slog.Warn("vmimage: this prepared checkout disk is ext4, which cannot clone files", "key", key, "error", res.Err)
				case s.xfsOff == nil:
					s.xfsOff = res.Err
					slog.Warn("vmimage: prepared checkout disks are ext4, which cannot clone files, until the server restarts", "error", res.Err)
				}
				s.mu.Unlock()
				fellBack = true
				continue
			}
			if res.Err != nil {
				return Base{}, res.Err
			}
		}
	}
}

// buildPrepared builds the prepared disk under key: XFS filled in place
// when xfs is set, else ext4 copied from a filled directory. It books twice
// what need gives, the ext4 build's two writes, before either starts.
func (s *Store) buildPrepared(ctx context.Context, class disk.Class, key string, xfs bool, size int64, need func(ctx context.Context) (uint64, error), fill func(ctx context.Context, dir string) error) error {
	dest := filepath.Join(s.preparedDir(), key)
	if _, err := os.Stat(dest); err == nil {
		return nil
	}
	filled, err := need(ctx)
	if err != nil {
		return fmt.Errorf("vmimage: measure prepared disk %s: %w", key, err)
	}
	release, err := s.ledger.Book(class, 2*filled, "a prepared checkout disk")
	if err != nil {
		return fmt.Errorf("vmimage: prepared disk %s: %w", key, err)
	}
	defer release()
	work, err := os.MkdirTemp(s.tmpDir(), "prepared-")
	if err != nil {
		return fmt.Errorf("vmimage: prepared disk %s: %w", key, err)
	}
	defer func() { _ = os.RemoveAll(work) }()
	prepared := filepath.Join(work, "disk.raw")
	if xfs {
		err = fillXFS(ctx, prepared, filepath.Join(work, xfsMount), size, fill)
	} else {
		err = fillExt4(ctx, prepared, filepath.Join(work, "root"), size, fill)
	}
	if err != nil {
		return fmt.Errorf("vmimage: prepared disk %s: %w", key, err)
	}
	if err = os.Chmod(prepared, 0o444); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Rename(work, dest); err != nil {
		return fmt.Errorf("vmimage: store prepared disk %s: %w", key, err)
	}
	return nil
}

// fillExt4 makes an ext4 filesystem of size bytes in a new sparse file at
// path, holding what fill writes in stage, a new directory.
func fillExt4(ctx context.Context, path, stage string, size int64, fill func(ctx context.Context, dir string) error) error {
	if err := os.Mkdir(stage, 0o755); err != nil {
		return fmt.Errorf("vmimage: %w", err)
	}
	if err := fill(ctx, stage); err != nil {
		return fmt.Errorf("fill: %w", err)
	}
	if err := mkfs(ctx, path, size, "cloudfield-repo", stage); err != nil {
		return err
	}
	return os.RemoveAll(stage)
}

func validPreparedKey(key string) bool {
	if key == "" || len(key) > 200 {
		return false
	}
	for _, r := range key {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}
