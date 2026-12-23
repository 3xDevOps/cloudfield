package gitengine

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestSyncPathsFlushesEveryKeptFileAndTheDirectoriesThatNameThem(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"web/node_modules/a/index.js", "web/node_modules/a/b/deep.js", "web/src/main.ts", ".env", "bad\xffname/file"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		writeCarryFile(t, filepath.Join(dir, name), name)
	}
	if err := os.Symlink("../src/main.ts", filepath.Join(dir, "web/node_modules/link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "web/node_modules/pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	flushed := map[string]int{}
	fail := "nothing"
	refused := errors.New("input/output error")
	flush := func(f *os.File) error {
		at, linkErr := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
		if linkErr != nil {
			return linkErr
		}
		at = strings.TrimPrefix(strings.TrimPrefix(at, real), "/")
		mu.Lock()
		defer mu.Unlock()
		flushed[at]++
		if at == fail {
			return refused
		}
		return nil
	}
	names := []string{"web/node_modules/", ".env", "bad\xffname/"}
	if err = syncPaths(t.Context(), dir, names, flush); err != nil {
		t.Fatal(err)
	}
	want := []string{"", ".env", "bad\xffname", "bad\xffname/file", "web", "web/node_modules", "web/node_modules/a", "web/node_modules/a/b", "web/node_modules/a/b/deep.js", "web/node_modules/a/index.js"}
	if got := slices.Sorted(maps.Keys(flushed)); !slices.Equal(got, want) {
		t.Fatalf("flushed %q, want %q", got, want)
	}
	for _, fail = range want {
		if err = syncPaths(t.Context(), dir, names, flush); !errors.Is(err, refused) {
			t.Errorf("with %q not on disk = %v", fail, err)
		}
	}
	if err = syncPaths(t.Context(), dir, []string{"gone/"}, flush); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a path that went = %v", err)
	}
}

// Each stop between two renames, on either side of the setup script, leaves
// every kept file in one place or the other, and the next start hides and
// returns them all.
func TestARenameCutOffAroundTheSetupLosesNoKeptFile(t *testing.T) {
	names := []string{".env", "node_modules/", "sub/data/"}
	files := map[string]string{".env": "by hand", "node_modules/index.js": "patched by hand", "sub/data/db": "rows"}
	rename := func(t *testing.T, from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	install := func(t *testing.T, checkout string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(checkout, "node_modules"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeCarryFile(t, filepath.Join(checkout, "node_modules", "index.js"), "fresh")
		writeCarryFile(t, filepath.Join(checkout, ".env"), "fresh")
	}
	stops := map[string]func(t *testing.T, s carriedSession, aside string){}
	for n := range len(names) + 1 {
		at := string(rune('0' + n))
		stops["before the setup, after "+at+" moves"] = func(t *testing.T, s carriedSession, aside string) {
			if err := os.MkdirAll(aside, 0o700); err != nil {
				t.Fatal(err)
			}
			writeCarryFile(t, filepath.Join(aside, asideNames), strings.Join(names, "\x00")+"\x00")
			for i, name := range names[:n] {
				rename(t, filepath.Join(s.checkout, name), filepath.Join(aside, string(rune('1'+i))))
			}
		}
		for _, half := range []bool{false, true} {
			if half && n == len(names) {
				continue
			}
			name := "after the setup, " + at + " back"
			if half {
				name += " and the script's own moved off the next"
			}
			stops[name] = func(t *testing.T, s carriedSession, aside string) {
				if err := s.e.SetIgnoredAside(t.Context(), "run1"); err != nil {
					t.Fatal(err)
				}
				install(t, s.checkout)
				for i, name := range names {
					number, place := string(rune('1'+i)), filepath.Join(s.checkout, name)
					if i > n || i == n && !half {
						break
					}
					if _, err := os.Lstat(place); err == nil {
						rename(t, place, filepath.Join(aside, "made-"+number))
					}
					if i < n {
						rename(t, filepath.Join(aside, number), place)
					}
				}
			}
		}
	}
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newProofSession(t)
			for file, text := range files {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(s.checkout, file)), 0o755); err != nil {
					t.Fatal(err)
				}
				writeCarryFile(t, filepath.Join(s.checkout, file), text)
			}
			if err := s.e.KeepIgnored([]domain.SavedCheckout{{Key: "run1", Ignored: names}}); err != nil {
				t.Fatal(err)
			}
			store, err := s.e.snapshotStorePath("run1")
			if err != nil {
				t.Fatal(err)
			}
			aside := filepath.Join(store, ignoredAsideDir)
			stop(t, s, aside)
			if err = s.e.RemoveRunCheckout(t.Context(), "run1"); !errors.Is(err, ErrCheckoutKept) {
				t.Fatalf("the cleanup after the stop = %v", err)
			}
			if err = s.e.SetIgnoredAside(t.Context(), "run1"); err != nil {
				t.Fatal(err)
			}
			for file := range files {
				if _, err = os.Lstat(filepath.Join(s.checkout, file)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the next setup sees %s: %v", file, err)
				}
			}
			install(t, s.checkout)
			if moved, returnErr := s.e.ReturnIgnored(t.Context(), "run1"); returnErr != nil || len(moved) != 0 {
				t.Fatalf("ReturnIgnored = %q, %v", moved, returnErr)
			}
			for file, text := range files {
				if got, readErr := os.ReadFile(filepath.Join(s.checkout, file)); readErr != nil || string(got) != text {
					t.Errorf("%s reads %q, %v; want %q", file, got, readErr, text)
				}
			}
		})
	}
}
