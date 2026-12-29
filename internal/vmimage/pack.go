package vmimage

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/klauspost/compress/zstd"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// packBlock is the unit a packed base is read and written in. A block of
// zeros is a hole on both sides.
const packBlock = 64 << 10

// packWindow bounds the memory a packed base can make its reader hold.
const packWindow = 8 << 20

// PackedBase is a base disk as PackBase packed it.
type PackedBase struct {
	// Digest is the SHA-256 of the whole raw disk, in lower-case hex.
	Digest string `json:"digest"`
	// Size is the raw disk's size, and DataSize what its blocks that are
	// not zeros take.
	Size       int64       `json:"size"`
	DataSize   int64       `json:"data_size"`
	PackedSize int64       `json:"packed_size"`
	Config     ImageConfig `json:"config"`
}

// Check refuses a description no PackBase made.
func (p PackedBase) Check() error {
	switch {
	case !ValidDigest(p.Digest):
		return fmt.Errorf("vmimage: %q is not a SHA-256 in lower-case hex", p.Digest)
	case p.Size <= 0 || p.Size > rootSize:
		return fmt.Errorf("vmimage: packed base %s has a disk of %d bytes", p.Digest, p.Size)
	case p.DataSize < 0 || p.DataSize > p.Size || p.PackedSize <= 0:
		return fmt.Errorf("vmimage: packed base %s has %d bytes of data in %d packed bytes", p.Digest, p.DataSize, p.PackedSize)
	}
	return nil
}

// ValidDigest reports whether d is a SHA-256 in lower-case hex, and so safe
// as a file name.
func ValidDigest(d string) bool {
	sum, err := hex.DecodeString(d)
	return err == nil && len(sum) == sha256.Size && hex.EncodeToString(sum) == d
}

// SavedBases counts the saved environments' disks in the store at dir,
// which another process may have open.
func SavedBases(dir string) (int, error) {
	entries, err := os.ReadDir(filepath.Join(dir, "bases"))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("vmimage: %w", err)
	}
	n := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), dirName(localPrefix)) {
			n++
		}
	}
	return n, nil
}

// PackBase writes the base disk tagged ref to dst, compressed. It books the
// room first, at the line of a write that can wait, and works on one thread
// at the lowest priority. A failure leaves nothing at dst.
func (s *Store) PackBase(ctx context.Context, ref, dst string) (PackedBase, error) {
	base, err := s.LookupBase(ref)
	if err != nil {
		return PackedBase{}, err
	}
	var packed PackedBase
	err = atLowestPriority(func() (err error) {
		packed, err = s.packDisk(ctx, base.Path, dst)
		return err
	})
	if err != nil {
		return PackedBase{}, fmt.Errorf("vmimage: pack %s: %w", ref, err)
	}
	packed.Config = base.Config
	return packed, nil
}

func (s *Store) packDisk(ctx context.Context, src, dst string) (packed PackedBase, err error) {
	// What does not compress takes about what the disk takes.
	need, err := copyNeed(src, "")
	if err != nil {
		return packed, err
	}
	release, err := s.ledger.Book(disk.Optional, need, "packing a saved environment for a joined machine")
	if err != nil {
		return packed, err
	}
	defer release()
	in, err := os.Open(src)
	if err != nil {
		return packed, err
	}
	defer func() { _ = in.Close() }()
	tmp := dst + ".tmp"
	if err = removeIfExists(tmp); err != nil {
		return packed, err
	}
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return packed, err
	}
	defer func() {
		if err = errors.Join(err, out.Close()); err == nil {
			err = os.Rename(tmp, dst)
		}
		if err != nil {
			err = errors.Join(err, removeIfExists(tmp))
		}
	}()
	enc, err := zstd.NewWriter(out, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithWindowSize(packWindow))
	if err != nil {
		return packed, err
	}
	sum := sha256.New()
	packed.Size, packed.DataSize, err = eachBlock(ctx, in, func(block []byte, _ int64, _ bool) error {
		_, _ = sum.Write(block)
		_, writeErr := enc.Write(block)
		return writeErr
	})
	if err = errors.Join(err, enc.Close()); err != nil {
		return packed, err
	}
	if err = out.Sync(); err != nil {
		return packed, err
	}
	info, err := out.Stat()
	if err != nil {
		return packed, err
	}
	packed.Digest, packed.PackedSize = hex.EncodeToString(sum.Sum(nil)), info.Size()
	return packed, nil
}

