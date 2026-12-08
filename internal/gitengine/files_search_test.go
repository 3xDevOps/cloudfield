package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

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

// found shows each match as path:line:text with the match in brackets.
func found(matches []SearchMatch) []string {
	out := make([]string, len(matches))
	for i, m := range matches {
		out[i] = fmt.Sprintf("%s:%d:%s[%s]%s", m.Path, m.Line, m.Text[:m.MatchStart], m.Text[m.MatchStart:m.MatchEnd], m.Text[m.MatchEnd:])
	}
	return out
}

func TestFilesFindListsWhatTheTreeShows(t *testing.T) {
	ctx := context.Background()
	e := newSearchCheckout(t, map[string]string{
		".gitignore":  ".env\nnode_modules/\n",
		"a b:c.txt":   "x\n",
		"src/main.go": "package main\n",
		"gone.txt":    "x\n",
		"docs/a.md":   "chapter one\n",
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
	// The folder is renamed and a link keeps its old name, unstaged.
	if err = os.Rename(filepath.Join(checkout, "docs"), filepath.Join(checkout, "documentation")); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("documentation", filepath.Join(checkout, "docs")); err != nil {
		t.Fatal(err)
	}

	paths, truncated, err := e.FilesFind(ctx, "ws1", "run1", "")
	want := []string{".env", ".gitignore", "a b:c.txt", "documentation/a.md", "src/main.go", "untracked.txt"}
	if err != nil || truncated || !slices.Equal(paths, want) {
		t.Fatalf("checkout find = %q, %v, %v; want %q", paths, truncated, err, want)
	}
	matches, _, err := e.FilesSearch(ctx, "ws1", "run1", "", SearchQuery{Text: "chapter"})
	if got := found(matches); err != nil || !slices.Equal(got, []string{"documentation/a.md:1:[chapter] one"}) {
		t.Fatalf("search through a symlinked folder = %q, %v", got, err)
	}
	paths, truncated, err = e.FilesFind(ctx, "ws1", "", "main")
	want = []string{".gitignore", "a b:c.txt", "docs/a.md", "gone.txt", "link", "src/main.go"}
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
		".gitignore":  ".env\nnode_modules/\n",
		"a b:c.txt":   "Hello world\nfoo:bar\n",
		"kept.log":    "hello log\n",
		"crlf.txt":    "hello crlf\r\n",
		"dash.txt":    "-x marks the spot\n",
		"bin.dat":     "\x00hello\n",
		"big.txt":     strings.Repeat("hello\n", maxSearchFileBytes/6+1),
		"many.txt":    strings.Repeat("hit\n", maxSearchMatches+500),
		"wide.txt":    strings.Repeat("é", 1000) + "needle and more\n",
		"unicode.txt": "Привет\nCAFÉ\n",
		"digits.txt":  "order 12345 shipped\n",
	}
	written := map[string]string{
		".gitignore":          ".env\nnode_modules/\n*.log\n__pycache__/\n",
		"untracked.txt":       "hello untracked\n",
		".env":                "hello secret\n",
		"node_modules/x.js":   "hello module\n",
		"a b:c.txt":           "Hello world\nfoo:bar\nhello again\n",
		"dir with space/x.md": "say hello\n",
		"logs/server.log":     "hello server\n",
	}
	// Ignored folders whose names together pass the 2 MiB argument limit.
	for i := range 3000 {
		written[fmt.Sprintf("%spkg%04d/__pycache__/m.pyc", strings.Repeat("deep/", 140), i)] = "hello cache\n"
	}
	e := newSearchCheckout(t, committed, written)
	search := func(run domain.RunID, ref string, q SearchQuery) []string {
		t.Helper()
		matches, truncated, err := e.FilesSearch(ctx, "ws1", run, ref, q)
		if err != nil || truncated {
			t.Fatalf("search %+v = %v, truncated %v", q, err, truncated)
		}
		return found(matches)
	}
	want := []string{
		".env:1:[hello] secret", "a b:c.txt:1:[Hello] world", "a b:c.txt:3:[hello] again", "crlf.txt:1:[hello] crlf",
		"dir with space/x.md:1:say [hello]", "kept.log:1:[hello] log", "logs/server.log:1:[hello] server", "untracked.txt:1:[hello] untracked",
	}
	if got := search("run1", "", SearchQuery{Text: "hello"}); !slices.Equal(got, want) {
		t.Fatalf("checkout search = %q, want what files.find lists: %q", got, want)
	}
	if got := search("", "main", SearchQuery{Text: "hello"}); !slices.Equal(got, []string{"a b:c.txt:1:[Hello] world", "crlf.txt:1:[hello] crlf", "kept.log:1:[hello] log"}) {
		t.Fatalf("base branch search = %q", got)
	}
	for q, want := range map[SearchQuery][]string{
		{Text: "Hello", CaseSensitive: true}: {"a b:c.txt:1:[Hello] world"},
		{Text: "fo+:b", Regex: true}:         {"a b:c.txt:2:[foo:b]ar"},
		{Text: "fo+:b"}:                      {},
		{Text: "b:c"}:                        {},
		{Text: "-x"}:                         {"dash.txt:1:[-x] marks the spot"},
		{Text: `\d+`, Regex: true}:           {"digits.txt:1:order [12345] shipped"},
		{Text: "привет"}:                     {"unicode.txt:1:[Привет]"},
		{Text: "café"}:                       {"unicode.txt:2:[CAFÉ]"},
		{Text: "needle"}:                     {"wide.txt:1:" + strings.Repeat("é", 192) + "[needle] and more"},
	} {
		got := search("run1", "", q)
		if !slices.Equal(got, want) {
			t.Errorf("checkout search %+v = %q, want %q", q, got, want)
		}
		if base := search("", "main", q); !slices.Equal(base, got) {
			t.Errorf("base branch search %+v = %q, want the checkout's %q", q, base, got)
		}
	}

	for _, ref := range []string{"", "main"} {
		run := domain.RunID("run1")
		if ref != "" {
			run = ""
		}
		matches, truncated, err := e.FilesSearch(ctx, "ws1", run, ref, SearchQuery{Text: "hit"})
		if err != nil || !truncated || len(matches) != maxSearchMatches || matches[maxSearchMatches-1].Line != maxSearchMatches {
			t.Fatalf("search of %q past the match cap = %d matches, truncated %v, %v", ref, len(matches), truncated, err)
		}
	}
	for query, message := range map[string]string{
		`(a)\1`:                "invalid search query: error parsing regexp: invalid escape sequence: `\\1`",
		"a(":                   "invalid search query: error parsing regexp: missing closing ): `a(`",
		"((a{100}){100}){100}": "invalid search query: error parsing regexp: invalid repeat count: `{100}`",
	} {
		start := time.Now()
		_, _, err := e.FilesSearch(ctx, "ws1", "run1", "", SearchQuery{Text: query, Regex: true})
		if !errors.Is(err, ErrInvalidQuery) || err.Error() != message || time.Since(start) > time.Second {
			t.Errorf("regex %q = %v after %v, want %q at once", query, err, time.Since(start), message)
		}
	}
	for _, query := range []string{"", strings.Repeat("q", maxSearchQueryBytes+1), "a\nb", "a\x00b"} {
		if _, _, err := e.FilesSearch(ctx, "ws1", "run1", "", SearchQuery{Text: query}); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("query %q = %v, want ErrInvalidQuery", query, err)
		}
	}
}

