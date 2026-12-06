package gitengine

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// pushEngine is an engine whose repositories live under dir, with workspace
// ws1 seeded.
func pushEngine(t *testing.T, dir string) (*Engine, string) {
	t.Helper()
	e, err := newConfiguredEngine(Config{ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	if _, err = e.InitWorkspaceRepo(t.Context(), "ws1"); err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	return e, repo
}

// commitRandom commits size bytes that do not compress, so the pack carrying
// them is at least that large.
func commitRandom(t *testing.T, checkout, name string, size int) string {
	t.Helper()
	data := make([]byte, size)
	_, _ = rand.Read(data)
	if err := os.WriteFile(filepath.Join(checkout, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "add", name)
	runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "--quiet", "-m", name)...)
	return runCheckoutGit(t, checkout, "rev-parse", "HEAD")
}

// pushOverBound is the receive-pack input of a push of a 100000-byte commit
// on main to refs/heads/big, over a bound of 20000 bytes set in repo.
func pushOverBound(t *testing.T, repo string) string {
	t.Helper()
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	clone := filepath.Join(t.TempDir(), "clone")
	runCheckoutGit(t, filepath.Dir(clone), "clone", "--quiet", repo, clone)
	before := runCheckoutGit(t, clone, "rev-parse", "HEAD")
	head := commitRandom(t, clone, "big.bin", 100_000)
	return pushInput(t, clone, before, head, "refs/heads/big")
}

// pushInput is the receive-pack input of a push from clone creating ref at
// head, with the objects head has and before does not.
func pushInput(t *testing.T, clone, before, head, ref string) string {
	t.Helper()
	packCmd := exec.Command("git", "-C", clone, "pack-objects", "--revs", "--stdout", "-q")
	packCmd.Stdin = strings.NewReader(head + "\n^" + before + "\n")
	pack, err := packCmd.Output()
	if err != nil {
		t.Fatalf("git pack-objects: %v", err)
	}
	command := strings.Repeat("0", 40) + " " + head + " " + ref + "\x00report-status\n"
	return fmt.Sprintf("%04x%s0000%s", len(command)+4, command, pack)
}

func TestWorkspaceBoundReadsOnlyTheWorkspaceRepository(t *testing.T) {
	e, repo := pushEngine(t, t.TempDir())
	ctx := t.Context()
	for _, c := range []struct {
		set  string
		want int64
	}{
		{"", defaultPushBound},
		{"1m", 1 << 20},
		{"20000", 20000},
		{"0", math.MaxInt64},
	} {
		if c.set != "" {
			runCheckoutGit(t, repo, "config", boundKey, c.set)
		}
		if got, err := e.workspaceBound(ctx, repo, defaultPushBound); err != nil || got != c.want {
			t.Fatalf("%s=%q: bound = %d, %v; want %d", boundKey, c.set, got, err, c.want)
		}
	}
	runCheckoutGit(t, repo, "config", boundKey, "lots")
	if _, err := e.workspaceBound(ctx, repo, defaultPushBound); err == nil {
		t.Fatal("an unreadable bound was taken")
	}
}

// The command a refused push prints raises the bound as printed, whatever
// the data directory's name: here it holds a space.
func TestThePushRefusalsCommandRunsAsPrinted(t *testing.T) {
	e, repo := pushEngine(t, filepath.Join(t.TempDir(), "Cloudfield Data"))
	var stderr strings.Builder
	_, _ = e.ReceivePack(t.Context(), "ws1", strings.NewReader(pushOverBound(t, repo)), io.Discard, &stderr)
	_, command, found := strings.Cut(stderr.String(), "an operator runs on the server:\n  ")
	if !found {
		t.Fatalf("the pusher read no command:\n%s", stderr.String())
	}
	// The test runs as the server's own user, so it runs the command without
	// the sudo a default install, whose server runs as root, needs.
	command, found = strings.CutPrefix(strings.TrimSpace(command), "sudo ")
	if !found {
		t.Fatalf("the printed command %q does not run as the server's user", command)
	}
	command = strings.Replace(command, "<bytes>", "10m", 1)
	if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
		t.Fatalf("the printed command %q failed: %v\n%s", command, err, out)
	}
	if got := runCheckoutGit(t, repo, "config", boundKey); got != "10m" {
		t.Fatalf("%s = %q after the printed command, want 10m", boundKey, got)
	}
}

