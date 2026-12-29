package gitengine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// An observation reads the checkout as it is now: clean only while its
// files are exactly HEAD's, ignored files aside, and a session with extra
// repositories or a cancelled read is an error, never a guess.
func TestObserveReadsTheCheckoutNow(t *testing.T) {
	e, _, _ := boundEngine(t)
	checkout, _, createErr := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "a task", "")
	if createErr != nil {
		t.Fatal(createErr)
	}
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	observe := func(name string, wantClean bool) {
		t.Helper()
		seen, err := e.ObserveRun(t.Context(), "run1")
		if err != nil || seen.Head != runCheckoutGit(t, checkout, "rev-parse", "HEAD") || seen.Clean != wantClean {
			t.Fatalf("%s: observed %+v, %v; want clean %v at HEAD", name, seen, err, wantClean)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(checkout, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	observe("fresh checkout", true)
	write("new.txt", "new\n")
	observe("untracked file", false)
	write(".gitignore", "new.txt\n")
	runCheckoutGit(t, checkout, "add", ".gitignore")
	observe("staged ignore file", false)
	runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "-q", "-m", "ignore")...)
	observe("committed, the untracked file ignored", true)
	if runCheckoutGit(t, checkout, "rev-parse", "HEAD") == head {
		t.Fatal("the commit did not move HEAD")
	}
	runCheckoutGit(t, checkout, "reset", "-q", "--soft", "HEAD^")
	observe("HEAD moved back with the files kept", false)

	runCheckoutGit(t, checkout, "reset", "-q", "--hard")
	if err := os.Remove(filepath.Join(checkout, "new.txt")); err != nil {
		t.Fatal(err)
	}
	commit := func(message string) {
		t.Helper()
		runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "-q", "-a", "-m", message)...)
	}
	write("a.txt", "one\n")
	runCheckoutGit(t, checkout, "add", "a.txt")
	commit("a")
	observe("a.txt committed", true)
	write("a.txt", "staged\n")
	runCheckoutGit(t, checkout, "add", "a.txt")
	write("a.txt", "one\n")
	observe("an edit staged, the file then put back", false)

	runCheckoutGit(t, checkout, "reset", "-q", "--hard")
	runCheckoutGit(t, checkout, "checkout", "-q", "-b", "side")
	write("a.txt", "side\n")
	commit("side")
	runCheckoutGit(t, checkout, "checkout", "-q", "-")
	write("a.txt", "main\n")
	commit("main")
	merge := exec.Command("git", append(strings.Fields(testAuthor), "merge", "-q", "side")...)
	merge.Dir, merge.Env = checkout, append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := merge.CombinedOutput(); err == nil {
		t.Fatalf("merge = %s, want a conflict", out)
	}
	write("a.txt", "main\n")
	observe("a conflict, the file put back", false)

	runCheckoutGit(t, checkout, "reset", "-q", "--hard")
	nested := filepath.Join(checkout, "sub")
	runCheckoutGit(t, checkout, "init", "-q", nested)
	write("sub/s.txt", "s\n")
	runCheckoutGit(t, nested, "add", "s.txt")
	runCheckoutGit(t, nested, append(strings.Fields(testAuthor), "commit", "-q", "-m", "s")...)
	runCheckoutGit(t, checkout, "add", "sub")
	commit("gitlink")
	write("sub/s.txt", "changed inside\n")
	if seen, err := e.ObserveRun(t.Context(), "run1"); !errors.Is(err, ErrObserveNestedRepos) {
		t.Fatalf("checkout with a repository at a gitlink = %+v, %v; want ErrObserveNestedRepos", seen, err)
	}
	if err := os.RemoveAll(nested); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "rm", "-q", "--cached", "sub")
	commit("no gitlink")
	observe("gitlink removed", true)

	runCheckoutGit(t, checkout, "update-index", "--split-index")
	observe("split index", true)
	shared, err := filepath.Glob(filepath.Join(checkout, ".git", "sharedindex.*"))
	if err != nil || len(shared) != 1 {
		t.Fatalf("shared index files %v, %v; want one", shared, err)
	}
	whole, err := os.ReadFile(shared[0])
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Truncate(shared[0], 64); err != nil {
		t.Fatal(err)
	}
	if seen, readErr := e.ObserveRun(t.Context(), "run1"); readErr == nil {
		t.Fatalf("checkout whose shared index was cut short = %+v, want an error", seen)
	}
	if err = os.WriteFile(shared[0], whole, 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "update-index", "--no-split-index")

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if seen, err := e.ObserveRun(cancelled, "run1"); err == nil {
		t.Fatalf("cancelled read = %+v, want an error", seen)
	}
	if err := os.MkdirAll(filepath.Join(filepath.Dir(checkout), "run1-r1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if seen, err := e.ObserveRun(t.Context(), "run1"); !errors.Is(err, ErrObserveExtraRepos) {
		t.Fatalf("session with an extra repository = %+v, %v; want ErrObserveExtraRepos", seen, err)
	}
}

