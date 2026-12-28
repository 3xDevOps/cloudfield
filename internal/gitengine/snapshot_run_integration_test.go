//go:build integration

package gitengine

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

func snapshotPaths(t *testing.T, e *Engine, run *domain.Run) []string {
	t.Helper()
	snaps, err := e.SnapshotRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, s := range snaps {
		for _, f := range s.Files {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

func TestPathRuleBetweenSnapshots(t *testing.T) {
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEngine(t, bus)
	e.cfg.MinInterval, e.cfg.MaxInterval = time.Hour, time.Hour
	url := serveTransport(t, e)
	seedWorkspace(t, e, url, "ws-shop")
	seedWorkspace(t, e, url, "ws-billing")
	const id = domain.RunID("run-path-rule")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-shop", id, "main", "migrate", "")
	if err != nil {
		t.Fatal(err)
	}
	extra, _, err := e.CreateRunCheckout(t.Context(), "ws-billing", domain.RepoKey(id, 1), "main", "migrate", "")
	if err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{ID: id, WorkspaceID: "ws-shop", Extras: []domain.RunRepo{{WorkspaceID: "ws-billing"}}}
	if err := e.StartDiffWatch(t.Context(), "ws-shop", id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.StopDiffWatch(id) })
	e.SnapshotNow(t.Context(), id)

	for _, dir := range []string{checkout, extra} {
		if err := os.MkdirAll(filepath.Join(dir, "db", "migrations"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(checkout, "db", "migrations", "0004.sql"), []byte("select 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := snapshotPaths(t, e, run); !slices.Contains(got, "db/migrations/0004.sql") {
		t.Fatalf("paths = %v, want the file written after the last snapshot", got)
	}
	if err := os.WriteFile(filepath.Join(extra, "db", "migrations", "0005.sql"), []byte("select 2;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := snapshotPaths(t, e, run); !slices.Contains(got, "db/migrations/0005.sql") {
		t.Fatalf("paths = %v, want the extra repository's file", got)
	}

	if err := os.RemoveAll(extra); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SnapshotRun(t.Context(), run); err == nil {
		t.Fatal("a checkout that cannot be read gave paths")
	}
}
