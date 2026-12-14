package evidence

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestRetainedCaptureServesOnlyBytesMatchingItsDigest(t *testing.T) {
	f := newDurableCaptureFixture(t)
	s := f.service(t)
	artifact, original := f.source.add(t, f.run.ID, 1)
	packet, err := s.Capture(t.Context(), f.request("review", artifact.ID))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(original)
	want := "sha256:" + hex.EncodeToString(sum[:])
	stored, err := s.Get(t.Context(), f.run.WorkspaceID, packet.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Captures[0].Digest != want {
		t.Fatalf("retained digest = %q, want %q", stored.Captures[0].Digest, want)
	}
	got, reader, err := s.OpenArtifact(t.Context(), f.run.WorkspaceID, packet.ID, artifact.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || !bytes.Equal(data, original) || got.Digest != want {
		t.Fatalf("served %d bytes, digest %q, err %v", len(data), got.Digest, err)
	}

	record, err := f.db.GetEvidencePacket(t.Context(), packet.ID)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := s.captureDirectory(StorageKey(record))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, artifact.ID+".png")
	changed := bytes.Clone(original)
	changed[len(changed)-1] ^= 0xff
	if err = os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{"same length": changed, "longer": append(changed, 0)} {
		if err = os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, reader, err = s.OpenArtifact(t.Context(), f.run.WorkspaceID, packet.ID, artifact.ID); !errors.Is(err, ErrCaptureChanged) {
			if reader != nil {
				_ = reader.Close()
			}
			t.Fatalf("%s bytes that differ from the digest were served: %v", name, err)
		}
	}
}
