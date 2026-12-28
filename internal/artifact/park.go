package artifact

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Park binds a flattened checkout to the session and sandbox that produced it.
// A disk no guest could read can still be exported.
type Park struct {
	Point
	Checkout domain.RunID
	Reason   string
	Readable bool
}

// ParkImage names one parked image: a checkout can have a selected image
// and older ones no reader could open.
type ParkImage struct {
	Checkout domain.RunID
	Manifest Digest
}

// SavePark checks the whole raw image against the digest from flattening.
// A caller must commit the park record before it can issue a receipt.
func (s *Folder) SavePark(ctx context.Context, p Park, disk io.Reader) (Park, error) {
	if p.Run == "" || p.Generation < 0 || p.Wake == 0 || p.At.IsZero() ||
		p.Checkout == "" || p.Reason == "" || p.Size <= 0 || p.Disk == (Digest{}) {
		return Park{}, errors.New("artifact: incomplete checkout park")
	}
	m := diskManifest{Capture: p.Capture, Kind: "park", Checkout: p.Checkout}
	point, err := s.saveDisk(ctx, m, disk)
	if err != nil {
		return Park{}, err
	}
	if point.Disk != p.Disk || point.Size != p.Size {
		return Park{}, errors.New("artifact: checkout changed after flattening")
	}
	p.Point = point
	return p, nil
}

// RestorePark returns a private, verified raw image. The caller removes
// it once the checkout has its own backing file.
func (s *Folder) RestorePark(ctx context.Context, p Park, dir string) (string, error) {
	path, _, err := s.restorePark(ctx, p, dir, true)
	return path, err
}

// RestoreParkBlocks is RestorePark with every block checked and the
// SHA-256 of all of the disk not: its receiver checks the BlocksDigest it
// returns, which is of the blocks p's manifest names.
func (s *Folder) RestoreParkBlocks(ctx context.Context, p Park, dir string) (path string, blocks Digest, err error) {
	return s.restorePark(ctx, p, dir, false)
}

func (s *Folder) restorePark(ctx context.Context, p Park, dir string, whole bool) (string, Digest, error) {
	defer s.Hold()()
	if p.Checkout == "" {
		return "", Digest{}, errors.New("artifact: missing parked checkout")
	}
	m, err := s.diskManifest(ctx, p.Point, "park", p.Checkout)
	if err != nil {
		return "", Digest{}, err
	}
	f, err := os.CreateTemp(dir, ".park-*")
	if err != nil {
		return "", Digest{}, err
	}
	err = s.restoreBlocks(ctx, m, f, whole)
	if err = errors.Join(err, f.Sync(), f.Close(), ctx.Err()); err != nil {
		return "", Digest{}, errors.Join(err, os.Remove(f.Name()))
	}
	return f.Name(), BlocksDigest(m.Size, m.Blocks), nil
}

// ExportPark verifies the whole disk before returning a reader. A second
// pass verifies each block again while streaming, without staging a raw
// copy on the controller.
func (s *Folder) ExportPark(ctx context.Context, p Park) (io.ReadCloser, error) {
	release := s.Hold()
	m, err := s.diskManifest(ctx, p.Point, "park", p.Checkout)
	if err == nil {
		err = s.walkDisk(ctx, m, true, nil)
	}
	if err != nil {
		release()
		return nil, err
	}
	r, w := io.Pipe()
	go func() {
		defer release()
		stop := context.AfterFunc(ctx, func() { _ = w.CloseWithError(ctx.Err()) })
		defer stop()
		err := s.walkDisk(ctx, m, true, func(block []byte, _ int64, _ bool) error {
			_, err := w.Write(block)
			return err
		})
		_ = w.CloseWithError(err)
	}()
	return r, nil
}
