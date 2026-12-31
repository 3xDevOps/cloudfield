package gitengine

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// boundsEngine is a minimal engine over a temp data directory for the
// snapshot-bound checks, which shell out to the real git CLI.
func boundsEngine(t *testing.T) *Engine {
	t.Helper()
	dir := t.TempDir()
	e, err := newConfiguredEngine(Config{ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts")})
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
			err := e.checkTreeBounds(ctx, store, nil, heldContent{repo: store}, tree, 1<<20, ErrSnapshotStorageLimit)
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

	if err := e.checkTreeBounds(t.Context(), store, nil, heldContent{repo: empty}, tree, 2<<20, ErrSnapshotStorageLimit); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("checkTreeBounds over the limit = %v, want ErrSnapshotStorageLimit", err)
	}
	if err := e.checkTreeBounds(t.Context(), store, nil, heldContent{repo: empty}, tree, 8<<20, ErrSnapshotStorageLimit); err != nil {
		t.Fatalf("checkTreeBounds within the limit = %v, want nil", err)
	}
	if err := e.checkTreeBounds(t.Context(), store, nil, heldContent{repo: store}, tree, 2<<20, ErrSnapshotStorageLimit); err != nil {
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
	if err := e.checkTreeBounds(t.Context(), store, nil, heldContent{repo: empty}, tree, 3<<20, ErrSnapshotStorageLimit); err != nil {
		t.Fatalf("checkTreeBounds of one new blob at five paths = %v, want nil", err)
	}
	if err := e.checkTreeBounds(t.Context(), store, nil, heldContent{}, tree, 3<<20, ErrSnapshotStorageLimit); !errors.Is(err, ErrSnapshotStorageLimit) {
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
	tree := mktree(t, store, fmt.Sprintf("100644 blob %s\tbig\n", claimedBlob(t, store, free+(1<<30))))
	if err = e.checkTreeBounds(t.Context(), store, nil, heldContent{}, tree, 1<<62, ErrSnapshotStorageLimit); err != nil {
		t.Fatalf("checkTreeBounds of a tree larger than the free disk = %v, want nil", err)
	}
	if err = e.checkStagedTree(t.Context(), store, store, heldContent{}, tree, 1<<62, ErrSnapshotStorageLimit, true, 0); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("checkStagedTree of a tree larger than the free disk = %v, want ErrSnapshotStorageLimit", err)
	}
}

// claimedBlob writes into store a loose object whose header claims size
// bytes while it holds one: git lists a blob's size from its header alone.
func claimedBlob(t *testing.T, store string, size uint64) string {
	t.Helper()
	object := fmt.Appendf(nil, "blob %d\x00x", size)
	id := fmt.Sprintf("%x", sha1.Sum(object))
	var packed bytes.Buffer
	writer := zlib.NewWriter(&packed)
	_, _ = writer.Write(object)
	_ = writer.Close()
	if err := os.MkdirAll(filepath.Join(store, "objects", id[:2]), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "objects", id[:2], id[2:]), packed.Bytes(), 0o444); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestStagedTreeMeasuresTheCheckoutsFreeDisk stages into /dev/shm a tree
// larger than /dev/shm's free space but not the checkout's. As on main, only
// the checkout's free disk is compared.
func TestStagedTreeMeasuresTheCheckoutsFreeDisk(t *testing.T) {
	e := boundsEngine(t)
	store, err := os.MkdirTemp("/dev/shm", "bounds-")
	if err != nil {
		t.Skipf("no /dev/shm: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(store) })
	checkout := t.TempDir()
	staged, err := disk.Free(store)
	if err != nil {
		t.Fatal(err)
	}
	free, err := disk.Free(checkout)
	if err != nil {
		t.Fatal(err)
	}
	if staged+(1<<20) >= free {
		t.Skipf("/dev/shm has %d bytes free, not less than the checkout's %d", staged, free)
	}
	if _, err = e.git(t.Context(), "", "init", "--bare", "--quiet", store); err != nil {
		t.Fatalf("init: %v", err)
	}
	tree := mktree(t, store, fmt.Sprintf("100644 blob %s\tbig\n", claimedBlob(t, store, staged+(1<<20))))
	if err = e.checkStagedTree(t.Context(), checkout, store, heldContent{}, tree, 1<<62, ErrSnapshotStorageLimit, true, 0); err != nil {
		t.Fatalf("checkStagedTree of a tree the checkout's disk holds = %v, want nil", err)
	}
}

// TestStagedTreeCountsRegularFilesOnly stages a regular file of exactly the
// limit and a symlink. As on main, the symlink's target is not counted, so
// the tree passes; the server's check of a VM's tree counts it, as on main.
func TestStagedTreeCountsRegularFilesOnly(t *testing.T) {
	e := boundsEngine(t)
	store := t.TempDir()
	if _, err := e.git(t.Context(), "", "init", "--bare", "--quiet", store); err != nil {
		t.Fatalf("init: %v", err)
	}
	file := hashBlob(t, store, make([]byte, 1<<20))
	link := hashBlob(t, store, []byte("file.bin"))
	tree := mktree(t, store, fmt.Sprintf("100644 blob %s\tfile.bin\n120000 blob %s\tlink\n", file, link))
	if err := e.checkStagedTree(t.Context(), store, store, heldContent{}, tree, 1<<20, ErrSnapshotStorageLimit, true, 0); err != nil {
		t.Fatalf("checkStagedTree of a 1 MiB file and a link at a 1 MiB limit = %v, want nil", err)
	}
	if err := e.checkTreeBounds(t.Context(), store, nil, heldContent{}, tree, 1<<20, ErrSnapshotStorageLimit); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("checkTreeBounds of a 1 MiB file and a link at a 1 MiB limit = %v, want ErrSnapshotStorageLimit", err)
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
	e.releaseVMReceive(grant)
	if _, err := e.reserveVMReceive(dir, 1<<20); err != nil {
		t.Fatalf("reserve after release: %v", err)
	}
}

// writeIndexV2 replaces dir/.git/index with a version 2 index holding one
// entry per name. Git refuses such names when it writes an index itself.
func writeIndexV2(t *testing.T, dir string, names ...string) {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("DIRC")
	_ = binary.Write(&buf, binary.BigEndian, [2]uint32{2, uint32(len(names))})
	blob, err := hex.DecodeString("e69de29bb2d1d6434b8b29ae775ad8c2e48c5391")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		start := buf.Len()
		_ = binary.Write(&buf, binary.BigEndian, [10]uint32{6: 0o100644})
		buf.Write(blob)
		_ = binary.Write(&buf, binary.BigEndian, uint16(len(name)))
		buf.WriteString(name)
		buf.Write(make([]byte, 8-(buf.Len()-start)%8))
	}
	sum := sha1.Sum(buf.Bytes())
	buf.Write(sum[:])
	if err := os.WriteFile(filepath.Join(dir, ".git", "index"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// captureBoundsModes runs the capture preflight of run both ways it lists
// paths: from the checkout's own listing, and from the staging index.
func captureBoundsModes(t *testing.T, e *Engine, run domain.RunID, checkout string) map[string]error {
	t.Helper()
	held, err := e.heldRepo(run)
	if err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	index, err := e.scratchIndex(t.Context(), store, checkout, run)
	if err != nil {
		t.Fatal(err)
	}
	_, listingErr := e.checkCaptureBounds(t.Context(), run, checkout, "", heldContent{}, MaxSnapshotInputBytes, ErrSnapshotStorageLimit, false)
	_, indexErr := e.checkCaptureBounds(t.Context(), run, checkout, index, held, MaxSnapshotInputBytes, ErrSnapshotStorageLimit, false)
	return map[string]error{"listing": listingErr, "staging index": indexErr}
}

func TestCaptureRefusesAPathWithParentSegments(t *testing.T) {
	cases := []struct {
		name  string
		path  string
		files []string
	}{
		{"leaving the checkout, file missing", "x/../../outside/outside.txt", nil},
		{"leaving the checkout, file present", "x/../../outside/outside.txt", []string{"../outside/outside.txt"}},
		{"inside the checkout", "dir/../file.txt", []string{"dir/kept.txt", "file.txt"}},
		{"the checkout itself", ".", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newUnitEngine(t)
			seedEvidenceWorkspace(t, e, "ws-staged-path")
			checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-staged-path", "run-staged-path", "main", "capture", "")
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range tc.files {
				writeTestFile(t, filepath.Join(checkout, name))
			}
			writeIndexV2(t, checkout, tc.path)
			want := fmt.Sprintf("gitengine: Git returned an invalid staged path %q", tc.path)
			for mode, err := range captureBoundsModes(t, e, "run-staged-path", checkout) {
				if err == nil || err.Error() != want {
					t.Errorf("%s: capture bounds = %v, want %s", mode, err, want)
				}
			}
		})
	}
}

func TestCaptureSkipsAPathUnderALinkedDirectory(t *testing.T) {
	type linkedCase struct {
		path, link string
		fileExists bool
	}
	var cases []linkedCase
	for _, path := range []string{"dir/f", "dir/f/x"} {
		for _, link := range []string{"../outside", "absolute"} {
			for _, fileExists := range []bool{false, true} {
				cases = append(cases, linkedCase{path, link, fileExists})
			}
		}
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s, link %s, f exists %v", tc.path, tc.link, tc.fileExists), func(t *testing.T) {
			e := newUnitEngine(t)
			seedEvidenceWorkspace(t, e, "ws-linked-dir")
			checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-linked-dir", "run-linked-dir", "main", "capture", "")
			if err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(filepath.Dir(checkout), "outside")
			if err = os.MkdirAll(outside, 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.fileExists {
				writeTestFile(t, filepath.Join(outside, "f"))
			}
			target := tc.link
			if target == "absolute" {
				target = outside
			}
			if err = os.Symlink(target, filepath.Join(checkout, "dir")); err != nil {
				t.Fatal(err)
			}
			writeIndexV2(t, checkout, tc.path)
			for mode, err := range captureBoundsModes(t, e, "run-linked-dir", checkout) {
				if err != nil {
					t.Errorf("%s: capture bounds = %v, want the path skipped", mode, err)
				}
			}
		})
	}
}

func writeTestFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotClearsInterruptedObjectsBeforeBounds(t *testing.T) {
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, "ws-temp")
	const run = "run-temp"
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-temp", run, "main", "capture", "")
	if err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.initSnapshotStore(t.Context(), run, checkout, store); err != nil {
		t.Fatal(err)
	}
	objects := filepath.Join(store, "objects")
	for _, name := range []string{"ab/tmp_obj_123456", "pack/tmp_pack_123456", "pack/keep.pack", "ab/keep"} {
		writeTestFile(t, filepath.Join(objects, name))
	}
	writeTestFile(t, filepath.Join(checkout, "new"))
	gitOutput(t, checkout, "add", "new")
	_, _, _, err = e.stageSnapshotTreeLocked(t.Context(), run, checkout, 0, ErrSnapshotStorageLimit)
	if !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("expected storage refusal, got %v", err)
	}
	for _, name := range []string{"ab/tmp_obj_123456", "pack/tmp_pack_123456"} {
		if _, err = os.Stat(filepath.Join(objects, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s remains: %v", name, err)
		}
	}
	for _, name := range []string{"ab/keep", "pack/keep.pack"} {
		if _, err = os.Stat(filepath.Join(objects, name)); err != nil {
			t.Error(err)
		}
	}
}