type observingGuest struct {
	packingGuest
	head  string
	clean bool
}

func (g observingGuest) Observe(context.Context, *guestpb.ObserveRequest) (*guestpb.ObserveReply, error) {
	return &guestpb.ObserveReply{Head: g.head, Clean: g.clean}, nil
}

// A session in a VM is observed by its guest, for a commit the server
// holds; a guest older than the read, one that names no commit, or one
// naming a commit the server does not hold is an error.
func TestObserveAsksTheGuestOfAVMSession(t *testing.T) {
	var head string
	known := func(c string) guestpb.GitServer {
		head = gitOutput(t, c, "rev-parse", "HEAD^")
		return observingGuest{packingGuest{checkout: c}, head, true}
	}
	for name, tc := range map[string]struct {
		guest func(string) guestpb.GitServer
		want  error
		base  string
	}{
		"current guest": {guest: known},
		"a commit id of another width than the session's base": {guest: known, base: strings.Repeat("b", 64)},
		"older guest": {guest: func(c string) guestpb.GitServer { return packingGuest{checkout: c} }, want: guest.ErrGuestObserveOutdated},
		"no commit named": {guest: func(c string) guestpb.GitServer {
			return observingGuest{packingGuest{checkout: c}, "HEAD", true}
		}},
		"a commit the server does not hold": {guest: func(c string) guestpb.GitServer {
			return observingGuest{packingGuest{checkout: c}, strings.Repeat("a", 40), true}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newBaseReceiveServing(t, tc.guest)
			if tc.base != "" {
				r.meta.Base = tc.base
			}
			if err := r.e.writeRunMeta(baseRun, r.meta); err != nil {
				t.Fatal(err)
			}
			seen, err := r.e.ObserveRun(t.Context(), baseRun)
			switch {
			case name == "current guest":
				if err != nil || seen != (CheckoutObservation{Head: head, Clean: true}) {
					t.Fatalf("observed %+v, %v; want clean at %s", seen, err, head)
				}
			case tc.want != nil && !errors.Is(err, tc.want):
				t.Fatalf("observed %+v, %v; want %v", seen, err, tc.want)
			case err == nil:
				t.Fatalf("observed %+v, want an error", seen)
			}
		})
	}
}

// A read returns once its caller's context ends, even while the read goes
// on, and a session with maxObservesPerRun reads still running is refused
// at once until one ends.
func TestObserveWaitsNoLongerThanItsCaller(t *testing.T) {
	r := newBaseReceiveServing(t, func(c string) guestpb.GitServer { return observingGuest{packingGuest{checkout: c}, "", true} })
	if err := r.e.writeRunMeta(baseRun, r.meta); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	r.e.cfg.VM.Guest = func(context.Context, domain.RunID) (*guest.Git, error) {
		<-release
		return nil, guest.ErrVMNotRunning
	}
	for i := range maxObservesPerRun {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		start := time.Now()
		_, err := r.e.ObserveRun(ctx, baseRun)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
			t.Fatalf("read %d = %v after %v, want the caller's deadline", i+1, err, time.Since(start))
		}
	}
	if _, err := r.e.ObserveRun(t.Context(), baseRun); !errors.Is(err, ErrObserveBusy) {
		t.Fatalf("read while %d still run = %v, want ErrObserveBusy", maxObservesPerRun, err)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := r.e.ObserveRun(t.Context(), baseRun)
		if errors.Is(err, guest.ErrVMNotRunning) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("read after the others ended = %v, want the VM's own error", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Two reads of a host checkout started together both read it.
func TestTwoReadsStartedTogetherBothRead(t *testing.T) {
	e, _, _ := boundEngine(t)
	if _, _, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "a task", ""); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, maxObservesPerRun)
	for range maxObservesPerRun {
		go func() {
			_, err := e.ObserveRun(t.Context(), "run1")
			errs <- err
		}()
	}
	for range maxObservesPerRun {
		if err := <-errs; err != nil {
			t.Fatalf("one of two reads started together = %v", err)
		}
	}
}