// stalledWriter is an SSH channel's stderr whose client grants room bytes of
// window and no more: a write past it blocks until the test ends.
type stalledWriter struct {
	mu       sync.Mutex
	room     int
	got      strings.Builder
	released chan struct{}
}

func (s *stalledWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	if len(p) <= s.room {
		s.room -= len(p)
		s.got.Write(p)
		s.mu.Unlock()
		return len(p), nil
	}
	s.mu.Unlock()
	<-s.released
	return 0, io.ErrClosedPipe
}

// A push refused at the bound ends, releasing the workspace, even when the
// client takes git's refusal but grants no window for the bound's.
func TestAPushRefusalNoClientTakesDoesNotHoldTheTransfer(t *testing.T) {
	e, repo := pushEngine(t, t.TempDir())
	push := pushOverBound(t, repo)
	stderr := &stalledWriter{room: 200, released: make(chan struct{})}
	t.Cleanup(func() { close(stderr.released) })
	done := make(chan struct{})
	go func() {
		_, _ = e.ReceivePack(t.Context(), "ws1", strings.NewReader(push), io.Discard, stderr)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the refused push still holds the transfer 20s after its client stopped granting window")
	}
	stderr.mu.Lock()
	defer stderr.mu.Unlock()
	if got := stderr.got.String(); !strings.Contains(got, packTooLargeMarker) {
		t.Fatalf("the client read %q, want git's refusal", got)
	}
}

// A bound the workspace repository's config sets through a file it
// includes is the bound, as it is for git.
func TestTheBoundAnIncludedConfigSetsCounts(t *testing.T) {
	e, repo := pushEngine(t, t.TempDir())
	included := filepath.Join(t.TempDir(), "bound.config")
	if err := os.WriteFile(included, []byte("[receive]\n\tmaxInputSize = 100m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", "include.path", included)
	if got, err := e.workspaceBound(t.Context(), repo, defaultPushBound); err != nil || got != 100<<20 {
		t.Fatalf("bound = %d, %v; want the included 100m", got, err)
	}
}

// A member's push in flight lands whole when the evidence gc runs in its
// workspace: the gc's prune, which deletes the push's quarantine and every
// object no ref reaches yet, waits for it. Another push meanwhile does not
// wait for the stalled one.
func TestAPushInFlightSurvivesTheEvidenceGC(t *testing.T) {
	e, repo := pushEngine(t, t.TempDir())
	ctx := t.Context()
	clone := filepath.Join(t.TempDir(), "clone")
	runCheckoutGit(t, filepath.Dir(clone), "clone", "--quiet", repo, clone)
	before := runCheckoutGit(t, clone, "rev-parse", "HEAD")
	head := commitRandom(t, clone, "member.bin", 100_000)
	input := pushInput(t, clone, before, head, "refs/heads/member")
	other := commitRandom(t, clone, "other.bin", 100)
	stdin, client := io.Pipe()
	var stdout strings.Builder
	pushed := make(chan error, 1)
	go func() {
		_, pushErr := e.ReceivePack(ctx, "ws1", stdin, &stdout, io.Discard)
		pushed <- pushErr
	}()
	if err := receiveWithin(t, writeAsync(client, input[:len(input)/2]), "the first half of the push"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); len(incomingLeft(t, repo)) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the push never made its quarantine")
		}
	}
	pruned := make(chan error, 1)
	go func() { pruned <- e.pruneEvidence(ctx, "ws1") }()
	pruneDone := false
	select {
	case pruneErr := <-pruned:
		pruneDone = true
		t.Errorf("the evidence gc ran while a push was in flight: %v", pruneErr)
	case <-time.After(time.Second):
	}
	otherInput := pushInput(t, clone, before, other, "refs/heads/other")
	var otherOut strings.Builder
	otherDone := make(chan error, 1)
	go func() {
		_, pushErr := e.ReceivePack(ctx, "ws1", strings.NewReader(otherInput), &otherOut, io.Discard)
		otherDone <- pushErr
	}()
	select {
	case err := <-otherDone:
		if err != nil || !strings.Contains(otherOut.String(), "ok refs/heads/other") {
			t.Errorf("the other push failed: %v\n%s", err, otherOut.String())
		}
	case <-time.After(20 * time.Second):
		t.Error("the other push waited for the stalled one")
	}
	if err := receiveWithin(t, writeAsync(client, input[len(input)/2:]), "the second half of the push"); err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
	if err := receiveWithin(t, pushed, "the push"); err != nil {
		t.Fatalf("ReceivePack: %v", err)
	}
	if !strings.Contains(stdout.String(), "ok refs/heads/member") {
		t.Fatalf("the push failed; receive-pack said:\n%s", stdout.String())
	}
	if got := runCheckoutGit(t, repo, "rev-parse", "refs/heads/member"); got != head {
		t.Fatalf("refs/heads/member = %s, want %s", got, head)
	}
	if !pruneDone {
		if err := receiveWithin(t, pruned, "the evidence gc"); err != nil {
			t.Fatalf("pruneEvidence: %v", err)
		}
	}
	runCheckoutGit(t, repo, "fsck", "--connectivity-only", "--no-dangling")
}

