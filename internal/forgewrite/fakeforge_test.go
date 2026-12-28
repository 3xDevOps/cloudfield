package forgewrite_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/forgetest"
	"github.com/cloudfield-ai/cloudfield/internal/forgewrite"
	"github.com/cloudfield-ai/cloudfield/internal/github"
)

type forgeLogin struct{}

func (forgeLogin) Credentials(context.Context, domain.MemberID) (string, github.Account, error) {
	return forgetest.Token, github.Account{ID: 1, Login: forgetest.Login}, nil
}

// countingTransport counts the requests it sends.
type countingTransport struct {
	next *http.Transport
	mu   sync.Mutex
	sent int
}

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.mu.Lock()
	c.sent++
	c.mu.Unlock()
	return c.next.RoundTrip(r)
}

// TestProofUsesOnlyFakeForge opens, finds and merges a session's pull
// request on the fake forge through api.github.com's name, and asserts the
// fake recorded every request the writer sent, only those calls, and that
// nothing dialled another address.
func TestProofUsesOnlyFakeForge(t *testing.T) {
	f := forgetest.New(t)
	initial := f.CreateRepo("acme/app", forgetest.RepoOptions{})
	work := t.TempDir()
	clone := filepath.Join(work, "clone")
	auth := "http.extraHeader=Authorization: " + forgetest.BasicAuth(forgetest.Token)
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(f.GitEnv(), "HOME="+work, "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid", "PATH="+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(work, "-c", auth, "clone", "-q", "https://github.com/acme/app.git", clone)
	if err := os.WriteFile(filepath.Join(clone, "fix.txt"), []byte("fix\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(clone, "add", "fix.txt")
	git(clone, "commit", "-q", "-m", "fix")
	head := git(clone, "rev-parse", "HEAD")
	git(clone, "-c", auth, "push", "-q", "origin", "HEAD:refs/heads/cloudfield/fix-it")
	f.ResetRequests()

	transport := f.Transport()
	var dialled []string
	var dialMu sync.Mutex
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialMu.Lock()
		dialled = append(dialled, addr)
		dialMu.Unlock()
		return dial(ctx, network, addr)
	}
	counting := &countingTransport{next: transport}
	s := forgewrite.New(forgeLogin{}, forgewrite.WithAPI("https://api.github.com", counting))
	target := forgewrite.Target{Repository: "acme/app", HeadBranch: "cloudfield/fix-it", BaseBranch: "main", Head: head, Member: "mem-1", Run: "run-abc", Login: forgetest.Login}
	opened, err := s.CreatePR(t.Context(), target, "Fix it", "What changed", false)
	if err != nil || !opened.Created || opened.HeadOID != head {
		t.Fatalf("create = %+v, %v", opened, err)
	}
	again, err := s.CreatePR(t.Context(), target, "Fix it", "What changed", false)
	if err != nil || again.Created || again.Number != opened.Number {
		t.Fatalf("second create = %+v, %v", again, err)
	}
	prs := f.PullRequests("acme/app")
	if len(prs) != 1 || !strings.HasSuffix(prs[0].Body, "Opened from Cloudfield session run-abc") || prs[0].Head != "cloudfield/fix-it" {
		t.Fatalf("pull requests = %+v", prs)
	}
	merged, err := s.MergePR(t.Context(), target, opened.Number, "squash", head)
	if err != nil || merged.State != "merged" {
		t.Fatalf("merge = %+v, %v", merged, err)
	}
	if got := f.Ref("acme/app", "refs/heads/main"); got == initial || got == "" {
		t.Fatalf("main did not move: %q", got)
	}
	f.ExpectOnly(t, forgetest.Route(http.MethodGet, "/repos/acme/app/git/ref/heads/cloudfield/fix-it"), forgetest.Route(http.MethodGet, "/repos/acme/app/pulls"), forgetest.Route(http.MethodPost, "/repos/acme/app/pulls"),
		forgetest.Route(http.MethodGet, "/repos/acme/app/pulls/1"), forgetest.Route(http.MethodPut, "/repos/acme/app/pulls/1/merge"))
	requests := f.Requests()
	for _, r := range requests {
		if r.Host != "api.github.com" || r.Authorization != "Bearer "+forgetest.Token || r.Review {
			t.Fatalf("request %+v", r)
		}
	}
	if counting.sent != len(requests) {
		t.Fatalf("the writer sent %d requests and the fake recorded %d", counting.sent, len(requests))
	}
	if len(dialled) == 0 || slices.ContainsFunc(dialled, func(addr string) bool { return addr != "api.github.com:443" }) {
		t.Fatalf("dialled %v", dialled)
	}
}
