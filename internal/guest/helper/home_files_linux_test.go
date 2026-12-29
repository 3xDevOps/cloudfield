package helper

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
)

const readSession = "dd6af2e5-4b03-4b80-88cf-53a2b8b4cb54"

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		at := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A read sends the files of the one conversation its patterns name, whole
// directories a pattern matches included, and nothing reached by a link.
func TestAReadSendsOnlyWhatItsPatternsMatch(t *testing.T) {
	layer := t.TempDir()
	writeTree(t, layer, map[string]string{
		".claude/projects/-workspace/" + readSession + ".jsonl":      "transcript",
		".claude/projects/-workspace/" + readSession + "/agent.json": "subagent",
		".claude/projects/-workspace/other.jsonl":                    "another conversation",
		".claude/projects/-other/" + readSession + ".jsonl":          "same id, other directory",
		".claude/projects/top.jsonl":                                 "no project",
	})
	// Links at names the patterns match, to a file and to a directory
	// outside the layer.
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"file": "outside the layer", "dir/" + readSession + ".jsonl": "outside the layer too"})
	if err := os.Mkdir(filepath.Join(layer, ".claude/projects/-elsewhere"), 0o700); err != nil {
		t.Fatal(err)
	}
	for target, link := range map[string]string{
		"file": ".claude/projects/-elsewhere/" + readSession + ".jsonl",
		"dir":  ".claude/projects/-linked",
	} {
		if err := os.Symlink(filepath.Join(outside, target), filepath.Join(layer, link)); err != nil {
			t.Fatal(err)
		}
	}
	patterns, err := homePatterns([]string{".claude/projects/*/" + readSession + ".jsonl", ".claude/projects/*/" + readSession})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	var name string
	r := &layerRead{ctx: t.Context(), patterns: patterns, uid: os.Getuid(), send: func(chunk *guestpb.HomeFileChunk) error {
		if chunk.GetPath() != "" {
			name = chunk.GetPath()
		}
		got[name] += string(chunk.GetData())
		return nil
	}}
	from, err := os.Open(filepath.Join(layer, ".claude/projects"))
	if err != nil {
		t.Fatal(err)
	}
	if err = r.walk(from, ".claude/projects"); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		".claude/projects/-workspace/" + readSession + ".jsonl":      "transcript",
		".claude/projects/-workspace/" + readSession + "/agent.json": "subagent",
		".claude/projects/-other/" + readSession + ".jsonl":          "same id, other directory",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("read = %v, want %v", got, want)
	}
}

// A read fails on a file another user owns and on a name that is not
// UTF-8, and takes no pattern that leaves the home.
func TestAReadRefusesWhatItCannotName(t *testing.T) {
	layer := t.TempDir()
	writeTree(t, layer, map[string]string{"sessions/" + readSession + ".jsonl": "x"})
	patterns, err := homePatterns([]string{"sessions/*"})
	if err != nil {
		t.Fatal(err)
	}
	read := func(uid int) error {
		from, openErr := os.Open(filepath.Join(layer, "sessions"))
		if openErr != nil {
			t.Fatal(openErr)
		}
		r := &layerRead{ctx: t.Context(), patterns: patterns, uid: uid, send: func(*guestpb.HomeFileChunk) error { return nil }}
		return r.walk(from, "sessions")
	}
	if err = read(os.Getuid() + 1); !errors.Is(err, errInvalid) {
		t.Fatalf("a read of another owner's file = %v, want it refused", err)
	}
	if err = os.WriteFile(filepath.Join(layer, "sessions", "bad\xff.jsonl"), nil, 0o600); err != nil {
		t.Skipf("the file system takes no name that is not UTF-8: %v", err)
	}
	if err = read(os.Getuid()); !errors.Is(err, errInvalid) {
		t.Fatalf("a read of a name that is not UTF-8 = %v, want it refused", err)
	}
	for _, pattern := range []string{"../x", "/etc/x", "a/../b", "a//b", "[", ""} {
		if _, err = homePatterns([]string{pattern}); !errors.Is(err, errInvalid) {
			t.Fatalf("pattern %q = %v, want it refused", pattern, err)
		}
	}
}

func newHomeWrite(t *testing.T, home string) *homeWrite {
	t.Helper()
	fd, err := unix.Open(home, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	return &homeWrite{home: fd, uid: os.Getuid(), gid: os.Getgid()}
}

// A write makes its files with mode 0600 in directories of mode 0700,
// keeps a file that is there, follows no link and leaves the home, and its
// undo removes the files it made.
func TestAWriteBeneathAHomeReplacesNothingAndFollowsNoLink(t *testing.T) {
	home, outside := t.TempDir(), t.TempDir()
	writeTree(t, home, map[string]string{"held/there": "the home's"})
	if err := os.Symlink(outside, filepath.Join(home, "linked")); err != nil {
		t.Fatal(err)
	}
	w := newHomeWrite(t, home)
	for _, step := range []func() error{
		func() error { return w.start("new/dir/file") },
		func() error { return w.data([]byte("first ")) },
		func() error { return w.data([]byte("second")) },
		func() error { return w.start("held/there") },
		func() error { return w.data([]byte("replaced")) },
		w.end,
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(w.written, []string{"new/dir/file"}) || !slices.Equal(w.kept, []string{"held/there"}) {
		t.Fatalf("written %v, kept %v; want the new file written and the held one kept", w.written, w.kept)
	}
	if data, err := os.ReadFile(filepath.Join(home, "new/dir/file")); err != nil || string(data) != "first second" {
		t.Fatalf("the written file = %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(home, "held/there")); err != nil || string(data) != "the home's" {
		t.Fatalf("the file the home held = %q, %v; want it as it was", data, err)
	}
	for at, mode := range map[string]os.FileMode{"new": 0o700, "new/dir": 0o700, "new/dir/file": 0o600} {
		if info, err := os.Lstat(filepath.Join(home, at)); err != nil || info.Mode().Perm() != mode {
			t.Fatalf("%s = %v, %v; want mode %v", at, info, err, mode)
		}
	}
	for _, rel := range []string{"linked/file", "../file", "/abs/file", "a/./b", ""} {
		if err := w.start(rel); err == nil {
			t.Fatalf("a write to %q was taken, want it refused", rel)
		}
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("outside the home after the writes: %v, %v; want nothing", entries, err)
	}
	w.undo()
	if _, err := os.Lstat(filepath.Join(home, "new/dir/file")); !os.IsNotExist(err) {
		t.Fatalf("the written file after the undo: %v, want it removed", err)
	}
	if _, err := os.Lstat(filepath.Join(home, "held/there")); err != nil {
		t.Fatalf("the file the home held after the undo: %v, want it there", err)
	}
}
