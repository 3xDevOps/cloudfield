package workerdisks

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

const (
	teamA teamkey.Key = "taaaaaaaaaaaa"
	teamB teamkey.Key = "tbbbbbbbbbbbb"
	markA             = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	markB             = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func bindingOf(team teamkey.Key, generation int64) hostvm.Binding {
	return hostvm.Binding{Team: team, Run: "run-1", Generation: generation, Create: "create-1", Checkout: &hostpb.CheckoutStage{
		PackDigest: "sha256:" + markA + markA, Commit: markA + "aaaaaaaa", Branch: "work", BaseBranch: "main", Target: "/workspace", Uid: 1000, Gid: 1000,
	}}
}

// bind writes what Prepare leaves of b but the checkout, which only git
// and a disk image make: the binding and the state disk's directory, with
// a state disk in it.
func bind(t *testing.T, p *Provider, b hostvm.Binding) (root string) {
	t.Helper()
	root, err := p.root(b.Team)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(recordOf(b))
	if err != nil {
		t.Fatal(err)
	}
	state := statePath(root, b.Run, b.Generation)
	for _, dir := range []string{filepath.Dir(recordPath(root, b.Run)), state} {
		if err = os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string][]byte{recordPath(root, b.Run): raw, filepath.Join(state, stateDisk): []byte("state")} {
		if err = os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// left is which of the binding, the state disk and the tie of run-1 are
// under root.
func left(t *testing.T, root string, generation int64) (binding, state, tie bool) {
	t.Helper()
	has := func(path string) bool {
		_, err := os.Lstat(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		return err == nil
	}
	return has(recordPath(root, "run-1")), has(filepath.Join(statePath(root, "run-1", generation), stateDisk)), has(tiePath(root, "run-1"))
}

func TestDropRemovesOnlyTheDisksTiedToItsRemoval(t *testing.T) {
	p := New(t.TempDir(), nil, "var/lib/state", "/var/lib/state")
	ctx := t.Context()
	// With nothing bound there is nothing to tie or to drop.
	if err := errors.Join(p.Mark(ctx, teamA, "run-1", 1, markA), p.Drop(ctx, teamA, "run-1", 1, markA)); err != nil {
		t.Fatal(err)
	}
	rootA, rootB := bind(t, p, bindingOf(teamA, 1)), bind(t, p, bindingOf(teamB, 1))
	if _, _, tie := left(t, rootA, 1); tie {
		t.Fatal("a mark with nothing bound was kept")
	}
	whole := func(root, when string) {
		t.Helper()
		if binding, state, _ := left(t, root, 1); !binding || !state {
			t.Fatalf("%s: binding kept %v, state disk kept %v", when, binding, state)
		}
	}

	// Disks tied to no removal, to another generation's or to another
	// mark are kept.
	if err := p.Drop(ctx, teamA, "run-1", 1, markA); err == nil {
		t.Fatal("disks tied to no removal were dropped")
	}
	if err := errors.Join(p.Mark(ctx, teamA, "run-1", 2, markA), p.Drop(ctx, teamA, "run-1", 2, markA)); err != nil {
		t.Fatal(err)
	}
	if _, _, tie := left(t, rootA, 1); tie {
		t.Fatal("a mark of another generation was kept")
	}
	if err := p.Mark(ctx, teamA, "run-1", 1, ""); err == nil {
		t.Fatal("a removal with no mark was taken")
	}
	if err := p.Mark(ctx, teamA, "run-1", 1, markB); err != nil {
		t.Fatal(err)
	}
	if err := p.Drop(ctx, teamA, "run-1", 1, markA); err == nil {
		t.Fatal("disks tied to another removal were dropped")
	}
	whole(rootA, "after every refused drop")

	// A later mark takes the place of one that went no further.
	if err := p.Mark(ctx, teamA, "run-1", 1, markA); err != nil {
		t.Fatal(err)
	}
	if err := p.Drop(ctx, teamB, "run-1", 1, markA); err == nil {
		t.Fatal("team B's disks were dropped for team A's removal")
	}
	for range 2 {
		if err := p.Drop(ctx, teamA, "run-1", 1, markA); err != nil {
			t.Fatal(err)
		}
		if binding, state, tie := left(t, rootA, 1); binding || state || tie {
			t.Fatalf("after the drop: binding kept %v, state disk kept %v, tie kept %v", binding, state, tie)
		}
	}
	if _, err := os.Lstat(filepath.Dir(statePath(rootA, "run-1", 1))); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the session's state folder after the drop: %v", err)
	}
	whole(rootB, "after team A's drop")
}

func TestDropGoesOnFromWhatAStopLeft(t *testing.T) {
	p := New(t.TempDir(), nil, "var/lib/state", "/var/lib/state")
	ctx := t.Context()
	root := bind(t, p, bindingOf(teamA, 3))
	if err := p.Mark(ctx, teamA, "run-1", 3, markA); err != nil {
		t.Fatal(err)
	}
	// The machine stopped once the binding was gone.
	if err := os.Remove(recordPath(root, "run-1")); err != nil {
		t.Fatal(err)
	}
	if err := p.Drop(ctx, teamA, "run-1", 3, markB); err == nil {
		t.Fatal("what another removal left was dropped")
	}
	if _, state, tie := left(t, root, 3); !state || !tie {
		t.Fatalf("after a drop under another mark: state disk kept %v, tie kept %v", state, tie)
	}
	if err := p.Drop(ctx, teamA, "run-1", 3, markA); err != nil {
		t.Fatal(err)
	}
	if binding, state, tie := left(t, root, 3); binding || state || tie {
		t.Fatalf("after the drop went on: binding kept %v, state disk kept %v, tie kept %v", binding, state, tie)
	}
}

// A mark that went no further is in nobody's way: the create still finds
// its disks.
func TestAMarkLeavesTheDisksBound(t *testing.T) {
	p := New(t.TempDir(), nil, "var/lib/state", "/var/lib/state")
	b := bindingOf(teamA, 1)
	root := bind(t, p, b)
	disk := filepath.Join(checkoutPath(root, checkoutKey(teamA, "run-1")), checkoutDisk)
	if err := os.MkdirAll(filepath.Dir(disk), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(disk, []byte("checkout"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.Mark(t.Context(), teamA, "run-1", 1, markA); err != nil {
		t.Fatal(err)
	}
	bound, err := p.Bound(t.Context(), b)
	if err != nil || bound.Checkout != filepath.Dir(disk) || bound.State != statePath(root, "run-1", 1) {
		t.Fatalf("Bound = %+v, %v", bound, err)
	}
}

func TestStageStateKeepsOnlyTheBytesItWasSent(t *testing.T) {
	dataDir := t.TempDir()
	p := New(dataDir, nil, "var/lib/state", "/var/lib/state")
	ctx := t.Context()
	b := bindingOf(teamA, 2)
	root, err := p.root(teamA)
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("state "), 1000)
	image := func(sent []byte) Image {
		return Image{Data: bytes.NewReader(sent), Size: int64(len(data)), Digest: sha256.Sum256(data)}
	}
	dir := statePath(root, "run-1", 2)
	dirs := []string{"var/lib/state"}
	// Only this machine's own name for the state directory is taken.
	for _, other := range [][]string{nil, {"home"}, {"var/lib/state", "home"}, {"/var/lib/state"}} {
		if err = p.StageState(ctx, b, other, image(data)); err == nil {
			t.Fatalf("a state image of the directories %q was kept", other)
		}
	}
	for name, sent := range map[string][]byte{
		"changed": bytes.Repeat([]byte("other "), 1000), "cut short": data[:len(data)-1], "too long": append(bytes.Clone(data), 0),
	} {
		if err = p.StageState(ctx, b, dirs, image(sent)); err == nil {
			t.Fatalf("a state image that was %s was kept", name)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatalf("a state image that was %s left %v", name, entries)
		}
	}
	if err = p.StageState(ctx, b, dirs, image(data)); err != nil {
		t.Fatal(err)
	}
	if kept, readErr := os.ReadFile(filepath.Join(dir, stateDisk)); readErr != nil || !bytes.Equal(kept, data) {
		t.Fatalf("the staged state disk: %d bytes, %v", len(kept), readErr)
	}
	if err = p.StageState(ctx, b, dirs, image(data)); err == nil {
		t.Fatal("a second state image took the place of the first")
	}

	// A state disk staged and not bound yet is its create's alone, also
	// once the machine has started again: another create of the session,
	// at this generation or another, neither removes it nor stages over
	// it.
	p = New(dataDir, nil, "var/lib/state", "/var/lib/state")
	other := b
	other.Create = "create-2"
	later := other
	later.Generation = 3
	for name, not := range map[string]hostvm.Binding{"another create": other, "another create of a later generation": later} {
		if err = p.Discard(ctx, not); err == nil {
			t.Fatalf("a discard of %s took a state disk staged for this one", name)
		}
		if err = p.StageState(ctx, not, dirs, image(data)); err == nil {
			t.Fatalf("%s staged its state beside this one's", name)
		}
	}
	if kept, readErr := os.ReadFile(filepath.Join(dir, stateDisk)); readErr != nil || !bytes.Equal(kept, data) {
		t.Fatalf("after another create's discard the staged state disk: %d bytes, %v", len(kept), readErr)
	}
	if _, err = os.Lstat(statePath(root, "run-1", 3)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the state folder of a refused generation: %v", err)
	}

	// What was staged and never bound goes with a discard of that create,
	// and another create's disks do not.
	if err = p.Discard(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the staged state disk after a discard: %v", err)
	}
	bind(t, p, b)
	if err = p.StageState(ctx, b, dirs, image(data)); err == nil {
		t.Fatal("a state image was staged over disks that are bound")
	}
	if err = p.Discard(ctx, other); err == nil {
		t.Fatal("another create's disks were discarded")
	}
	if binding, state, _ := left(t, root, 2); !binding || !state {
		t.Fatalf("after a discard of another create: binding kept %v, state disk kept %v", binding, state)
	}
	if err = p.Discard(ctx, b); err != nil {
		t.Fatal(err)
	}
	if binding, state, tie := left(t, root, 2); binding || state || tie {
		t.Fatalf("after the discard: binding kept %v, state disk kept %v, tie kept %v", binding, state, tie)
	}
}
