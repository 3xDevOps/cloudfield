package github

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// Links a reply may carry for acme/app#7 that are not its address.
var otherPullLinks = map[string]string{
	"host":       "https://github.example/acme/app/pull/7",
	"scheme":     "http://github.com/acme/app/pull/7",
	"repository": "https://github.com/acme/other/pull/7",
	"number":     "https://github.com/acme/app/pull/8",
	"userinfo":   "https://someone@github.com/acme/app/pull/7",
	"suffix":     "https://github.com/acme/app/pull/7/files",
}

const acmePull = "https://github.com/acme/app/pull/7"

func pullLinks() map[string]string {
	links := map[string]string{"right": acmePull}
	for name, link := range otherPullLinks {
		links[name] = link
	}
	return links
}

func TestPullRequestLinkHasTheRepositorysForm(t *testing.T) {
	for name, link := range pullLinks() {
		s, _ := newTestService(t, nativeCredentials(), func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/user" {
				return accountResponse(), nil
			}
			return jsonResponse(http.StatusOK, `{"number":7,"html_url":"`+link+`","state":"open","title":"Fix login","draft":false,"merged_at":null,"head":{"ref":"fix-login"},"base":{"ref":"main"}}`), nil
		})
		if _, pr, err := s.PullRequest(context.Background(), "member-1", "acme/app", 7); err != nil || pr.URL != acmePull {
			t.Fatalf("%s: pull request link = %q, %v", name, pr.URL, err)
		}
	}
}

func TestSessionPullRequestLinkHasTheRepositorysForm(t *testing.T) {
	for name, link := range pullLinks() {
		s, _ := newTestService(t, nativeCredentials(), func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/user" {
				return accountResponse(), nil
			}
			return jsonResponse(http.StatusOK, `{"total_count":1,"incomplete_results":false,"items":[{"number":7,"html_url":"`+link+`","state":"open","title":"Fix login",`+
				`"repository_url":"https://api.github.com/repos/acme/app","body":"Opened from Cloudfield session run-abc","created_at":"2026-11-30T09:00:00Z",`+
				`"user":{"login":"octocat"},"pull_request":{"merged_at":null}}]}`), nil
		})
		got, err := s.SessionPullRequests(context.Background(), "member-1", "run-abc")
		if err != nil || len(got) != 1 || got[0].URL != acmePull {
			t.Fatalf("%s: session pull requests = %+v, %v", name, got, err)
		}
	}
}

func TestSnapshotLinksHaveTheRepositorysForm(t *testing.T) {
	for _, tc := range []struct {
		name, pull, check, status string
		pass                      bool
	}{
		{"right", acmePull, "https://github.com/acme/app/actions/runs/5/job/6", "https://ci.example.test/deploy/1", true},
		{"app run", acmePull, "https://github.com/Acme/App/runs/1", "https://ci.example.test:8443/deploy/1?attempt=2", true},
		{"host", otherPullLinks["host"], "https://github.example/acme/app/runs/1", "https://:443/report", false},
		{"scheme", otherPullLinks["scheme"], "http://github.com/acme/app/runs/1", "http://ci.example.test/deploy/1", false},
		{"repository", otherPullLinks["repository"], "https://github.com/acme/other/runs/1", "javascript:void(0)", false},
		{"userinfo", otherPullLinks["userinfo"], "https://someone@github.com/acme/app/runs/1", "https://someone@ci.example.test/deploy/1", false},
		{"suffix", otherPullLinks["suffix"], "https://github.com/acme/app/runs/1/more", "ci.example.test/deploy/1", false},
		{"long s", "https://github.com/acme/app/pull/7", "https://github.com/acme/\u017fapp/runs/1", "https:///deploy/1", false},
	} {
		f := newFakeGitHub(t)
		standardPR(f)
		f.bodies[pullPath] = strings.Replace(pullBody("open", "null"), acmePull, tc.pull, 1)
		f.bodies[checksPage1] = checkRunsBody(strings.Replace(checkRun(1, "build", "completed", "success"), "https://github.com/acme/app/runs/1", tc.check, 1))
		f.bodies[statusPage1] = fmt.Sprintf(`{"state":"success","statuses":[{"id":11,"context":"deploy","state":"success","target_url":%q,"updated_at":"2026-10-26T10:00:00Z"}]}`, tc.status)
		s := snapshotService(t, f)
		snap, err := s.PullRequestSnapshot(t.Context(), testToken, "acme/app", 7, nil)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		check, status := tc.check, tc.status
		if !tc.pass {
			check, status = "", ""
		}
		if snap.URL != acmePull || snap.CheckRuns[0].URL != check || snap.Statuses[0].TargetURL != status {
			t.Fatalf("%s: links = %q %q %q", tc.name, snap.URL, snap.CheckRuns[0].URL, snap.Statuses[0].TargetURL)
		}
	}
}

func TestSnapshotLinksFromAnEarlierReadHaveTheRepositorysForm(t *testing.T) {
	f := newFakeGitHub(t)
	standardPR(f)
	f.bodies[statusPage1] = `{"state":"success","statuses":[{"id":11,"context":"deploy","state":"success","target_url":"https://ci.example.test/deploy/1","updated_at":"2026-10-26T10:00:00Z"}]}`
	s := snapshotService(t, f)
	prev, err := s.PullRequestSnapshot(t.Context(), testToken, "acme/app", 7, nil)
	if err != nil {
		t.Fatal(err)
	}
	prev.URL, prev.CheckRuns[0].URL, prev.Statuses[0].TargetURL = otherPullLinks["host"], "https://github.example/acme/app/runs/1", "http://ci.example.test/deploy/1"
	notModified := f.notMod
	snap, err := s.PullRequestSnapshot(t.Context(), testToken, "acme/app", 7, &prev)
	if err != nil || f.notMod == notModified {
		t.Fatalf("second read = %v, %d unchanged pages", err, f.notMod-notModified)
	}
	if snap.URL != acmePull || snap.CheckRuns[0].URL != "" || snap.Statuses[0].TargetURL != "" {
		t.Fatalf("links kept from the earlier read = %q %q %q", snap.URL, snap.CheckRuns[0].URL, snap.Statuses[0].TargetURL)
	}
}

func TestCheckLogDetailsLinkIsAnHTTPSAddress(t *testing.T) {
	for link, kept := range map[string]bool{
		"https://ci.example/runs/11":         true,
		"http://ci.example/runs/11":          false,
		"https://someone@ci.example/runs/11": false,
		"https://:443/runs/11":               false,
		"javascript:void(0)":                 false,
	} {
		s, _ := newTestService(t, nativeCredentials(), nil)
		f := newLogGitHub(t, s)
		f.bodies[checkRunPath] = strings.Replace(checkRunBody(headSHA, "other-ci"), "https://ci.example/runs/11", link, 1)
		_, l, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 1024, pass)
		want := link
		if !kept {
			want = ""
		}
		if err != nil || l.DetailsURL != want {
			t.Fatalf("details link %q = %q, %v", link, l.DetailsURL, err)
		}
	}
}
