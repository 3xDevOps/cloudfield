package workerdisks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

// cutImage is an image whose transfer stops part of the way: its first
// read says the transfer has begun, and it has no byte to give until halt,
// after which it fails.
type cutImage struct {
	begun, stop chan struct{}
	first, last sync.Once
}

func newCutImage() *cutImage {
	return &cutImage{begun: make(chan struct{}), stop: make(chan struct{})}
}

func (c *cutImage) Read([]byte) (int, error) {
	c.first.Do(func() { close(c.begun) })
	<-c.stop
	return 0, errors.New("the transfer stopped")
}

func (c *cutImage) halt() { c.last.Do(func() { close(c.stop) }) }

func (c *cutImage) image() Image {
	return Image{Data: c, Size: 1 << 20, Digest: sha256.Sum256([]byte("never sent"))}
}

func bytesImage(data []byte) Image {
	return Image{Data: bytes.NewReader(data), Size: int64(len(data)), Digest: sha256.Sum256(data)}
}

// filesIn is the path of each entry of dir that is no directory.
func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	var paths []string
	for _, entry := range entries {
		if !entry.IsDir() {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	return paths
}

// holdIndexPack puts a git first on PATH that is the machine's own, but
// for index-pack: that one makes the file reached and then waits for as
// long as the file hold is there.
func holdIndexPack(t *testing.T) (reached, hold string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	reached, hold = filepath.Join(dir, "reached"), filepath.Join(dir, "hold")
	script := "#!/bin/sh\n" +
		"for arg in \"$@\"; do\n" +
		"\tif [ \"$arg\" = index-pack ]; then\n" +
		"\t\t: > '" + reached + "'\n" +
		"\t\twhile [ -e '" + hold + "' ]; do sleep 0.05; done\n" +
		"\tfi\n" +
		"done\n" +
		"exec '" + git + "' \"$@\"\n"
	bin := filepath.Join(dir, "bin")
	if err = os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return reached, hold
}

// A machine that stops while it stages a checkout keeps the image it had
// received and its own copy of the pack. Once it has started again, the
// discard of that create leaves neither, and leaves what another session
// is being sent as it is.
func TestADiscardLeavesNothingOfAStagingAStopCutShort(t *testing.T) {
	dataDir := t.TempDir()
	stopped := New(dataDir, &fileDisks{}, "var/lib/state", "/var/lib/state")
	t.Cleanup(func() { _ = stopped.Close() })
	p := New(dataDir, &fileDisks{}, "var/lib/state", "/var/lib/state")
	t.Cleanup(func() { _ = p.Close() })
	b := stagedBinding(t, dataDir, teamA, 2)
	root, err := stopped.root(teamA)
	if err != nil {
		t.Fatal(err)
	}
	received, repos := filepath.Join(root, "received"), filepath.Join(root, "repos")
	reached, hold := holdIndexPack(t)

	// The stopped machine's call does not end before the test does: it
	// holds its files as a process that is gone would have left them.
	ctx, stop := context.WithCancel(t.Context())
	var stageErr error
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		stageErr = stopped.StageCheckout(ctx, b, bytesImage([]byte("the raw image of a checkout")))
	}()
	t.Cleanup(func() {
		stop()
		_ = os.Remove(hold)
		<-ended
	})
	for deadline := time.Now().Add(time.Minute); !present(t, reached); time.Sleep(10 * time.Millisecond) {
		select {
		case <-ended:
			t.Fatalf("the staging ended before its pack was read: %v", stageErr)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the staging never read its pack")
		}
	}
	image, pack := filesIn(t, received), filesIn(t, repos)
	if len(image) != 1 || len(pack) == 0 {
		t.Fatalf("the stop left the image %q and the pack %q", image, pack)
	}

	// The machine has started again, and another session of the team is
	// being sent its checkout.
	c := b.Checkout
	other := b
	other.Run, other.Create = "run-2", "create-2"
	other.Checkout = &hostpb.CheckoutStage{
		PackDigest: c.GetPackDigest(), Commit: c.GetCommit(), Branch: "work-2", BaseBranch: c.GetBaseBranch(), Target: c.GetTarget(), Uid: c.GetUid(), Gid: c.GetGid(),
	}
	sent := newCutImage()
	var otherErr error
	otherEnded := make(chan struct{})
	go func() {
		defer close(otherEnded)
		otherErr = p.StageCheckout(ctx, other, sent.image())
	}()
	t.Cleanup(func() {
		sent.halt()
		<-otherEnded
	})
	select {
	case <-sent.begun:
	case <-otherEnded:
		t.Fatalf("the other session's staging ended before its image was read: %v", otherErr)
	}
	var live string
	for _, path := range filesIn(t, received) {
		if path != image[0] {
			live = path
		}
	}
	if live == "" {
		t.Fatalf("the other session's transfer keeps no file among %q", filesIn(t, received))
	}

	if err = p.Discard(ctx, b); err != nil {
		t.Fatal(err)
	}
	for _, path := range append(image, pack...) {
		if present(t, path) {
			t.Errorf("the discard left %s", path)
		}
	}
	if !present(t, live) {
		t.Errorf("the discard removed %s, which another session is being sent", live)
	}
	sent.halt()
	<-otherEnded
	if otherErr == nil {
		t.Fatal("an image whose transfer stopped was staged")
	}
	if left := filesIn(t, received); len(left) != 0 {
		t.Fatalf("after the discard and the other transfer's end the machine keeps %q", left)
	}
}

