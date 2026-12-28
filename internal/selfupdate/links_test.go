package selfupdate

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows gets cfd.cmd, not symlinks")
	}
}

func writeBinaries(t *testing.T, dir, body string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func assertLayout(t *testing.T, dir, body string) {
	t.Helper()
	for _, bin := range []string{"cloudfield", "cloudfield-server"} {
		info, err := os.Lstat(filepath.Join(dir, bin))
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("%s = %v, %v; want a regular file", bin, info, err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, bin)); err != nil || string(got) != body {
			t.Fatalf("%s = %q, %v; want %q", bin, got, err, body)
		}
	}
	assertCfd(t, dir)
	assertCfdServer(t, dir)
}

func assertCfd(t *testing.T, dir string) {
	t.Helper()
	if target, err := os.Readlink(filepath.Join(dir, "cfd")); err != nil || target != "cloudfield" {
		t.Fatalf("cfd -> %q, %v; want a link to cloudfield", target, err)
	}
}

func assertCfdServer(t *testing.T, dir string) {
	t.Helper()
	if target, err := os.Readlink(filepath.Join(dir, "cfd-server")); err != nil || target != "cloudfield-server" {
		t.Fatalf("cfd-server -> %q, %v; want a link to cloudfield-server", target, err)
	}
}

func TestLinkGivesEachBinaryItsSecondName(t *testing.T) {
	skipOnWindows(t)
	dir := t.TempDir()
	writeBinaries(t, dir, "bin", "cloudfield", "cloudfield-server")
	for range 2 {
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
	}
	assertLayout(t, dir, "bin")
}

func TestLinkTakesNoOtherNameAsTheBinary(t *testing.T) {
	skipOnWindows(t)
	dir := t.TempDir()
	writeBinaries(t, dir, "someone else's", "cfd", "cfd-server")
	if err := Link(dir); err != nil {
		t.Fatal(err)
	}
	for bin, link := range map[string]string{"cloudfield": "cfd", "cloudfield-server": "cfd-server"} {
		if _, err := os.Lstat(filepath.Join(dir, bin)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %v, want none", bin, err)
		}
		if data, err := os.ReadFile(filepath.Join(dir, link)); err != nil || string(data) != "someone else's" {
			t.Fatalf("%s = %q, %v; want it untouched", link, data, err)
		}
		if info, err := os.Lstat(filepath.Join(dir, link)); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("%s = %v, %v; want the regular file", link, info, err)
		}
	}
}

func TestLinkSkipsABinaryThatIsNotThere(t *testing.T) {
	skipOnWindows(t)
	dir := t.TempDir()
	writeBinaries(t, dir, "bin", "cloudfield")
	if err := Link(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "cfd-server")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("cfd-server without cloudfield-server: %v", err)
	}
}

