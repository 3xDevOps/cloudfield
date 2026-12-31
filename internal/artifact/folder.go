// Package artifact stores verified blocks and manifests for session recovery.
package artifact

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
)

const BlockSize = 4 << 20

// packedExt ends the name of an object kept compressed. Objects older
// servers wrote, and those that do not shrink, have no extension. The name
// keeps a server rolled back to an older build from reading one as damaged.
const packedExt = ".zst"

var ErrCorrupt = errors.New("artifact: block verification failed")

type Digest [sha256.Size]byte

func (d Digest) MarshalText() ([]byte, error) { return hex.AppendEncode(nil, d[:]), nil }

func (d *Digest) UnmarshalText(b []byte) error {
	if len(b) != hex.EncodedLen(len(d)) {
		return errors.New("artifact: invalid digest length")
	}
	_, err := hex.Decode(d[:], b)
	return err
}

// A Folder belongs to one team. The caller supplies the team's encryption
// key and a directory on the controller's persistent volume.
type Folder struct {
	Ledger    *disk.Ledger
	transfers sync.RWMutex
	dir       string
	aead      cipher.AEAD
	team      string
	open      func(string) (*os.File, error)
	pack      *zstd.Encoder
	unpack    *zstd.Decoder
}

func Open(dir string, team string, key [32]byte) (*Folder, error) {
	s, err := newFolder(dir, team, key, os.Open)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("artifact: create directory: %w", err)
	}
	for _, parent := range []string{dir, filepath.Dir(dir)} {
		if err := syncDir(parent); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func newFolder(dir string, team string, key [32]byte, open func(string) (*os.File, error)) (*Folder, error) {
	if team == "" || key == [32]byte{} {
		return nil, errors.New("artifact: missing team or key")
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	pack, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest))
	if err != nil {
		return nil, err
	}
	unpack, err := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(BlockSize))
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256([]byte(team))))
	return &Folder{dir: path, aead: aead, team: team, open: open, pack: pack, unpack: unpack}, nil
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func (s *Folder) path(d Digest) string {
	return filepath.Join(s.dir, hex.EncodeToString(d[:]))
}

// stat finds the file that holds d, compressed or not.
func (s *Folder) stat(d Digest) (fs.FileInfo, error) {
	info, err := os.Lstat(s.path(d) + packedExt)
	if errors.Is(err, fs.ErrNotExist) {
		return os.Lstat(s.path(d))
	}
	return info, err
}

// Put never replaces a block, even when another transfer wins the race.
// Existing bytes must pass the same check as a fresh transfer.
func (s *Folder) Put(ctx context.Context, d Digest, data []byte) error {
	return s.put(ctx, d, data, disk.Save)
}

func (s *Folder) put(ctx context.Context, d Digest, data []byte, class disk.Class) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(data) > BlockSize || sha256.Sum256(data) != d {
		return errors.New("artifact: wrong size or digest")
	}
	if _, err := s.stat(d); err == nil {
		return s.Durable(ctx, d)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// Most of a state disk's block is empty space.
	body, ext := s.pack.EncodeAll(data, nil), packedExt
	if len(body) >= len(data) {
		body, ext = data, ""
	}
	if s.Ledger != nil {
		release, err := s.Ledger.Book(class, uint64(len(body)+s.aead.Overhead()), "a session recovery block")
		if err != nil {
			return err
		}
		defer release()
	}
	f, err := os.CreateTemp(s.dir, ".put-*"+ext)
	if err != nil {
		return fmt.Errorf("artifact: start transfer: %w", err)
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(s.aead.Seal(nil, nil, body, append([]byte(s.team), d[:]...)))
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("artifact: write block: %w", err)
	}
	if _, err := s.read(ctx, f.Name(), d); err != nil {
		return err
	}
	if err := os.Link(f.Name(), s.path(d)+ext); errors.Is(err, fs.ErrExist) {
		return s.Durable(ctx, d)
	} else if err != nil {
		return fmt.Errorf("artifact: publish block: %w", err)
	}
	return syncDir(s.dir)
}

func (s *Folder) Get(ctx context.Context, d Digest) ([]byte, error) {
	data, err := s.read(ctx, s.path(d)+packedExt, d)
	if errors.Is(err, fs.ErrNotExist) {
		return s.read(ctx, s.path(d), d)
	}
	return data, err
}

func (s *Folder) read(ctx context.Context, path string, d Digest) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := s.open(path)
	if err != nil {
		return nil, fmt.Errorf("artifact: open block: %w", err)
	}
	limit := int64(BlockSize + s.aead.Overhead() + 1)
	raw, err := io.ReadAll(io.LimitReader(f, limit))
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	if int64(len(raw)) == limit {
		return nil, fmt.Errorf("%w: oversized block", ErrCorrupt)
	}
	data, err := s.aead.Open(nil, nil, raw, append([]byte(s.team), d[:]...))
	if err == nil && strings.HasSuffix(path, packedExt) {
		data, err = s.unpack.DecodeAll(data, nil)
	}
	if err != nil || sha256.Sum256(data) != d {
		return nil, ErrCorrupt
	}
	return data, nil
}

func (s *Folder) Durable(ctx context.Context, d Digest) error {
	if _, err := s.Get(ctx, d); err != nil {
		return err
	}
	return syncDir(s.dir)
}

func (s *Folder) Has(ctx context.Context, ids []Digest) ([]bool, error) {
	present := make([]bool, len(ids))
	for i, d := range ids {
		_, err := s.Get(ctx, d)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		present[i] = true
	}
	return present, nil
}