// A push held open does not postpone the evidence gc past its wait for
// pushes: the gc then runs, and the held push may fail.
func TestAPushHeldOpenDoesNotPostponeTheEvidenceGC(t *testing.T) {
	e, repo := pushEngine(t, t.TempDir())
	e.evidencePushWait = 100 * time.Millisecond
	ctx := t.Context()
	clone := filepath.Join(t.TempDir(), "clone")
	runCheckoutGit(t, filepath.Dir(clone), "clone", "--quiet", repo, clone)
	before := runCheckoutGit(t, clone, "rev-parse", "HEAD")
	head := commitRandom(t, clone, "member.bin", 100_000)
	input := pushInput(t, clone, before, head, "refs/heads/member")
	stdin, client := io.Pipe()
	pushed := make(chan error, 1)
	go func() {
		_, pushErr := e.ReceivePack(ctx, "ws1", stdin, io.Discard, io.Discard)
		pushed <- pushErr
	}()
	if err := receiveWithin(t, writeAsync(client, input[:len(input)/2]), "the first half of the push"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); len(incomingLeft(t, repo)) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the push never made its quarantine")
		}
	}
	pruned := make(chan error, 1)
	go func() { pruned <- e.pruneEvidence(ctx, "ws1") }()
	if err := receiveWithin(t, pruned, "the evidence gc while a push was held open"); err != nil {
		t.Fatalf("pruneEvidence: %v", err)
	}
	_ = client.CloseWithError(io.ErrUnexpectedEOF)
	_ = receiveWithin(t, pushed, "the held push")
	e.mu.Lock()
	left := len(e.pushGates)
	e.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d push gates left after the gc and the push ended", left)
	}
	runCheckoutGit(t, repo, "fsck", "--connectivity-only", "--no-dangling")
}

// A push does not wait for an evidence gc that waits for the workspace's
// lock. A session's publish holds that lock shared for as long as its
// receive takes, and a gc queued for it holds back the readers that follow.
func TestAPushDoesNotWaitForAQueuedEvidenceGC(t *testing.T) {
	e, repo := pushEngine(t, t.TempDir())
	ctx := t.Context()
	clone := filepath.Join(t.TempDir(), "clone")
	runCheckoutGit(t, filepath.Dir(clone), "clone", "--quiet", repo, clone)
	before := runCheckoutGit(t, clone, "rev-parse", "HEAD")
	head := commitRandom(t, clone, "member.bin", 100)
	input := pushInput(t, clone, before, head, "refs/heads/member")
	lock := e.repoLock("ws1")
	lock.RLock()
	pruned := make(chan error, 1)
	go func() { pruned <- e.pruneEvidence(ctx, "ws1") }()
	// TryRLock fails once a writer waits for the lock.
	waitFor(t, func() bool {
		if lock.TryRLock() {
			lock.RUnlock()
			return false
		}
		return true
	})
	var stdout strings.Builder
	pushed := make(chan error, 1)
	go func() {
		_, pushErr := e.ReceivePack(ctx, "ws1", strings.NewReader(input), &stdout, io.Discard)
		pushed <- pushErr
	}()
	pushDone := false
	select {
	case err := <-pushed:
		pushDone = true
		if err != nil || !strings.Contains(stdout.String(), "ok refs/heads/member") {
			t.Errorf("the push failed: %v\n%s", err, stdout.String())
		}
	case <-time.After(20 * time.Second):
		t.Error("the push waited behind the gc queued for the workspace's lock")
	}
	lock.RUnlock()
	if err := receiveWithin(t, pruned, "the evidence gc"); err != nil {
		t.Fatalf("pruneEvidence: %v", err)
	}
	if !pushDone {
		_ = receiveWithin(t, pushed, "the push")
	}
}