// TestLinkNeverReplacesWhatHoldsTheName covers every kind of entry at a
// second name that this code did not make: each is left exactly as it was
// and is no error, because an update must not fail over it.
func TestLinkNeverReplacesWhatHoldsTheName(t *testing.T) {
	skipOnWindows(t)
	for name, setup := range map[string]func(t *testing.T, dir, path string){
		"another program": func(t *testing.T, _, path string) {
			if err := os.WriteFile(path, []byte("someone else's cfd"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"a dangling link": func(t *testing.T, _, path string) {
			if err := os.Symlink("gone", path); err != nil {
				t.Fatal(err)
			}
		},
		"a link elsewhere": func(t *testing.T, dir, path string) {
			writeBinaries(t, dir, "other", "other")
			if err := os.Symlink("other", path); err != nil {
				t.Fatal(err)
			}
		},
		"a directory": func(t *testing.T, _, path string) {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		for link, bin := range map[string]string{"cfd": "cloudfield", "cfd-server": "cloudfield-server"} {
			t.Run(link+"/"+name, func(t *testing.T) {
				dir := t.TempDir()
				writeBinaries(t, dir, "bin", bin)
				path := filepath.Join(dir, link)
				setup(t, dir, path)
				before, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}
				target, _ := os.Readlink(path)

				if err = Link(dir); err != nil {
					t.Fatalf("Link: %v", err)
				}
				if _, err = Symlink(dir, bin, link); !errors.Is(err, ErrNameTaken) {
					t.Fatalf("Symlink = %v, want ErrNameTaken", err)
				}
				after, err := os.Lstat(path)
				if err != nil || !os.SameFile(before, after) || after.Mode() != before.Mode() {
					t.Fatalf("%s was replaced: %v, %v", path, after, err)
				}
				if got, _ := os.Readlink(path); got != target {
					t.Fatalf("link now points at %q, want %q", got, target)
				}
				t.Setenv("PATH", dir)
				if got := CommandName(filepath.Join(dir, bin)); got == link {
					t.Fatalf("CommandName = %s, a name that is not ours", got)
				}
				if got := ServerCommandName(filepath.Join(dir, bin)); got == link {
					t.Fatalf("ServerCommandName = %s, a name that is not ours", got)
				}
			})
		}
	}
}

func TestLinkKeepsAnAbsoluteLinkToTheBinary(t *testing.T) {
	skipOnWindows(t)
	dir := t.TempDir()
	writeBinaries(t, dir, "bin", "cloudfield")
	abs := filepath.Join(dir, "cloudfield")
	if err := os.Symlink(abs, filepath.Join(dir, "cfd")); err != nil {
		t.Fatal(err)
	}
	if created, err := Symlink(dir, "cloudfield", "cfd"); err != nil || created {
		t.Fatalf("Symlink over our own absolute link = %v, %v; want it kept", created, err)
	}
	if got, _ := os.Readlink(filepath.Join(dir, "cfd")); got != abs {
		t.Fatalf("link = %q, want it kept at %q", got, abs)
	}
}

func TestLinkNamesTheCommandItMayNotRun(t *testing.T) {
	skipOnWindows(t)
	if os.Geteuid() == 0 {
		t.Skip("root writes any directory")
	}
	dir := t.TempDir()
	writeBinaries(t, dir, "bin", "cloudfield", "cloudfield-server")
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	err := Link(dir)
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("Link = %v, want the permission error", err)
	}
	want := "\nrun: sudo ln -s cloudfield " + filepath.Join(dir, "cfd") +
		" && sudo ln -s cloudfield-server " + filepath.Join(dir, "cfd-server")
	if !strings.HasSuffix(err.Error(), want) || strings.Count(err.Error(), "run: ") != 1 {
		t.Fatalf("Link = %q, want one line ending %q", err, want)
	}
}

func TestWindowsShimRunsCloudfieldBesideIt(t *testing.T) {
	dir := t.TempDir()
	if err := writeShim(dir, "cloudfield.exe", "cfd.cmd"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "cfd.cmd"))
	if err != nil || string(got) != "@\"%~dp0cloudfield.exe\" %*\r\n" {
		t.Fatalf("cfd.cmd = %q, %v", got, err)
	}
	if err := writeShim(dir, "cloudfield.exe", "cfd.cmd"); err != nil {
		t.Fatalf("writeShim over its own shim: %v", err)
	}

	if leftovers, _ := filepath.Glob(filepath.Join(dir, ".cfd.cmd.*")); len(leftovers) != 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
	empty := filepath.Join(dir, "empty.cmd")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeShim(dir, "cloudfield.exe", "empty.cmd"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("writeShim over an empty file = %v, want ErrNameTaken", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "dir.cmd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeShim(dir, "cloudfield.exe", "dir.cmd"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("writeShim over a directory = %v, want ErrNameTaken", err)
	}

	other := filepath.Join(dir, "other.cmd")
	if err := os.WriteFile(other, []byte("@echo someone else's\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeShim(dir, "cloudfield.exe", "other.cmd"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("writeShim over another file = %v, want ErrNameTaken", err)
	}
	if got, _ := os.ReadFile(other); string(got) != "@echo someone else's\r\n" {
		t.Fatalf("other.cmd was replaced: %q", got)
	}
}

func TestUpdateFromEitherNameWritesTheRealFiles(t *testing.T) {
	skipOnWindows(t)
	suffix := "-" + runtime.GOOS + "-" + runtime.GOARCH
	_, srv := newFakeRelease(t, "v1.3.0", map[string][]byte{
		"cloudfield" + suffix:        []byte("new"),
		"cloudfield-server" + suffix: []byte("new"),
	})
	for _, start := range []string{"cloudfield", "cfd", "cloudfield-server", "cfd-server"} {
		for _, linked := range []bool{false, true} {
			if !linked && strings.HasPrefix(start, "cfd") {
				continue
			}
			dir := t.TempDir()
			writeBinaries(t, dir, "old", "cloudfield", "cloudfield-server")
			if linked {
				if err := Link(dir); err != nil {
					t.Fatal(err)
				}
			}
			primary, companion := "cloudfield", "cloudfield-server"
			if strings.HasSuffix(start, "-server") {
				primary, companion = companion, primary
			}
			replaced, err := UpdateBinaries(t.Context(), srv.URL, "v1.3.0", filepath.Join(dir, start), primary, companion)
			if err != nil {
				t.Fatalf("update from %s: %v", start, err)
			}
			want := []string{filepath.Join(dir, primary), filepath.Join(dir, companion)}
			if strings.Join(replaced, " ") != strings.Join(want, " ") {
				t.Fatalf("update from %s replaced %v, want %v", start, replaced, want)
			}
			if err = Link(dir); err != nil {
				t.Fatal(err)
			}
			assertLayout(t, dir, "new")
		}
	}
}

func TestUpdateKeepsACompanionThatIsALink(t *testing.T) {
	skipOnWindows(t)
	suffix := "-" + runtime.GOOS + "-" + runtime.GOARCH
	_, srv := newFakeRelease(t, "v1.3.0", map[string][]byte{
		"cloudfield" + suffix:        []byte("new cli"),
		"cloudfield-server" + suffix: []byte("new server"),
	})
	dir := t.TempDir()
	writeBinaries(t, dir, "old", "cloudfield-server", "cli")
	if err := os.Symlink("cli", filepath.Join(dir, "cloudfield")); err != nil {
		t.Fatal(err)
	}

	if _, err := UpdateBinaries(t.Context(), srv.URL, "v1.3.0", filepath.Join(dir, "cloudfield-server"), "cloudfield-server", "cloudfield"); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(dir, "cloudfield")); err != nil || target != "cli" {
		t.Fatalf("cloudfield -> %q, %v; want the link kept", target, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "cloudfield")); string(got) != "new cli" {
		t.Fatalf("cloudfield = %q, want the release", got)
	}
}

func TestSymlinkReportsWhetherItCreated(t *testing.T) {
	skipOnWindows(t)
	dir := t.TempDir()
	writeBinaries(t, dir, "bin", "cloudfield")
	for _, want := range []bool{true, false} {
		if created, err := Symlink(dir, "cloudfield", "cfd"); err != nil || created != want {
			t.Fatalf("Symlink = %v, %v; want created %v", created, err, want)
		}
	}
}

// TestUpdateProbesTheDirectoryALinkedCompanionResolvesTo is a companion
// linked into a directory this user may not write: the update stops
// before downloading, with the command that can.
func TestUpdateProbesTheDirectoryALinkedCompanionResolvesTo(t *testing.T) {
	skipOnWindows(t)
	if os.Geteuid() == 0 {
		t.Skip("root writes any directory")
	}
	_, srv := newFakeRelease(t, "v1.3.0", map[string][]byte{})
	dir, elsewhere := t.TempDir(), t.TempDir()
	writeBinaries(t, dir, "old", "cloudfield")
	writeBinaries(t, elsewhere, "old", "cloudfield-server")
	if err := os.Symlink(filepath.Join(elsewhere, "cloudfield-server"), filepath.Join(dir, "cloudfield-server")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(elsewhere, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(elsewhere, 0o755) })

	_, err := UpdateBinaries(t.Context(), srv.URL, "v1.3.0", filepath.Join(dir, "cloudfield"), "cloudfield", "cloudfield-server")
	if !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), elsewhere+" is not writable by this user; re-run as `sudo cloudfield update`") {
		t.Fatalf("UpdateBinaries = %v, want the unwritable directory and the sudo command", err)
	}
}

