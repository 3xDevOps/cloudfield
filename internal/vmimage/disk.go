package vmimage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
)

// HelperDisk links path to a read-only ext4 disk holding binary as /init,
// with empty /dev, /proc, /sys and /mnt for the helper to mount on. The disk
// is built once per binary digest. Booting it as the kernel's root keeps the
// helper's pages reclaimable, which an initramfs would not.
func (s *Store) HelperDisk(ctx context.Context, binary, path string) (Disk, error) {
	info, err := os.Stat(binary)
	if err != nil {
		return Disk{}, fmt.Errorf("vmimage: helper disk for %s: %w", binary, err)
	}
	// Building under the lock keeps a sweep from removing the disk before it
	// is linked; it happens once per helper binary.
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.helper; h.info == nil || !os.SameFile(h.info, info) || h.info.Size() != info.Size() || !h.info.ModTime().Equal(info.ModTime()) {
		sum, err := fileDigest(ctx, binary)
		if err != nil {
			return Disk{}, err
		}
		s.helper = helperDigest{info: info, sum: sum}
	}
	sum := s.helper.sum
	dir := filepath.Join(s.helpersDir(), sum)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if err = s.buildHelper(ctx, binary, info.Size(), dir); err != nil {
			return Disk{}, fmt.Errorf("vmimage: helper disk for %s: %w", binary, err)
		}
	} else if err != nil {
		return Disk{}, fmt.Errorf("vmimage: helper disk for %s: %w", binary, err)
	}
	if err := s.pinLocked(filepath.Join(dir, "helper.raw"), path); err != nil {
		return Disk{}, err
	}
	return Disk{Path: path, Format: FormatRaw}, nil
}

// buildHelper builds the helper disk of binary, size bytes long, in dir. No
// VM starts without it, so its two copies of binary are booked as a wake is.
func (s *Store) buildHelper(ctx context.Context, binary string, size int64, dir string) error {
	release, err := s.ledger.Book(disk.Wake, 2*uint64(size)+16<<20, "the helper disk every VM starts with")
	if err != nil {
		return err
	}
	defer release()
	work, err := os.MkdirTemp(s.tmpDir(), "helper-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()
	stage := filepath.Join(work, "root")
	for _, d := range []string{"", "dev", "proc", "sys", "mnt"} {
		if err = os.Mkdir(filepath.Join(stage, d), 0o755); err != nil {
			return err
		}
	}
	if size, err = copyFile(binary, filepath.Join(stage, "init")); err != nil {
		return err
	}
	helper := filepath.Join(work, "helper.raw")
	if err := mkfs(ctx, helper, (size+16<<20)&^(1<<20-1), "cloudfield-boot", stage, "-O", "^has_journal"); err != nil {
		return err
	}
	if err := os.RemoveAll(stage); err != nil {
		return err
	}
	if err := os.Chmod(helper, 0o444); err != nil {
		return err
	}
	return os.Rename(work, dir)
}

// mkfs makes an ext4 filesystem of size bytes in a new sparse file at path,
// filled from srcDir when it is not empty. The new file reads as zeros, so
// neither its inode tables nor its journal need writing: mkfs.ext4 marks the
// inode tables of a regular file zeroed, and lazy_journal_init keeps it from
// allocating the journal's blocks to zero them.
func mkfs(ctx context.Context, path string, size int64, label, srcDir string, extra ...string) error {
	if err := sparseFile(path, size); err != nil {
		return err
	}
	args := []string{"-q", "-F", "-t", "ext4", "-L", label, "-E", "lazy_journal_init=1"}
	if srcDir != "" {
		args = append(args, "-d", srcDir)
	}
	args = append(append(args, extra...), path)
	return run(ctx, "mkfs.ext4", args...)
}

// sparseFile creates a file of size bytes at path that takes no blocks.
func sparseFile(path string, size int64) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("vmimage: create %s: %w", path, err)
	}
	err = f.Truncate(size)
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("vmimage: size %s: %w", path, err)
	}
	return nil
}

// copyDisk copies the disk image src to a new file dst as bytes, sharing
// blocks where the filesystem can and keeping holes. dst is writable even
// when src, a base, is not.
func copyDisk(ctx context.Context, src, dst string) error {
	if err := run(ctx, "cp", "--reflink=auto", "--sparse=always", "--", src, dst); err != nil {
		return err
	}
	if err := os.Chmod(dst, 0o600); err != nil {
		return fmt.Errorf("vmimage: copy %s: %w", src, err)
	}
	return nil
}

func run(ctx context.Context, name string, args ...string) error {
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("vmimage: %s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(out.String()))
	}
	return nil
}

func fileDigest(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("vmimage: read %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	return diskDigest(ctx, f)
}

func diskDigest(ctx context.Context, f *os.File) (string, error) {
	h := sha256.New()
	// Even a sparse checkout hashes its full virtual size.
	buf := make([]byte, 128<<10)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.Read(buf)
		_, _ = h.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("vmimage: read %s: %w", f.Name(), err)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyFile(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	return n, errors.Join(err, out.Close())
}
