package artifact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParkRestoresOnlyTheRecordedCheckout(t *testing.T) {
	ctx := t.Context()
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, BlockSize*3)
	copy(data[BlockSize:], "checkout")
	c := Capture{Run: "session", Generation: 1, Wake: 2, At: time.Now()}
	p := Park{Point: Point{Capture: c, Disk: sha256.Sum256(data), Size: int64(len(data))}, Checkout: "tree", Reason: "unreadable"}
	if _, err = store.SavePark(ctx, p, bytes.NewReader(data[:BlockSize])); err == nil {
		t.Fatal("accepted partial checkout")
	}
	p, err = store.SavePark(ctx, p, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	other := p
	other.Checkout = "other"
	if _, err = store.RestorePark(ctx, other, dir); err == nil {
		t.Fatal("restored another checkout")
	}
	if err = store.RestoreState(ctx, p.Point, dir+"/state"); err == nil {
		t.Fatal("accepted a checkout as a state point")
	}
	name, err := store.RestorePark(ctx, p, dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("restored %d bytes: %v", len(got), err)
	}
	if err = os.Remove(name); err != nil {
		t.Fatal(err)
	}
	stream, err := store.ExportPark(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	got, err = io.ReadAll(stream)
	if closeErr := stream.Close(); err != nil || closeErr != nil || !bytes.Equal(got, data) {
		t.Fatalf("exported %d bytes: %v, %v", len(got), err, closeErr)
	}
	download, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err = store.ExportPark(download, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.CopyN(io.Discard, stream, 10); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err = io.Copy(io.Discard, stream); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted export: %v", err)
	}
	if err = stream.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(store.path(sha256.Sum256(data[BlockSize:2*BlockSize])) + packedExt); err != nil {
		t.Fatal(err)
	}
	if _, err = store.RestorePark(ctx, p, dir); err == nil {
		t.Fatal("restored without the middle block")
	}
	if _, err = store.ExportPark(ctx, p); err == nil {
		t.Fatal("export began with a missing block")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("left partial checkout: %v, %v", files, err)
	}
}

// A checkout restored without its whole SHA-256 is named by its blocks: the
// file has that digest however its zeros are kept, and no other file has.
func TestARestoredCheckoutIsOfItsBlocks(t *testing.T) {
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, BlockSize*4+7)
	copy(data[BlockSize:], "checkout")
	p, err := store.SavePark(t.Context(), Park{Point: Point{
		Capture: Capture{Run: "session", Generation: 1, Wake: 2, At: time.Now()}, Disk: sha256.Sum256(data), Size: int64(len(data)),
	}, Checkout: "tree", Reason: "unreadable"}, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path, want, err := store.RestoreParkBlocks(t.Context(), p, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, readErr := os.ReadFile(path); readErr != nil || !bytes.Equal(got, data) {
		t.Fatalf("restored %d bytes: %v", len(got), readErr)
	}
	of := func(path string) Digest {
		f, openErr := os.Open(path)
		if openErr != nil {
			t.Fatal(openErr)
		}
		defer func() { _ = f.Close() }()
		got, sumErr := FileBlocks(t.Context(), f)
		if sumErr != nil {
			t.Fatal(sumErr)
		}
		return got
	}
	file := func(data []byte) string {
		name := filepath.Join(t.TempDir(), "disk")
		if writeErr := os.WriteFile(name, data, 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
		return name
	}
	if of(path) != want || of(file(data)) != want {
		t.Fatal("the restored checkout, or the same with its zeros written, is not of the blocks it was saved with")
	}
	moved := bytes.Clone(data)
	copy(moved[BlockSize:], make([]byte, 8))
	copy(moved[2*BlockSize:], "checkout")
	for name, other := range map[string][]byte{
		"one byte": append(bytes.Clone(data[:len(data)-1]), 1), "a block at another place": moved,
		"longer by a zero": append(bytes.Clone(data), 0), "shorter by a block": data[:3*BlockSize],
	} {
		if of(file(other)) == want {
			t.Errorf("a disk with another %s has the same digest", name)
		}
	}
	if d, ok := ParseBlocksName(BlocksName(want)); !ok || d != want {
		t.Fatal("the name of a digest does not name it")
	}
	if _, ok := ParseBlocksName(hex.EncodeToString(want[:])); ok {
		t.Fatal("a SHA-256 was read as a digest of blocks")
	}
	if err = os.Remove(store.path(sha256.Sum256(data[BlockSize:2*BlockSize])) + packedExt); err != nil {
		t.Fatal(err)
	}
	if _, _, err = store.RestoreParkBlocks(t.Context(), p, dir); err == nil {
		t.Fatal("restored without a block")
	}
}
