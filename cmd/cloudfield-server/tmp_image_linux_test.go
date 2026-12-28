package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"golang.org/x/sys/unix"
)

func TestTmpImageHelperConfinesReads(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "draft proof-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	read := func(path string, out *bytes.Buffer) error {
		return writeTmpImage("tmp:"+base64.RawURLEncoding.EncodeToString([]byte(path)), out)
	}
	file := write("桌面 01.jpg", img.Bytes())
	var out bytes.Buffer
	if err := read(file, &out); err != nil || !bytes.Equal(out.Bytes(), img.Bytes()) {
		t.Fatalf("read image: %v, got %d bytes", err, out.Len())
	}
	leaf, parent := filepath.Join(dir, "leaf"), filepath.Join(dir, "parent")
	if err := os.Symlink(file, leaf); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, parent); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	large := write("large.png", img.Bytes())
	if err := os.Truncate(large, domain.MaxImageBytes+1); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, leaf, filepath.Join(parent, filepath.Base(file)), fifo, large, write("fake.png", []byte("<svg/>"))} {
		out.Reset()
		if err := read(path, &out); err == nil || out.Len() != 0 {
			t.Fatalf("unsafe file %s: %v, got %d bytes", path, err, out.Len())
		}
	}
	if err := os.Link(file, filepath.Join(dir, "hardlink")); err != nil {
		t.Fatal(err)
	}
	if err := read(file, &out); err == nil || out.Len() != 0 {
		t.Fatalf("read multiply linked image: %v, got %d bytes", err, out.Len())
	}
}
