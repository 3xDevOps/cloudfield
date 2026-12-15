package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const detailsPath = "/repos/acme/app/pulls/7"

func detailsBody(changed int) string {
	return fmt.Sprintf(`{"number":7,"title":"Fix login","state":"open","merged_at":null,"head":{"ref":"fix-login","sha":%q},`+
		`"additions":120,"deletions":30,"changed_files":%d}`, headSHA, changed)
}

func filesBody(from, n int) string {
	files := make([]string, n)
	for i := range files {
		files[i] = fmt.Sprintf(`{"filename":"src/f%d.go","status":"modified","additions":2,"deletions":1}`, from+i)
	}
	return "[" + strings.Join(files, ",") + "]"
}

func detailsGitHub(t *testing.T, changed int) *fakeGitHub {
	f := newFakeGitHub(t)
	f.bodies["/user"] = `{"id":42,"login":"octocat"}`
	f.bodies[detailsPath] = detailsBody(changed)
	f.bodies["/repos/acme/app/commits/"+headSHA+"/check-runs?per_page=100"] = `{"total_count":2,"check_runs":[` +
		`{"id":11,"name":"test","status":"completed","conclusion":"failure","app":{"id":15368,"name":"GitHub Actions"}},` +
		`{"id":12,"name":"lint","status":"in_progress","conclusion":null,"app":{"id":15368,"name":"GitHub Actions"}}]}`
	return f
}

func pass(context.Context) error { return nil }

// TestDetailsListHeadCheckIDs: the details of a pull request name each
// check run on its head commit by id, with its app.
func TestDetailsListHeadCheckIDs(t *testing.T) {
	f := detailsGitHub(t, 3)
	s, _ := newTestService(t, nativeCredentials(), f.serve)
	account, d, err := s.MemberPullDetails(t.Context(), "member-1", "acme/app", 7, 0, pass)
	if err != nil {
		t.Fatal(err)
	}
	want := []CheckRun{{ID: 11, Name: "test", Status: "completed", Conclusion: "failure", App: "GitHub Actions", AppID: 15368},
		{ID: 12, Name: "lint", Status: "in_progress", App: "GitHub Actions", AppID: 15368}}
	if account.Login != "octocat" || d.HeadSHA != headSHA || d.State != "open" || d.Additions != 120 || d.Deletions != 30 || d.ChangedFiles != 3 ||
		d.ChecksTotal != 2 || fmt.Sprint(d.Checks) != fmt.Sprint(want) || d.Files != nil {
		t.Fatalf("details = %+v as %+v; want the head's check ids and no files", d, account)
	}
}

// TestFilesPageAtAHundred: one read lists at most a hundred files and
// names the next page while more remain.
func TestFilesPageAtAHundred(t *testing.T) {
	f := detailsGitHub(t, 150)
	f.bodies[detailsPath+"/files?page=1&per_page=100"] = filesBody(0, 100)
	f.bodies[detailsPath+"/files?page=2&per_page=100"] = filesBody(100, 50)
	s, _ := newTestService(t, nativeCredentials(), f.serve)
	_, first, err := s.MemberPullDetails(t.Context(), "member-1", "acme/app", 7, 1, pass)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Files) != 100 || first.NextFilesPage != 2 || first.Files[0] != (PullFile{Path: "src/f0.go", Status: "modified", Additions: 2, Deletions: 1}) {
		t.Fatalf("page 1 = %d files, next %d, first %+v; want 100 and page 2 next", len(first.Files), first.NextFilesPage, first.Files[0])
	}
	_, second, err := s.MemberPullDetails(t.Context(), "member-1", "acme/app", 7, 2, pass)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Files) != 50 || second.NextFilesPage != 0 || second.Files[0].Path != "src/f100.go" {
		t.Fatalf("page 2 = %d files, next %d; want the last 50 and no next page", len(second.Files), second.NextFilesPage)
	}
}

// TestFilesOfAMovedPullRequestAreRefused: a push between the pull
// request's metadata and its files fails the read, which names the change,
// rather than pairing one head with another's files.
func TestFilesOfAMovedPullRequestAreRefused(t *testing.T) {
	f := detailsGitHub(t, 1)
	f.bodies[detailsPath+"/files?page=1&per_page=100"] = filesBody(0, 100)
	moved := strings.Replace(detailsBody(101), headSHA, "89abcdef0123456789abcdef0123456789abcdef", 1)
	s, _ := newTestService(t, nativeCredentials(), func(r *http.Request) (*http.Response, error) {
		resp, err := f.serve(r)
		if strings.HasSuffix(r.URL.Path, "/files") {
			f.bodies[detailsPath] = moved
		}
		return resp, err
	})
	_, d, err := s.MemberPullDetails(t.Context(), "member-1", "acme/app", 7, 1, pass)
	if err == nil || err.Error() != "github: pull request acme/app#7 changed while it was read; read it again" {
		t.Fatalf("read across a push = %d files, %v; want it refused as changed", len(d.Files), err)
	}
}

