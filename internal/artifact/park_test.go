package artifact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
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
	if err = os.Remove(store.path(sha256.Sum256(data[BlockSize : 2*BlockSize]))); err != nil {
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