// A push that starts while the evidence gc runs waits for it, and gives up
// when its context ends.
func TestAPushWaitsForARunningEvidenceGC(t *testing.T) {
	e, repo := pushEngine(t, t.TempDir())
	ctx := t.Context()
	clone := filepath.Join(t.TempDir(), "clone")
	runCheckoutGit(t, filepath.Dir(clone), "clone", "--quiet", repo, clone)
	before := runCheckoutGit(t, clone, "rev-parse", "HEAD")
	head := commitRandom(t, clone, "member.bin", 100)
	input := pushInput(t, clone, before, head, "refs/heads/member")
	// The gc marks itself running before it takes the repository's fence.
	release, err := e.fenceRepo(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	pruned := make(chan error, 1)
	go func() { pruned <- e.pruneEvidence(ctx, "ws1") }()
	waitFor(t, func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		g := e.pushGates["ws1"]
		return g != nil && g.gc != nil
	})
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	gaveUp := make(chan error, 1)
	go func() {
		_, pushErr := e.ReceivePack(cancelled, "ws1", strings.NewReader(input), io.Discard, io.Discard)
		gaveUp <- pushErr
	}()
	if err = receiveWithin(t, gaveUp, "the cancelled push"); err == nil || !strings.Contains(err.Error(), "wait for the evidence gc") {
		t.Errorf("a cancelled push during the gc returned %v, want its wait's error", err)
	}
	var stdout strings.Builder
	pushed := make(chan error, 1)
	go func() {
		_, pushErr := e.ReceivePack(ctx, "ws1", strings.NewReader(input), &stdout, io.Discard)
		pushed <- pushErr
	}()
	pushDone := false
	select {
	case err = <-pushed:
		pushDone = true
		t.Error("the push ran while the evidence gc ran")
	case <-time.After(time.Second):
	}
	release()
	if !pushDone {
		err = receiveWithin(t, pushed, "the push")
	}
	if pruneErr := receiveWithin(t, pruned, "the evidence gc"); pruneErr != nil {
		t.Fatalf("pruneEvidence: %v", pruneErr)
	}
	if err != nil || !strings.Contains(stdout.String(), "ok refs/heads/member") {
		t.Fatalf("the push failed: %v\n%s", err, stdout.String())
	}
}

// receiveWithin is what ch delivers, failing the test when nothing comes
// within a minute.
func receiveWithin[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(time.Minute):
		t.Fatalf("%s did not finish within a minute", what)
	}
	var zero T
	return zero
}

// writeAsync writes s to w and delivers the write's error.
func writeAsync(w io.Writer, s string) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := io.WriteString(w, s)
		done <- err
	}()
	return done
}

// A server started with a relative data directory prints the command with
// the repository's absolute path, which runs from any directory.
func TestThePushRefusalsCommandNamesTheRepositoryAbsolutely(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	got := pushRefusal(filepath.Join("data", "repos", "ws1.git"), 20000, 100000, true)
	if want := "sudo git -C " + filepath.Join(dir, "data", "repos", "ws1.git") + " config "; !strings.Contains(got, want) {
		t.Fatalf("the pusher reads\n%s\nwant the command to start %q", got, want)
	}
}
