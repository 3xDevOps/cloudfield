package artifact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Hold pins an in-flight transfer until its database row commits or the
// reader finishes. The controller shares one Folder across transfers.
func (s *Folder) Hold() func() {
	s.transfers.RLock()
	return s.transfers.RUnlock
}

type scan struct {
	At     time.Time
	Unused map[Digest]bool
}

// Sweep removes only objects absent from two complete scans at least one
// day apart, so an object outlives its last reference by a day or more.
// Snapshot archives contain their own copies of all blocks.
func (s *Folder) Sweep(ctx context.Context, now time.Time, roots func(context.Context) ([]Digest, error)) error {
	if !s.transfers.TryLock() {
		return nil
	}
	defer s.transfers.Unlock()
	path := filepath.Join(s.dir, ".scan")
	var last scan
	raw, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(raw, &last); err != nil {
			return fmt.Errorf("artifact: read previous scan: %w", err)
		}
		if now.Sub(last.At) < 24*time.Hour {
			return nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	ids, err := roots(ctx)
	if err != nil {
		return err
	}
	live := make(map[Digest]bool)
	for _, id := range ids {
		blocks, scanErr := s.recoveryBlocks(ctx, id)
		if scanErr != nil {
			return scanErr
		}
		live[id] = true
		for _, block := range blocks {
			live[block] = true
		}
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	next := scan{At: now, Unused: make(map[Digest]bool)}
	for _, entry := range entries {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		var id Digest
		if id.UnmarshalText([]byte(strings.TrimSuffix(entry.Name(), packedExt))) != nil || live[id] {
			continue
		}
		info, statErr := entry.Info()
		if statErr != nil {
			return statErr
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if !last.Unused[id] {
			next.Unused[id] = true
			continue
		}
		if removeErr := os.Remove(filepath.Join(s.dir, entry.Name())); removeErr != nil {
			return removeErr
		}
	}
	f, err := os.CreateTemp(s.dir, ".scan-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if err = errors.Join(json.NewEncoder(f).Encode(next), f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDir(s.dir)
}

func (s *Folder) recoveryBlocks(ctx context.Context, id Digest) ([]Digest, error) {
	data, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	var m diskManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m.Size <= 0 || int64(len(m.Blocks)) != (m.Size-1)/BlockSize+1 {
		return nil, errors.New("artifact: invalid recovery manifest during scan")
	}
	return m.Blocks, nil
}
