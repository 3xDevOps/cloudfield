package workerdisks

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
)

// branchAt is the commit branch names in teamA's repository under root, and
// "" where the repository has no such branch.
func branchAt(t *testing.T, root, branch string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "--git-dir", repoPath(root, teamA.String()), "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return ""
	}
	if err != nil {
		t.Fatalf("read branch %q: %v", branch, err)
	}
	return strings.TrimSpace(string(out))
}

// present reports whether a file is at path.
func present(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// leaveTie writes the tie a removal of mark leaves for b's session until
// its last step.
func leaveTie(t *testing.T, root string, b hostvm.Binding, mark string) {
	t.Helper()
	raw, err := json.Marshal(tied{Generation: b.Generation, Mark: mark})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(tiePath(root, b.Run), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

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
	b := bindingOf(teamA, 2)
	// RLIMIT_FSIZE also limits Go's test log. Run only the short write
	// in a child without the test runner's log file.
	const shortWriteRoot = "CLOUDFIELD_TEST_SHORT_BIND_ROOT"
	if root := os.Getenv(shortWriteRoot); root != "" {
		var old syscall.Rlimit
		if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 8, Max: old.Max}); err != nil {
			t.Fatal(err)
		}
		err := bindRecord(root, b)
		// The child may still need to write coverage data.
		if rerr := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old); rerr != nil {
			t.Fatal(rerr)
		}
		if !errors.Is(err, syscall.EFBIG) {
			t.Fatalf("binding with an eight-byte file limit: got %v, want EFBIG", err)
		}
		return
	}

	ctx := t.Context()
	dataDir := t.TempDir()
	p := New(dataDir, nil, "var/lib/state", "/var/lib/state")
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

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), shortWriteRoot+"="+root)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Fatalf("short binding write: %v\n%s", runErr, out)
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

