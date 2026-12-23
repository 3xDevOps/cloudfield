package linkwire

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/klauspost/compress/zstd"

	"github.com/3xDevOps/cloudfield/internal/artifact"
)

// Before each block of artifact.BlockSize bytes, the last one shorter, a
// worker writes one byte: the block is the one the controller named at that
// place, it is all zero, its bytes follow, or they follow as one zstd frame
// behind the frame's length as four bytes, big-endian.
const (
	blockKept byte = iota + 1
	blockZero
	blockSent
	blockPacked
)

// ExportMaxBlocks is the most blocks a state disk has, and the most
// digests a controller names.
const ExportMaxBlocks = ExportMaxState / artifact.BlockSize

var zeroBlock [artifact.BlockSize]byte

// SendBlocks writes the size bytes of disk to w as blocks, without the
// bytes of a block that is all zero or whose digest is have's at the same
// place.
func SendBlocks(w io.Writer, disk io.Reader, size int64, have []artifact.Digest) error {
	pack, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return err
	}
	defer func() { _ = pack.Close() }()
	buf := make([]byte, artifact.BlockSize)
	var packed []byte
	for i := 0; size > 0; i++ {
		block := buf[:min(size, artifact.BlockSize)]
		if _, err := io.ReadFull(disk, block); err != nil {
			return fmt.Errorf("read block %d: %w", i, err)
		}
		size -= int64(len(block))
		sum := artifact.Digest(sha256.Sum256(block))
		kind := blockSent
		switch {
		case i < len(have) && have[i] == sum:
			kind = blockKept
		case sum == sha256.Sum256(zeroBlock[:len(block)]):
			kind = blockZero
		default:
			// The length is before the frame, in the room kept for it.
			if packed = pack.EncodeAll(block, append(packed[:0], blockPacked, 0, 0, 0, 0)); len(packed) < len(block) {
				kind, block = blockPacked, packed[1:]
				binary.BigEndian.PutUint32(block, uint32(len(block)-4))
			}
		}
		if _, err := w.Write([]byte{kind}); err != nil {
			return err
		}
		if kind == blockSent || kind == blockPacked {
			if _, err := w.Write(block); err != nil {
				return err
			}
		}
	}
	return nil
}

// Blocks reads what SendBlocks wrote as the whole disk of size bytes. A
// block the worker says is have's is read with kept, and one it says so of
// at a place have names nothing is refused. Its reader checks the digest of
// the whole disk: nothing here is taken on the worker's word.
type Blocks struct {
	r    io.Reader
	left int64
	have []artifact.Digest
	kept func(artifact.Digest) ([]byte, error)
	next int
	// rest is what is still to be given of a kept or zero block, and sent
	// what is still to be read from r of one that was sent.
	rest []byte
	sent int64
	// unpack reads the packed blocks, once there is one.
	unpack *zstd.Decoder
}

func NewBlocks(r io.Reader, size int64, have []artifact.Digest, kept func(artifact.Digest) ([]byte, error)) *Blocks {
	return &Blocks{r: r, left: size, have: have, kept: kept}
}

func (b *Blocks) Read(p []byte) (int, error) {
	if len(b.rest) == 0 && b.sent == 0 {
		if b.left == 0 {
			return 0, io.EOF
		}
		if err := b.open(); err != nil {
			return 0, err
		}
	}
	if len(b.rest) > 0 {
		n := copy(p, b.rest)
		b.rest = b.rest[n:]
		return n, nil
	}
	n, err := b.r.Read(p[:min(int64(len(p)), b.sent)])
	b.sent -= int64(n)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	if n > 0 {
		return n, nil
	}
	return 0, err
}

func (b *Blocks) open() error {
	size, i := min(b.left, artifact.BlockSize), b.next
	var kind [1]byte
	if _, err := io.ReadFull(b.r, kind[:]); err != nil {
		return fmt.Errorf("read block %d: %w", i, errors.Join(io.ErrUnexpectedEOF, err))
	}
	switch kind[0] {
	case blockKept:
		if i >= len(b.have) || b.have[i] == (artifact.Digest{}) {
			return fmt.Errorf("the worker names block %d as one this server has, and it has none", i)
		}
		block, err := b.kept(b.have[i])
		if err == nil && int64(len(block)) != size {
			err = fmt.Errorf("it has %d bytes, not %d", len(block), size)
		}
		if err != nil {
			return fmt.Errorf("read the kept block %d: %w", i, err)
		}
		b.rest = block
	case blockZero:
		b.rest = zeroBlock[:size]
	case blockSent:
		b.sent = size
	case blockPacked:
		block, err := b.packed(size)
		if err != nil {
			return fmt.Errorf("unpack block %d: %w", i, err)
		}
		b.rest = block
	default:
		return fmt.Errorf("the worker sent a block of an unknown kind %d", kind[0])
	}
	b.next++
	b.left -= size
	return nil
}

// packed is the next block, of size bytes, from its frame. A frame is
// never longer than a block, and unpacks to no more than one.
func (b *Blocks) packed(size int64) ([]byte, error) {
	var length uint32
	if err := binary.Read(b.r, binary.BigEndian, &length); err != nil {
		return nil, err
	}
	if length == 0 || int64(length) >= size {
		return nil, fmt.Errorf("a frame of %d bytes is not one of a block of %d", length, size)
	}
	frame := make([]byte, length)
	if _, err := io.ReadFull(b.r, frame); err != nil {
		return nil, err
	}
	if b.unpack == nil {
		var err error
		if b.unpack, err = zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(artifact.BlockSize)); err != nil {
			return nil, err
		}
	}
	block, err := b.unpack.DecodeAll(frame, make([]byte, 0, size))
	if err == nil && int64(len(block)) != size {
		err = fmt.Errorf("it has %d bytes, not %d", len(block), size)
	}
	return block, err
}