func TestSearchReadsALongLineInBoundedMemory(t *testing.T) {
	re, err := compileQuery(SearchQuery{Text: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	s := newSearcher(context.Background(), re)
	content := append(bytes.Repeat([]byte("x"), 6<<20), "needle\nneedle\n"...)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err = s.scan("big.txt", bytes.NewReader(content))
	runtime.ReadMemStats(&after)
	// The first line is searched in its first maxSearchLineBytes only.
	if got := found(s.matches); err != nil || !slices.Equal(got, []string{"big.txt:2:[needle]"}) {
		t.Fatalf("search of a 6 MiB line = %q, %v", got, err)
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 1<<20 {
		t.Fatalf("search of a 6 MiB line allocated %d bytes", grew)
	}
}

// endless is a file that never ends and cancels the search reading it.
type endless struct{ cancel context.CancelFunc }

func (r endless) Read(p []byte) (int, error) {
	r.cancel()
	return copy(p, "hay\n"), nil
}

func TestSearchStopsAtItsDeadline(t *testing.T) {
	re, err := compileQuery(SearchQuery{Text: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err = newSearcher(ctx, re).scan("endless.txt", endless{cancel}); !errors.Is(err, context.Canceled) {
		t.Fatalf("scan of an endless file = %v, want it stopped", err)
	}
	expired, cancel := context.WithDeadline(context.Background(), time.Now())
	defer cancel()
	e := newSearchCheckout(t, map[string]string{"a.txt": "needle\n"}, nil)
	if _, _, err = e.FilesSearch(expired, "ws1", "run1", "", SearchQuery{Text: "needle"}); !errors.Is(err, ErrSearchTimeout) {
		t.Fatalf("search past its deadline = %v, want ErrSearchTimeout", err)
	}
}

func TestMatchWindow(t *testing.T) {
	line := []byte(strings.Repeat("a", 300) + "é\xffMATCH" + strings.Repeat("b", 300))
	text, start, end := matchWindow(line, 303, 308)
	if len(text) > maxMatchTextBytes || text[start:end] != "MATCH" || !strings.HasPrefix(text[start-5:], "é\uFFFDMATCH") {
		t.Fatalf("window = %q [%d:%d]", text, start, end)
	}
	text, start, end = matchWindow([]byte(strings.Repeat("é", 300)), 0, 600)
	if len(text) != maxMatchTextBytes || start != 0 || end != len(text) {
		t.Fatalf("window of a long match = %d bytes [%d:%d]", len(text), start, end)
	}
}
