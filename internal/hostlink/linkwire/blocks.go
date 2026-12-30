package linkwire

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/klauspost/compress/zstd"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
)

// Before each block of artifact.BlockSize bytes, the last one shorter, the
// sender writes one byte: the block is the one the reader named at that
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

// HoleSkipper is a disk that passes over its next n bytes unread, and says
// so, where its file has a hole for all of them.
type HoleSkipper interface{ SkipHole(n int64) bool }

// fileSection is a part of a file, as an export gives a disk.
type fileSection struct {
	*io.SectionReader
	file       *os.File
	base, data int64
}

func (s *fileSection) SkipHole(n int64) bool {
	at, err := s.Seek(0, io.SeekCurrent)
	if err != nil {
		return false
	}
	if at += s.base; s.data <= at {
		s.data = disk.NextData(s.file, at)
	}
	if s.data < at+n {
		return false
	}
	_, err = s.Seek(n, io.SeekCurrent)
	return err == nil
}

// SendBlocks writes the size bytes of source to w as blocks, without the
// bytes of a block that is all zero or whose digest is have's at the same
// place. A hole of its file is not read.
func SendBlocks(w io.Writer, source io.Reader, size int64, have []artifact.Digest) error {
	return sendBlocks(w, source, size, have, nil)
}

// SendCheckoutBlocks waits for the controller between batches when next is set.
func SendCheckoutBlocks(w io.Writer, source io.Reader, size int64, next io.ByteReader) error {
	return sendBlocks(w, source, size, nil, next)
}

func sendBlocks(w io.Writer, source io.Reader, size int64, have []artifact.Digest, next io.ByteReader) error {
	if section, ok := source.(*io.SectionReader); ok {
		if outer, base, _ := section.Outer(); outer != nil {
			if file, isFile := outer.(*os.File); isFile {
				source = &fileSection{SectionReader: section, file: file, base: base}
			}
		}
	}
	holes, _ := source.(HoleSkipper)
	pack, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return err
	}
	defer func() { _ = pack.Close() }()
	buf := make([]byte, artifact.BlockSize)
	var packed []byte
	for i := 0; size > 0; i++ {
		if next != nil && i > 0 && i%checkoutBatch == 0 {
			b, err := next.ReadByte()
			if err != nil {
				return fmt.Errorf("wait for checkout block %d: %w", i, err)
			}
			if b != exportNext {
				return fmt.Errorf("expected a request for checkout block %d, got %#x", i, b)
			}
		}
		block := buf[:min(size, artifact.BlockSize)]
		if holes != nil && holes.SkipHole(int64(len(block))) {
			size -= int64(len(block))
			if _, err := w.Write([]byte{blockZero}); err != nil {
				return err
			}
			continue
		}
		if _, err := io.ReadFull(source, block); err != nil {
			return fmt.Errorf("read block %d: %w", i, err)
		}
		size -= int64(len(block))
		kind := blockSent
		switch {
		case bytes.Equal(block, zeroBlock[:len(block)]):
			kind = blockZero
		case i < len(have) && have[i] == sha256.Sum256(block):
			kind = blockKept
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
// block the sender says is have's is read with kept, and one it says so of
// at a place have names nothing is refused. Its reader checks the digest of
// the whole disk: nothing here is taken on the sender's word.
type Blocks struct {
	r    io.Reader
	left int64
	have []artifact.Digest
	kept func(artifact.Digest) ([]byte, error)
	next int
	more io.Writer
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

// NewCheckoutBlocks requests each subsequent batch when batches were agreed.
func NewCheckoutBlocks(ch io.ReadWriter, size int64, batches bool) *Blocks {
	b := NewBlocks(ch, size, nil, nil)
	if batches {
		b.more = ch
	}
	return b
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

// WriteFile writes the disk to f, which is empty, with a hole for each zero
// block, and leaves f as long as the disk. take is asked before the bytes
// of any other block are written.
func (b *Blocks) WriteFile(f *os.File, take func(n uint64) error) error {
	size, buf := b.left, make([]byte, artifact.BlockSize)
	for at := int64(0); b.left > 0; {
		block := buf[:min(b.left, artifact.BlockSize)]
		if err := b.open(); err != nil {
			return err
		}
		if len(b.rest) > 0 && &b.rest[0] == &zeroBlock[0] {
			b.rest = nil
		} else {
			if _, err := io.ReadFull(b, block); err != nil {
				return err
			}
			if err := take(uint64(len(block))); err != nil {
				return err
			}
			if _, err := f.WriteAt(block, at); err != nil {
				return err
			}
		}
		at += int64(len(block))
	}
	return f.Truncate(size)
}

func (b *Blocks) open() error {
	size, i := min(b.left, artifact.BlockSize), b.next
	if b.more != nil && i > 0 && i%checkoutBatch == 0 {
		if _, err := b.more.Write([]byte{exportNext}); err != nil {
			return fmt.Errorf("request checkout block %d: %w", i, err)
		}
	}
	var kind [1]byte
	if _, err := io.ReadFull(b.r, kind[:]); err != nil {
		return fmt.Errorf("read block %d: %w", i, errors.Join(io.ErrUnexpectedEOF, err))
	}
	switch kind[0] {
	case blockKept:
		if i >= len(b.have) || b.have[i] == (artifact.Digest{}) {
			return fmt.Errorf("the sender names block %d as one that is here, and it is not", i)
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
		return fmt.Errorf("the sender sent a block of an unknown kind %d", kind[0])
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
