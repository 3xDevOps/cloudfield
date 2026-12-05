//go:build kvm

package gitengine

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/gitview"
)

func init() {
	if len(os.Args) > 1 && os.Args[1] == gitview.Command {
		os.Exit(gitview.Main(os.Args[2:]))
	}
}

// viewCheckout is a session checkout of an engine that runs git in views
// when view is set, and a made-up file outside it holding a unique marker.
func viewCheckout(t *testing.T, view bool) (e *Engine, checkout, outside string, marker []byte) {
	t.Helper()
	dir := t.TempDir()
	e, err := New(Config{ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts"), GitView: view})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = e.Close() })
	seedEvidenceWorkspace(t, e, "ws-view")
	if checkout, _, err = e.CreateRunCheckout(t.Context(), "ws-view", "run-view", "main", "view", ""); err != nil {
		t.Fatal(err)
	}
	marker = []byte("made-up-outside-" + rand.Text() + "\n")
	outside = filepath.Join(t.TempDir(), "outside.txt")
	if err = os.WriteFile(outside, marker, 0o600); err != nil {
		t.Fatal(err)
	}
	return e, checkout, outside, marker
}

func TestKVMGitViewKeepsStagingInsideTheCheckout(t *testing.T) {
	e, checkout, outside, marker := viewCheckout(t, true)
	file, link := filepath.Join(checkout, "a.txt"), filepath.Join(checkout, "b.txt")
	if err := os.WriteFile(file, []byte("inside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var swaps sync.WaitGroup
	// A new file each round, so the stat cache never lets staging skip it,
	// as long as the marker, as staging reads the size it found.
	swaps.Go(func() {
		fresh := filepath.Join(t.TempDir(), "fresh.tmp")
		for n := 0; ; n++ {
			select {
			case <-stop:
				return
			default:
			}
			_ = unix.Renameat2(unix.AT_FDCWD, file, unix.AT_FDCWD, link, unix.RENAME_EXCHANGE)
			_ = unix.Renameat2(unix.AT_FDCWD, file, unix.AT_FDCWD, link, unix.RENAME_EXCHANGE)
			if os.WriteFile(fresh, []byte(fmt.Sprintf("%0*d\n", len(marker)-1, n)), 0o644) == nil {
				_ = os.Rename(fresh, file)
			}
		}
	})
	staged := 0
	var failed error
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		if _, err := e.writeSnapshotTreeLocked(t.Context(), "run-view", checkout); err == nil {
			staged++
		} else {
			failed = err
		}
	}
	close(stop)
	swaps.Wait()
	store, err := e.snapshotStorePath("run-view")
	if err != nil {
		t.Fatal(err)
	}
	objects, err := exec.Command("git", "--git-dir", store, "cat-file", "--batch-all-objects", "--batch").Output()
	if err != nil {
		t.Fatalf("read the store's objects: %v", err)
	}
	if bytes.Contains(objects, marker) {
		t.Fatal("a snapshot stored the outside file's content")
	}
	if staged == 0 {
		t.Fatalf("no snapshot succeeded: %v", failed)
	}
	t.Logf("%d snapshots; the last failure: %v", staged, failed)
}

func TestKVMGitViewReadsObjectsOnlyFromTheCheckout(t *testing.T) {
	for _, view := range []bool{false, true} {
		t.Run(map[bool]string{false: "without a view", true: "in a view"}[view], func(t *testing.T) {
			e, checkout, outside, marker := viewCheckout(t, view)
			repo := filepath.Join(filepath.Dir(outside), "repo")
			if out, err := exec.Command("git", "init", "-q", "--bare", repo).CombinedOutput(); err != nil {
				t.Fatalf("git init: %v: %s", err, out)
			}
			hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", outside)
			out, err := hash.Output()
			if err != nil {
				t.Fatalf("git hash-object: %v", err)
			}
			id := strings.TrimSpace(string(out))
			folder := filepath.Join(checkout, ".git", "objects", id[:2])
			if err = os.MkdirAll(folder, 0o755); err != nil {
				t.Fatal(err)
			}
			if err = os.Symlink(filepath.Join(repo, "objects", id[:2], id[2:]), filepath.Join(folder, id[2:])); err != nil {
				t.Fatal(err)
			}
			got, err := e.gitCheckout(t.Context(), "run-view", checkout, "cat-file", "blob", id)
			switch {
			case !view && (err != nil || got+"\n" != string(marker)):
				t.Fatalf("without a view the linked object did not read: %q, %v", got, err)
			case view && err == nil:
				t.Fatalf("in a view the linked object read: %q", got)
			}
			t.Logf("cat-file: %v", err)
		})
	}
}
