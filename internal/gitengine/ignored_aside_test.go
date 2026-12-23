package gitengine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestASetupScriptNeverReachesKeptIgnoredFiles(t *testing.T) {
	kept := map[string]string{"node_modules/dep/index.js": "patched by hand", "app/it's $HOME.env": "NOTE=1", "sealed/file": "read only"}
	remove := func(t *testing.T, path string) {
		t.Helper()
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	make := func(t *testing.T, path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		writeCarryFile(t, path, text)
	}
	reinstall := func(t *testing.T, s carriedSession) {
		t.Helper()
		remove(t, filepath.Join(s.checkout, "node_modules"))
		make(t, filepath.Join(s.checkout, "node_modules", "dep", "index.js"), "fresh")
		make(t, filepath.Join(s.checkout, "node_modules", "other", "index.js"), "fresh")
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, s carriedSession)
		// moved are kept paths that come back under another name.
		moved map[string]string
		// also is what else the checkout must hold.
		also map[string]string
		// told is what the answer says of the moved.
		told string
	}{
		{name: "it installs again", setup: reinstall},
		{name: "it makes nothing", setup: func(*testing.T, carriedSession) {}},
		{name: "it removes the whole checkout, .git too", setup: func(t *testing.T, s carriedSession) {
			entries, err := os.ReadDir(s.checkout)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				remove(t, filepath.Join(s.checkout, e.Name()))
			}
			reinstall(t, s)
		}},
		{name: "it is stopped and runs again", setup: func(t *testing.T, s carriedSession) {
			reinstall(t, s)
			// The next start, by a server that only has what is on disk.
			if err := s.e.SetIgnoredAside(t.Context(), "run1"); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(filepath.Join(s.checkout, "node_modules")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the second setup sees the kept files: %v", err)
			}
			reinstall(t, s)
		}},
		{name: "it makes tracked files in their place", also: map[string]string{"node_modules/dep/index.js": "fresh"},
			moved: map[string]string{"node_modules/dep/index.js": "node_modules.cloudfield-kept/dep/index.js"},
			told:  `"node_modules" is at "node_modules.cloudfield-kept"`,
			setup: func(t *testing.T, s carriedSession) {
				reinstall(t, s)
				runCheckoutGit(t, s.checkout, "add", "-f", "node_modules/dep/index.js")
			}},
		{name: "it makes a file where their folder was", also: map[string]string{"app": "a program"},
			moved: map[string]string{"app/it's $HOME.env": "it's $HOME.env.cloudfield-kept"},
			told:  `"app/it's $HOME.env" is at "it's $HOME.env.cloudfield-kept"`,
			setup: func(t *testing.T, s carriedSession) {
				remove(t, filepath.Join(s.checkout, "app"))
				writeCarryFile(t, filepath.Join(s.checkout, "app"), "a program")
			}},
		{name: "it takes the name beside them too, and is stopped", also: map[string]string{"node_modules/dep/index.js": "fresh", "node_modules.cloudfield-kept": "mine"},
			moved: map[string]string{"node_modules/dep/index.js": "node_modules.cloudfield-kept-2/dep/index.js"},
			told:  `"node_modules" is at "node_modules.cloudfield-kept-2"`,
			setup: func(t *testing.T, s carriedSession) {
				reinstall(t, s)
				writeCarryFile(t, filepath.Join(s.checkout, "node_modules.cloudfield-kept"), "mine")
				runCheckoutGit(t, s.checkout, "add", "-f", "node_modules/dep/index.js")
				if err := s.e.SetIgnoredAside(t.Context(), "run1"); err != nil {
					t.Fatal(err)
				}
				// The next setup is kept from its new place too.
				if _, err := os.Lstat(filepath.Join(s.checkout, "node_modules.cloudfield-kept-2")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("the second setup sees the kept files: %v", err)
				}
				reinstall(t, s)
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newProofSession(t)
			ctx := t.Context()
			make(t, filepath.Join(s.checkout, ".gitignore"), "node_modules/\n*.env\nsealed/\n")
			runCheckoutGit(t, s.checkout, "add", ".gitignore")
			runCheckoutGit(t, s.checkout, append(strings.Fields(testAuthor), "commit", "-q", "-m", "ignore")...)
			for name, text := range kept {
				make(t, filepath.Join(s.checkout, name), text)
			}
			sealed := filepath.Join(s.checkout, "sealed")
			if err := os.Chmod(sealed, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(sealed, 0o755) })
			if err := s.e.KeepIgnored([]domain.SavedCheckout{{Key: "run1", Ignored: []string{"app/it's $HOME.env", "gone/", "node_modules/", "sealed/"}}}); err != nil {
				t.Fatal(err)
			}
			if err := s.e.SetIgnoredAside(ctx, "run1"); err != nil {
				t.Fatal(err)
			}
			for name := range kept {
				if _, err := os.Lstat(filepath.Join(s.checkout, name)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("the setup script sees %s: %v", name, err)
				}
			}
			// A cleanup meanwhile removes nothing.
			if err := s.e.RemoveRunCheckout(ctx, "run1"); !errors.Is(err, ErrCheckoutKept) {
				t.Fatalf("RemoveRunCheckout during the setup = %v", err)
			}
			tc.setup(t, s)
			for _, want := range []string{tc.told, ""} {
				moved, err := s.e.ReturnIgnored(ctx, "run1")
				if err != nil || strings.Join(moved, "; ") != want {
					t.Fatalf("ReturnIgnored = %q, %v; want %q", moved, err, want)
				}
			}
			want := map[string]string{}
			for name, text := range kept {
				if to := tc.moved[name]; to != "" {
					name = to
				}
				want[name] = text
			}
			for name, text := range tc.also {
				want[name] = text
			}
			for name, text := range want {
				if got, err := os.ReadFile(filepath.Join(s.checkout, name)); err != nil || string(got) != text {
					t.Errorf("%s reads %q, %v; want %q", name, got, err, text)
				}
			}
			if _, err := os.Lstat(filepath.Join(s.checkout, "node_modules", "other")); tc.moved["node_modules/dep/index.js"] == "" && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the script's files are mixed into the kept ones: %v", err)
			}
			if info, err := os.Stat(sealed); err != nil || info.Mode().Perm() != 0o555 {
				t.Errorf("the read-only directory: %v, %v", info, err)
			}
			if _, err := os.Lstat(filepath.Join(s.checkout, "gone")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a path that was not there: %v", err)
			}
			store, err := s.e.snapshotStorePath("run1")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = os.Lstat(filepath.Join(store, ignoredAsideDir)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the folder they were in is still there: %v", err)
			}
			if left, err := s.e.IgnoredKept("run1"); err != nil || len(left) != 4 {
				t.Errorf("the record before the session runs = %q, %v", left, err)
			}
		})
	}
}

