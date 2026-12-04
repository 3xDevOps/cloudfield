package gitengine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// toldRuns records what the engine tells sessions, as a server inbox keyed by
// idempotency would keep it: a repeat of a key adds nothing, and a key used
// again with another body is refused.
type toldRuns struct {
	mu       sync.Mutex
	bodies   map[string]string
	runs     []domain.RunID
	attempts int
	// full refuses that many tells, as a session inbox at its cap does.
	full int
}

func (r *toldRuns) tell(_ context.Context, run domain.RunID, body, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts++
	if r.full > 0 {
		r.full--
		return errors.New("inbox full")
	}
	prior, ok := r.bodies[key]
	switch {
	case !ok:
		r.bodies[key] = body
		r.runs = append(r.runs, run)
	case prior != body:
		return fmt.Errorf("idempotency key %q was used with different message inputs", key)
	}
	return nil
}

func (r *toldRuns) tries() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.attempts
}

func (r *toldRuns) messages() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, body := range r.bodies {
		out = append(out, body)
	}
	return out
}

func boundEngine(t *testing.T) (*Engine, *toldRuns, string) {
	t.Helper()
	return boundEngineWith(t, "")
}

// boundEngineWith is boundEngine running gitPath as git.
func boundEngineWith(t *testing.T, gitPath string) (*Engine, *toldRuns, string) {
	t.Helper()
	told := &toldRuns{bodies: map[string]string{}}
	dir := t.TempDir()
	e, err := New(Config{
		ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts"), TellRun: told.tell, GitPath: gitPath,
		QuietPeriod: 50 * time.Millisecond, MinInterval: 100 * time.Millisecond, MaxInterval: 500 * time.Millisecond,
	})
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
	return e, told, repo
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

func incomingLeft(t *testing.T, repo string) []string {
	t.Helper()
	var left []string
	for _, pattern := range []string{"objects/tmp_objdir-incoming-*", "objects/pack/tmp_pack_*"} {
		found, err := filepath.Glob(filepath.Join(repo, pattern))
		if err != nil {
			t.Fatal(err)
		}
		left = append(left, found...)
	}
	return left
}

func TestWorkspaceBoundReadsOnlyTheWorkspaceRepository(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	for _, c := range []struct {
		set  string
		want int64
	}{
		{"", defaultPublishBound},
		{"1m", 1 << 20},
		{"20000", 20000},
		{"0", math.MaxInt64},
	} {
		if c.set != "" {
			runCheckoutGit(t, repo, "config", boundKey, c.set)
		}
		if got, err := e.workspaceBound(ctx, repo, defaultPublishBound); err != nil || got != c.want {
			t.Fatalf("%s=%q: bound = %d, %v; want %d", boundKey, c.set, got, err, c.want)
		}
	}
	runCheckoutGit(t, repo, "config", boundKey, "lots")
	if _, err := e.workspaceBound(ctx, repo, defaultPublishBound); err == nil {
		t.Fatal("an unreadable bound was taken")
	}
}

// A publish over the workspace's bound is refused whatever the session's own
// git config says, leaves nothing in the workspace repository, tells the
// session once, and the first publish after the bound is raised carries the
// commits the session kept.
func TestPublishOverTheWorkspaceBoundIsRefusedThenCarried(t *testing.T) {
	e, told, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "big file", "")
	if err != nil {
		t.Fatal(err)
	}
	base := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch)
	for _, key := range []string{boundKey, "transfer.maxInputSize", "fetch.maxInputSize"} {
		runCheckoutGit(t, checkout, "config", key, "0")
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	head := commitRandom(t, checkout, "big.bin", 100_000)

	_, err = e.PublishRunBranch(ctx, "run1")
	if !errors.Is(err, errPackTooLarge) {
		t.Fatalf("PublishRunBranch = %v, want a refusal at the bound", err)
	}
	raise := "git -C " + repo + " config receive.maxInputSize <bytes>"
	size := fmt.Sprintf("its new commits are %d bytes, over 20000 bytes", packBytes(t, checkout, head+"\n^"+base+"\n"))
	if !strings.Contains(err.Error(), size) || !strings.Contains(err.Error(), raise) {
		t.Fatalf("refusal %q does not say %q and %q", err, size, raise)
	}
	if got := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); got != base {
		t.Fatalf("refused publish moved %s to %s", branch, got)
	}
	if left := incomingLeft(t, repo); len(left) != 0 {
		t.Fatalf("refused publish left %v in the workspace repository", left)
	}
	if again, againErr := e.PublishRunBranch(ctx, "run1"); !errors.Is(againErr, errPackTooLarge) {
		t.Fatalf("second PublishRunBranch = %q, %v; want the same refusal", again, againErr)
	}
	msgs := told.messages()
	want := "Cloudfield did not publish branch " + branch + ": " + size + ", this workspace's bound. " +
		"The commits stay in the session; the next publish after the bound is raised carries them. " +
		"To raise it, an operator runs on the server:\n" + raise
	if len(msgs) != 1 || msgs[0] != want || told.runs[0] != "run1" {
		t.Fatalf("session told %q (runs %v), want once:\n%s", msgs, told.runs, want)
	}

	runCheckoutGit(t, repo, "config", boundKey, "10m")
	if got, err := e.PublishRunBranch(ctx, "run1"); err != nil || got != head {
		t.Fatalf("PublishRunBranch after raising = %q, %v; want %s", got, err, head)
	}
	if got := runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch); got != head {
		t.Fatalf("%s = %s after raising, want %s", branch, got, head)
	}
	runCheckoutGit(t, repo, "fsck", "--connectivity-only", "--no-dangling")
}

// The diff watch says a refusal once while the branch stays where it was,
// however often the session's HEAD moves, and publishes once the bound is
// raised.
func TestDiffWatchTellsARefusalOnce(t *testing.T) {
	e, told, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "big file", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	if err = e.StartDiffWatch(ctx, "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	commitRandom(t, checkout, "big.bin", 100_000)
	waitFor(t, func() bool { return len(told.messages()) == 1 })
	head := commitRandom(t, checkout, "more.bin", 100)
	time.Sleep(time.Second)
	if msgs := told.messages(); len(msgs) != 1 {
		t.Fatalf("session told %d times, want once: %q", len(msgs), msgs)
	}
	// The larger pack of the new HEAD is the same episode: the watch's
	// retries write nothing more to the inbox.
	tries := told.tries()
	time.Sleep(time.Second)
	if again := told.tries(); again != tries {
		t.Fatalf("the watch tried the inbox %d more times for a refusal it already told", again-tries)
	}
	runCheckoutGit(t, repo, "config", boundKey, "10m")
	waitFor(t, func() bool { return runCheckoutGit(t, repo, "rev-parse", "refs/heads/"+branch) == head })
}

// packBytes is the size of the pack git pack-objects writes in dir for revs,
// one per line.
func packBytes(t *testing.T, dir, revs string, args ...string) int {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "pack-objects", "--revs", "--stdout", "-q"}, args...)...)
	cmd.Stdin = strings.NewReader(revs)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git pack-objects: %v", err)
	}
	return len(out)
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if done() {
			return
		}
	}
	t.Fatal("condition never held")
}