// UnpackBase stores, tagged ref, the base disk packed describes, read from
// r as PackBase wrote it. It books the disk's data first, at the line of a
// write that can wait. It never writes more than packed says, and a disk
// that is not packed's leaves nothing behind. One that is stored already is
// only tagged, and r is not read. One call at a time stores a disk.
func (s *Store) UnpackBase(ctx context.Context, packed PackedBase, ref string, r io.Reader) error {
	if err := packed.Check(); err != nil {
		return err
	}
	id := localPrefix + packed.Digest
	s.mu.Lock()
	_, err := s.load(id)
	if err == nil {
		err = s.tagLocked(ref, id)
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	if !errors.Is(err, runtime.ErrNotFound) {
		return err
	}
	fail := func(err error) error { return fmt.Errorf("vmimage: unpack %s: %w", packed.Digest, err) }
	release, err := s.ledger.Book(disk.Optional, uint64(packed.DataSize), "a saved environment")
	if err != nil {
		return fail(err)
	}
	defer release()
	work, err := os.MkdirTemp(s.tmpDir(), "unpack-")
	if err != nil {
		return fail(err)
	}
	defer func() { _ = os.RemoveAll(work) }()
	if err = atLowestPriority(func() error { return unpackDisk(ctx, packed, r, filepath.Join(work, "disk.raw")) }); err != nil {
		return fail(err)
	}
	if _, err = s.commit(work, record{ID: id, Config: packed.Config}, ref); err != nil {
		// It may be stored with no name.
		return errors.Join(err, s.Sweep())
	}
	return nil
}

func unpackDisk(ctx context.Context, packed PackedBase, r io.Reader, path string) error {
	dec, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(packWindow), zstd.WithDecoderLowmem(true))
	if err != nil {
		return err
	}
	defer dec.Close()
	if err = sparseFile(path, packed.Size); err != nil {
		return err
	}
	out, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	sum, room := sha256.New(), packed.DataSize
	// One byte more than the disk has is enough to tell a longer one.
	size, _, err := eachBlock(ctx, io.LimitReader(dec, packed.Size+1), func(block []byte, at int64, zeros bool) error {
		if at+int64(len(block)) > packed.Size {
			return fmt.Errorf("it is larger than the %d bytes it was listed with", packed.Size)
		}
		_, _ = sum.Write(block)
		if zeros {
			return nil
		}
		if room -= int64(len(block)); room < 0 {
			return fmt.Errorf("it holds more than the %d bytes of data it was listed with", packed.DataSize)
		}
		_, writeErr := out.WriteAt(block, at)
		return writeErr
	})
	if err == nil {
		switch got := hex.EncodeToString(sum.Sum(nil)); {
		case size != packed.Size:
			err = fmt.Errorf("it ends after %d of the %d bytes it was listed with", size, packed.Size)
		case got != packed.Digest:
			err = fmt.Errorf("its SHA-256 is %s", got)
		default:
			err = out.Sync()
		}
	}
	return errors.Join(err, out.Close())
}

// eachBlock calls do with each block of r and where it starts, and returns
// how much r held and how much of it was in blocks that are not zeros.
func eachBlock(ctx context.Context, r io.Reader, do func(block []byte, at int64, zeros bool) error) (size, data int64, err error) {
	in := bufio.NewReaderSize(r, 1<<20)
	block, none := make([]byte, packBlock), make([]byte, packBlock)
	for {
		if err = ctx.Err(); err != nil {
			return size, data, err
		}
		n, readErr := io.ReadFull(in, block)
		if n > 0 {
			zeros := bytes.Equal(block[:n], none[:n])
			if err = do(block[:n], size, zeros); err != nil {
				return size, data, err
			}
			size += int64(n)
			if !zeros {
				data += int64(n)
			}
		}
		switch {
		case errors.Is(readErr, io.EOF), errors.Is(readErr, io.ErrUnexpectedEOF):
			return size, data, nil
		case readErr != nil:
			return size, data, readErr
		}
	}
}
