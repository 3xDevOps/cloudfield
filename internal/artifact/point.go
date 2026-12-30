package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Capture identifies the specific quiesced disk. A VM can wake without
// changing its generation.
type Capture struct {
	Run        domain.RunID `json:"run"`
	Generation int64        `json:"generation"`
	Wake       uint64       `json:"wake"`
	At         time.Time    `json:"at"`
	Live       bool         `json:"live,omitempty"`
	Clean      bool         `json:"clean"`
}

type Point struct {
	Capture
	Manifest Digest
	Size     int64
	Disk     Digest
}

type diskManifest struct {
	Capture
	Kind     string       `json:"kind"`
	Checkout domain.RunID `json:"checkout,omitempty"`
	Dirs     []string     `json:"dirs"`
	Blocks   []Digest     `json:"blocks"`
	Size     int64        `json:"size"`
	Disk     Digest       `json:"disk"`
}

// SaveState reads a frozen copy. Only the controller can commit the returned
// point to its session record and issue the receipt.
func (s *Folder) SaveState(ctx context.Context, c Capture, dirs []string, disk io.Reader) (Point, error) {
	if c.Run == "" || c.Generation < 0 || c.At.IsZero() || len(dirs) == 0 {
		return Point{}, errors.New("artifact: incomplete capture")
	}
	return s.saveDisk(ctx, diskManifest{Capture: c, Kind: "state", Dirs: dirs}, disk)
}

func (s *Folder) saveDisk(ctx context.Context, m diskManifest, source io.Reader) (Point, error) {
	class := disk.Save
	if m.Live {
		class = disk.Optional
	}
	m.At = m.At.UTC()
	buf := make([]byte, BlockSize)
	h := sha256.New()
	saved := make(map[Digest]bool)
	for {
		if err := ctx.Err(); err != nil {
			return Point{}, err
		}
		n, err := io.ReadFull(source, buf)
		if err == io.EOF {
			break
		}
		if err != nil && err != io.ErrUnexpectedEOF {
			return Point{}, fmt.Errorf("artifact: read disk: %w", err)
		}
		block := buf[:n]
		id := Digest(sha256.Sum256(block))
		if !saved[id] {
			if putErr := s.put(ctx, id, block, class); putErr != nil {
				return Point{}, putErr
			}
			saved[id] = true
		}
		m.Blocks = append(m.Blocks, id)
		m.Size += int64(n)
		_, _ = h.Write(block)
		if err == io.ErrUnexpectedEOF {
			break
		}
	}
	if m.Size == 0 {
		return Point{}, errors.New("artifact: empty disk")
	}
	copy(m.Disk[:], h.Sum(nil))
	raw, err := json.Marshal(m)
	if err != nil {
		return Point{}, err
	}
	id := Digest(sha256.Sum256(raw))
	if err := s.put(ctx, id, raw, class); err != nil {
		return Point{}, err
	}
	return Point{Capture: m.Capture, Manifest: id, Size: m.Size, Disk: m.Disk}, nil
}

// CheckState verifies the previous point before the controller drops its
// fallback. The manifest binds block order and lengths to the original disk.
func (s *Folder) CheckState(ctx context.Context, p Point) error {
	return s.checkDisk(ctx, p, "state", "")
}

// CheckPark reads each distinct block of the verified image once, including
// a single read for all full-size holes in a sparse checkout.
func (s *Folder) CheckPark(ctx context.Context, p Park) error {
	if p.Checkout == "" {
		return errors.New("artifact: missing parked checkout")
	}
	return s.checkDisk(ctx, p.Point, "park", p.Checkout)
}

func (s *Folder) checkDisk(ctx context.Context, p Point, kind string, checkout domain.RunID) error {
	m, err := s.diskManifest(ctx, p, kind, checkout)
	if err != nil {
		return err
	}
	seen := make(map[Digest]bool)
	for _, id := range m.Blocks {
		if !seen[id] {
			if _, err := s.Get(ctx, id); err != nil {
				return err
			}
			seen[id] = true
		}
	}
	return nil
}

