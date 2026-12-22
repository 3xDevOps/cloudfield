package workerdisks

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/hostvm"
)

// A session whose state was staged for one create is that create's alone,
// also once the machine has started again before its checkout was made:
// another create neither makes its checkout over that state nor removes
// it, the create it was staged for binds it, and once that create has
// discarded it the session is another create's to stage.
func TestOnlyTheCreateThatStagedASessionBindsOrDiscardsIt(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	open := func() *Provider {
		p := New(dataDir, &fileDisks{}, "var/lib/state", "/var/lib/state")
		t.Cleanup(func() { _ = p.Close() })
		return p
	}
	p := open()
	mine := stagedBinding(t, dataDir, teamA, 2)
	other := mine
	other.Create = "create-2"
	root, err := p.root(teamA)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("the session's state")
	dirs := []string{"var/lib/state"}
	image := func() Image {
		return Image{Data: bytes.NewReader(data), Size: int64(len(data)), Digest: sha256.Sum256(data)}
	}
	disk := filepath.Join(statePath(root, mine.Run, mine.Generation), stateDisk)
	if err = p.StageState(ctx, mine, dirs, image()); err != nil {
		t.Fatal(err)
	}

	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	p = open()
	if err = p.Prepare(ctx, other); err == nil {
		t.Fatal("another create made its checkout over the state staged for this one")
	}
	if _, err = p.Bound(ctx, other); err == nil {
		t.Fatal("another create is bound to the state staged for this one")
	}
	if err = p.Discard(ctx, other); err == nil {
		t.Fatal("another create's discard took the state staged for this one")
	}
	if kept, readErr := os.ReadFile(disk); readErr != nil || !bytes.Equal(kept, data) {
		t.Fatalf("after another create's steps the staged state disk: %d bytes, %v", len(kept), readErr)
	}

	if err = p.Prepare(ctx, mine); err != nil {
		t.Fatal(err)
	}
	bound, err := p.Bound(ctx, mine)
	if err != nil || filepath.Join(bound.State, stateDisk) != disk {
		t.Fatalf("Bound = %+v, %v", bound, err)
	}
	if kept, readErr := os.ReadFile(disk); readErr != nil || !bytes.Equal(kept, data) {
		t.Fatalf("the state disk its own create is bound to: %d bytes, %v", len(kept), readErr)
	}
	if err = p.Discard(ctx, mine); err != nil {
		t.Fatal(err)
	}
	if binding, state, tie := left(t, root, mine.Generation); binding || state || tie {
		t.Fatalf("after its own discard: binding kept %v, state disk kept %v, tie kept %v", binding, state, tie)
	}

	// The other create takes the session, its branch included.
	if err = p.StageState(ctx, other, dirs, image()); err != nil {
		t.Fatal(err)
	}
	if err = p.Prepare(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Bound(ctx, other); err != nil {
		t.Fatal(err)
	}
}

// A binding is on the machine whole or not at all. One whose write stops
// part way, as on a full disk, leaves no record: the create's own discard
// goes through and its retry binds. A machine that stops before it has
// published one leaves a file no create finds, which that discard takes
// too. A whole binding is never replaced.
func TestABindingCutShortIsNotPublished(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	p := New(dataDir, nil, "var/lib/state", "/var/lib/state")
	b := bindingOf(teamA, 2)
	root, err := p.root(teamA)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("the session's state")
	stage := func() {
		t.Helper()
		state := Image{Data: bytes.NewReader(data), Size: int64(len(data)), Digest: sha256.Sum256(data)}
		if stageErr := p.StageState(ctx, b, []string{"var/lib/state"}, state); stageErr != nil {
			t.Fatal(stageErr)
		}
	}
	bindings := filepath.Dir(recordPath(root, b.Run))
	kept := func() []string {
		t.Helper()
		entries, readErr := os.ReadDir(bindings)
		if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
			t.Fatal(readErr)
		}
		names := make([]string, len(entries))
		for i, entry := range entries {
			names[i] = entry.Name()
		}
		return names
	}
	stage()

	// RLIMIT_FSIZE stops the write after its first bytes.
	var old syscall.Rlimit
	if err = syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Fatal(err)
	}
	if err = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 8, Max: old.Max}); err != nil {
		t.Skipf("cannot limit file size: %v", err)
	}
	err = bindRecord(root, b)
	if rerr := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old); rerr != nil {
		t.Fatal(rerr)
	}
	if err == nil {
		t.Fatal("a binding was written past the file size limit")
	}

	p = New(dataDir, nil, "var/lib/state", "/var/lib/state")
	if names := kept(); len(names) != 0 {
		t.Fatalf("a binding cut short left %q", names)
	}
	if err = os.WriteFile(filepath.Join(bindings, "."+b.Run+".json.stopped"), []byte(`{"team":"`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Bound(ctx, b); err == nil {
		t.Fatal("a create found a binding that was never published")
	}
	if err = p.Discard(ctx, b); err != nil {
		t.Fatalf("the create's own discard after a binding cut short: %v", err)
	}
	if _, state, _ := left(t, root, b.Generation); state {
		t.Fatal("the discard left the staged state disk")
	}
	if names := kept(); len(names) != 0 {
		t.Fatalf("the discard left %q", names)
	}

	stage()
	if err = bindRecord(root, b); err != nil {
		t.Fatal(err)
	}
	other := b
	other.Create = "create-2"
	if err = bindRecord(root, other); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("a second binding of the session = %v", err)
	}
	if rec, _, loadErr := p.load(teamA, b.Run); loadErr != nil || rec != recordOf(b) {
		t.Fatalf("the binding after a refused second one: %+v, %v", rec, loadErr)
	}
	if names := kept(); len(names) != 1 {
		t.Fatalf("beside the one binding the machine keeps %q", names)
	}
}

