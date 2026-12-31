package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

type noSandboxPull struct{}

func (noSandboxPull) SaveImage(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("unexpected sandbox image pull")
}

func TestCheckWorkerSandbox(t *testing.T) {
	t.Parallel()
	const ref = "cloudfield/standard:1"
	id := "sha256:" + strings.Repeat("a", 64)
	dir := t.TempDir()
	images, err := vmimage.Open(dir, "", noSandboxPull{}, disk.NewLedger(nil, -1, 0))
	if err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(dir, "tags.json"), map[string]string{ref: id})
	base := filepath.Join(dir, "bases", strings.ReplaceAll(id, ":", "-"))
	raw := filepath.Join(base, "disk.raw")
	writeUser := func(user string) {
		t.Helper()
		writeJSON(t, filepath.Join(base, "image.json"), map[string]any{"id": id, "config": vmimage.ImageConfig{User: user}})
	}
	writeUser("1000:1000")
	if err = checkWorkerSandbox(images, "cloudfield/standard:2", id); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("missing tag: %v", err)
	}
	if err = checkWorkerSandbox(images, ref, id); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing disk: %v", err)
	}
	if err = os.Symlink(filepath.Join(base, "image.json"), raw); err != nil {
		t.Fatal(err)
	}
	if err = checkWorkerSandbox(images, ref, id); err == nil {
		t.Error("accepted a symlink to a regular file")
	}
	if err = os.Remove(raw); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(raw, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = checkWorkerSandbox(images, ref, id); err == nil {
		t.Error("accepted an empty disk")
	}
	writeScratch(t, raw)
	if err = checkWorkerSandbox(images, ref, id); err != nil {
		t.Fatal(err)
	}
	if err = checkWorkerSandbox(images, ref, "sha256:"+strings.Repeat("b", 64)); err == nil {
		t.Error("accepted a different config ID")
	}
	writeUser("1000")
	if err = checkWorkerSandbox(images, ref, id); err != nil {
		t.Errorf("bare uid: %v", err)
	}
	for _, user := range []string{"", "0:0", "guest", "1000:0", "1001:1001"} {
		writeUser(user)
		if err = checkWorkerSandbox(images, ref, id); err == nil {
			t.Errorf("accepted sandbox image user %q", user)
		}
	}
}
