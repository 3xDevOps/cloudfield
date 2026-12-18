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

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Capture identifies the specific quiesced disk. A VM can wake without
// changing its generation.
type Capture struct {
	Run        domain.RunID `json:"run"`
	Generation int64        `json:"generation"`
	Wake       uint64       `json:"wake"`
	At         time.Time    `json:"at"`
	Clean      bool         `json:"clean"`
}

type Point struct {
	Capture
	Manifest Digest
	Size     int64
	Disk     Digest
}

type stateManifest struct {
	Capture
	Kind   string   `json:"kind"`
	Dirs   []string `json:"dirs"`
	Blocks []Digest `json:"blocks"`
	Size   int64    `json:"size"`
	Disk   Digest   `json:"disk"`
}

// SaveState reads a frozen copy. Only the controller can commit the returned
// point to its session record and issue the receipt.
func (s *Folder) SaveState(ctx context.Context, c Capture, dirs []string, disk io.Reader) (Point, error) {
	if c.Run == "" || c.Generation < 0 || c.At.IsZero() || len(dirs) == 0 {
		return Point{}, errors.New("artifact: incomplete capture")
	}
	c.At = c.At.UTC()
	m := stateManifest{Capture: c, Kind: "state", Dirs: dirs}
	buf := make([]byte, BlockSize)
	h := sha256.New()
	saved := make(map[Digest]bool)
	for {
		if err := ctx.Err(); err != nil {
			return Point{}, err
		}
		n, err := io.ReadFull(disk, buf)
		if err == io.EOF {
			break
		}
		if err != nil && err != io.ErrUnexpectedEOF {
			return Point{}, fmt.Errorf("artifact: read state disk: %w", err)
		}
		block := buf[:n]
		id := Digest(sha256.Sum256(block))
		if !saved[id] {
			if putErr := s.Put(ctx, id, block); putErr != nil {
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
		return Point{}, errors.New("artifact: empty state disk")
	}
	copy(m.Disk[:], h.Sum(nil))
	raw, err := json.Marshal(m)
	if err != nil {
		return Point{}, err
	}
	id := Digest(sha256.Sum256(raw))
	if err := s.Put(ctx, id, raw); err != nil {
		return Point{}, err
	}
	return Point{Capture: c, Manifest: id, Size: m.Size, Disk: m.Disk}, nil
}

// RestoreState publishes a complete state directory under the session lock.
// It never modifies an existing disk. The directory numbers in the guest
// depend on the exact order of dirs.json.
func (s *Folder) RestoreState(ctx context.Context, p Point, dir string) error {
	raw, err := s.Get(ctx, p.Manifest)
	if err != nil {
		return err
	}
	var m stateManifest
	if err = json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("artifact: decode state manifest: %w", err)
	}
	if m.Kind != "state" || m.Capture != p.Capture || m.Disk != p.Disk ||
		m.Size != p.Size || m.Size <= 0 || len(m.Dirs) == 0 ||
		int64(len(m.Blocks)) != (m.Size-1)/BlockSize+1 {
		return errors.New("artifact: state manifest does not match recovery point")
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
	err = s.restoreBlocks(ctx, m, f)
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

func (s *Folder) restoreBlocks(ctx context.Context, m stateManifest, dst io.Writer) error {
	h := sha256.New()
	w := io.MultiWriter(dst, h)
	left := m.Size
	for _, id := range m.Blocks {
		block, err := s.Get(ctx, id)
		if err != nil {
			return err
		}
		if int64(len(block)) != min(left, BlockSize) {
			return errors.New("artifact: state block length mismatch")
		}
		if _, err := w.Write(block); err != nil {
			return err
		}
		left -= int64(len(block))
	}
	if Digest(h.Sum(nil)) != m.Disk {
		return errors.New("artifact: state disk digest mismatch")
	}
	return nil
}
