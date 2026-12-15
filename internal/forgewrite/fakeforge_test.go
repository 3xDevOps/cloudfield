package forgewrite_test

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/forgetest"
	"github.com/3xDevOps/cloudfield/internal/forgewrite"
	"github.com/3xDevOps/cloudfield/internal/github"
)

type forgeLogin struct{}

func (forgeLogin) Credentials(context.Context, domain.MemberID) (string, github.Account, error) {
	return forgetest.Token, github.Account{ID: 1, Login: forgetest.Login}, nil
}

// TestForgeWriterOnTheFakeForge opens, finds and merges a session's pull
// request on the fake forge through api.github.com's name, and asserts the
// forge received only those calls.
func TestForgeWriterOnTheFakeForge(t *testing.T) {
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

	s := forgewrite.New(forgeLogin{}, forgewrite.WithAPI("https://api.github.com", f.Transport()))
	target := forgewrite.Target{Repository: "acme/app", HeadBranch: "cloudfield/fix-it", BaseBranch: "main", Member: "mem-1", Run: "run-abc", Login: forgetest.Login}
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
	f.ExpectOnly(t, forgetest.Route(http.MethodGet, "/repos/acme/app/pulls"), forgetest.Route(http.MethodPost, "/repos/acme/app/pulls"),
		forgetest.Route(http.MethodGet, "/repos/acme/app/pulls/1"), forgetest.Route(http.MethodPut, "/repos/acme/app/pulls/1/merge"))
	for _, r := range f.Requests() {
		if r.Host != "api.github.com" || r.Authorization != "Bearer "+forgetest.Token || r.Review {
			t.Fatalf("request %+v", r)
		}
	}
}
