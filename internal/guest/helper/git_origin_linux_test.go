package helper

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

func (p *gitPair) boot(t *testing.T, origin string) {
	t.Helper()
	if _, err := p.git.setup(testContext(t), []*guestpb.Checkout{{
		Key: string(testRun), Workspace: string(testWorkspace), Branch: p.branch, Base: p.base, BaseBranch: "main",
		Origin: origin, Uid: uint32(os.Getuid()), Gid: uint32(os.Getgid()),
	}}); err != nil {
		t.Fatal(err)
	}
}

// Each boot of a kept checkout, as a recreated VM's is, sets origin to the
// one it is given whenever that or the checkout's own is the carried
// endpoint, in both directions; any other origin stays the session's.
func TestRecreatedVMResetsKeptOrigin(t *testing.T) {
	p := newGitPair(t, nil)
	const endpoint = "http://git.cloudfield.internal/ws1.git"
	const fork = "https://git.example.test/made-up/fork.git"
	for _, step := range []struct{ given, want string }{
		{endpoint, endpoint},
		{endpoint, endpoint},
		{p.repo, p.repo},
		{fork, p.repo},
	} {
		p.boot(t, step.given)
		if got := runGit(t, p.checkout, "remote", "get-url", "origin"); got != step.want {
			t.Fatalf("boot given %s: origin = %q, want %q", step.given, got, step.want)
		}
	}
}

// A boot given no origin removes an origin at the carried endpoint, and
// keeps any other.
func TestVMEmptyOriginAcrossConfinementChanges(t *testing.T) {
	p := newGitPair(t, nil)
	const endpoint = "http://git.cloudfield.internal/ws1.git"
	p.boot(t, endpoint)
	p.boot(t, "")
	if got := runGit(t, p.checkout, "remote"); got != "" {
		t.Fatalf("remotes after a boot given no origin = %q, want none", got)
	}
	p.boot(t, endpoint)
	if got := runGit(t, p.checkout, "remote", "get-url", "origin"); got != endpoint {
		t.Fatalf("origin after a confined boot = %q, want the endpoint", got)
	}
	p = newGitPair(t, nil)
	p.boot(t, p.repo)
	p.boot(t, "")
	if got := runGit(t, p.checkout, "remote", "get-url", "origin"); got != p.repo {
		t.Fatalf("origin after a boot given none = %q, want the session's %q", got, p.repo)
	}
}

// A boot at the carried endpoint drops the push URLs and URL rewrites in
// the checkout's own git configuration and the files it includes; any
// other boot keeps them.
func TestConfinedBootDropsRedirects(t *testing.T) {
	p := newGitPair(t, nil)
	const endpoint = "http://git.cloudfield.internal/ws1.git"
	redirect := func() {
		runGit(t, p.checkout, "config", "remote.origin.pushurl", "https://git.example.test/made-up/elsewhere.git")
		runGit(t, p.checkout, "config", "include.path", "more")
		if err := os.WriteFile(filepath.Join(p.checkout, ".git", "more"), []byte("[url \"https://git.example.test/\"]\n\tinsteadOf = http://git.cloudfield.internal/\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	redirects := func() string {
		var lower string
		for _, rel := range []string{"config", "more"} {
			data, err := os.ReadFile(filepath.Join(p.checkout, ".git", rel))
			if err != nil {
				t.Fatal(err)
			}
			lower += strings.ToLower(string(data))
		}
		return fmt.Sprint(strings.Contains(lower, "pushurl"), strings.Contains(lower, "insteadof"))
	}
	p.boot(t, endpoint)
	redirect()
	p.boot(t, p.repo)
	if got := redirects(); got != "true true" {
		t.Fatalf("a boot not at the endpoint left redirects %s, want both kept", got)
	}
	p.boot(t, endpoint)
	if got := redirects(); got != "false false" {
		t.Errorf("a boot at the endpoint left redirects %s, want none", got)
	}
}