// A session's branch is its own on the machine for as long as the machine
// keeps its disks, and no longer: a create whose checkout was discarded
// makes it again on the same branch after a restart, a second session is
// placed from a base branch that has moved on while the first is held as it
// was, and a released session's next generation takes its branch again.
func TestABranchIsFreeOnceItsCheckoutIsGone(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	open := func() *Provider {
		p := New(dataDir, &fileDisks{}, "var/lib/state", "/var/lib/state")
		t.Cleanup(func() { _ = p.Close() })
		return p
	}
	p := open()
	first := stagedBinding(t, dataDir, teamA, 1)
	if err := p.Prepare(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := p.Discard(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	p = open()
	if err := p.Prepare(ctx, first); err != nil {
		t.Fatalf("the same create on its branch after its discard: %v", err)
	}
	held, err := p.Held(teamA, first.Run, first.Generation)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(held.CheckoutDisk)
	if err != nil {
		t.Fatal(err)
	}

	moved := stagedCheckout(t, dataDir, teamA, "a later commit of the base branch\n")
	if moved.GetCommit() == first.Checkout.GetCommit() {
		t.Fatal("the base branch did not move")
	}
	moved.Branch = "work-2"
	second := hostvm.Binding{Team: teamA, Run: "run-2", Generation: 1, Create: "create-2", Checkout: moved}
	if err = p.Prepare(ctx, second); err != nil {
		t.Fatalf("a second session from a base branch that moved on: %v", err)
	}
	if _, err = p.Bound(ctx, second); err != nil {
		t.Fatal(err)
	}

	// The first session's branch is not a third's to take while it is held.
	taken := stagedCheckout(t, dataDir, teamA, "a later commit of the base branch\n")
	third := hostvm.Binding{Team: teamA, Run: "run-3", Generation: 1, Create: "create-3", Checkout: taken}
	if err = p.Prepare(ctx, third); err == nil {
		t.Fatal("a third session was placed on the first one's branch")
	}
	if err = p.Discard(ctx, third); err != nil {
		t.Fatal(err)
	}
	after, err := p.Held(teamA, first.Run, first.Generation)
	if err != nil || after != held {
		t.Fatalf("the first session is held as %+v, %v; it was %+v", after, err, held)
	}
	if now, readErr := os.ReadFile(held.CheckoutDisk); readErr != nil || !bytes.Equal(now, disk) {
		t.Fatalf("the first session's checkout disk changed: %v", readErr)
	}
	if _, err = p.Bound(ctx, first); err != nil {
		t.Fatal(err)
	}

	if err = errors.Join(p.Mark(ctx, teamA, first.Run, first.Generation, markA), p.Drop(ctx, teamA, first.Run, first.Generation, markA)); err != nil {
		t.Fatal(err)
	}
	next := hostvm.Binding{Team: teamA, Run: first.Run, Generation: 2, Create: "create-4", Checkout: taken}
	if err = p.Prepare(ctx, next); err != nil {
		t.Fatalf("the released session's next generation on its branch: %v", err)
	}
	if _, err = p.Bound(ctx, second); err != nil {
		t.Fatalf("the second session after the first one's release: %v", err)
	}
}
