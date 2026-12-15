package helper

import (
	"os"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

func (p *gitPair) boot(t *testing.T, origin string, setOrigin bool) {
	t.Helper()
	if err := p.git.setup(testContext(t), []*guestpb.Checkout{{
		Key: string(testRun), Workspace: string(testWorkspace), Branch: p.branch, Base: p.base, BaseBranch: "main",
		Origin: origin, SetOrigin: setOrigin, Uid: uint32(os.Getuid()), Gid: uint32(os.Getgid()),
	}}); err != nil {
		t.Fatal(err)
	}
}

func TestSetOriginAppliesOnEveryBoot(t *testing.T) {
	p := newGitPair(t, nil)
	const endpoint = "http://git.cloudfield.internal/ws1.git"
	p.boot(t, endpoint, true)
	if got := runGit(t, p.checkout, "remote", "get-url", "origin"); got != endpoint {
		t.Fatalf("origin after the second boot = %q, want %q", got, endpoint)
	}
	p.boot(t, p.repo, true)
	if got := runGit(t, p.checkout, "remote", "get-url", "origin"); got != p.repo {
		t.Fatalf("origin after the third boot = %q, want %q", got, p.repo)
	}
}

func TestOriginUnchangedWithoutSetOrigin(t *testing.T) {
	p := newGitPair(t, nil)
	before := runGit(t, p.checkout, "remote", "get-url", "origin")
	p.boot(t, "http://git.cloudfield.internal/ws1.git", false)
	if got := runGit(t, p.checkout, "remote", "get-url", "origin"); got != before {
		t.Fatalf("origin = %q, want %q unchanged", got, before)
	}
}
