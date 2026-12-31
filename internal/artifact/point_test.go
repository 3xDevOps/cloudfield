package artifact

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
)

func TestStateRecovery(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	store, err := Open(filepath.Join(root, "artifacts"), "one", [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	dirs := []string{"agent/b", "agent/a"}
	c := Capture{Run: "first", Generation: 1, Wake: 5, At: time.Now(), Clean: true}
	data := append(bytes.Repeat([]byte("disk"), BlockSize/2), []byte("tail")...)
	p, err := store.SaveState(ctx, c, dirs, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	c.Run = "second"
	other, err := store.SaveState(ctx, c, dirs, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(store.dir)
	if err != nil || len(entries) != 4 || p.Manifest == other.Manifest {
		t.Fatalf("want two shared blocks and two distinct manifests, got %v, %v", entries, err)
	}
	if p.Disk != sha256.Sum256(data) || p.Size != int64(len(data)) {
		t.Fatal("point does not describe the captured disk")
	}
	target := filepath.Join(root, "restore")
	stale := p
	stale.Wake++
	if err = store.RestoreState(ctx, stale, target); err == nil {
		t.Fatal("accepted stale point")
	}
	if err = store.RestoreState(ctx, p, target); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(target, "disk.img"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("restored disk: %d bytes, %v", len(got), err)
	}
	raw, err := os.ReadFile(filepath.Join(target, "dirs.json"))
	var names []string
	if err != nil || json.Unmarshal(raw, &names) != nil || !slices.Equal(names, dirs) {
		t.Fatalf("directory mapping %q: %v", raw, err)
	}
	if err := store.RestoreState(ctx, other, target); !errors.Is(err, os.ErrExist) {
		t.Fatalf("restore over live disk: %v", err)
	}
	tail := sha256.Sum256([]byte("tail"))
	if err := os.WriteFile(store.path(tail), []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveState(ctx, c, dirs, bytes.NewReader(data)); err == nil {
		t.Fatal("reused corrupt block")
	}
	dst := filepath.Join(root, "failed")
	if err := store.RestoreState(ctx, p, dst); err == nil {
		t.Fatal("restored corrupt point")
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial restore visible: %v", err)
	}
}

func TestFolderVerifiesBeforePublication(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	a, err := Open(root, "one", [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(root, "two", [32]byte{2})
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("a synthetic state disk block")
	id := Digest(sha256.Sum256(data))
	if err = a.Put(ctx, id, []byte("different")); err == nil {
		t.Fatal("accepted mismatched data")
	}
	if _, err = os.Stat(a.path(id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed put visible: %v", err)
	}
	if err = a.Put(ctx, id, data); err != nil {
		t.Fatal(err)
	}
	if found, hasErr := b.Has(ctx, []Digest{id}); hasErr != nil || found[0] {
		t.Fatalf("unexpected presence: %v, %v", found, hasErr)
	}
	raw, err := os.ReadFile(a.path(id))
	if err != nil || bytes.Contains(raw, data) {
		t.Fatalf("encrypted file: %v", err)
	}
	if err := os.WriteFile(b.path(id), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.Durable(ctx, id); err == nil {
		t.Fatal("accepted block under another key")
	}
}

func TestLocalKeyFollowsTheController(t *testing.T) {
	dir := t.TempDir()
	first, err := OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("example")
	id := sha256.Sum256(data)
	if err = first.Put(t.Context(), id, data); err != nil {
		t.Fatal(err)
	}
	next, err := OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Durable(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "artifact.key")); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenLocal(dir); err == nil {
		t.Fatal("created a replacement key over existing objects")
	}
}

func TestStateRecoveryDiskReserve(t *testing.T) {
	ctx := t.Context()
	objects, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const total = 64 << 30
	lines := disk.LinesFor(total, 0, 8<<30)
	free := lines.Reclaim
	objects.Ledger = disk.NewLedger(func() (disk.Usage, error) {
		return disk.Usage{TotalBytes: total, FreeBytes: free}, nil
	}, 0, 8<<30)
	c := Capture{Run: "session", At: time.Now(), Wake: 1, Live: true}
	capture := func(data string) error {
		t.Helper()
		_, saveErr := objects.SaveState(ctx, c, []string{"state"}, bytes.NewReader([]byte(data)))
		if objects.Ledger.Booked() != 0 {
			t.Fatal("left recovery space booked")
		}
		return saveErr
	}
	var short *disk.Shortage
	if err = capture("live"); !errors.As(err, &short) || short.Class != disk.Optional {
		t.Errorf("live point at reclaim threshold: %v", err)
	}
	c.Live = false
	if err = capture("stopped"); err != nil {
		t.Fatal(err)
	}
	free = lines.Reserve
	if err = capture("stopped"); err != nil {
		t.Fatalf("charged existing objects: %v", err)
	}
	if err = capture("other"); !errors.As(err, &short) || short.Class != disk.Save {
		t.Errorf("stopped point at reserve: %v", err)
	}
	c.At = c.At.Add(time.Minute)
	if err = capture("stopped"); !errors.As(err, &short) {
		t.Errorf("new manifest at reserve: %v", err)
	}
}

func TestBlocksAreKeptCompressed(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir(), "one", [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	// A state disk's block: a few database pages and empty space.
	sparse, noise := make([]byte, BlockSize), make([]byte, BlockSize)
	for _, b := range [][]byte{sparse[:32<<10], noise} {
		if _, err = rand.Read(b); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name  string
		block []byte
		limit int64
	}{
		{"mostly empty", sparse, 64 << 10},
		{"does not shrink", noise, BlockSize + int64(store.aead.Overhead())},
	} {
		id := Digest(sha256.Sum256(c.block))
		if err = store.Put(ctx, id, c.block); err != nil {
			t.Fatal(err)
		}
		if got, getErr := store.Get(ctx, id); getErr != nil || !bytes.Equal(got, c.block) {
			t.Errorf("%s: read back %d bytes, %v", c.name, len(got), getErr)
		}
		if info, statErr := store.stat(id); statErr != nil || info.Size() > c.limit {
			t.Errorf("%s: stored as %v, %v; want at most %d bytes", c.name, info, statErr, c.limit)
		}
	}
}

// A block an older server wrote uncompressed is read and used again as it is.
func TestAnUncompressedBlockStaysInUse(t *testing.T) {
	ctx := t.Context()
	store, err := Open(t.TempDir(), "one", [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, BlockSize)
	id := Digest(sha256.Sum256(data))
	old := store.aead.Seal(nil, nil, data, append([]byte("one"), id[:]...))
	if err = os.WriteFile(store.path(id), old, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = store.Put(ctx, id, data); err != nil {
		t.Fatal(err)
	}
	if got, getErr := store.Get(ctx, id); getErr != nil || !bytes.Equal(got, data) {
		t.Fatalf("read back %d bytes, %v", len(got), getErr)
	}
	if entries, _ := os.ReadDir(store.dir); len(entries) != 1 {
		t.Fatalf("stored again beside the old block: %v", entries)
	}
}
