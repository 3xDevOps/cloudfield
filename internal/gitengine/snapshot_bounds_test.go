package gitengine

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
)

// boundsEngine is a minimal engine over a temp data directory for the
// snapshot-bound checks, which shell out to the real git CLI.
func boundsEngine(t *testing.T) *Engine {
	t.Helper()
	dir := t.TempDir()
	e, err := New(Config{ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e
}

// mktree builds one Git tree object in store from a mktree spec.
func mktree(t *testing.T, store, spec string) string {
	t.Helper()
	cmd := exec.Command("git", "-C", store, "mktree")
	cmd.Stdin = strings.NewReader(spec)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git mktree: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// hashBlob writes one blob into store and returns its id.
func hashBlob(t *testing.T, store string, data []byte) string {
	t.Helper()
	cmd := exec.Command("git", "-C", store, "hash-object", "-w", "--stdin")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git hash-object: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestCheckTreeBoundsStopsTreeBomb builds a tree whose recursive expansion is
// enormous from a handful of objects and checks that checkTreeBounds refuses
// it quickly. The empty-folder case has no blob to list, so only the -t that
// prints every descended subtree keeps its listing growing past the bound.
func TestCheckTreeBoundsStopsTreeBomb(t *testing.T) {
	for _, leafKind := range []string{"blob", "tree"} {
		t.Run(leafKind+" leaves", func(t *testing.T) {
			e := boundsEngine(t)
			store := t.TempDir()
			if _, err := e.git(t.Context(), "", "init", "--bare", "--quiet", store); err != nil {
				t.Fatalf("init store: %v", err)
			}
			mode := map[string]string{"blob": "100644", "tree": "040000"}
			fanOut := func(child, kind string) string {
				var spec strings.Builder
				for i := 0; i < 100; i++ {
					fmt.Fprintf(&spec, "%s %s %s\td%03d\n", mode[kind], kind, child, i)
				}
				return mktree(t, store, spec.String())
			}
			var leaf string
			if leafKind == "blob" {
				leaf = hashBlob(t, store, []byte("x"))
			} else {
				leaf = mktree(t, store, "") // the empty tree
			}
			tree := fanOut(leaf, leafKind)
			for i := 0; i < 4; i++ { // depth 5: 100^5 = 1e10 paths from a few objects
				tree = fanOut(tree, "tree")
			}

			// A small limit keeps the test cheap: git is cancelled as soon as
			// its listing passes the bound, a couple of MiB in.
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			start := time.Now()
			err := e.checkTreeBounds(ctx, store, heldContent{repo: store}, tree, 1<<20, ErrSnapshotStorageLimit)
			elapsed := time.Since(start)
			if !errors.Is(err, ErrSnapshotStorageLimit) {
				t.Fatalf("checkTreeBounds = %v, want ErrSnapshotStorageLimit", err)
			}
			if elapsed > 15*time.Second {
				t.Fatalf("checkTreeBounds took %s; the tree bomb was not cut short", elapsed)
			}
		})
	}
}

// TestCheckTreeBoundsRefusesOversizeContent rejects a tree whose blobs the
// workspace repository lacks past the limit, and accepts the same tree once
// that repository holds them.
func TestCheckTreeBoundsRefusesOversizeContent(t *testing.T) {
	e := boundsEngine(t)
	store, empty := t.TempDir(), t.TempDir()
	for _, dir := range []string{store, empty} {
		if _, err := e.git(t.Context(), "", "init", "--bare", "--quiet", dir); err != nil {
			t.Fatalf("init: %v", err)
		}
	}
	big := hashBlob(t, store, bytes.Repeat([]byte("A"), 3<<20))
	tree := mktree(t, store, fmt.Sprintf("100644 blob %s\tbig\n", big))

	if err := e.checkTreeBounds(t.Context(), store, heldContent{repo: empty}, tree, 2<<20, ErrSnapshotStorageLimit); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("checkTreeBounds over the limit = %v, want ErrSnapshotStorageLimit", err)
	}
	if err := e.checkTreeBounds(t.Context(), store, heldContent{repo: empty}, tree, 8<<20, ErrSnapshotStorageLimit); err != nil {
		t.Fatalf("checkTreeBounds within the limit = %v, want nil", err)
	}
	if err := e.checkTreeBounds(t.Context(), store, heldContent{repo: store}, tree, 2<<20, ErrSnapshotStorageLimit); err != nil {
		t.Fatalf("checkTreeBounds of held content = %v, want nil", err)
	}
}

// TestCheckTreeBoundsCountsABlobOnce lists one blob at many paths: content
// the workspace repository lacks counts once, while with no repository, as
// for a VM, every path counts.
func TestCheckTreeBoundsCountsABlobOnce(t *testing.T) {
	e := boundsEngine(t)
	store, empty := t.TempDir(), t.TempDir()
	for _, dir := range []string{store, empty} {
		if _, err := e.git(t.Context(), "", "init", "--bare", "--quiet", dir); err != nil {
			t.Fatalf("init: %v", err)
		}
	}
	blob := hashBlob(t, store, bytes.Repeat([]byte("A"), 1<<20))
	var spec strings.Builder
	for i := range 5 {
		fmt.Fprintf(&spec, "100644 blob %s\tcopy-%d\n", blob, i)
	}
	tree := mktree(t, store, spec.String())
	if err := e.checkTreeBounds(t.Context(), store, heldContent{repo: empty}, tree, 3<<20, ErrSnapshotStorageLimit); err != nil {
		t.Fatalf("checkTreeBounds of one new blob at five paths = %v, want nil", err)
	}
	if err := e.checkTreeBounds(t.Context(), store, heldContent{}, tree, 3<<20, ErrSnapshotStorageLimit); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("checkTreeBounds counting every path = %v, want ErrSnapshotStorageLimit", err)
	}
}

// TestTreeBoundsLeaveFreeDiskToStaging lists a tree whose one blob, by its
// header, is larger than the free disk. The check the server runs on a VM's
// tree passes it, as on main; only a check of a tree just staged refuses.
func TestTreeBoundsLeaveFreeDiskToStaging(t *testing.T) {
	e := boundsEngine(t)
	store := t.TempDir()
	if _, err := e.git(t.Context(), "", "init", "--bare", "--quiet", store); err != nil {
		t.Fatalf("init: %v", err)
	}
	free, err := disk.Free(store)
	if err != nil {
		t.Fatal(err)
	}
	// A loose object whose header claims more bytes than it holds: git
	// lists a blob's size from its header alone.
	object := fmt.Appendf(nil, "blob %d\x00x", free+(1<<30))
	id := fmt.Sprintf("%x", sha1.Sum(object))
	var packed bytes.Buffer
	writer := zlib.NewWriter(&packed)
	_, _ = writer.Write(object)
	_ = writer.Close()
	if err = os.MkdirAll(filepath.Join(store, "objects", id[:2]), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(store, "objects", id[:2], id[2:]), packed.Bytes(), 0o444); err != nil {
		t.Fatal(err)
	}
	tree := mktree(t, store, fmt.Sprintf("100644 blob %s\tbig\n", id))
	if err = e.checkTreeBounds(t.Context(), store, heldContent{}, tree, 1<<62, ErrSnapshotStorageLimit); err != nil {
		t.Fatalf("checkTreeBounds of a tree larger than the free disk = %v, want nil", err)
	}
	if err = e.checkStagedTree(t.Context(), store, heldContent{}, tree, 1<<62, ErrSnapshotStorageLimit); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("checkStagedTree of a tree larger than the free disk = %v, want ErrSnapshotStorageLimit", err)
	}
}

// TestReserveVMReceiveSharesHeadroom proves concurrent receives of VM objects
// share the free-disk headroom: a first receive that claims nearly the whole
// disk leaves the next below the floor, where two independent disk.Free checks
// would each have proceeded.
func TestReserveVMReceiveSharesHeadroom(t *testing.T) {
	e := boundsEngine(t)
	dir := t.TempDir()
	grant, err := e.reserveVMReceive(dir, 1<<62)
	if err != nil {
		t.Fatalf("first reserve: %v", err)
	}
	if grant <= 0 {
		t.Fatalf("first grant = %d, want > 0", grant)
	}
	if _, err := e.reserveVMReceive(dir, 1<<20); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("second reserve while the first holds the headroom = %v, want ErrSnapshotStorageLimit", err)
	}
	if err := e.checkVMReceiveSpace(dir); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("checkVMReceiveSpace while reserved = %v, want ErrSnapshotStorageLimit", err)
	}
	e.releaseVMReceive(grant)
	if _, err := e.reserveVMReceive(dir, 1<<20); err != nil {
		t.Fatalf("reserve after release: %v", err)
	}
}
