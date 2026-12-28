//go:build linux

package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
)

// copyHost is a home and a helper's upper layer over it, in a directory of
// the test's.
type copyHost struct {
	home, upper, outside string
	// intents is where a copy writes down what it is about to do.
	intents string
	rec     slotRecord
	mark    copiedMark
}

func newCopyHost(t *testing.T) *copyHost {
	t.Helper()
	root := t.TempDir()
	h := &copyHost{home: filepath.Join(root, "home"), upper: filepath.Join(root, "upper"), outside: filepath.Join(root, "outside"), intents: filepath.Join(root, "copying")}
	for _, dir := range []string{h.home, h.upper, h.outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h.rec = slotRecord{
		Run: "a", Incarnation: "one", Overlay: []string{h.home},
		Conversations: []string{filepath.Join(h.home, ".agent/talks"), filepath.Join(h.home, ".agent/history")},
	}
	h.mark = copiedMark{Files: map[string]copiedFile{}}
	return h
}

func (h *copyHost) write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (h *copyHost) copy(t *testing.T) copied {
	t.Helper()
	got, err := copyConversations(t.Context(), h.rec, func(int) string { return h.upper }, &h.mark, h.intents)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (h *copyHost) read(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(data)
}

func TestAHelpersConversationsAreCopiedHome(t *testing.T) {
	h := newCopyHost(t)
	talks, layer := filepath.Join(h.home, ".agent/talks"), filepath.Join(h.upper, ".agent/talks")
	h.write(t, filepath.Join(layer, "one.jsonl"), "one")
	h.write(t, filepath.Join(layer, "deep/er/two.jsonl"), "two")
	if err := os.Chmod(filepath.Join(layer, "one.jsonl"), 0o640); err != nil {
		t.Fatal(err)
	}
	// The session and the helper each wrote an index of their own.
	h.write(t, filepath.Join(talks, "index.json"), "the session's")
	h.write(t, filepath.Join(layer, "index.json"), "the helper's")
	// What the helper wrote beside the named directories stays in its layer.
	h.write(t, filepath.Join(h.upper, ".agent/notes.txt"), "notes")
	h.write(t, filepath.Join(h.upper, "elsewhere/talk.jsonl"), "elsewhere")
	// Links in the layer: to a file, and in place of a named directory.
	h.write(t, filepath.Join(h.outside, "secret"), "not the helper's")
	if err := os.Symlink(filepath.Join(h.outside, "secret"), filepath.Join(layer, "link.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(h.outside, filepath.Join(h.upper, ".agent/history")); err != nil {
		t.Fatal(err)
	}
	// A link in the home where the layer has a directory.
	h.write(t, filepath.Join(layer, "linked/three.jsonl"), "three")
	if err := os.Symlink(h.outside, filepath.Join(talks, "linked")); err != nil {
		t.Fatal(err)
	}

	got := h.copy(t)
	one, two := filepath.Join(talks, "one.jsonl"), filepath.Join(talks, "deep/er/two.jsonl")
	if !slices.Equal(got.Copied, []string{two, one}) || !slices.Equal(got.Kept, []string{filepath.Join(talks, "index.json")}) {
		t.Fatalf("copied %v, kept %v", got.Copied, got.Kept)
	}
	var refused []string
	for _, r := range got.Refused {
		refused = append(refused, r.Path)
	}
	if want := []string{filepath.Join(h.home, ".agent/history"), filepath.Join(talks, "link.jsonl"), filepath.Join(talks, "linked")}; !slices.Equal(refused, want) {
		t.Fatalf("refused %v, want %v", got.Refused, want)
	}
	if got := []string{h.read(one), h.read(two), h.read(filepath.Join(talks, "index.json"))}; !slices.Equal(got, []string{"one", "two", "the session's"}) {
		t.Fatalf("the home reads %q", got)
	}
	// A file keeps the mode its helper gave it. That it and the directories
	// made for it are the home owner's shows only where the guest is not
	// that owner: TestKVMHelperKeepsItsAgentsStateBesideItsSession.
	if info, err := os.Stat(one); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("%s has mode %v, %v, want that of the helper's file", one, info.Mode(), err)
	}
	for _, absent := range []string{
		filepath.Join(h.home, ".agent/notes.txt"), filepath.Join(h.home, "elsewhere"), filepath.Join(talks, "link.jsonl"),
		filepath.Join(h.outside, "three.jsonl"), filepath.Join(h.outside, "one.jsonl"),
	} {
		if _, err := os.Lstat(absent); err == nil {
			t.Errorf("%s was written", absent)
		}
	}
	if entries, err := os.ReadDir(h.outside); err != nil || len(entries) != 1 || h.read(filepath.Join(h.outside, "secret")) != "not the helper's" {
		t.Fatalf("outside the home there is now %v, %v", entries, err)
	}
	if entries, err := os.ReadDir(talks); err != nil || len(entries) != 4 {
		t.Fatalf("the named directory holds %v, %v: a file of the copy's own was left", entries, err)
	}

	// A repeat writes nothing: the home's files are the ones it has.
	before, err := os.Stat(one)
	if err != nil {
		t.Fatal(err)
	}
	if again := h.copy(t); !slices.Equal(again.Copied, got.Copied) || !slices.Equal(again.Kept, got.Kept) || len(again.Refused) != len(got.Refused) {
		t.Fatalf("a repeat: %+v, want %+v", again, got)
	}
	if after, statErr := os.Stat(one); statErr != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("a repeat wrote %s again: %v", one, statErr)
	}

	// The helper ran on: its own file is brought up to date, and a file the
	// session wrote meanwhile under a new name of the helper's is kept.
	h.write(t, filepath.Join(layer, "one.jsonl"), "one and more")
	h.write(t, filepath.Join(layer, "four.jsonl"), "the helper's")
	h.write(t, filepath.Join(talks, "four.jsonl"), "the session's")
	later := h.copy(t)
	if !slices.Equal(later.Copied, []string{two, one}) || !slices.Equal(later.Kept, []string{filepath.Join(talks, "four.jsonl"), filepath.Join(talks, "index.json")}) {
		t.Fatalf("after more work: copied %v, kept %v", later.Copied, later.Kept)
	}
	if got := []string{h.read(one), h.read(filepath.Join(talks, "four.jsonl"))}; !slices.Equal(got, []string{"one and more", "the session's"}) {
		t.Fatalf("after more work the home reads %q", got)
	}
}

// An agent that looks for its conversations inside a directory of the
// helper's own writes them where the helper is shown its layer's: the copy
// finds them in the layer under the home's name, and takes them as it takes
// any other.
func TestWhatAHelperWritesWhereItIsShownIsCopiedHome(t *testing.T) {
	h := newCopyHost(t)
	kept, layer := filepath.Join(h.home, ".agent/kept"), filepath.Join(h.upper, ".agent/kept")
	h.rec.Conversations = []string{kept}
	// The directory the helper is shown is the one a placement opens in its
	// layer, and makes where the home has none.
	fd, err := ownDir(h.upper, ".agent/kept")
	if err != nil {
		t.Fatal(err)
	}
	_ = unix.Close(fd)
	h.write(t, filepath.Join(layer, "one.jsonl"), "one")
	h.write(t, filepath.Join(layer, "sub/two.jsonl"), "two")
	h.write(t, filepath.Join(h.outside, "secret"), "not the helper's")
	if err = os.Symlink(filepath.Join(h.outside, "secret"), filepath.Join(layer, "link.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err = unix.Mkfifo(filepath.Join(layer, "pipe.jsonl"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.write(t, filepath.Join(layer, "index.json"), "the helper's")
	h.write(t, filepath.Join(kept, "index.json"), "the session's")

	one, two, index := filepath.Join(kept, "one.jsonl"), filepath.Join(kept, "sub/two.jsonl"), filepath.Join(kept, "index.json")
	check := func(when, wantOne string) {
		t.Helper()
		got := h.copy(t)
		var refused []string
		for _, r := range got.Refused {
			refused = append(refused, r.Path)
		}
		if !slices.Equal(got.Copied, []string{one, two}) || !slices.Equal(got.Kept, []string{index}) ||
			!slices.Equal(refused, []string{filepath.Join(kept, "link.jsonl"), filepath.Join(kept, "pipe.jsonl")}) {
			t.Fatalf("%s: copied %v, kept %v, refused %v", when, got.Copied, got.Kept, got.Refused)
		}
		if read := []string{h.read(one), h.read(two), h.read(index)}; !slices.Equal(read, []string{wantOne, "two", "the session's"}) {
			t.Fatalf("%s: the home reads %q", when, read)
		}
		if names := h.names(t, kept); !slices.Equal(names, []string{"index.json", "one.jsonl", "sub"}) {
			t.Fatalf("%s: the home's directory holds %v", when, names)
		}
		if h.read(filepath.Join(h.outside, "secret")) != "not the helper's" || len(h.names(t, h.outside)) != 1 {
			t.Fatalf("%s: outside the home there is now %v", when, h.names(t, h.outside))
		}
	}
	check("a first copy", "one")
	// The guest stopped before its marker listed the copy, and the helper
	// ran on.
	h.stopped()
	h.write(t, filepath.Join(layer, "one.jsonl"), "one and more")
	check("a copy after one that stopped", "one and more")
}

// stopped forgets what the copies so far wrote down as done, as a guest
// that stopped before it wrote the marker: what they were about to do
// stays.
func (h *copyHost) stopped() {
	h.mark = copiedMark{Files: map[string]copiedFile{}}
}

func (h *copyHost) names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestACopyReplacesOnlyTheFileItPutInTheHome(t *testing.T) {
	h := newCopyHost(t)
	talks, layer := filepath.Join(h.home, ".agent/talks"), filepath.Join(h.upper, ".agent/talks")
	one := filepath.Join(talks, "one.jsonl")
	h.write(t, filepath.Join(layer, "one.jsonl"), "one")
	if got := h.copy(t); !slices.Equal(got.Copied, []string{one}) {
		t.Fatalf("the first copy: %+v", got)
	}
	// The session puts a file of its own where the copy's was, of the same
	// size and with the same times.
	before, err := os.Stat(one)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(one); err != nil {
		t.Fatal(err)
	}
	h.write(t, one, "eno")
	if err = os.Chtimes(one, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	for _, more := range []string{"one and more", "one, once more"} {
		h.write(t, filepath.Join(layer, "one.jsonl"), more)
		if got := h.copy(t); len(got.Copied) != 0 || !slices.Equal(got.Kept, []string{one}) || h.read(one) != "eno" {
			t.Fatalf("a copy over a file the session put there: %+v, and the home reads %q", got, h.read(one))
		}
	}
	// Removed, the place is free again.
	if err = os.Remove(one); err != nil {
		t.Fatal(err)
	}
	if got := h.copy(t); !slices.Equal(got.Copied, []string{one}) || h.read(one) != "one, once more" {
		t.Fatalf("a copy to the freed place: %+v, and the home reads %q", got, h.read(one))
	}
}

func TestACopyRefusesAPlaceThatHoldsNoRegularFile(t *testing.T) {
	h := newCopyHost(t)
	talks, layer := filepath.Join(h.home, ".agent/talks"), filepath.Join(h.upper, ".agent/talks")
	for _, name := range []string{"dir.jsonl", "link.jsonl", "dangling.jsonl", "pipe.jsonl", "file.jsonl", "mine.jsonl"} {
		h.write(t, filepath.Join(layer, name), "the helper's")
	}
	h.write(t, filepath.Join(h.outside, "secret"), "not the helper's")
	h.write(t, filepath.Join(talks, "file.jsonl"), "the session's")
	place := func() {
		t.Helper()
		err := errors.Join(
			os.Mkdir(filepath.Join(talks, "dir.jsonl"), 0o755),
			os.Symlink(filepath.Join(h.outside, "secret"), filepath.Join(talks, "link.jsonl")),
			os.Symlink(filepath.Join(h.outside, "absent"), filepath.Join(talks, "dangling.jsonl")),
			unix.Mkfifo(filepath.Join(talks, "pipe.jsonl"), 0o600),
		)
		if err != nil {
			t.Fatal(err)
		}
	}
	place()
	check := func(when string) {
		t.Helper()
		got := h.copy(t)
		var refused []string
		for _, r := range got.Refused {
			refused = append(refused, filepath.Base(r.Path))
		}
		if !slices.Equal(refused, []string{"dangling.jsonl", "dir.jsonl", "link.jsonl", "pipe.jsonl"}) || !slices.Equal(got.Kept, []string{filepath.Join(talks, "file.jsonl")}) {
			t.Fatalf("%s: refused %v, kept %v", when, got.Refused, got.Kept)
		}
		if h.read(filepath.Join(h.outside, "secret")) != "not the helper's" || len(h.names(t, h.outside)) != 1 || len(h.names(t, talks)) != 6 {
			t.Fatalf("%s: outside holds %v and the directory %v", when, h.names(t, h.outside), h.names(t, talks))
		}
	}
	check("a first copy")
	// The same where an earlier copy's files were.
	for _, name := range []string{"dir.jsonl", "link.jsonl", "dangling.jsonl", "pipe.jsonl"} {
		if err := os.Remove(filepath.Join(talks, name)); err != nil {
			t.Fatal(err)
		}
	}
	if got := h.copy(t); len(got.Copied) != 5 {
		t.Fatalf("a copy to free places: %+v", got)
	}
	for _, name := range []string{"dir.jsonl", "link.jsonl", "dangling.jsonl", "pipe.jsonl"} {
		if err := os.Remove(filepath.Join(talks, name)); err != nil {
			t.Fatal(err)
		}
		h.write(t, filepath.Join(layer, name), "the helper's, later")
	}
	place()
	check("a later copy")
}

func TestACopyThatStoppedIsEndedByTheNext(t *testing.T) {
	h := newCopyHost(t)
	talks, layer := filepath.Join(h.home, ".agent/talks"), filepath.Join(h.upper, ".agent/talks")
	one, two, three := filepath.Join(talks, "one.jsonl"), filepath.Join(talks, "two.jsonl"), filepath.Join(talks, "three.jsonl")
	h.write(t, filepath.Join(layer, "one.jsonl"), "one")
	h.copy(t)
	// The guest stopped after the file was in the home and before the
	// marker listed it.
	h.stopped()
	// It also stopped with a file half written beside its place, and with
	// one written down that never left the layer while the session put a
	// file of its own there.
	intend := func(path, temp, content string) {
		t.Helper()
		line, err := json.Marshal(copyIntent{Path: path, Temp: temp, File: copiedFile{Size: int64(len(content)), Sum: sumOf(t, content)}})
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(h.intents, os.O_WRONLY|os.O_APPEND, 0)
		if err == nil {
			_, err = f.Write(append(line, '\n'))
			err = errors.Join(err, f.Close())
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	h.write(t, filepath.Join(layer, "two.jsonl"), "two")
	h.write(t, filepath.Join(talks, ".two.jsonl.helper-a-left"), "tw")
	intend(two, ".two.jsonl.helper-a-left", "two")
	h.write(t, filepath.Join(layer, "three.jsonl"), "three")
	h.write(t, three, "the session's")
	intend(three, ".three.jsonl.helper-a-never", "three")
	// A line the guest stopped in.
	if f, err := os.OpenFile(h.intents, os.O_WRONLY|os.O_APPEND, 0); err != nil {
		t.Fatal(err)
	} else if _, err = f.WriteString(`{"path":"` + one + `","temp":".one`); errors.Join(err, f.Close()) != nil {
		t.Fatal(err)
	}

	got := h.copy(t)
	if !slices.Equal(got.Copied, []string{one, two}) || !slices.Equal(got.Kept, []string{three}) || len(got.Refused) != 0 {
		t.Fatalf("the copy after one that stopped: %+v", got)
	}
	if names := h.names(t, talks); !slices.Equal(names, []string{"one.jsonl", "three.jsonl", "two.jsonl"}) {
		t.Fatalf("the directory holds %v", names)
	}
	if got := []string{h.read(one), h.read(two), h.read(three)}; !slices.Equal(got, []string{"one", "two", "the session's"}) {
		t.Fatalf("the home reads %q", got)
	}
	// The helper runs on: what it writes next reaches the files that are
	// its own.
	for _, name := range []string{"one.jsonl", "two.jsonl", "three.jsonl"} {
		h.write(t, filepath.Join(layer, name), name+" and more")
	}
	got = h.copy(t)
	if !slices.Equal(got.Copied, []string{one, two}) || !slices.Equal(got.Kept, []string{three}) {
		t.Fatalf("the copy after more work: %+v", got)
	}
	if got := []string{h.read(one), h.read(two), h.read(three)}; !slices.Equal(got, []string{"one.jsonl and more", "two.jsonl and more", "the session's"}) {
		t.Fatalf("after more work the home reads %q", got)
	}
}

func TestACopyGivesADirectoryItMakesTheLayersMode(t *testing.T) {
	h := newCopyHost(t)
	layer := filepath.Join(h.upper, ".agent/talks/deep")
	h.write(t, filepath.Join(layer, "one.jsonl"), "one")
	// A mode the process's file mode mask would take a part of.
	if err := os.Chmod(layer, 0o777); err != nil {
		t.Fatal(err)
	}
	h.copy(t)
	info, err := os.Stat(filepath.Join(h.home, ".agent/talks/deep"))
	if err != nil || info.Mode().Perm() != 0o777 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		t.Fatalf("the directory the copy made: %v, %v", info, err)
	}
}

func TestACopyWritesDownItsNextFileAfterALineItStoppedIn(t *testing.T) {
	h := newCopyHost(t)
	talks, layer := filepath.Join(h.home, ".agent/talks"), filepath.Join(h.upper, ".agent/talks")
	one := filepath.Join(talks, "one.jsonl")
	h.write(t, h.intents, `{"path":"`+one+`","temp":".one`)
	h.write(t, filepath.Join(layer, "one.jsonl"), "one")
	if got := h.copy(t); !slices.Equal(got.Copied, []string{one}) {
		t.Fatalf("the copy after a line the guest stopped in: %+v", got)
	}
	// Each later copy stops too, the second after it replaced its own file.
	for _, more := range []string{"one and more", "one, once more"} {
		h.stopped()
		h.write(t, filepath.Join(layer, "one.jsonl"), more)
		if got := h.copy(t); !slices.Equal(got.Copied, []string{one}) || h.read(one) != more {
			t.Fatalf("the copy after one that stopped too: %+v, and the home reads %q", got, h.read(one))
		}
	}
}

// actsOnce is a context under which act runs once, when the file at path
// holds something.
type actsOnce struct {
	context.Context
	path string
	act  func() error
	done *bool
}

func (a actsOnce) Err() error {
	if info, err := os.Stat(a.path); err == nil && info.Size() > 0 && !*a.done {
		*a.done = true
		return a.act()
	}
	return nil
}

func (h *copyHost) copyWhile(t *testing.T, act func() error) copied {
	t.Helper()
	got, err := copyConversations(actsOnce{t.Context(), h.intents, act, new(bool)}, h.rec, func(int) string { return h.upper }, &h.mark, h.intents)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestACopyLooksAgainAtAPlaceTakenWhileItReadTheLayer(t *testing.T) {
	for kind, enter := range map[string]func(place string) error{
		"a file":      func(place string) error { return os.WriteFile(place, []byte("the session's"), 0o600) },
		"a directory": func(place string) error { return os.Mkdir(place, 0o755) },
		"a link":      func(place string) error { return os.Symlink("elsewhere", place) },
	} {
		h := newCopyHost(t)
		talks, layer := filepath.Join(h.home, ".agent/talks"), filepath.Join(h.upper, ".agent/talks")
		one := filepath.Join(talks, "one.jsonl")
		h.write(t, filepath.Join(layer, "one.jsonl"), "one")
		// The entry is made once the copy wrote down what it is about to do.
		got := h.copyWhile(t, func() error { return enter(one) })
		kept, refused := slices.Equal(got.Kept, []string{one}), len(got.Refused) == 1 && got.Refused[0].Path == one
		if len(got.Copied) != 0 || kept != (kind == "a file") || refused == kept {
			t.Errorf("a place that got %s: %+v", kind, got)
		}
		if names := h.names(t, talks); len(names) != 1 || len(h.mark.Files) != 0 {
			t.Errorf("a place that got %s: the copy left %v in the home and %v in its marker", kind, names, h.mark.Files)
		}
	}
}

func TestACopyKeepsAFileTheSessionWroteWhileItReadTheLayer(t *testing.T) {
	h := newCopyHost(t)
	talks, layer := filepath.Join(h.home, ".agent/talks"), filepath.Join(h.upper, ".agent/talks")
	one := filepath.Join(talks, "one.jsonl")
	h.write(t, filepath.Join(layer, "one.jsonl"), "one")
	h.copy(t)
	if err := os.Remove(h.intents); err != nil {
		t.Fatal(err)
	}
	h.write(t, filepath.Join(layer, "one.jsonl"), "one and more")
	// The session writes the place once the copy wrote down what it is
	// about to do.
	got := h.copyWhile(t, func() error { return os.WriteFile(one, []byte("the session's"), 0o600) })
	if len(got.Copied) != 0 || !slices.Equal(got.Kept, []string{one}) || h.read(one) != "the session's" {
		t.Fatalf("the copy: %+v, and the home reads %q", got, h.read(one))
	}
	if names := h.names(t, talks); len(names) != 1 || len(h.mark.Files) != 0 {
		t.Fatalf("the copy left %v in the home and %v in its marker", names, h.mark.Files)
	}
}

func TestACopyThatStoppedTakesOnlyThePlacesItReached(t *testing.T) {
	h := newCopyHost(t)
	talks, layer := filepath.Join(h.home, ".agent/talks"), filepath.Join(h.upper, ".agent/talks")
	one, two := filepath.Join(talks, "one.jsonl"), filepath.Join(talks, "two.jsonl")
	var lines []byte
	for path, temp := range map[string]string{one: ".one.jsonl.helper-a-never", two: ".two.jsonl.helper-a-linked"} {
		line, err := json.Marshal(copyIntent{Path: path, Temp: temp, File: copiedFile{Sum: sumOf(t, "")}})
		if err != nil {
			t.Fatal(err)
		}
		lines = append(append(lines, line...), '\n')
	}
	h.write(t, h.intents, string(lines))
	// The guest stopped before anything of the first file reached the home,
	// and the session then wrote a file of the same content there. It
	// stopped right after it linked the second to its place.
	h.write(t, one, "")
	h.write(t, two, "")
	if err := os.Link(two, filepath.Join(talks, ".two.jsonl.helper-a-linked")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one.jsonl", "two.jsonl"} {
		h.write(t, filepath.Join(layer, name), "the helper's")
	}
	got := h.copy(t)
	if !slices.Equal(got.Copied, []string{two}) || !slices.Equal(got.Kept, []string{one}) {
		t.Fatalf("the copy after one that stopped: %+v", got)
	}
	if got := []string{h.read(one), h.read(two)}; !slices.Equal(got, []string{"", "the helper's"}) {
		t.Fatalf("the home reads %q", got)
	}
	if names := h.names(t, talks); !slices.Equal(names, []string{"one.jsonl", "two.jsonl"}) {
		t.Fatalf("the directory holds %v", names)
	}
}

func TestACopyTakesOnlyFilesOfTheHomesOwner(t *testing.T) {
	h := newCopyHost(t)
	layer := filepath.Join(h.upper, ".agent/talks")
	h.write(t, filepath.Join(layer, "one.jsonl"), "one")
	h.write(t, filepath.Join(layer, "deep/two.jsonl"), "two")
	from, err := os.Open(layer)
	if err != nil {
		t.Fatal(err)
	}
	home, err := unix.Open(h.home, unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(home) }()
	// The home is another user's than the layer's files.
	c := &homeCopy{ctx: t.Context(), rec: h.rec, mark: &h.mark, uid: os.Getuid() + 1, gid: os.Getgid()}
	if err = c.walk(from, &homeDir{path: h.home, fd: home, opened: true}); err != nil {
		t.Fatal(err)
	}
	var refused []string
	for _, r := range c.out.Refused {
		refused = append(refused, r.Path+": "+r.Reason)
	}
	slices.Sort(refused)
	want := []string{filepath.Join(h.home, "deep") + ": not the helper's file", filepath.Join(h.home, "one.jsonl") + ": not the helper's file"}
	if !slices.Equal(refused, want) || len(c.out.Copied)+len(c.out.Kept) != 0 || len(h.names(t, h.home)) != 0 {
		t.Fatalf("the copy refused %q, took %+v and left %v in the home", refused, c.out, h.names(t, h.home))
	}
}

func sumOf(t *testing.T, content string) string {
	t.Helper()
	sum, err := contentSum(t.Context(), strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func TestACopyRemovesNoFileItDidNotMake(t *testing.T) {
	h := newCopyHost(t)
	talks, layer := filepath.Join(h.home, ".agent/talks"), filepath.Join(h.upper, ".agent/talks")
	// Files named as a copy of this helper might name its own, in the home
	// and in the layer.
	const theirs, own = ".one.jsonl.helper-a-one", ".two.jsonl.helper-a-one"
	h.write(t, filepath.Join(talks, theirs), "the session's")
	h.write(t, filepath.Join(layer, "one.jsonl"), "one")
	h.write(t, filepath.Join(layer, "two.jsonl"), "two")
	h.write(t, filepath.Join(layer, own), "the helper's")
	for range 2 {
		got := h.copy(t)
		if want := []string{filepath.Join(talks, own), filepath.Join(talks, "one.jsonl"), filepath.Join(talks, "two.jsonl")}; !slices.Equal(got.Copied, want) || len(got.Kept)+len(got.Refused) != 0 {
			t.Fatalf("the copy: %+v", got)
		}
		if got := []string{h.read(filepath.Join(talks, theirs)), h.read(filepath.Join(talks, own)), h.read(filepath.Join(talks, "two.jsonl"))}; !slices.Equal(got, []string{"the session's", "the helper's", "two"}) {
			t.Fatalf("the home reads %q", got)
		}
		if names := h.names(t, talks); len(names) != 4 {
			t.Fatalf("the directory holds %v", names)
		}
	}
}

// endsOnce is a context that ends once the file at path holds something.
type endsOnce struct {
	context.Context
	path string
}

func (e endsOnce) Err() error {
	if info, err := os.Stat(e.path); err == nil && info.Size() > 0 {
		return context.Canceled
	}
	return nil
}

func TestACopyOfAFileStopsWhenItsCallEnds(t *testing.T) {
	h := newCopyHost(t)
	talks, layer := filepath.Join(h.home, ".agent/talks"), filepath.Join(h.upper, ".agent/talks")
	h.write(t, filepath.Join(layer, "one.jsonl"), "one")
	// The call ends once the copy wrote down what it is about to do.
	_, err := copyConversations(endsOnce{t.Context(), h.intents}, h.rec, func(int) string { return h.upper }, &h.mark, h.intents)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a copy whose call ended: %v", err)
	}
	if names := h.names(t, talks); len(names) != 0 || len(h.mark.Files) != 0 {
		t.Fatalf("the copy left %v in the home and %v in its marker", names, h.mark.Files)
	}
	if got := h.copy(t); !slices.Equal(got.Copied, []string{filepath.Join(talks, "one.jsonl")}) || len(h.names(t, talks)) != 1 {
		t.Fatalf("the repeat: %+v, and the home holds %v", got, h.names(t, talks))
	}
}

func TestACopyTakesNoMoreThanAReplyHolds(t *testing.T) {
	for name, fill := range map[string]func(dir string) error{
		"too many entries": func(dir string) error {
			for i := range maxCopied + 1 {
				if err := os.Mkdir(filepath.Join(dir, fmt.Sprint(i)), 0o755); err != nil {
					return err
				}
			}
			return nil
		},
		"names too long together": func(dir string) error {
			for i := range maxCopied - 1 {
				if err := os.Mkdir(filepath.Join(dir, fmt.Sprintf("%0250d", i)), 0o755); err != nil {
					return err
				}
			}
			return nil
		},
	} {
		h := newCopyHost(t)
		layer := filepath.Join(h.upper, ".agent/talks")
		if err := os.MkdirAll(layer, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := fill(layer); err != nil {
			t.Fatal(err)
		}
		if _, err := copyConversations(t.Context(), h.rec, func(int) string { return h.upper }, &h.mark, h.intents); !errors.Is(err, errInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestACopyRefusesANameAReplyCannotHold(t *testing.T) {
	h := newCopyHost(t)
	talks, layer := filepath.Join(h.home, ".agent/talks"), filepath.Join(h.upper, ".agent/talks")
	h.write(t, filepath.Join(layer, "one.jsonl"), "one")
	h.write(t, filepath.Join(layer, "bad\xff.jsonl"), "bad")
	h.write(t, filepath.Join(layer, "bad\xfe/two.jsonl"), "two")
	got := h.copy(t)
	var refused []string
	for _, r := range got.Refused {
		refused = append(refused, r.Path)
	}
	if want := []string{talks + `/"bad\xfe"`, talks + `/"bad\xff.jsonl"`}; !slices.Equal(refused, want) || !slices.Equal(got.Copied, []string{filepath.Join(talks, "one.jsonl")}) {
		t.Fatalf("copied %v, refused %q, want %q", got.Copied, refused, want)
	}
	if names := h.names(t, talks); !slices.Equal(names, []string{"one.jsonl"}) {
		t.Fatalf("the home holds %q", names)
	}
}

func TestACopySeesAFileRewrittenUnderItsOldTimes(t *testing.T) {
	h := newCopyHost(t)
	one, from := filepath.Join(h.home, ".agent/talks/one.jsonl"), filepath.Join(h.upper, ".agent/talks/one.jsonl")
	h.write(t, from, "one")
	h.copy(t)
	before, err := os.Stat(from)
	if err != nil {
		t.Fatal(err)
	}
	h.write(t, from, "eno")
	if err = os.Chtimes(from, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got := h.copy(t); !slices.Equal(got.Copied, []string{one}) || h.read(one) != "eno" {
		t.Fatalf("the copy: %+v, and the home reads %q", got, h.read(one))
	}
}

// talksStart is a start of helper a whose home and conversations are in
// home.
func talksStart(home string) *guestpb.StartHelperRequest {
	req := helperStart("a", "one")
	req.Overlay, req.Conversations = []string{home}, []string{filepath.Join(home, ".agent/talks")}
	return req
}

func TestACopyWithDiscardLeavesBehindWhatIsRefused(t *testing.T) {
	ctx, home, vm := t.Context(), t.TempDir(), &countedSlots{layers: t.TempDir()}
	table, err := newSlots(t.TempDir(), nil, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	req := talksStart(home)
	ref := req.GetHelper()
	if err = table.start(ctx, req); err != nil {
		t.Fatal(err)
	}
	layer := filepath.Join(vm.layers, "a", "0", ".agent/talks")
	if err = os.MkdirAll(layer, 0o755); err == nil {
		err = errors.Join(os.WriteFile(filepath.Join(layer, "one.jsonl"), []byte("one"), 0o600), os.Symlink("one.jsonl", filepath.Join(layer, "link.jsonl")))
	}
	if err != nil {
		t.Fatal(err)
	}
	if err = table.quiesce(ctx, ref); err != nil {
		t.Fatal(err)
	}
	markParked(t, table, "a")
	link := filepath.Join(home, ".agent/talks/link.jsonl")
	for range 2 {
		got, copyErr := table.copyHome(ctx, ref, false)
		if copyErr != nil || got.Dropped || len(got.Refused) != 1 || got.Refused[0].Path != link {
			t.Fatalf("a copy with a link in the layer: %+v, %v", got, copyErr)
		}
		if err = table.remove(ctx, ref); !errors.Is(err, errPaused) {
			t.Fatalf("a removal after a copy that refused a file: %v", err)
		}
	}
	got, err := table.copyHome(ctx, ref, true)
	if err != nil || !got.Dropped || len(got.Refused) != 1 || !slices.Equal(got.Copied, []string{filepath.Join(home, ".agent/talks/one.jsonl")}) {
		t.Fatalf("the copy with discard: %+v, %v", got, err)
	}
	if err = table.remove(ctx, ref); err != nil {
		t.Fatalf("the removal after the copy with discard: %v", err)
	}
	for _, left := range []string{copiedPath(table.records, "a"), copyingPath(table.records, "a")} {
		if _, statErr := os.Stat(left); statErr == nil {
			t.Fatalf("the removed helper left %s", filepath.Base(left))
		}
	}
}

func TestACopyThatFailedKeepsWhatItWroteDown(t *testing.T) {
	ctx, home, vm := t.Context(), t.TempDir(), &countedSlots{layers: t.TempDir()}
	table, err := newSlots(t.TempDir(), nil, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	req := talksStart(home)
	ref := req.GetHelper()
	if err = table.start(ctx, req); err != nil {
		t.Fatal(err)
	}
	layer := filepath.Join(vm.layers, "a", "0", ".agent/talks")
	if err = os.MkdirAll(layer, 0o755); err == nil {
		err = os.WriteFile(filepath.Join(layer, "one.jsonl"), []byte("one"), 0o600)
	}
	if err == nil {
		err = table.quiesce(ctx, ref)
	}
	if err != nil {
		t.Fatal(err)
	}
	intents := copyingPath(table.records, "a")
	for _, discard := range []bool{false, true} {
		// The call ends once the copy wrote down what it is about to do.
		_, copyErr := table.copyHome(endsOnce{ctx, intents}, ref, discard)
		if discard == (copyErr != nil) {
			t.Fatalf("a copy whose call ended, with discard %v: %v", discard, copyErr)
		}
		if info, statErr := os.Stat(intents); statErr != nil || info.Size() == 0 {
			t.Fatalf("after a copy that failed, with discard %v, what it wrote down: %v", discard, statErr)
		}
	}
	if _, err = table.copyHome(ctx, ref, false); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(intents); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("after a copy that ended, what it wrote down: %v", err)
	}
}

func TestAFileIsTheHelpersOnceItIsLinkedToItsPlace(t *testing.T) {
	ctx, home, vm := t.Context(), t.TempDir(), &countedSlots{layers: t.TempDir()}
	table, err := newSlots(t.TempDir(), nil, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	req := talksStart(home)
	ref := req.GetHelper()
	if err = table.start(ctx, req); err != nil {
		t.Fatal(err)
	}
	layer, talks := filepath.Join(vm.layers, "a", "0", ".agent/talks"), filepath.Join(home, ".agent/talks")
	one := filepath.Join(talks, "one.jsonl")
	if err = os.MkdirAll(layer, 0o755); err == nil {
		err = os.WriteFile(filepath.Join(layer, "one.jsonl"), []byte("one"), 0o600)
	}
	if err == nil {
		err = table.quiesce(ctx, ref)
	}
	if err != nil {
		t.Fatal(err)
	}
	// The file the copy wrote beside the place cannot be removed, once.
	removeBeside = func(int, string, int) error { return unix.EIO }
	t.Cleanup(func() { removeBeside = unix.Unlinkat })
	if _, err = table.copyHome(ctx, ref, false); !errors.Is(err, unix.EIO) {
		t.Fatalf("a copy that could not remove its own file: %v", err)
	}
	removeBeside = unix.Unlinkat
	if mark, readErr := readCopied(copiedPath(table.records, "a")); readErr != nil || mark.Files[one].Sum == "" {
		t.Fatalf("after that copy the marker lists %v: %v", mark.Files, readErr)
	}
	if _, err = os.Stat(copyingPath(table.records, "a")); err != nil {
		t.Fatalf("after that copy, what it wrote down: %v", err)
	}
	// The helper runs on and is quiesced again.
	if err = table.setFrozen(ctx, ref, false); err == nil {
		err = os.WriteFile(filepath.Join(layer, "one.jsonl"), []byte("one and more"), 0o600)
	}
	if err == nil {
		err = table.quiesce(ctx, ref)
	}
	if err != nil {
		t.Fatal(err)
	}
	got, err := table.copyHome(ctx, ref, false)
	data, _ := os.ReadFile(one)
	if err != nil || !slices.Equal(got.Copied, []string{one}) || len(got.Kept) != 0 || string(data) != "one and more" {
		t.Fatalf("the copy after more work: %+v, %v, and the home reads %q", got, err, data)
	}
	if entries, _ := os.ReadDir(talks); len(entries) != 1 {
		t.Fatalf("the home holds %v", entries)
	}
}

func TestACopyWaitsForAHelperABootCouldNotFreeze(t *testing.T) {
	ctx, home, records, vm := t.Context(), t.TempDir(), t.TempDir(), &countedSlots{layers: t.TempDir()}
	table, err := newSlots(records, nil, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	req := talksStart(home)
	ref := req.GetHelper()
	if err = table.start(ctx, req); err == nil {
		err = table.quiesce(ctx, ref)
	}
	if err != nil {
		t.Fatal(err)
	}
	// The VM boots, and the helper's freeze does not end.
	vm.unfreezable = errors.New("the freeze did not end")
	if table, err = newSlots(records, nil, slotCheckouts, vm.system()); err != nil {
		t.Fatal(err)
	}
	table.recover(ctx)
	if _, err = table.copyHome(ctx, ref, false); !errors.Is(err, errPaused) {
		t.Fatalf("a copy for a helper that is not frozen: %v", err)
	}
	vm.unfreezable = nil
	if err = table.quiesce(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, err = table.copyHome(ctx, ref, false); err != nil {
		t.Fatalf("the copy once the helper is frozen: %v", err)
	}
}

func TestRemovalNeedsAHelpersConversationsCopiedHome(t *testing.T) {
	ctx, vm := t.Context(), &countedSlots{layers: t.TempDir()}
	table, err := newSlots(t.TempDir(), nil, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	req := homeStart("a")
	req.Conversations = []string{"/home/dev/.agent/talks"}
	for name, change := range map[string]func(*guestpb.StartHelperRequest){
		"conversations outside every layer": func(r *guestpb.StartHelperRequest) { r.Conversations = []string{"/var/talks"} },
		"conversations that are a layer":    func(r *guestpb.StartHelperRequest) { r.Conversations = []string{"/home/dev"} },
		"conversations in a private one":    func(r *guestpb.StartHelperRequest) { r.Conversations = []string{"/home/dev/.agent/state/talks"} },
		"conversations over a private one":  func(r *guestpb.StartHelperRequest) { r.Conversations = []string{"/home/dev/.agent"} },
		"conversations inside another": func(r *guestpb.StartHelperRequest) {
			r.Conversations = []string{"/home/dev/.agent/talks", "/home/dev/.agent/talks/old"}
		},
		"conversations that climb out": func(r *guestpb.StartHelperRequest) { r.Conversations = []string{"/home/dev/.agent/talks/../../.ssh"} },
		"a file written through in them": func(r *guestpb.StartHelperRequest) {
			r.Through = []string{"/home/dev/.agent/talks/login.json"}
		},
	} {
		refused := homeStart("a")
		refused.Conversations = []string{"/home/dev/.agent/talks"}
		change(refused)
		if err = table.start(ctx, refused); !errors.Is(err, errInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err = table.start(ctx, req); err != nil {
		t.Fatal(err)
	}
	ref := req.GetHelper()
	if _, err = table.copyHome(ctx, ref, false); !errors.Is(err, errPaused) {
		t.Fatalf("a copy for a helper that runs: %v", err)
	}
	if err = table.quiesce(ctx, ref); err != nil {
		t.Fatal(err)
	}
	markParked(t, table, "a")
	if err = table.remove(ctx, ref); !errors.Is(err, errPaused) {
		t.Fatalf("a removal before the conversations were copied home: %v", err)
	}
	for range 2 {
		if _, err = table.copyHome(ctx, ref, false); err != nil {
			t.Fatal(err)
		}
	}
	// The helper runs on: what was copied stands for the earlier quiesce.
	if err = table.setFrozen(ctx, ref, false); err != nil {
		t.Fatal(err)
	}
	if err = table.quiesce(ctx, ref); err != nil {
		t.Fatal(err)
	}
	markParked(t, table, "a")
	if err = table.remove(ctx, ref); !errors.Is(err, errPaused) {
		t.Fatalf("a removal on a copy from before the helper ran on: %v", err)
	}
	if _, err = table.copyHome(ctx, ref, false); err != nil {
		t.Fatal(err)
	}
	if err = table.remove(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(copiedPath(table.records, "a")); statErr == nil {
		t.Fatal("the removed helper left its list of copied files")
	}
}