// A discard while the files are aside, as after a start that was cut off,
// leaves none of them.
func TestADiscardTakesTheIgnoredFilesSetAside(t *testing.T) {
	s := newProofSession(t)
	writeCarryFile(t, filepath.Join(s.checkout, ".env"), "NOTE=1")
	if err := s.e.KeepIgnored([]domain.SavedCheckout{{Key: "run1", Ignored: []string{".env"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.e.SetIgnoredAside(t.Context(), "run1"); err != nil {
		t.Fatal(err)
	}
	if err := s.e.DiscardRunCheckout(t.Context(), "run1"); err != nil {
		t.Fatal(err)
	}
	store, err := s.e.snapshotStorePath("run1")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{ignoredAsideDir, ignoredKeptFile} {
		if _, err = os.Lstat(filepath.Join(store, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s after the discard: %v", name, err)
		}
	}
}

// Names a returning file could take can be those of other kept files, or of
// folders they need. Every original outlives a setup that takes the first
// one's place with a tracked file, and every stop on the way back.
func TestReturningFilesNeverTakeEachOthersPlaces(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
		// at is where the first file ends.
		at string
	}{
		{"another file has the name", []string{".env", ".env.cloudfield-kept"}, ".env.cloudfield-kept-2"},
		{"it is listed after the other", []string{".env.cloudfield-kept", ".env"}, ".env.cloudfield-kept-2"},
		{"another file's folder has the name", []string{".env", ".env.cloudfield-kept/deep/secret"}, ".env.cloudfield-kept-2"},
	} {
		for stop := range 4 {
			t.Run(fmt.Sprintf("%s, stopped at %d", tc.name, stop), func(t *testing.T) {
				t.Parallel()
				s := newProofSession(t)
				ctx := t.Context()
				put := func(name, text string) {
					t.Helper()
					if err := os.MkdirAll(filepath.Dir(filepath.Join(s.checkout, name)), 0o755); err != nil {
						t.Fatal(err)
					}
					writeCarryFile(t, filepath.Join(s.checkout, name), text)
				}
				for _, name := range tc.files {
					put(name, "original "+name)
				}
				if err := s.e.KeepIgnored([]domain.SavedCheckout{{Key: "run1", Ignored: tc.files}}); err != nil {
					t.Fatal(err)
				}
				setup := func() {
					t.Helper()
					if err := s.e.SetIgnoredAside(ctx, "run1"); err != nil {
						t.Fatal(err)
					}
					for _, name := range append(slices.Clone(tc.files), tc.at) {
						if got, err := os.ReadFile(filepath.Join(s.checkout, name)); err == nil && strings.HasPrefix(string(got), "original") {
							t.Fatalf("the setup sees %s", name)
						}
					}
					if err := os.RemoveAll(filepath.Join(s.checkout, ".env.cloudfield-kept")); err != nil {
						t.Fatal(err)
					}
					put(".env", "tracked by the setup")
					runCheckoutGit(t, s.checkout, "add", "-f", ".env")
				}
				setup()
				if stop > 0 {
					// The return is cut off once it has put stop-1 paths back.
					store, err := s.e.snapshotStorePath("run1")
					if err != nil {
						t.Fatal(err)
					}
					aside := filepath.Join(store, ignoredAsideDir)
					for i, name := range tc.files[:min(stop-1, len(tc.files))] {
						to := name
						if name == ".env" {
							to = tc.at
							if err = writePlaces(aside, map[string]string{name: to}); err != nil {
								t.Fatal(err)
							}
						}
						if err = os.MkdirAll(filepath.Dir(filepath.Join(s.checkout, to)), 0o755); err != nil {
							t.Fatal(err)
						}
						if err = os.Rename(filepath.Join(aside, strconv.Itoa(i+1)), filepath.Join(s.checkout, to)); err != nil {
							t.Fatal(err)
						}
					}
					setup()
				}
				moved, err := s.e.ReturnIgnored(ctx, "run1")
				if want := fmt.Sprintf("%q is at %q", ".env", tc.at); err != nil || !slices.Equal(moved, []string{want}) {
					t.Fatalf("ReturnIgnored = %q, %v; want %q", moved, err, want)
				}
				want := map[string]string{".env": "tracked by the setup", tc.at: "original .env"}
				for _, name := range tc.files {
					if name != ".env" {
						want[name] = "original " + name
					}
				}
				for name, text := range want {
					if got, readErr := os.ReadFile(filepath.Join(s.checkout, name)); readErr != nil || string(got) != text {
						t.Errorf("%s reads %q, %v; want %q", name, got, readErr, text)
					}
				}
			})
		}
	}
}
