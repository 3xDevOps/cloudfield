package artifact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
)

// BlocksDigest is one digest of a disk of size bytes over the digests of
// its blocks of BlockSize bytes, the last one shorter. It names the disk's
// bytes as its SHA-256 does, and a disk that is nearly all zero has it
// without its zeros being read.
func BlocksDigest(size int64, blocks []Digest) Digest {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "cloudfield disk blocks 1\n%d\n", size)
	for _, block := range blocks {
		_, _ = h.Write(block[:])
	}
	return Digest(h.Sum(nil))
}

// blocksPrefix starts a BlocksDigest where a SHA-256 of all of the disk is
// named by its hex alone.
const blocksPrefix = "blocks:"

// BlocksName names d, a BlocksDigest.
func BlocksName(d Digest) string { return blocksPrefix + hex.EncodeToString(d[:]) }

// ParseBlocksName is the digest BlocksName named name for, if it did.
func ParseBlocksName(name string) (d Digest, ok bool) {
	raw, err := hex.DecodeString(name[min(len(blocksPrefix), len(name)):])
	if err != nil || len(raw) != len(d) || name != blocksPrefix+hex.EncodeToString(raw) {
		return d, false
	}
	return Digest(raw), true
}

// FileBlocks is the BlocksDigest of what f reads as. Its holes are not
// read. It moves f's offset.
func FileBlocks(ctx context.Context, f *os.File) (Digest, error) {
	info, err := f.Stat()
	if err != nil {
		return Digest{}, err
	}
	size := info.Size()
	buf, zeros := make([]byte, BlockSize), make([]byte, BlockSize)
	empty := Digest(sha256.Sum256(zeros))
	var blocks []Digest
	data := int64(0)
	for at := int64(0); at < size; at += BlockSize {
		if err = ctx.Err(); err != nil {
			return Digest{}, err
		}
		block := buf[:min(size-at, BlockSize)]
		if data <= at {
			data = disk.NextData(f, at)
		}
		if data >= at+int64(len(block)) {
			if len(block) == BlockSize {
				blocks = append(blocks, empty)
			} else {
				blocks = append(blocks, sha256.Sum256(zeros[:len(block)]))
			}
			continue
		}
		if n, readErr := f.ReadAt(block, at); n != len(block) {
			return Digest{}, errors.Join(readErr, io.ErrUnexpectedEOF)
		}
		if len(block) == BlockSize && bytes.Equal(block, zeros) {
			blocks = append(blocks, empty)
			continue
		}
		blocks = append(blocks, sha256.Sum256(block))
	}
	return BlocksDigest(size, blocks), nil
}