// A removal that stopped before its last step still has the session, also
// once the machine has started again: no create stages or prepares it, at
// that generation or the next, until the removal has gone on and ended.
// Then the session is another create's, and nothing of it was the old
// removal's to take.
func TestASessionIsItsRemovalsUntilTheRemovalEnds(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	open := func() *Provider {
		p := New(dataDir, &fileDisks{}, "var/lib/state", "/var/lib/state")
		t.Cleanup(func() { _ = p.Close() })
		return p
	}
	p := open()
	first := stagedBinding(t, dataDir, teamA, 2)
	root, err := p.root(teamA)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.Prepare(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err = errors.Join(p.Mark(ctx, teamA, first.Run, first.Generation, markA), p.Drop(ctx, teamA, first.Run, first.Generation, markA)); err != nil {
		t.Fatal(err)
	}
	// The machine stopped with the claim gone and the tie still kept.
	leaveTie(t, root, first, markA)
	if present(t, claimPath(root, first.Run)) {
		t.Fatal("the removal left the session's claim")
	}
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	p = open()

	data := []byte("the session's state")
	dirs := []string{"var/lib/state"}
	image := func() Image {
		return Image{Data: bytes.NewReader(data), Size: int64(len(data)), Digest: sha256.Sum256(data)}
	}
	other := first
	other.Create = "create-2"
	later := other
	later.Generation = first.Generation + 1
	for name, next := range map[string]hostvm.Binding{"another create": other, "a create of the next generation": later} {
		if err = p.StageState(ctx, next, dirs, image()); err == nil {
			t.Fatalf("%s staged its state under a removal that has not ended", name)
		}
		if err = p.Prepare(ctx, next); err == nil {
			t.Fatalf("%s made its checkout under a removal that has not ended", name)
		}
		if _, err = p.Bound(ctx, next); err == nil {
			t.Fatalf("%s is bound under a removal that has not ended", name)
		}
		if present(t, claimPath(root, next.Run)) || present(t, statePath(root, next.Run, next.Generation)) {
			t.Fatalf("%s left a claim or a state disk under a removal that has not ended", name)
		}
	}
	if err = p.Drop(ctx, teamA, first.Run, first.Generation, markB); err == nil {
		t.Fatal("another removal ended this one")
	}
	if !present(t, tiePath(root, first.Run)) {
		t.Fatal("the tie of a removal that has not ended is gone")
	}

	if err = p.Drop(ctx, teamA, first.Run, first.Generation, markA); err != nil {
		t.Fatal(err)
	}
	if present(t, tiePath(root, first.Run)) {
		t.Fatal("the removal ended and its tie is kept")
	}
	if err = p.StageState(ctx, other, dirs, image()); err != nil {
		t.Fatalf("another create's state once the removal ended: %v", err)
	}
	if err = p.Prepare(ctx, other); err != nil {
		t.Fatalf("another create's checkout once the removal ended: %v", err)
	}
	bound, err := p.Bound(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	if stored, readErr := os.ReadFile(filepath.Join(bound.State, stateDisk)); readErr != nil || !bytes.Equal(stored, data) {
		t.Fatalf("the state disk of the create that followed the removal: %d bytes, %v", len(stored), readErr)
	}
}

// A create's discard of disks that were bound is a removal like any other:
// stopped after the binding went, with the claim still kept or already
// gone, it holds the session across a restart, another create's discard
// does not end it, and the same create's discard goes on to the end and
// leaves nothing, the tie included.
func TestADiscardCutShortGoesOnWhereItStopped(t *testing.T) {
	markOf := func(b hostvm.Binding) string {
		sum := sha256.Sum256([]byte("discard " + b.Create))
		return hex.EncodeToString(sum[:])
	}
	stops := map[string]func(t *testing.T, p *Provider, root string, b hostvm.Binding){
		"with the claim kept": func(t *testing.T, p *Provider, root string, b hostvm.Binding) {
			if err := p.Mark(t.Context(), b.Team, b.Run, b.Generation, markOf(b)); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(recordPath(root, b.Run)); err != nil {
				t.Fatal(err)
			}
		},
		"with the claim gone": func(t *testing.T, p *Provider, root string, b hostvm.Binding) {
			if err := p.Discard(t.Context(), b); err != nil {
				t.Fatal(err)
			}
			leaveTie(t, root, b, markOf(b))
		},
	}
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			dataDir := t.TempDir()
			open := func() *Provider {
				p := New(dataDir, &fileDisks{}, "var/lib/state", "/var/lib/state")
				t.Cleanup(func() { _ = p.Close() })
				return p
			}
			p := open()
			mine := stagedBinding(t, dataDir, teamA, 2)
			root, err := p.root(teamA)
			if err != nil {
				t.Fatal(err)
			}
			if err = p.Prepare(ctx, mine); err != nil {
				t.Fatal(err)
			}
			stop(t, p, root, mine)
			if err = p.Close(); err != nil {
				t.Fatal(err)
			}
			p = open()

			data := []byte("the session's state")
			dirs := []string{"var/lib/state"}
			image := func() Image {
				return Image{Data: bytes.NewReader(data), Size: int64(len(data)), Digest: sha256.Sum256(data)}
			}
			other := mine
			other.Create = "create-2"
			if err = p.StageState(ctx, other, dirs, image()); err == nil {
				t.Fatal("another create staged its state under a discard that has not ended")
			}
			if err = p.Discard(ctx, other); err == nil {
				t.Fatal("another create's discard ended this one's")
			}
			if !present(t, tiePath(root, mine.Run)) {
				t.Fatal("the tie of a discard that has not ended is gone")
			}

			if err = p.Discard(ctx, mine); err != nil {
				t.Fatal(err)
			}
			if binding, state, tie := left(t, root, mine.Generation); binding || state || tie {
				t.Fatalf("after the discard went on: binding kept %v, state disk kept %v, tie kept %v", binding, state, tie)
			}
			if present(t, claimPath(root, mine.Run)) || present(t, checkoutPath(root, checkoutKey(teamA, mine.Run))) {
				t.Fatal("the discard went on and left the session's claim or its checkout")
			}
			if at := branchAt(t, root, mine.Checkout.GetBranch()); at != "" {
				t.Fatalf("the discard went on and left the session's branch at %s", at)
			}
			if err = p.StageState(ctx, other, dirs, image()); err != nil {
				t.Fatalf("another create's state once the discard ended: %v", err)
			}
			if err = p.Prepare(ctx, other); err != nil {
				t.Fatalf("another create's checkout once the discard ended: %v", err)
			}
			if _, err = p.Bound(ctx, other); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A held session's branch is not another checkout's base branch, and its
// base branch is not another checkout's branch: a create that names either
// is refused before it writes a ref, and its discard leaves the held
// session's branch and base where they were. Sessions share a base branch,
// and the name is free once the session that held it is released.
func TestAHeldBranchIsNoOtherCheckoutsBase(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	p := New(dataDir, &fileDisks{}, "var/lib/state", "/var/lib/state")
	t.Cleanup(func() { _ = p.Close() })
	root, err := p.root(teamA)
	if err != nil {
		t.Fatal(err)
	}
	first := stagedBinding(t, dataDir, teamA, 1)
	first.Checkout.Branch = "develop"
	commit := first.Checkout.GetCommit()
	if err = p.Prepare(ctx, first); err != nil {
		t.Fatal(err)
	}
	held, err := p.Held(teamA, first.Run, first.Generation)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(held.CheckoutDisk)
	if err != nil {
		t.Fatal(err)
	}
	asItWas := func(when string) {
		t.Helper()
		if branch, base := branchAt(t, root, "develop"), branchAt(t, root, "main"); branch != commit || base != commit {
			t.Fatalf("%s the first session's branch is at %q and its base at %q, not %s", when, branch, base, commit)
		}
		if after, heldErr := p.Held(teamA, first.Run, first.Generation); heldErr != nil || after != held {
			t.Fatalf("%s the first session is held as %+v, %v; it was %+v", when, after, heldErr, held)
		}
		if now, readErr := os.ReadFile(held.CheckoutDisk); readErr != nil || !bytes.Equal(now, disk) {
			t.Fatalf("%s the first session's checkout disk changed: %v", when, readErr)
		}
		if _, boundErr := p.Bound(ctx, first); boundErr != nil {
			t.Fatalf("%s the first session: %v", when, boundErr)
		}
	}
	asItWas("once prepared")

	// Another repository's commit, whose base branch has the name of the
	// first session's branch.
	elsewhere := stagedCheckout(t, dataDir, teamA, "a commit of another repository\n")
	elsewhere.Branch, elsewhere.BaseBranch = "work-2", "develop"
	second := hostvm.Binding{Team: teamA, Run: "run-2", Generation: 1, Create: "create-2", Checkout: elsewhere}
	if err = p.Prepare(ctx, second); err == nil {
		t.Fatal("a checkout was made from a base branch that is the first session's branch")
	}
	asItWas("after a refused create from its branch")
	if err = p.Discard(ctx, second); err != nil {
		t.Fatal(err)
	}
	asItWas("after the discard of a refused create from its branch")

	// A create on the first session's base branch, at the same commit.
	onBase := &hostpb.CheckoutStage{
		PackDigest: first.Checkout.GetPackDigest(), Commit: commit, Branch: "main", BaseBranch: "trunk", Target: "/workspace", Uid: 1000, Gid: 1000,
	}
	third := hostvm.Binding{Team: teamA, Run: "run-3", Generation: 1, Create: "create-3", Checkout: onBase}
	if err = p.Prepare(ctx, third); err == nil {
		t.Fatal("a checkout was made on the first session's base branch")
	}
	if at := branchAt(t, root, "trunk"); at != "" {
		t.Fatalf("a refused create left its base branch at %s", at)
	}
	if err = p.Discard(ctx, third); err != nil {
		t.Fatal(err)
	}
	asItWas("after the discard of a refused create on its base branch")

	// A checkout's branch is not its own base branch.
	same := &hostpb.CheckoutStage{
		PackDigest: first.Checkout.GetPackDigest(), Commit: commit, Branch: "same", BaseBranch: "same", Target: "/workspace", Uid: 1000, Gid: 1000,
	}
	fourth := hostvm.Binding{Team: teamA, Run: "run-4", Generation: 1, Create: "create-4", Checkout: same}
	if err = p.Prepare(ctx, fourth); err == nil {
		t.Fatal("a checkout was made on its own base branch")
	}
	if at := branchAt(t, root, "same"); at != "" {
		t.Fatalf("a refused create left its branch at %s", at)
	}

	// Two sessions share a base branch, which moves on for the second.
	shared := stagedCheckout(t, dataDir, teamA, "a later commit of the base branch\n")
	shared.Branch = "work-5"
	fifth := hostvm.Binding{Team: teamA, Run: "run-5", Generation: 1, Create: "create-5", Checkout: shared}
	if err = p.Prepare(ctx, fifth); err != nil {
		t.Fatalf("a second session from the first one's base branch: %v", err)
	}
	if _, err = p.Bound(ctx, fifth); err != nil {
		t.Fatal(err)
	}
	if branch, base := branchAt(t, root, "develop"), branchAt(t, root, "main"); branch != commit || base != shared.GetCommit() {
		t.Fatalf("with a second session from its base the first one's branch is at %q and the base at %q", branch, base)
	}
	if _, err = p.Bound(ctx, first); err != nil {
		t.Fatal(err)
	}

	// Released, the first session's branch is a name like any other.
	if err = errors.Join(p.Mark(ctx, teamA, first.Run, first.Generation, markA), p.Drop(ctx, teamA, first.Run, first.Generation, markA)); err != nil {
		t.Fatal(err)
	}
	if err = p.Prepare(ctx, second); err != nil {
		t.Fatalf("a create from a base branch of the released session's name: %v", err)
	}
	if at := branchAt(t, root, "develop"); at != elsewhere.GetCommit() {
		t.Fatalf("the base branch of the create that followed is at %q, not %s", at, elsewhere.GetCommit())
	}

	// With the last checkout made from it gone, the name is a branch's
	// again, also once the machine has started again: the first session's
	// next create takes it, and that create's discard leaves no claim.
	if err = p.Discard(ctx, second); err != nil {
		t.Fatal(err)
	}
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	p = New(dataDir, &fileDisks{}, "var/lib/state", "/var/lib/state")
	t.Cleanup(func() { _ = p.Close() })
	again := first
	again.Generation, again.Create = 2, "create-6"
	if err = p.Prepare(ctx, again); err != nil {
		t.Fatalf("a create on a branch that was the base branch of a discarded checkout: %v", err)
	}
	if _, err = p.Bound(ctx, again); err != nil {
		t.Fatal(err)
	}
	if at := branchAt(t, root, "develop"); at != commit {
		t.Fatalf("the first session's branch is at %q, not %s", at, commit)
	}
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	p = New(dataDir, &fileDisks{}, "var/lib/state", "/var/lib/state")
	t.Cleanup(func() { _ = p.Close() })
	if err = p.Discard(ctx, again); err != nil {
		t.Fatalf("the discard of that create: %v", err)
	}
	if present(t, claimPath(root, again.Run)) || branchAt(t, root, "develop") != "" {
		t.Fatal("the discard left the session's claim or its branch")
	}
	// The base branch the remaining session was made from is kept.
	if at := branchAt(t, root, "main"); at == "" {
		t.Fatal("the discard took the base branch of a session that is still held")
	}
	if _, err = p.Bound(ctx, fifth); err != nil {
		t.Fatalf("the session that is still held: %v", err)
	}
	later := again
	later.Generation, later.Create = 3, "create-7"
	if err = p.Prepare(ctx, later); err != nil {
		t.Fatalf("the session's next generation after that discard: %v", err)
	}
}

// A released session leaves no name behind in its team's repository: a
// branch that nests with the one it had, above it or under it, is another
// session's to take once the machine has started again, and with every
// session gone the repository keeps no ref of any of them.
func TestAReleasedBranchLeavesNoNameBehind(t *testing.T) {
	for name, branches := range map[string][2]string{
		"then a branch under it": {"work", "work/session"},
		"then a branch above it": {"work/session", "work"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			dataDir := t.TempDir()
			open := func() *Provider {
				p := New(dataDir, &fileDisks{}, "var/lib/state", "/var/lib/state")
				t.Cleanup(func() { _ = p.Close() })
				return p
			}
			p := open()
			root, err := p.root(teamA)
			if err != nil {
				t.Fatal(err)
			}
			first := stagedBinding(t, dataDir, teamA, 1)
			first.Checkout.Branch = branches[0]
			if err = p.Prepare(ctx, first); err != nil {
				t.Fatal(err)
			}
			if err = p.Discard(ctx, first); err != nil {
				t.Fatal(err)
			}
			if err = p.Close(); err != nil {
				t.Fatal(err)
			}
			p = open()

			nested := stagedCheckout(t, dataDir, teamA, "of "+teamA.String()+"\n")
			nested.Branch = branches[1]
			second := hostvm.Binding{Team: teamA, Run: "run-2", Generation: 1, Create: "create-2", Checkout: nested}
			if err = p.Prepare(ctx, second); err != nil {
				t.Fatalf("a session on %q after the release of one on %q: %v", branches[1], branches[0], err)
			}
			if _, err = p.Bound(ctx, second); err != nil {
				t.Fatal(err)
			}
			if at := branchAt(t, root, branches[1]); at != nested.GetCommit() {
				t.Fatalf("the second session's branch is at %q, not %s", at, nested.GetCommit())
			}
			if err = p.Discard(ctx, second); err != nil {
				t.Fatal(err)
			}

			cmd := exec.CommandContext(ctx, "git", "--git-dir", repoPath(root, teamA.String()), "for-each-ref", "--format=%(refname)", "refs/heads", "refs/cloudfield/owned")
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
			refs, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			if len(bytes.TrimSpace(refs)) != 0 {
				t.Fatalf("with every session gone the repository keeps:\n%s", refs)
			}
		})
	}
}

func TestAClaimRequiresAValidCheckoutOrigin(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := New(dir, &fileDisks{}, "var/lib/state", "/var/lib/state")
	t.Cleanup(func() { _ = p.Close() })
	b := stagedBinding(t, dir, teamA, 1)
	b.Checkout.Origin = "-x"
	if err := p.Prepare(t.Context(), b); err == nil {
		t.Error("prepared a checkout with an invalid origin")
	}
	root, err := p.root(b.Team)
	if err != nil {
		t.Fatal(err)
	}
	if present(t, claimPath(root, b.Run)) {
		t.Error("kept a claim for the refused checkout")
	}
}
