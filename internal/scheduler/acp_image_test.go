package scheduler

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"os"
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
	ref, err := saveReplyImage(dir, encoded)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(ref.URI, "aether://reply/")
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
	if _, err := saveReplyImage(dir, base64.StdEncoding.EncodeToString([]byte("<svg/>"))); err == nil {
		t.Fatal("saved arbitrary bytes as an image")
	}
	if again, err := saveReplyImage(dir, encoded); err != nil || again != ref {
		t.Fatalf("replayed image: %v, %v", again, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("replay left extra images: %v, %v", entries, err)
	}
}