// A create staged again after a stop cut its first transfer short leaves
// nothing of that transfer beside what it stages.
func TestAStagingAfterAStopLeavesNothingOfTheOneCutShort(t *testing.T) {
	dataDir := t.TempDir()
	stopped := New(dataDir, nil, "var/lib/state", "/var/lib/state")
	b := bindingOf(teamA, 2)
	root, err := stopped.root(teamA)
	if err != nil {
		t.Fatal(err)
	}
	dir := statePath(root, b.Run, b.Generation)
	dirs := []string{"var/lib/state"}
	cut := newCutImage()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = stopped.StageState(t.Context(), b, dirs, cut.image())
	}()
	t.Cleanup(func() {
		cut.halt()
		<-ended
	})
	<-cut.begun
	if left := filesIn(t, dir); len(left) != 1 {
		t.Fatalf("the stop left %q", left)
	}

	p := New(dataDir, nil, "var/lib/state", "/var/lib/state")
	if err = p.StageState(t.Context(), b, dirs, bytesImage([]byte("the session's state"))); err != nil {
		t.Fatal(err)
	}
	if left := filesIn(t, dir); len(left) != 1 || left[0] != filepath.Join(dir, stateDisk) {
		t.Fatalf("beside the state disk the machine keeps %q", left)
	}
}

// A create asked for again while its first transfer still runs takes
// nothing from that transfer: only what a stop cut off is removed.
func TestAStagingLeavesATransferThatStillRuns(t *testing.T) {
	p := New(t.TempDir(), nil, "var/lib/state", "/var/lib/state")
	b := bindingOf(teamA, 2)
	root, err := p.root(teamA)
	if err != nil {
		t.Fatal(err)
	}
	dir := statePath(root, b.Run, b.Generation)
	dirs := []string{"var/lib/state"}
	running := newCutImage()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = p.StageState(t.Context(), b, dirs, running.image())
	}()
	t.Cleanup(func() {
		running.halt()
		<-ended
	})
	<-running.begun
	first := filesIn(t, dir)
	if len(first) != 1 {
		t.Fatalf("the running transfer keeps %q", first)
	}

	if err = p.StageState(t.Context(), b, dirs, bytesImage([]byte("the session's state"))); err != nil {
		t.Fatal(err)
	}
	if !present(t, first[0]) {
		t.Fatal("a second staging removed the file of a transfer that still runs")
	}
	running.halt()
	<-ended
	if left := filesIn(t, dir); len(left) != 1 || left[0] != filepath.Join(dir, stateDisk) {
		t.Fatalf("beside the state disk the machine keeps %q", left)
	}
}

func TestStagedDiscardAfterRestart(t *testing.T) {
	for cut, name := range []string{"staged", "state removed", "binding temp removed", "image removed", "pack removed", "claim removed"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			p := New(dir, &fileDisks{}, "var/lib/state", "/var/lib/state")
			b := stagedBinding(t, dir, teamA, 2)
			root, err := p.root(teamA)
			if err != nil {
				t.Fatal(err)
			}
			other := b
			other.Run, other.Create = "run-2", "create-2"
			c := b.Checkout
			other.Checkout = &hostpb.CheckoutStage{
				Branch: "work-2", BaseBranch: c.GetBaseBranch(), Commit: c.GetCommit(), PackDigest: c.GetPackDigest(),
			}
			dirs := []string{"var/lib/state"}
			if err := p.StageState(ctx, b, dirs, bytesImage([]byte("first"))); err != nil {
				t.Fatal(err)
			}
			if err := p.StageState(ctx, other, dirs, bytesImage([]byte("second"))); err != nil {
				t.Fatal(err)
			}
			state := statePath(root, b.Run, b.Generation)
			tmp := filepath.Join(filepath.Dir(recordPath(root, b.Run)), "."+b.Run+".json.stopped")
			received := filepath.Join(root, "received")
			paths := []string{state, tmp}
			if err := os.MkdirAll(filepath.Dir(tmp), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(tmp, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, folder := range []string{received, filepath.Join(root, "repos")} {
				if err := os.MkdirAll(folder, 0o700); err != nil {
					t.Fatal(err)
				}
				f, _, err := p.scratch(folder, b)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
				paths = append(paths, f.Name())
			}
			paths = append(paths, claimPath(root, b.Run))
			for _, path := range paths[:cut] {
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			p = New(dir, &fileDisks{}, "var/lib/state", "/var/lib/state")
			defer func() { _ = p.Close() }()
			live, done, liveErr := p.scratch(received, other)
			if liveErr != nil {
				t.Fatal(liveErr)
			}
			defer done()
			defer func() { _ = live.Close() }()
			if cut < len(paths) {
				claimed, ok, err := readClaim(root, b.Run)
				if err != nil || !ok || claimed != recordOf(b) {
					t.Fatalf("claim after restart: %+v, %v", claimed, err)
				}
				stale := b
				stale.Generation--
				if err := p.Discard(ctx, stale); err == nil {
					t.Fatal("accepted another generation")
				}
				for _, path := range paths[cut:] {
					if !present(t, path) {
						t.Fatalf("missing before retry: %s", path)
					}
				}
			}
			for attempt := range 2 {
				if err := p.Discard(ctx, b); err != nil {
					t.Fatal(err)
				}
				for _, path := range paths {
					if present(t, path) {
						t.Fatalf("discard %d left %s", attempt, path)
					}
				}
				held, ok, err := readClaim(root, other.Run)
				if err != nil || !ok || held != recordOf(other) || !present(t, live.Name()) {
					t.Fatalf("other staging after discard %d: %+v, %v", attempt, held, err)
				}
				data, err := os.ReadFile(filepath.Join(statePath(root, other.Run, other.Generation), stateDisk))
				if err != nil || string(data) != "second" {
					t.Fatalf("other state after discard %d: %q, %v", attempt, data, err)
				}
			}
		})
	}
}
