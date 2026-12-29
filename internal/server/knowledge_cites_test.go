package server

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// The step records a blob for each file git finds and "" for the rest. It
// scans past versions git cannot answer for, however many, leaving them
// pending, skips a version removed while it runs, and a later run looks
// up only what is still pending.
func TestResolveKnowledgeCitesResumes(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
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
	removed := add("Removed while the step runs.", "c-removed", "a.go")
	var broken []string
	for i := range 12 {
		broken = append(broken, add(fmt.Sprintf("Git fails here %d.", i), "c-broken", "a.go"))
	}
	after := add("After the failures.", "c-good", "a.go")
	uncited := add("Cites nothing.", "c-good")
	calls := 0
	git := func(_ context.Context, _ domain.WorkspaceID, commit string, paths []string) ([]string, error) {
		calls++
		switch commit {
		case "c-broken":
			return nil, errors.New("git: object store unreadable")
		case "c-removed":
			if rmErr := db.DeleteMemory(ctx, ws.ID, removed, "", nil); rmErr != nil {
				t.Fatal(rmErr)
			}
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
	if recorded != 2 || err == nil || strings.Count(err.Error(), "object store unreadable") != 10 || !strings.Contains(err.Error(), "2 more versions could not be looked up") {
		t.Fatalf("first run = %d recorded, %v; want 2, ten git errors named and two counted", recorded, err)
	}
	blobsOf := func(id string) []string {
		t.Helper()
		_, versions, getErr := db.GetKnowledge(ctx, ws.ID, id, nil)
		if getErr != nil {
			t.Fatal(getErr)
		}
		return versions[0].Blobs
	}
	for id, want := range map[string][]string{found: {"blob-a", ""}, after: {"blob-a"}, broken[0]: nil, broken[11]: nil, uncited: nil} {
		if got := blobsOf(id); !slices.Equal(got, want) {
			t.Errorf("blobs of %s = %q; want %q", id, got, want)
		}
	}
	git2 := func(ctx context.Context, ws domain.WorkspaceID, _ string, paths []string) ([]string, error) {
		return git(ctx, ws, "c-good", paths)
	}
	calls = 0
	if recorded, err = resolveKnowledgeCites(ctx, db, git2); recorded != 12 || err != nil || calls != 12 {
		t.Fatalf("second run = %d recorded after %d lookups, %v; want only the 12 pending versions", recorded, calls, err)
	}
	if got := blobsOf(broken[11]); !slices.Equal(got, []string{"blob-a"}) {
		t.Errorf("blobs after the second run = %q; want resolved", got)
	}
}
