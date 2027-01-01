package linkwire

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
)

// BlockBase names the previous verified, still pinned image of this disk.
type BlockBase struct {
	Pin    CopyPin
	Blocks []artifact.Digest
}

// ChangeCounts covers one read of a frozen image. SourceBytes counts bytes
// actually returned by the source, including short reads on failure. Only
// a successful read partitions the image into changed and reused bytes.
// A changed block counts at its logical length even when it became zero.
type ChangeCounts struct {
	SourceBytes  int64
	ChangedBytes int64
	ReusedBytes  int64
}

// ReadChangedBlocks reads candidates once and returns the ordered block
// digests only if they reproduce the independently authorized current root.
// Both pins must come from local authority. The caller holds the frozen
// source and base through the read. Never derive current.Root from dirty,
// the proposed block list or a peer's offer.
//
// dirty has one hint per block. With no hints (nil), check all data blocks
// if the roots differ. A missed change fails the read. stage receives each
// new nonzero block once in borrowed memory for provisional, content-addressed
// storage only. It must publish no references. Neither staging nor a matching
// root is a receipt.
func ReadChangedBlocks(ctx context.Context, source *io.SectionReader, current CopyPin, base BlockBase, dirty []bool,
	stage func(context.Context, artifact.Digest, []byte) error,
) ([]artifact.Digest, ChangeCounts, error) {
	var counts ChangeCounts
	if source == nil || stage == nil || source.Size() != current.Size || !base.matches(current) ||
		dirty != nil && len(dirty) != len(base.Blocks) {
		return nil, counts, errCopyStream
	}
	blocks := slices.Clone(base.Blocks)
	if slices.Contains(blocks, artifact.Digest{}) || artifact.BlocksDigest(current.Size, blocks) != base.Pin.Root {
		return nil, counts, errCopyStream
	}
	outer, start, _ := source.Outer()
	if outer == nil || start < 0 {
		return nil, counts, errCopyStream
	}
	file, _ := outer.(*os.File)
	if file != nil {
		info, err := file.Stat()
		if err != nil {
			return nil, counts, err
		}
		if !info.Mode().IsRegular() || start > info.Size()-current.Size {
			return nil, counts, errCopyStream
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, counts, err
	}
	if current.Root == base.Pin.Root {
		counts.ReusedBytes = current.Size
		return blocks, counts, nil
	}

	var changed, data int64
	kept := make(map[artifact.Digest]bool, len(blocks))
	for _, id := range blocks {
		kept[id] = true
	}
	buf := make([]byte, artifact.BlockSize)
	empty := artifact.Digest(sha256.Sum256(zeroBlock[:]))
	for i, previous := range blocks {
		if err := ctx.Err(); err != nil {
			return nil, counts, err
		}
		if dirty != nil && !dirty[i] {
			continue
		}
		at := int64(i) * artifact.BlockSize
		block := buf[:min(current.Size-at, artifact.BlockSize)]
		if len(block) < artifact.BlockSize {
			empty = sha256.Sum256(zeroBlock[:len(block)])
		}
		if file != nil && data <= start+at {
			data = disk.NextData(file, start+at)
		}
		id := empty
		if file == nil || data < start+at+int64(len(block)) {
			read, err := source.ReadAt(block, at)
			counts.SourceBytes += int64(read)
			if read != len(block) {
				err = errors.Join(err, io.ErrUnexpectedEOF)
			}
			if err != nil && err != io.EOF {
				return nil, counts, fmt.Errorf("read block %d: %w", i, err)
			}
			if err := ctx.Err(); err != nil {
				return nil, counts, err
			}
			id = sha256.Sum256(block)
		}
		if id == previous {
			continue
		}
		blocks[i] = id
		changed += int64(len(block))
		if id != empty && !kept[id] {
			if err := stage(ctx, id, block); err != nil {
				return nil, counts, fmt.Errorf("stage block %d: %w", i, err)
			}
			kept[id] = true
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, counts, err
	}
	if artifact.BlocksDigest(current.Size, blocks) != current.Root {
		return nil, counts, errCopyStream
	}
	counts.ChangedBytes = changed
	counts.ReusedBytes = current.Size - changed
	return blocks, counts, nil
}

func (b BlockBase) matches(current CopyPin) bool {
	if current.Size <= 0 || current.Size > ExportMaxCheckout || current.Version != 1 ||
		current.Direction != ExportBlocks || current.Generation == 0 || current.Worker == (artifact.Digest{}) ||
		current.Scope == (artifact.Digest{}) || current.Base == (artifact.Digest{}) ||
		current.Root == (artifact.Digest{}) || current.Operation == (artifact.Digest{}) {
		return false
	}
	// The operation and root can change between checkpoints. Everything
	// else, including the authenticated disk scope, must stay the same.
	current.Operation, current.Root = b.Pin.Operation, b.Pin.Root
	return b.Pin == current && current.Operation != (artifact.Digest{}) && current.Root != (artifact.Digest{}) &&
		int64(len(b.Blocks)) == 1+(current.Size-1)/artifact.BlockSize
}
