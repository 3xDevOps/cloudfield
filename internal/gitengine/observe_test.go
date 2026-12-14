package gitengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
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

// A session in a VM is observed by its guest; a guest older than the read,
// or one that names no commit, is an error.
func TestObserveAsksTheGuestOfAVMSession(t *testing.T) {
	head := strings.Repeat("a", 40)
	for name, tc := range map[string]struct {
		guest func(string) guestpb.GitServer
		want  error
	}{
		"current guest":   {guest: func(c string) guestpb.GitServer { return observingGuest{packingGuest{checkout: c}, head, true} }},
		"older guest":     {guest: func(c string) guestpb.GitServer { return packingGuest{checkout: c} }, want: guest.ErrGuestObserveOutdated},
		"no commit named": {guest: func(c string) guestpb.GitServer { return observingGuest{packingGuest{checkout: c}, "HEAD", true} }},
	} {
		t.Run(name, func(t *testing.T) {
			r := newBaseReceiveServing(t, tc.guest)
			if err := r.e.writeRunMeta(baseRun, r.meta); err != nil {
				t.Fatal(err)
			}
			seen, err := r.e.ObserveRun(t.Context(), baseRun)
			switch {
			case name == "current guest" && (err != nil || seen != CheckoutObservation{Head: head, Clean: true}):
				t.Fatalf("observed %+v, %v; want clean at %s", seen, err, head)
			case tc.want != nil && !errors.Is(err, tc.want):
				t.Fatalf("observed %+v, %v; want %v", seen, err, tc.want)
			case name == "no commit named" && err == nil:
				t.Fatalf("observed %+v, want an error", seen)
			}
		})
	}
}
