package gitengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// newSearchCheckout is run1's checkout of ws1, whose main holds the
// committed files, with the written files on top.
func newSearchCheckout(t *testing.T, committed, written map[string]string) *Engine {
	t.Helper()
	e := newUnitEngine(t)
	ctx := context.Background()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	gitFileTest(t, source, "init", "-q", "-b", "main")
	writeFiles(t, source, committed)
	if err = os.Symlink("a b:c.txt", filepath.Join(source, "link")); err != nil {
		t.Fatal(err)
	}
	gitFileTest(t, source, "add", "-A")
	gitFileTest(t, source, "-c", "user.name=Files Test", "-c", "user.email=files@example.test", "commit", "-q", "-m", "seed")
	gitFileTest(t, source, "push", "-q", repo, "main")
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "search", "")
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, checkout, written)
	return e
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFilesFindListsWhatTheTreeShows(t *testing.T) {
	ctx := context.Background()
	e := newSearchCheckout(t, map[string]string{
		".gitignore":  ".env\nnode_modules/\n",
		"a b:c.txt":   "x\n",
		"src/main.go": "package main\n",
		"gone.txt":    "x\n",
	}, map[string]string{
		"untracked.txt":            "x\n",
		".env":                     "SECRET=x\n",
		"node_modules/pkg/main.js": "x\n",
	})
	checkout, err := e.existingCheckoutPath("run1")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(checkout, "gone.txt")); err != nil {
		t.Fatal(err)
	}

	paths, truncated, err := e.FilesFind(ctx, "ws1", "run1", "")
	want := []string{".env", ".gitignore", "a b:c.txt", "src/main.go", "untracked.txt"}
	if err != nil || truncated || !slices.Equal(paths, want) {
		t.Fatalf("checkout find = %q, %v, %v; want %q", paths, truncated, err, want)
	}
	paths, truncated, err = e.FilesFind(ctx, "ws1", "", "main")
	want = []string{".gitignore", "a b:c.txt", "gone.txt", "link", "src/main.go"}
	if err != nil || truncated || !slices.Equal(paths, want) {
		t.Fatalf("base branch find = %q, %v, %v; want %q", paths, truncated, err, want)
	}

	many := make([]string, maxFindPaths+1)
	for i := range many {
		many[i] = fmt.Sprintf("f%06d", maxFindPaths-i)
	}
	if kept, over := boundPaths(many); len(kept) != maxFindPaths || !over || kept[0] != "f000000" || !slices.IsSorted(kept) {
		t.Fatalf("bound of %d paths = %d paths starting %q, truncated %v", len(many), len(kept), kept[0], over)
	}
	long := slices.Repeat([]string{strings.Repeat("n", 4000)}, 3000)
	for i := range long {
		long[i] += fmt.Sprint(i)
	}
	if kept, over := boundPaths(long); len(kept)*4000 > maxListingBytes || !over {
		t.Fatalf("bound of 12 MB of paths kept %d of them, truncated %v", len(kept), over)
	}
}

func TestFilesSearch(t *testing.T) {
	ctx := context.Background()
	committed := map[string]string{
		".gitignore": ".env\nnode_modules/\n",
		"a b:c.txt":  "Hello world\nfoo:bar\n",
		"kept.log":   "hello log\n",
		"dash.txt":   "-x marks the spot\n",
		"bin.dat":    "\x00hello\n",
		"many.txt":   strings.Repeat("hit\n", maxSearchMatches+500),
		"wide.txt":   strings.Repeat("é", 1000) + "needle\n",
	}
	e := newSearchCheckout(t, committed, map[string]string{
		".gitignore":          ".env\nnode_modules/\n*.log\n",
		"untracked.txt":       "hello untracked\n",
		".env":                "hello secret\n",
		"node_modules/x.js":   "hello module\n",
		"a b:c.txt":           "Hello world\nfoo:bar\nhello again\n",
		"dir with space/x.md": "say hello\n",
	})
	search := func(run domain.RunID, ref string, q SearchQuery) []SearchMatch {
		t.Helper()
		matches, truncated, err := e.FilesSearch(ctx, "ws1", run, ref, q)
		if err != nil || truncated {
			t.Fatalf("search %+v = %v, truncated %v", q, err, truncated)
		}
		return matches
	}
	got := search("run1", "", SearchQuery{Text: "hello"})
	want := []SearchMatch{
		{".env", 1, "hello secret"}, {"a b:c.txt", 1, "Hello world"}, {"a b:c.txt", 3, "hello again"},
		{"dir with space/x.md", 1, "say hello"}, {"kept.log", 1, "hello log"}, {"untracked.txt", 1, "hello untracked"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("checkout search = %+v, want what files.find lists: %+v", got, want)
	}
	if got = search("run1", "", SearchQuery{Text: "Hello", CaseSensitive: true}); !slices.Equal(got, want[1:2]) {
		t.Fatalf("case-sensitive search = %+v", got)
	}
	if got = search("run1", "", SearchQuery{Text: "fo+:b", Regex: true}); !slices.Equal(got, []SearchMatch{{"a b:c.txt", 2, "foo:bar"}}) {
		t.Fatalf("regex search = %+v", got)
	}
	if got = search("run1", "", SearchQuery{Text: "fo+:b"}); len(got) != 0 {
		t.Fatalf("fixed-string search for a pattern = %+v", got)
	}
	if got = search("run1", "", SearchQuery{Text: "-x"}); !slices.Equal(got, []SearchMatch{{"dash.txt", 1, "-x marks the spot"}}) {
		t.Fatalf("search for a dash = %+v", got)
	}
	if got = search("run1", "", SearchQuery{Text: "needle"}); len(got) != 1 || len(got[0].Text) > maxMatchTextBytes || !utf8.ValidString(got[0].Text) || !strings.HasPrefix(got[0].Text, "éé") {
		t.Fatalf("search in a long line = %+v", got)
	}
	if got = search("", "main", SearchQuery{Text: "hello"}); !slices.Equal(got, []SearchMatch{{"a b:c.txt", 1, "Hello world"}, {"kept.log", 1, "hello log"}}) {
		t.Fatalf("base branch search = %+v", got)
	}

	matches, truncated, err := e.FilesSearch(ctx, "ws1", "run1", "", SearchQuery{Text: "hit"})
	if err != nil || !truncated || len(matches) != maxSearchMatches {
		t.Fatalf("search past the match cap = %d matches, truncated %v, %v", len(matches), truncated, err)
	}
	_, _, err = e.FilesSearch(ctx, "ws1", "run1", "", SearchQuery{Text: "a(", Regex: true})
	if !errors.Is(err, ErrInvalidQuery) || !strings.Contains(err.Error(), "'a('") {
		t.Fatalf("invalid regex = %v, want git's own refusal", err)
	}
	for _, query := range []string{"", strings.Repeat("q", maxSearchQueryBytes+1), "a\nb", "a\x00b"} {
		if _, _, err = e.FilesSearch(ctx, "ws1", "run1", "", SearchQuery{Text: query}); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("query %q = %v, want ErrInvalidQuery", query, err)
		}
	}
}
