package vmimage

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ProgramVersion identifies a raw program disk within one member's publications.
type ProgramVersion struct {
	Team, Member string
	Size         int64
	Version      int
	Generation   uint64
	Digest       string
}

// PinProgramDisk takes the session's durable selection and the validated
// publication for that selection. The caller owns the session-specific dir
// and supplies an authorized immutable local source.
// A retry can reuse the pin after the source is evicted.
func PinProgramDisk(ctx context.Context, dir, source string, selected, validated ProgramVersion) (Disk, error) {
	if selected.Team == "" || selected.Member == "" || selected.Size <= 0 || selected != validated ||
		selected.Version != 1 || selected.Generation == 0 || !ValidDigest(selected.Digest) {
		return Disk{}, errors.New("vmimage: expected a matching program version")
	}
	scope := sha256.Sum256([]byte(fmt.Sprintf("%q/%q", selected.Team, selected.Member)))
	name := fmt.Sprintf("v1-%x-%d-%s.raw", scope, selected.Generation, selected.Digest)
	path := filepath.Join(dir, name)
	if info, statErr := os.Lstat(dir); errors.Is(statErr, fs.ErrNotExist) {
		tmp, err := os.MkdirTemp(filepath.Dir(dir), ".program-")
		if err != nil {
			return Disk{}, err
		}
		defer func() { _ = os.RemoveAll(tmp) }()
		staged := filepath.Join(tmp, name)
		if err = os.Link(source, staged); err != nil {
			return Disk{}, err
		}
		if err = selected.verify(ctx, staged); err != nil {
			return Disk{}, err
		}
		// Publish the name and bytes together without replacing another launch.
		err = unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, dir, unix.RENAME_NOREPLACE)
		if err == nil {
			return Disk{Path: path, Format: FormatRaw}, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return Disk{}, fmt.Errorf("vmimage: pin program disk: %w", err)
		}
	} else if statErr != nil {
		return Disk{}, statErr
	} else if !info.IsDir() {
		return Disk{}, errors.New("vmimage: expected a program directory")
	}
	if err := selected.verify(ctx, path); err != nil {
		return Disk{}, err
	}
	return Disk{Path: path, Format: FormatRaw}, nil
}

func (v ProgramVersion) verify(ctx context.Context, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != v.Size || info.Mode().Perm() != 0400 {
		return errors.New("vmimage: expected a read-only program disk")
	}
	digest, err := fileDigest(ctx, path)
	if err != nil {
		return err
	}
	if digest != v.Digest {
		return errors.New("vmimage: program disk digest does not match")
	}
	return nil
}
