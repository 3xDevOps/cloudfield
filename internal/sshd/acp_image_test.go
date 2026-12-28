package sshd

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestReplyImageFollowsTranscriptAccess(t *testing.T) {
	e := newTestEnv(t, nil)
	_, viewer := addMember(t, e, "reply viewer", domain.RoleViewer, false)
	id := strings.Repeat("a", 64)
	data := bytes.Repeat([]byte{1}, 256<<10)
	e.runs.readACPImage = func(run domain.RunID, key string) ([]byte, string, error) {
		if run != e.run.ID || key != id {
			t.Fatalf("unexpected session or image: %q %q", run, key)
		}
		return data, "image/png", nil
	}
	req := protocol.DevArtifactDownloadRequest{DevArtifactGetParams: protocol.DevArtifactGetParams{
		DevRunParams: protocol.DevRunParams{RunID: string(e.run.ID)}, ArtifactID: "reply:" + id,
	}}
	e.srv.cfg.Services.Development = nil
	stream, meta, err := e.srv.Local(viewer.ID).Artifact(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	if meta.Bytes != int64(len(data)) || meta.ContentType != "image/png" {
		t.Fatalf("bad metadata: %+v", meta)
	}
	if err := e.store.DeleteRun(t.Context(), e.run.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(stream); err == nil || len(got) == len(data) {
		t.Fatalf("deleted session returned %d image bytes, %v", len(got), err)
	}
	if next, _, err := e.srv.Local(viewer.ID).Artifact(t.Context(), req); err == nil {
		_ = next.Close()
		t.Fatal("reopened image after session deletion")
	}
}