// KeptBlocks is the blocks of the state point p in their order, for a copy
// that leaves out what is kept. One that does not read back whole is the
// zero digest.
func (s *Folder) KeptBlocks(ctx context.Context, p Point) ([]Digest, error) {
	m, err := s.diskManifest(ctx, p, "state", "")
	if err != nil {
		return nil, err
	}
	whole := make(map[Digest]bool)
	blocks := make([]Digest, len(m.Blocks))
	for i, id := range m.Blocks {
		if _, seen := whole[id]; !seen {
			_, err = s.Get(ctx, id)
			whole[id] = err == nil
		}
		if whole[id] {
			blocks[i] = id
		}
	}
	return blocks, ctx.Err()
}

// RestoreState publishes a complete state directory under the session lock.
// It never modifies an existing disk. The directory numbers in the guest
// depend on the exact order of dirs.json.
func (s *Folder) RestoreState(ctx context.Context, p Point, dir string) error {
	m, err := s.diskManifest(ctx, p, "state", "")
	if err != nil {
		return err
	}
	if _, err = os.Lstat(dir); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(dir)
	tmp, err := os.MkdirTemp(parent, ".restore-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	f, err := os.OpenFile(filepath.Join(tmp, "disk.img"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = s.restoreBlocks(ctx, m, f, true)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("artifact: restore disk: %w", err)
	}
	f, err = os.OpenFile(filepath.Join(tmp, "dirs.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(m.Dirs)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("artifact: restore directory list: %w", err)
	}
	if err := syncDir(tmp); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return err
	}
	return syncDir(parent)
}

func (s *Folder) diskManifest(ctx context.Context, p Point, kind string, key domain.RunID) (diskManifest, error) {
	var m diskManifest
	raw, err := s.Get(ctx, p.Manifest)
	if err != nil {
		return m, err
	}
	if err = json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("artifact: decode disk manifest: %w", err)
	}
	if m.Kind != kind || m.Checkout != key || m.Capture != p.Capture || m.Disk != p.Disk ||
		m.Size != p.Size || m.Size <= 0 || (len(m.Dirs) != 0) != (kind == "state") ||
		int64(len(m.Blocks)) != (m.Size-1)/BlockSize+1 {
		return m, errors.New("artifact: disk manifest does not match receipt")
	}
	return m, nil
}

func (s *Folder) restoreBlocks(ctx context.Context, m diskManifest, dst *os.File, whole bool) error {
	err := s.walkDisk(ctx, m, whole, func(block []byte, offset int64, hole bool) error {
		if hole {
			return nil
		}
		_, err := dst.WriteAt(block, offset)
		return err
	})
	if err != nil {
		return err
	}
	return dst.Truncate(m.Size)
}

// walkDisk visits the blocks of m, each checked against its digest. With
// whole set the SHA-256 of all of the disk is checked at the end too, which
// takes a pass over its zeros.
func (s *Folder) walkDisk(ctx context.Context, m diskManifest, whole bool, visit func([]byte, int64, bool) error) error {
	h := sha256.New()
	left := m.Size
	var zero []byte
	empty := Digest(sha256.Sum256(make([]byte, BlockSize)))
	for _, id := range m.Blocks {
		if err := ctx.Err(); err != nil {
			return err
		}
		// A flattened checkout can have more than 100 GiB of holes.
		// Verify the zero block once, then leave those extents sparse.
		block := zero
		if zero == nil || id != empty {
			var err error
			block, err = s.Get(ctx, id)
			if err != nil {
				return err
			}
			if zero == nil && len(block) == BlockSize && id == empty {
				zero = block
			}
		}
		if int64(len(block)) != min(left, BlockSize) {
			return errors.New("artifact: disk block length mismatch")
		}
		if visit != nil {
			if err := visit(block, m.Size-left, zero != nil && id == empty); err != nil {
				return err
			}
		}
		if whole {
			_, _ = h.Write(block)
		}
		left -= int64(len(block))
	}
	if whole && Digest(h.Sum(nil)) != m.Disk {
		return errors.New("artifact: disk digest mismatch")
	}
	return nil
}
