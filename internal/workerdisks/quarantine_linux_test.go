package workerdisks

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
)

const (
	asideA = "held-" + markA
	asideB = "held-" + markB
)

// checkedOut gives b's session a checkout as the git engine keeps one
// under root: its folder with a disk and the link that keeps the disk's
// base, its record and its claim. base stands for the base in the image
// store.
func checkedOut(t *testing.T, root, base string, b hostvm.Binding) {
	t.Helper()
	checkout := checkoutPath(root, checkoutKey(b.Team, b.Run))
	for _, dir := range []string{checkout, filepath.Dir(claimPath(root, b.Run))} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	record, err := os.ReadFile(recordPath(root, b.Run))
	if err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string][]byte{
		filepath.Join(checkout, "disk.qcow2"): []byte("checkout"), checkout + ".json": []byte(`{"vm":true}`), claimPath(root, b.Run): record,
	} {
		if err = os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Link(base, filepath.Join(checkout, "disk.qcow2.base-1.base")); err != nil {
		t.Fatal(err)
	}
}

func there(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// sessionFiles is where run-1's disks are under root while they are
// live, and asideFiles where a quarantine puts them.
func sessionFiles(root string, b hostvm.Binding) []string {
	checkout := checkoutPath(root, checkoutKey(b.Team, b.Run))
	return []string{
		recordPath(root, b.Run), checkout + ".json", filepath.Join(checkout, "disk.qcow2"),
		filepath.Join(statePath(root, b.Run, b.Generation), stateDisk), claimPath(root, b.Run),
	}
}

func asideFiles(root, id string) []string {
	dst := filepath.Join(filepath.Dir(root), "quarantine", id, folder)
	return []string{
		filepath.Join(dst, "binding.json"), filepath.Join(dst, "checkout.json"), filepath.Join(dst, "checkout", "disk.qcow2"),
		filepath.Join(dst, "checkout", "disk.qcow2.base-1.base"), filepath.Join(dst, "state", stateDisk), filepath.Join(dst, "claim.json"),
		filepath.Join(dst, "aside.json"),
	}
}

// A quarantine moves every disk of exactly that create out of where a
// VM's disks are looked for and deletes none: the checkout's disk still
// keeps its base from the image store's sweep, and another team's
// session of the same name is as it was. Asked again, and after a later
// generation was bound in its place, it touches nothing.
func TestQuarantineMovesTheDisksOfOneCreateAndDeletesNone(t *testing.T) {
	p := New(t.TempDir(), nil, "var/lib/state", "/var/lib/state")
	ctx := t.Context()
	base := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(base, []byte("base"), 0o600); err != nil {
		t.Fatal(err)
	}
	// With nothing that says the session has disks, none are said to be
	// aside.
	if err := p.Quarantine(ctx, teamA, "run-1", 1, "create-1", asideA); err == nil {
		t.Fatal("a session with no binding and no claim was answered as put aside")
	}
	a, b := bindingOf(teamA, 1), bindingOf(teamB, 1)
	rootA, rootB := bind(t, p, a), bind(t, p, b)
	if there(t, filepath.Join(filepath.Dir(rootA), "quarantine")) {
		t.Fatal("a quarantine with nothing to hold left a folder")
	}
	checkedOut(t, rootA, base, a)
	checkedOut(t, rootB, base, b)

	for _, refused := range []struct {
		name       string
		generation int64
		create, id string
	}{
		{"another generation", 2, "create-1", asideA},
		{"another create", 1, "create-2", asideA},
		{"a name that is no quarantine's", 1, "create-1", "../" + asideA},
		{"a name with a path in it", 1, "create-1", asideA + "/x"},
	} {
		if err := p.Quarantine(ctx, teamA, "run-1", refused.generation, refused.create, refused.id); err == nil {
			t.Errorf("%s: the disks were put aside", refused.name)
		}
	}
	for _, path := range append(sessionFiles(rootA, a), sessionFiles(rootB, b)...) {
		if !there(t, path) {
			t.Fatalf("after every refusal %s is gone", path)
		}
	}
	if there(t, filepath.Join(filepath.Dir(rootA), "quarantine")) {
		t.Fatal("a refused quarantine left a folder")
	}

	for range 2 {
		if err := p.Quarantine(ctx, teamA, "run-1", 1, "create-1", asideA); err != nil {
			t.Fatal(err)
		}
		for _, path := range sessionFiles(rootA, a) {
			if there(t, path) {
				t.Errorf("%s is still where a VM's disks are looked for", path)
			}
		}
		for _, path := range asideFiles(rootA, asideA) {
			if !there(t, path) {
				t.Errorf("%s is not in the quarantine", path)
			}
		}
	}
	// The base has its own name, the link in team B's checkout and the
	// one in the quarantine: the sweep reads it as linked.
	if linked, err := os.Stat(base); err != nil {
		t.Fatal(err)
	} else if !os.SameFile(linked, mustStat(t, filepath.Join(filepath.Dir(rootA), "quarantine", asideA, folder, "checkout", "disk.qcow2.base-1.base"))) {
		t.Error("the quarantined checkout no longer links its disk's base")
	}
	for _, path := range sessionFiles(rootB, b) {
		if !there(t, path) {
			t.Errorf("team B's %s is gone", path)
		}
	}
	if claims, err := p.Claims(); err != nil || len(claims) != 1 || claims[0].Team != teamB {
		t.Errorf("the disks this machine counts after the quarantine: %+v, %v", claims, err)
	}
	if _, _, err := p.load(teamA, "run-1"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a create still finds the quarantined disks: %v", err)
	}

	// A later generation of the session is not the quarantine's.
	later := bindingOf(teamA, 2)
	bind(t, p, later)
	checkedOut(t, rootA, base, later)
	if err := p.Quarantine(ctx, teamA, "run-1", 1, "create-1", asideA); err != nil {
		t.Fatalf("the quarantine again, with a later generation bound: %v", err)
	}
	if err := p.Quarantine(ctx, teamA, "run-1", 1, "create-1", asideB); err == nil {
		t.Error("a later generation's disks were put aside for the earlier one")
	}
	for _, path := range sessionFiles(rootA, later) {
		if !there(t, path) {
			t.Errorf("the later generation's %s is gone", path)
		}
	}
}

func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// A quarantine that stopped part way goes on from what is left, also in
// a provider started anew, and takes no other create's disks under its
// name. Disks tied to a removal, and a checkout nothing says the owner
// of, are left.
func TestQuarantineGoesOnFromWhatAStopLeftAndTakesNoOtherDisks(t *testing.T) {
	dir := t.TempDir()
	p := New(dir, nil, "var/lib/state", "/var/lib/state")
	ctx := t.Context()
	base := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(base, []byte("base"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := bindingOf(teamA, 1)
	root := bind(t, p, a)
	checkedOut(t, root, base, a)

	if err := p.Mark(ctx, teamA, "run-1", 1, markA); err != nil {
		t.Fatal(err)
	}
	if err := p.Quarantine(ctx, teamA, "run-1", 1, "create-1", asideA); err == nil {
		t.Fatal("disks tied to a removal were put aside")
	}
	if err := os.Remove(tiePath(root, "run-1")); err != nil {
		t.Fatal(err)
	}

	// A stop after the binding moved: the folder says whose the rest is.
	dst := filepath.Join(filepath.Dir(root), "quarantine", asideA, folder)
	if err := os.MkdirAll(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	began := []byte(`{"team":"taaaaaaaaaaaa","run":"run-1","generation":1,"create":"create-1","parts":["binding.json","checkout.json","checkout","state","claim.json"],"done":false}`)
	if err := os.WriteFile(filepath.Join(dst, "aside.json"), began, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(recordPath(root, "run-1"), filepath.Join(dst, "binding.json")); err != nil {
		t.Fatal(err)
	}
	if err := p.Quarantine(ctx, teamA, "run-1", 2, "create-1", asideA); err == nil {
		t.Error("a quarantine was carried on for another generation")
	}
	p = New(dir, nil, "var/lib/state", "/var/lib/state")
	if err := p.Quarantine(ctx, teamA, "run-1", 1, "create-1", asideA); err != nil {
		t.Fatalf("the quarantine again after a stop: %v", err)
	}
	for _, path := range sessionFiles(root, a) {
		if there(t, path) {
			t.Errorf("%s is still where a VM's disks are looked for", path)
		}
	}
	for _, path := range asideFiles(root, asideA) {
		if !there(t, path) {
			t.Errorf("%s is not in the quarantine", path)
		}
	}

	// A checkout with no binding and no claim is nobody's to put aside.
	b := bindingOf(teamB, 1)
	rootB := bind(t, p, b)
	checkedOut(t, rootB, base, b)
	for _, path := range []string{recordPath(rootB, "run-1"), claimPath(rootB, "run-1")} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Quarantine(ctx, teamB, "run-1", 1, "create-1", asideB); err == nil {
		t.Error("a checkout nothing says the owner of was put aside")
	}
	if !there(t, filepath.Join(checkoutPath(rootB, checkoutKey(teamB, "run-1")), "disk.qcow2")) || there(t, filepath.Join(filepath.Dir(rootB), "quarantine")) {
		t.Error("a refused quarantine moved the checkout or left a folder")
	}
}

// A part that is lost between a quarantine's start and its repeat, and a
// part that lies behind a link, stop the quarantine: it is not said to be
// done, and nothing is moved through the link.
func TestQuarantineStopsAtALostPartAndAtALink(t *testing.T) {
	ctx := t.Context()
	base := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(base, []byte("base"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := bindingOf(teamA, 1)

	dir := t.TempDir()
	p := New(dir, nil, "var/lib/state", "/var/lib/state")
	root := bind(t, p, a)
	checkedOut(t, root, base, a)
	dst := filepath.Join(filepath.Dir(root), "quarantine", asideA, folder)
	if err := os.MkdirAll(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	began := []byte(`{"team":"taaaaaaaaaaaa","run":"run-1","generation":1,"create":"create-1","parts":["binding.json","checkout.json","checkout","state","claim.json"],"done":false}`)
	if err := os.WriteFile(filepath.Join(dst, "aside.json"), began, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(statePath(root, "run-1", 1)); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []*Provider{p, New(dir, nil, "var/lib/state", "/var/lib/state")} {
		if err := provider.Quarantine(ctx, teamA, "run-1", 1, "create-1", asideA); err == nil {
			t.Fatal("a quarantine with a part lost was answered as done")
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dst, "aside.json")); err != nil || bytes.Contains(raw, []byte(`"done":true`)) {
		t.Errorf("after a lost part the folder says %s, %v", raw, err)
	}

	p = New(t.TempDir(), nil, "var/lib/state", "/var/lib/state")
	root = bind(t, p, a)
	checkedOut(t, root, base, a)
	states, elsewhere := filepath.Dir(statePath(root, "run-1", 1)), filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(states, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, states); err != nil {
		t.Fatal(err)
	}
	if err := p.Quarantine(ctx, teamA, "run-1", 1, "create-1", asideA); err == nil {
		t.Fatal("disks behind a link were put aside")
	}
	if !there(t, filepath.Join(elsewhere, "1", stateDisk)) || !there(t, recordPath(root, "run-1")) || there(t, filepath.Join(filepath.Dir(root), "quarantine")) {
		t.Error("a quarantine refused for a link moved a part or left a folder")
	}
}