// TestPullDetailsChecksBeforeEveryRequest: check runs before each request,
// so one that fails stops the read before the request after it.
func TestPullDetailsChecksBeforeEveryRequest(t *testing.T) {
	f := detailsGitHub(t, 3)
	f.bodies[detailsPath+"/files?page=1&per_page=100"] = filesBody(0, 3)
	s, _ := newTestService(t, nativeCredentials(), f.serve)
	revoked := errors.New("revoked")
	checks := 0
	_, _, err := s.MemberPullDetails(t.Context(), "member-1", "acme/app", 7, 1, func(context.Context) error {
		if checks++; checks == 4 {
			return revoked
		}
		return nil
	})
	if !errors.Is(err, revoked) || len(f.requests) != 3 || strings.Contains(strings.Join(f.requests, " "), "/files") {
		t.Fatalf("read revoked before the files = %v after %q; want the check's error and no files request", err, f.requests)
	}
}

// TestSignOutStopsTheNextPRRead: each read takes the sign-in from the
// member's home, so removing it stops the next read before GitHub.
func TestSignOutStopsTheNextPRRead(t *testing.T) {
	f := detailsGitHub(t, 3)
	s, home := newTestService(t, nativeCredentials(), f.serve)
	if _, _, err := s.MemberPullDetails(t.Context(), "member-1", "acme/app", 7, 0, pass); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, credentialPath)); err != nil {
		t.Fatal(err)
	}
	before := len(f.requests)
	if _, _, err := s.MemberPullDetails(t.Context(), "member-1", "acme/app", 7, 0, pass); !errors.Is(err, ErrNoLogin) || len(f.requests) != before {
		t.Fatalf("read after sign-out = %v, requests %q; want no login and no request", err, f.requests[before:])
	}
}

// TestPRReadMakesNoHome: a member with no home reads no sign-in, and the
// read leaves them without one.
func TestPRReadMakesNoHome(t *testing.T) {
	f := detailsGitHub(t, 3)
	s, first := newTestService(t, "", f.serve)
	home := filepath.Join(filepath.Dir(first), "member-2")
	if _, _, err := s.MemberPullDetails(t.Context(), "member-2", "acme/app", 7, 0, pass); !errors.Is(err, ErrNoLogin) {
		t.Fatalf("read without a home = %v, want no login", err)
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("home after the read: %v, want none", err)
	}
	if _, _, err := s.MemberCheckLog(t.Context(), "member-2", "acme/app", 7, 11, 1024, pass); !errors.Is(err, ErrNoLogin) {
		t.Fatalf("check log without a home = %v, want no login", err)
	}
	if _, _, err := s.MemberMergeQueue(t.Context(), "member-2", "acme/app", 7, pass); !errors.Is(err, ErrNoLogin) {
		t.Fatalf("merge queue without a home = %v, want no login", err)
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("home after the check log and merge queue reads: %v, want none", err)
	}
}

// TestEnterpriseOnlySignInIsNoLogin: a sign-in with no github.com account
// reads as no login, keeping what it lacks in the error.
func TestEnterpriseOnlySignInIsNoLogin(t *testing.T) {
	f := detailsGitHub(t, 3)
	s, _ := newTestService(t, "ghe.example.com:\n  user: octocat\n  oauth_token: gho_test_only_enterprise\n", f.serve)
	_, _, err := s.MemberPullDetails(t.Context(), "member-1", "acme/app", 7, 0, pass)
	if !errors.Is(err, ErrNoLogin) || !strings.Contains(err.Error(), "no active github.com account in native gh credentials") || len(f.requests) != 0 {
		t.Fatalf("read with only an enterprise sign-in = %v, requests %q; want no login before GitHub", err, f.requests)
	}
}

// TestAccountSwitchChangesReadAs: a read after the member switched their
// GitHub account reads as the new one, with its token.
func TestAccountSwitchChangesReadAs(t *testing.T) {
	const second = "gho_test_only_second_credential"
	logins := map[string]string{testToken: "octocat", second: "hubot"}
	var seen []string
	s, home := newTestService(t, nativeCredentials(), func(r *http.Request) (*http.Response, error) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		seen = append(seen, token)
		switch r.URL.Path {
		case "/user":
			return jsonResponse(http.StatusOK, fmt.Sprintf(`{"id":%d,"login":%q}`, len(logins[token]), logins[token])), nil
		case detailsPath:
			return jsonResponse(http.StatusOK, detailsBody(1)), nil
		}
		return jsonResponse(http.StatusOK, `{"total_count":0,"check_runs":[]}`), nil
	})
	if account, _, err := s.MemberPullDetails(t.Context(), "member-1", "acme/app", 7, 0, pass); err != nil || account.Login != "octocat" {
		t.Fatalf("first read as %+v, %v; want octocat", account, err)
	}
	if err := os.WriteFile(filepath.Join(home, credentialPath), []byte("github.com:\n  user: hubot\n  oauth_token: "+second+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	seen = nil
	account, _, err := s.MemberPullDetails(t.Context(), "member-1", "acme/app", 7, 0, pass)
	if err != nil || account.Login != "hubot" || strings.Contains(strings.Join(seen, " "), testToken) {
		t.Fatalf("read after the switch as %+v, %v, tokens %q; want hubot with only its token", account, err, seen)
	}
}
