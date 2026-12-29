package hoststage

import (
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

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// Images is the part of the host's image store an image transfer goes to.
type Images interface {
	ImportImage(ctx context.Context, ref, id string, r io.Reader) (vmimage.Base, error)
	Images() ([]string, error)
}

// Stager keeps on a host what its primary sends: images in the image
// store, program disks and packs as files under Dir, named by digest and
// by commit. MinFree is the server's free-disk reserve override.
type Stager struct {
	Dir     string
	Images  Images
	MinFree int64
}

// Receive is Serve's receive on a host.
func (s *Stager) Receive(ctx context.Context) func(Header, io.Reader) error {
	return func(h Header, body io.Reader) error {
		if err := s.room(h); err != nil {
			return err
		}
		switch h.Kind {
		case KindImage:
			_, err := s.Images.ImportImage(ctx, h.Ref, h.Digest, body)
			return err
		case KindProgram:
			return s.keep(body, h, s.ProgramPath(h.Digest))
		default:
			return s.keep(body, h, s.PackPath(h.Commit))
		}
	}
}

// room refuses a transfer the filesystem under Dir cannot hold above its
// reserve, before any of it is written. A negative MinFree turns the check
// off, as it does for the server. An image takes about three times
// its size while it is built: the archive, its unpacked files and the disk.
func (s *Stager) room(h Header) error {
	if s.MinFree < 0 {
		return nil
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	usage, err := disk.Filesystem(s.Dir)
	if err != nil {
		return fmt.Errorf("receive %s: %w", h.Staged(), err)
	}
	need := uint64(h.Size)
	if h.Kind == KindImage {
		need *= 3
	}
	floor := disk.Reserve(usage.TotalBytes, s.MinFree)
	if usage.FreeBytes < floor+need {
		return fmt.Errorf("receive %s: it needs %d bytes, and %s has %d free with %d to keep free", h.Staged(), need, s.Dir, usage.FreeBytes, floor)
	}
	return nil
}

// RemoveLeftovers deletes what transfers cut off by a stop of the host
// agent left behind. The agent runs it before it serves any transfer.
func (s *Stager) RemoveLeftovers() error {
	for _, dir := range []string{"programs", "packs"} {
		leftovers, err := filepath.Glob(filepath.Join(s.Dir, dir, ".receive-*"))
		if err != nil {
			return err
		}
		for _, f := range leftovers {
			if err = os.Remove(f); err != nil {
				return err
			}
		}
	}
	return nil
}

// ProgramPath is where the program disk of digest is kept.
func (s *Stager) ProgramPath(digest string) string {
	return filepath.Join(s.Dir, "programs", strings.TrimPrefix(digest, "sha256:")+".raw")
}

// PackPath is where the pack of everything commit reaches is kept.
func (s *Stager) PackPath(commit string) string {
	return filepath.Join(s.Dir, "packs", commit+".pack")
}

// keep writes body to path only when its sha256 is h.Digest, and syncs it
// before the host answers: Staged lists it from then on, so the primary
// never sends it again. A file there already is kept as it is.
func (s *Stager) keep(body io.Reader, h Header, path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".receive-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, sum), body)
	if err == nil {
		err = tmp.Chmod(0o444)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return fmt.Errorf("receive %s: %w", h.Staged(), err)
	}
	if got := "sha256:" + hex.EncodeToString(sum.Sum(nil)); got != h.Digest {
		return fmt.Errorf("receive %s: its bytes have digest %s", h.Staged(), got)
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// Staged lists what the host holds, as the entries of its report.
func (s *Stager) Staged() ([]string, error) {
	images, err := s.Images.Images()
	if err != nil {
		return nil, err
	}
	var staged []string
	for _, id := range images {
		staged = append(staged, Header{Kind: KindImage, Digest: id}.Staged())
	}
	for _, d := range []struct{ kind, dir, suffix, prefix string }{
		{KindProgram, "programs", ".raw", "sha256:"},
		{KindPack, "packs", ".pack", ""},
	} {
		entries, err := os.ReadDir(filepath.Join(s.Dir, d.dir))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if name, ok := strings.CutSuffix(e.Name(), d.suffix); ok && !strings.HasPrefix(name, ".") {
				staged = append(staged, d.kind+":"+d.prefix+name)
			}
		}
	}
	return staged, nil
}
