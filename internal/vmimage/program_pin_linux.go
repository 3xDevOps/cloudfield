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
	name := selected.name()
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

func (v ProgramVersion) name() string {
	scope := sha256.Sum256([]byte(fmt.Sprintf("%q/%q", v.Team, v.Member)))
	return fmt.Sprintf("v1-%x-%d-%s.raw", scope, v.Generation, v.Digest)
}

// OpenPinnedProgram opens only the disk already pinned for this session.
func OpenPinnedProgram(ctx context.Context, dir string, v ProgramVersion) (*os.File, error) {
	if !ValidDigest(v.Digest) {
		return nil, errors.New("vmimage: invalid program digest")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("vmimage: expected a program directory")
	}
	return v.open(ctx, filepath.Join(dir, v.name()))
}

func (v ProgramVersion) verify(ctx context.Context, path string) error {
	f, err := v.open(ctx, path)
	if err != nil {
		return err
	}
	return f.Close()
}

func (v ProgramVersion) open(ctx context.Context, path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && (!info.Mode().IsRegular() || info.Size() != v.Size || info.Mode().Perm() != 0400) {
		err = errors.New("vmimage: expected a read-only program disk")
	}
	if err == nil {
		_, err = CheckRawDisk(ctx, f, v.Digest)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// CheckRawDisk verifies a read-only file and leaves it at byte zero.
func CheckRawDisk(ctx context.Context, f *os.File, want string) (int64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	flags, err := unix.FcntlInt(f.Fd(), unix.F_GETFL, 0)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || flags&unix.O_ACCMODE != unix.O_RDONLY {
		return 0, errors.New("vmimage: expected a read-only disk")
	}
	if _, err = f.Seek(0, 0); err != nil {
		return 0, err
	}
	digest, err := diskDigest(ctx, f)
	if err != nil {
		return 0, err
	}
	if digest != want {
		return 0, errors.New("vmimage: disk digest does not match")
	}
	_, err = f.Seek(0, 0)
	return info.Size(), err
}
