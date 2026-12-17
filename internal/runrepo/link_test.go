package runrepo

import (
	"context"
	"strings"
	"testing"
)

// Links a reply may carry that are not the address they stand for.
var otherLinks = map[string]string{
	"host":       "https://github.example/upstream/project/pull/42",
	"scheme":     "http://github.com/upstream/project/pull/42",
	"repository": "https://github.com/upstream/other/pull/42",
	"number":     "https://github.com/upstream/project/pull/43",
	"userinfo":   "https://someone@github.com/upstream/project/pull/42",
	"suffix":     "https://github.com/upstream/project/pull/42/files",
	"query":      "https://github.com/upstream/project/pull/42?tab=files",
}

func TestPullRequestLinkHasTheRepositorysForm(t *testing.T) {
	const want = "https://github.com/upstream/project/pull/42"
	s, run, expected := newRepo(t)
	f := newGitHubFixture(expected.Head)
	s.exec = githubExec(t, f)
	links := map[string]string{"right": want}
	for name, link := range otherLinks {
		links[name] = link
	}
	for name, link := range links {
		f.mu.Lock()
		f.pullLink, f.prs, f.posts = link, nil, 0
		f.mu.Unlock()
		created, err := s.CreatePR(t.Context(), run, PRCreateRequest{Expected: expected, Target: f.target, Title: "Publish", Body: "Reviewed"})
		if err != nil || !created.Created || created.PullRequest.URL != want {
			t.Fatalf("%s: created link = %+v, %v", name, created.PullRequest, err)
		}
		found, err := s.LookupPR(t.Context(), run, f.target)
		if err != nil || found.PullRequest == nil || found.PullRequest.URL != want {
			t.Fatalf("%s: looked-up link = %+v, %v", name, found.PullRequest, err)
		}
	}
}

func TestReadPullRequestLinkHasTheRepositorysForm(t *testing.T) {
	const want = "https://github.com/acme/app/pull/7"
	run := Execution{ContainerID: "test", WorkDir: "/work", Authorize: func(context.Context, bool) error { return nil }}
	links := map[string]string{"right": want}
	for name, link := range otherLinks {
		links[name] = link
	}
	for name, link := range links {
		var calls [][]string
		s := New(fakeGH(func() (int, string) { return 0, "" }, strings.Replace(openPull, want, link, 1), &calls))
		result, err := s.MergePR(t.Context(), run, PRMergeRequest{Repository: "acme/app", Number: 7, Method: "squash", ExpectedHead: "0123456789abcdef0123456789abcdef01234567"})
		if err != nil || result.PullRequest == nil || result.PullRequest.URL != want {
			t.Fatalf("%s: read link = %+v, %v", name, result.PullRequest, err)
		}
	}
	var calls [][]string
	s := New(fakeGH(func() (int, string) { return 0, "" }, strings.Replace(openPull, `"number":7`, `"number":8`, 1), &calls))
	result, err := s.MergePR(t.Context(), run, PRMergeRequest{Repository: "acme/app", Number: 7, Method: "squash", ExpectedHead: "0123456789abcdef0123456789abcdef01234567"})
	if err == nil || result.PullRequest != nil {
		t.Fatalf("reply for another number = %+v, %v", result.PullRequest, err)
	}
	for _, other := range []string{"acme/other", "acme/ap\u017f"} {
		s = New(fakeGH(func() (int, string) { return 0, "" }, strings.Replace(openPull, `"base":{"ref":"main","repo":{"full_name":"acme/app"}}`, `"base":{"ref":"main","repo":{"full_name":"`+other+`"}}`, 1), &calls))
		result, err = s.MergePR(t.Context(), run, PRMergeRequest{Repository: "acme/app", Number: 7, Method: "squash", ExpectedHead: "0123456789abcdef0123456789abcdef01234567"})
		if err == nil || result.PullRequest != nil {
			t.Fatalf("reply for %s = %+v, %v", other, result.PullRequest, err)
		}
	}
	s = New(fakeGH(func() (int, string) { return 0, "" }, strings.Replace(openPull, `"base":{"ref":"main","repo":{"full_name":"acme/app"}}`, `"base":{"ref":"main","repo":{"full_name":"ACME/App"}}`, 1), &calls))
	result, err = s.MergePR(t.Context(), run, PRMergeRequest{Repository: "acme/app", Number: 7, Method: "squash", ExpectedHead: "0123456789abcdef0123456789abcdef01234567"})
	if err != nil || result.PullRequest == nil || result.PullRequest.Target.Repository != "acme/app" || result.PullRequest.URL != want {
		t.Fatalf("reply spelling the repository in capitals = %+v, %v", result.PullRequest, err)
	}
}

