package scheduler

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplyImageIsolationAndReplay(t *testing.T) {
	e, _ := newACPEnv(t)
	dir := e.pty.ItemLogPath("run-1") + ".images"
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(buf.Bytes())
	ref, err := saveReplyImage(dir, encoded, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(ref.URI, "cloudfield://reply/")
	data, mime, err := e.sched.ReadACPImage("run-1", id)
	if err != nil || mime != "image/png" || !bytes.Equal(data, buf.Bytes()) {
		t.Fatalf("read reply: %q, %v", mime, err)
	}
	if _, _, err := e.sched.ReadACPImage("run-2", id); err == nil {
		t.Fatal("opened an image of another session")
	}
	if _, _, err := e.sched.ReadACPImage("run-2", "../run-1.items.jsonl.images/"+id); err == nil {
		t.Fatal("accepted a caller path")
	}
	if _, err := saveReplyImage(dir, base64.StdEncoding.EncodeToString([]byte("<svg/>")), nil); err == nil {
		t.Fatal("saved arbitrary bytes as an image")
	}
	if again, err := saveReplyImage(dir, encoded, nil); err != nil || again != ref {
		t.Fatalf("replayed image: %v, %v", again, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("replay left extra images: %v, %v", entries, err)
	}
}

func TestDurableReplyImageSyncAndReplay(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "reply.images")
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(buf.Bytes())
	failed := errors.New("sync failed")
	for i := range 3 {
		calls := 0
		ref, err := saveReplyImage(dir, encoded, func(f *os.File) error {
			calls++
			if calls == i+1 {
				return failed
			}
			return f.Sync()
		})
		if !errors.Is(err, failed) || ref.URI != "" {
			t.Fatalf("sync %d returned %q, %v", i, ref.URI, err)
		}
	}
	ref, err := saveReplyImage(dir, encoded, (*os.File).Sync)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, strings.TrimPrefix(ref.URI, "cloudfield://reply/"))
	if err = os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	again, err := saveReplyImage(dir, encoded, (*os.File).Sync)
	if err != nil || again != ref {
		t.Fatalf("replay returned %+v, %v", again, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(raw, buf.Bytes()) {
		t.Fatalf("replay after a partial write: %v", err)
	}
}
