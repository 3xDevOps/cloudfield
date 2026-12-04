package server

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// The step records a blob for each file git finds and "" for the rest,
// leaves a version git could not answer for pending, and a later run
// resolves only that one.
func TestResolveKnowledgeCitesResumes(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws := &domain.Workspace{Name: "proj"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	add := func(body, commit string, files ...string) string {
		t.Helper()
		note := &store.Memory{WorkspaceID: ws.ID, Kind: store.MemoryGotcha, Source: store.MemoryFromMember, Body: body, Commit: commit, Files: files}
		if _, addErr := db.InsertMemory(ctx, note, nil); addErr != nil {
			t.Fatal(addErr)
		}
		return note.ID
	}
	found := add("Found and missing.", "c-good", "a.go", "gone.go")
	broken := add("Git fails here.", "c-broken", "a.go")
	uncited := add("Cites nothing.", "c-good")
	calls := 0
	git := func(_ context.Context, _ domain.WorkspaceID, commit string, paths []string) ([]string, error) {
		calls++
		if commit == "c-broken" {
			return nil, errors.New("git: object store unreadable")
		}
		blobs := make([]string, len(paths))
		for i, p := range paths {
			if p == "a.go" {
				blobs[i] = "blob-a"
			}
		}
		return blobs, nil
	}
	recorded, err := resolveKnowledgeCites(ctx, db, git)
	if recorded != 1 || err == nil || !strings.Contains(err.Error(), "object store unreadable") {
		t.Fatalf("first run = %d recorded, %v; want 1 and the git error", recorded, err)
	}
	blobsOf := func(id string) []string {
		t.Helper()
		_, versions, getErr := db.GetKnowledge(ctx, ws.ID, id, nil)
		if getErr != nil {
			t.Fatal(getErr)
		}
		return versions[0].Blobs
	}
	if got := blobsOf(found); !slices.Equal(got, []string{"blob-a", ""}) {
		t.Errorf("blobs of %s = %q; want the found file's blob and an unresolved citation", found, got)
	}
	if got := blobsOf(broken); got != nil {
		t.Errorf("blobs of the version git failed on = %q; want none recorded", got)
	}
	if got := blobsOf(uncited); got != nil {
		t.Errorf("blobs of a version citing nothing = %q; want none", got)
	}
	git2 := func(ctx context.Context, ws domain.WorkspaceID, _ string, paths []string) ([]string, error) {
		return git(ctx, ws, "c-good", paths)
	}
	calls = 0
	if recorded, err = resolveKnowledgeCites(ctx, db, git2); recorded != 1 || err != nil || calls != 1 {
		t.Fatalf("second run = %d recorded after %d lookups, %v; want only the pending version", recorded, calls, err)
	}
	if got := blobsOf(broken); !slices.Equal(got, []string{"blob-a"}) {
		t.Errorf("blobs after the second run = %q; want resolved", got)
	}
}
