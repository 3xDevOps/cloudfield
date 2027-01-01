package linkwire

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
)

// CopyConfig is local to each end of a certified worker link. Cache gives
// the private, persistent block store of the team the link authenticated.
// Timeout bounds a single image, including its independent connection.
type CopyConfig struct {
	Cache   func(context.Context, string) (string, [32]byte, error)
	Timeout time.Duration
}

// Copies opens a new transport for each image of an admitted operation.
type Copies struct {
	Config *CopyConfig
	Team   string
	Epoch  uint64
	Open   func(context.Context) (CopyStream, error)
}

// CopyImage names an image within the checked stage or export request.
type CopyImage struct {
	run, create, part string
	generation        int64
	direction         uint8
	image             *Image
	request           any
}

func (h Header) StageImage(part string) CopyImage {
	image := map[string]*Image{"state": h.State, "park": h.Park, "pack": h.Pack, "base": h.Base, "program": h.Program}[part]
	return CopyImage{h.Run, h.Create, part, h.Generation, StageBlocks, image, h}
}

func (h ExportHeader) ExportImage(ask ExportAsk, checkout bool) CopyImage {
	part, image := "state", ImageOf(h.Size, h.Inventory.Disk)
	if checkout {
		part, image = "park", ImageOf(h.CheckoutSize, h.CheckoutDigest)
	}
	return CopyImage{ask.Run, ask.Create, part, ask.Generation, ExportBlocks, image, struct {
		Ask    ExportAsk
		Header ExportHeader
	}{ask, h}}
}

func (c *Copies) pin(i CopyImage) (CopyPin, artifact.Digest, error) {
	if c.Config == nil || c.Config.Timeout <= 0 || c.Config.Cache == nil || c.Team == "" || c.Epoch == 0 ||
		i.run == "" || i.create == "" || i.generation < 1 || i.image == nil || i.image.Size > ExportMaxCheckout {
		return CopyPin{}, artifact.Digest{}, errCopyStream
	}
	digest, err := i.image.Sum()
	if err != nil || digest == (artifact.Digest{}) {
		return CopyPin{}, artifact.Digest{}, errCopyStream
	}
	scope, err := json.Marshal([]any{"disk-v1", c.Team, c.Epoch, i.run, i.generation, i.create, i.direction, i.part})
	if err != nil {
		return CopyPin{}, artifact.Digest{}, err
	}
	op, err := json.Marshal(i.request)
	if err != nil {
		return CopyPin{}, artifact.Digest{}, err
	}
	return CopyPin{Version: 1, Generation: uint64(i.generation), Direction: i.direction,
		Scope: sha256.Sum256(scope), Operation: sha256.Sum256(op), Size: i.image.Size}, digest, nil
}

// Cache reuse is confined to one worker and the same reserved create.
// The operation also pins the exact current image and its control request.
func (p *CopyPin) bind(worker artifact.Digest, create string, root artifact.Digest) {
	p.Worker = worker
	p.Base = sha256.Sum256(append(worker[:], create...))
	p.Root = root
}

// Send consumes the pinned source to EOF, including a recovery stream's
// final length check. Only requested extents are reread for transmission.
func (c *Copies) Send(ctx context.Context, i CopyImage, source io.Reader) error {
	p, disk, err := c.pin(i)
	if err != nil {
		return err
	}
	image, ok := source.(io.ReaderAt)
	if !ok {
		return errors.New("blockcopy: image cannot be read by extent")
	}
	ctx, cancel := context.WithTimeout(ctx, c.Config.Timeout)
	defer cancel()
	s, err := c.Open(ctx)
	if err != nil {
		return err
	}
	defer s.Abort()
	defer context.AfterFunc(ctx, s.Abort)()
	verified := artifact.VerifiedDisk(source, disk, p.Size)
	buf := make([]byte, artifact.BlockSize)
	var blocks []artifact.Digest
	for left := p.Size; left > 0; left -= artifact.BlockSize {
		if err = ctx.Err(); err != nil {
			return err
		}
		b := buf[:min(left, artifact.BlockSize)]
		if _, err = io.ReadFull(verified, b); err != nil {
			return err
		}
		blocks = append(blocks, sha256.Sum256(b))
	}
	if n, end := verified.Read(buf[:1]); n != 0 || end != io.EOF {
		return errors.Join(errCopyStream, end)
	}
	if err = binary.Write(s.Conn, binary.BigEndian, blocks); err != nil {
		return err
	}
	p.bind(s.Worker, i.create, artifact.BlocksDigest(p.Size, blocks))
	return s.Send(ctx, p, image)
}

// Receive returns a reader for the normal stage or receipt path. A cache
// hit by itself never authorizes a commit.
func (c *Copies) Receive(ctx context.Context, i CopyImage) (io.Reader, error) {
	p, disk, err := c.pin(i)
	if err != nil {
		return nil, err
	}
	copyCtx, cancel := context.WithTimeout(ctx, c.Config.Timeout)
	defer cancel()
	dir, key, err := c.Config.Cache(copyCtx, c.Team)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(dir) || key == ([32]byte{}) {
		return nil, errCopyStream
	}
	s, err := c.Open(copyCtx)
	if err != nil {
		return nil, err
	}
	defer s.Abort()
	defer context.AfterFunc(copyCtx, s.Abort)()
	blocks := make([]artifact.Digest, 1+(p.Size-1)/artifact.BlockSize)
	if err = binary.Read(s.Conn, binary.BigEndian, blocks); err != nil {
		return nil, err
	}
	p.bind(s.Worker, i.create, artifact.BlocksDigest(p.Size, blocks))
	s.disk = disk
	store, err := s.Receive(copyCtx, p, dir, key, blocks)
	if err != nil {
		return nil, err
	}
	return &copiedDisk{ctx: ctx, store: store, blocks: blocks, left: p.Size, empty: sha256.Sum256(zeroBlock[:])}, nil
}

type copiedDisk struct {
	ctx    context.Context
	store  *artifact.Folder
	blocks []artifact.Digest
	left   int64
	empty  artifact.Digest
	data   []byte
}

func (r *copiedDisk) Read(dst []byte) (int, error) {
	if r.left == 0 {
		return 0, io.EOF
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if len(r.data) == 0 {
		size := min(r.left, artifact.BlockSize)
		empty := r.empty
		if size != artifact.BlockSize {
			empty = sha256.Sum256(zeroBlock[:size])
		}
		id := r.blocks[0]
		if id == empty {
			r.data = zeroBlock[:size]
		} else {
			data, err := r.store.Get(r.ctx, id)
			if err != nil {
				return 0, err
			}
			if int64(len(data)) != size {
				return 0, errCopyStream
			}
			r.data = data
		}
		r.blocks = r.blocks[1:]
	}
	n := copy(dst, r.data)
	r.data = r.data[n:]
	r.left -= int64(n)
	return n, nil
}