func TestLinkAllLinksEachDirectoryOnce(t *testing.T) {
	skipOnWindows(t)
	one, two := t.TempDir(), t.TempDir()
	writeBinaries(t, one, "bin", "cloudfield")
	writeBinaries(t, two, "bin", "cloudfield-server")
	if err := LinkAll([]string{filepath.Join(one, "cloudfield"), filepath.Join(two, "cloudfield-server"), filepath.Join(one, "cloudfield")}); err != nil {
		t.Fatal(err)
	}
	assertCfdServer(t, two)
	assertCfd(t, one)
}

func TestRunsAsRecognizesTheInstalledBinaryOnPath(t *testing.T) {
	name := "cloudfield"
	if runtime.GOOS == "windows" {
		name += ".exe"
		t.Setenv("PATHEXT", ".EXE;.CMD")
	}
	dir, other := t.TempDir(), t.TempDir()
	writeBinaries(t, dir, "bin", name)
	writeBinaries(t, other, "another program", name)
	self := filepath.Join(dir, name)
	t.Setenv("PATH", dir)
	if !RunsAs(self, "cloudfield") {
		t.Fatal("the installed binary is on PATH")
	}
	t.Setenv("PATH", other+string(os.PathListSeparator)+dir)
	if RunsAs(self, "cloudfield") {
		t.Fatal("another program is first on PATH")
	}
}

func TestLinkWritesTheShimOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows only")
	}
	dir := t.TempDir()
	writeBinaries(t, dir, "bin", "cloudfield.exe")
	for range 2 {
		if err := Link(dir); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(dir, "cfd.cmd")); err != nil || string(got) != "@\"%~dp0cloudfield.exe\" %*\r\n" {
		t.Fatalf("cfd.cmd = %q, %v", got, err)
	}
	for _, name := range []string{"cloudfield.cmd", "cfd"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("unexpected %s on Windows: %v", name, err)
		}
	}
}
