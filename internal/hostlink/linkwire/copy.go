package linkwire

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
)

type BlockRecord struct {
	Version           int
	Scope, Base, Root artifact.Digest
	Size              int64
	disk              artifact.Digest
}

func (r BlockRecord) matches(other BlockRecord) bool {
	return r == other && r.Version == 1 && r.Size > 0 &&
		r.Scope != (artifact.Digest{}) && r.Base != (artifact.Digest{}) && r.Root != (artifact.Digest{})
}

// ReceiveBlocks expects a locally verified record whose scope includes the operation,
// disk and direction. Fetch returns one bounded SendBlocks body for index i.
// A zero block is implicit. The caller keeps the store pinned through restore.
func ReceiveBlocks(ctx context.Context, dir string, key [32]byte, want, offered BlockRecord, blocks []artifact.Digest, fetch func(i int) ([]byte, error)) (*artifact.Folder, error) {
	const size = artifact.BlockSize
	if !want.matches(offered) || int64(len(blocks)) != (want.Size-1)/size+1 {
		return nil, errors.New("blockcopy: unexpected disk record")
	}
	blocks = append([]artifact.Digest(nil), blocks...)
	if artifact.BlocksDigest(want.Size, blocks) != want.Root {
		return nil, errors.New("blockcopy: unexpected block list")
	}
	store, err := artifact.Open(dir, fmt.Sprintf("disk-v1/%x/%x", want.Scope, want.Base), key)
	if err != nil {
		return nil, err
	}
	whole := sha256.New()
	check := want.disk != (artifact.Digest{})
	buf := make([]byte, size)
	empty := sha256.Sum256(buf)
	tail := sha256.Sum256(buf[:want.Size%size])
	isZero := func(i int, d artifact.Digest) bool {
		if i == len(blocks)-1 && want.Size%size != 0 {
			return d == tail
		}
		return d == empty
	}
	for i, d := range blocks {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := min(int64(size), want.Size-int64(i)*size)
		if isZero(i, d) {
			if check {
				_, _ = whole.Write(zeroBlock[:n])
			}
			continue
		}
		data, err := store.Get(ctx, d)
		if errors.Is(err, fs.ErrNotExist) {
			frame, fetchErr := fetch(i)
			if fetchErr != nil {
				return nil, fmt.Errorf("fetch block %d: %w", i, fetchErr)
			}
			r := bytes.NewReader(frame)
			data = buf[:n]
			if _, err = io.ReadFull(NewBlocks(r, n, nil, nil), data); err != nil {
				return nil, fmt.Errorf("decode block %d: %w", i, err)
			}
			if r.Len() != 0 {
				return nil, fmt.Errorf("extra data after block %d", i)
			}
			if err = store.Put(ctx, d, data); err != nil {
				return nil, fmt.Errorf("save block %d: %w", i, err)
			}
		} else if err != nil {
			return nil, err
		}
		if int64(len(data)) != n {
			return nil, fmt.Errorf("unexpected size of block %d", i)
		}
		if check {
			_, _ = whole.Write(data)
		}
	}
	if check && artifact.Digest(whole.Sum(nil)) != want.disk {
		return nil, errors.New("blockcopy: unexpected image digest")
	}
	for i, d := range blocks {
		if !isZero(i, d) {
			if err := store.Durable(ctx, d); err != nil {
				return nil, fmt.Errorf("verify block %d: %w", i, err)
			}
		}
	}
	return store, nil
}

// SendBlock reads only the requested extent of a pinned image.
func SendBlock(w io.Writer, image io.ReaderAt, pinned, requested BlockRecord, i int) error {
	if !pinned.matches(requested) || i < 0 || int64(i) > (pinned.Size-1)/artifact.BlockSize {
		return errors.New("blockcopy: unexpected block request")
	}
	at := int64(i) * artifact.BlockSize
	n := min(pinned.Size-at, int64(artifact.BlockSize))
	return SendBlocks(w, io.NewSectionReader(image, at, n), n, nil)
}