func TestLookupMatchesRepositoryCaseOverAZOnly(t *testing.T) {
	s, run, expected := newRepo(t)
	f := newGitHubFixture(expected.Head)
	s.exec = githubExec(t, f)
	f.target.Repository = "upstream/kit"
	for name, base := range map[string]string{"long s": "up\u017ftream/kit", "kelvin": "upstream/\u212ait", "right": "Upstream/Kit"} {
		pr := f.pull(42, f.target.HeadRepository)
		pr.Base.Repo.FullName = base
		f.mu.Lock()
		f.prs = []githubPR{pr}
		f.mu.Unlock()
		found, err := s.LookupPR(t.Context(), run, f.target)
		if name == "right" {
			if err != nil || found.PullRequest == nil || found.PullRequest.URL != "https://github.com/upstream/kit/pull/42" {
				t.Fatalf("%s: lookup = %+v, %v", name, found.PullRequest, err)
			}
		} else if err != nil || found.PullRequest != nil {
			t.Fatalf("%s: lookup = %+v, %v", name, found.PullRequest, err)
		}
	}
}

func TestFeedbackLinksHaveTheRepositorysForm(t *testing.T) {
	s, run, expected := newRepo(t)
	f := newGitHubFixture(expected.Head)
	f.prs = []githubPR{f.pull(42, f.target.HeadRepository)}
	s.exec = githubExec(t, f)
	for _, tc := range []struct {
		name, check, comment string
		pass                 bool
	}{
		{"actions job", "https://github.com/upstream/project/actions/runs/5/job/6", "https://github.com/upstream/project/pull/42#discussion_r72", true},
		{"app run", "https://github.com/Upstream/Project/runs/9", "https://github.com/upstream/project/pull/42#issuecomment-8", true},
		{"review", "https://github.com/upstream/project/runs/9", "https://github.com/upstream/project/pull/42#pullrequestreview-7", true},
		{"host", "https://github.example/upstream/project/runs/9", "https://github.example/upstream/project/pull/42#issuecomment-8", false},
		{"scheme", "http://github.com/upstream/project/runs/9", "http://github.com/upstream/project/pull/42#issuecomment-8", false},
		{"repository", "https://github.com/upstream/other/runs/9", "https://github.com/upstream/other/pull/42#issuecomment-8", false},
		{"number", "https://github.com/upstream/project/runs/9x", "https://github.com/upstream/project/pull/43#issuecomment-8", false},
		{"userinfo", "https://someone@github.com/upstream/project/runs/9", "https://someone@github.com/upstream/project/pull/42#issuecomment-8", false},
		{"suffix", "https://github.com/upstream/project/runs/9/more", "https://github.com/upstream/project/pull/42#issuecomment-8/more", false},
		{"long s", "https://github.com/up\u017ftream/project/runs/9", "https://github.com/up\u017ftream/project/pull/42#issuecomment-8", false},
	} {
		f.mu.Lock()
		f.checkLink, f.commentLink = tc.check, tc.comment
		f.comments = []map[string]any{{"id": 8, "user": map[string]string{"login": "commenter"}, "body": "Looks right", "html_url": tc.comment, "created_at": "2026-09-25T10:00:00Z"}}
		f.mu.Unlock()
		result, err := s.PRFeedback(t.Context(), run, f.target, 0)
		if err != nil || len(result.Checks) != 2 || len(result.Comments) != 1 || len(result.ReviewComments) != 1 {
			t.Fatalf("%s: feedback = %+v, %v", tc.name, result, err)
		}
		check, comment, inline := tc.check, tc.comment, tc.comment
		if !tc.pass {
			check, comment, inline = "", "", ""
		}
		if result.Checks[0].URL != check || result.Comments[0].URL != comment || result.ReviewComments[0].URL != inline {
			t.Fatalf("%s: links = %q %q %q", tc.name, result.Checks[0].URL, result.Comments[0].URL, result.ReviewComments[0].URL)
		}
	}
	for link, pass := range map[string]bool{
		"https://ci.example.test/deploy/1?attempt=2": true,
		"http://ci.example.test/deploy/1":            false,
		"https://someone@ci.example.test/deploy/1":   false,
		"https:///deploy/1":                          false,
		"javascript:void(0)":                         false,
		"https://:443/report":                        false,
		"ci.example.test/deploy/1":                   false,
	} {
		f.mu.Lock()
		f.statusLink = link
		f.mu.Unlock()
		result, err := s.PRFeedback(t.Context(), run, f.target, 0)
		if err != nil || len(result.Checks) != 2 {
			t.Fatalf("%s: feedback = %+v, %v", link, result, err)
		}
		want := link
		if !pass {
			want = ""
		}
		if result.Checks[1].URL != want {
			t.Fatalf("status link %q passed on as %q", link, result.Checks[1].URL)
		}
	}
}
