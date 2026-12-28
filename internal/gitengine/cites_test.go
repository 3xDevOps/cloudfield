package gitengine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestCitedBlobsLeavesMissingCitationsUnresolved(t *testing.T) {
	e := newUnitEngine(t)
	ctx := context.Background()
	repo, err := e.InitWorkspaceRepo(ctx, domain.WorkspaceID("ws1"))
	if err != nil {
		t.Fatalf("InitWorkspaceRepo: %v", err)
	}
	source := t.TempDir()
	gitFileTest(t, source, "init", "-q", "-b", "main")
	gitFileTest(t, source, "config", "user.name", "Cites Test")
	gitFileTest(t, source, "config", "user.email", "cites@example.test")
	if err = os.MkdirAll(filepath.Join(source, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(source, "docs", "a.md"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitFileTest(t, source, "add", "-A")
	gitFileTest(t, source, "commit", "-q", "-m", "a")
	gitFileTest(t, source, "push", "-q", repo, "main")
	revParse := func(rev string) string {
		out, revErr := exec.Command("git", "-C", source, "rev-parse", rev).Output()
		if revErr != nil {
			t.Fatalf("rev-parse %s: %v", rev, revErr)
		}
		return strings.TrimSpace(string(out))
	}
	commit, blob := revParse("HEAD"), revParse("HEAD:docs/a.md")

	got, err := e.CitedBlobs(ctx, "ws1", commit, []string{"docs/a.md", "docs/gone.md", "docs", "../x", "./docs/a.md", "docs/", "docs/../docs/a.md", ".", "docs/a.md/", "docs/a.md/.", ":(glob)docs/*.md", "docs/*.md"})
	if err != nil {
		t.Fatalf("CitedBlobs: %v", err)
	}
	if want := []string{blob, "", "", "", blob, "", "", "", "", "", "", ""}; !slices.Equal(got, want) {
		t.Errorf("CitedBlobs = %q; want the file's blob and the rest unresolved %q", got, want)
	}
	for name, c := range map[string]struct {
		ws     domain.WorkspaceID
		commit string
	}{
		"missing commit": {"ws1", strings.Repeat("ab", 20)},
		"short commit":   {"ws1", commit[:7]},
		"missing repo":   {"ws2", commit},
	} {
		blobs, citeErr := e.CitedBlobs(ctx, c.ws, c.commit, []string{"docs/a.md"})
		if citeErr != nil || !slices.Equal(blobs, []string{""}) {
			t.Errorf("%s: CitedBlobs = %q, %v; want unresolved without an error", name, blobs, citeErr)
		}
	}
	loop := filepath.Join(e.cfg.ReposDir, "ws3.git")
	if err = os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	if got, err = e.CitedBlobs(ctx, "ws3", commit, []string{"docs/a.md"}); err == nil {
		t.Errorf("unreadable repo: CitedBlobs = %q; want an error so the version stays pending", got)
	}
}
