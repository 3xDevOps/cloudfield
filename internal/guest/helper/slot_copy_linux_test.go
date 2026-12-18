//go:build linux

package helper

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// copyHost is a home and a helper's upper layer over it, in a directory of
// the test's.
type copyHost struct {
	home, upper, outside string
	rec                  slotRecord
	mark                 copiedMark
}

func newCopyHost(t *testing.T) *copyHost {
	t.Helper()
	root := t.TempDir()
	h := &copyHost{home: filepath.Join(root, "home"), upper: filepath.Join(root, "upper"), outside: filepath.Join(root, "outside")}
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
	got, err := copyConversations(t.Context(), h.rec, func(int) string { return h.upper }, &h.mark)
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
	homeOwner := func(path string) uint32 {
		t.Helper()
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info.Sys().(*syscall.Stat_t).Uid
	}
	for _, made := range []string{one, two, filepath.Join(talks, "deep"), filepath.Join(talks, "deep/er")} {
		if homeOwner(made) != homeOwner(h.home) {
			t.Errorf("%s is not the home owner's", made)
		}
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
	// The session put a link where the helper's file was: the copy replaces
	// the link and writes through none.
	if err = os.Remove(one); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(h.outside, "secret"), one); err != nil {
		t.Fatal(err)
	}
	h.write(t, filepath.Join(layer, "one.jsonl"), "one, once more")
	h.copy(t)
	if info, statErr := os.Lstat(one); statErr != nil || !info.Mode().IsRegular() || h.read(one) != "one, once more" || h.read(filepath.Join(h.outside, "secret")) != "not the helper's" {
		t.Fatalf("a copy over a link in the home left %v, %v, and outside %q", info, statErr, h.read(filepath.Join(h.outside, "secret")))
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
