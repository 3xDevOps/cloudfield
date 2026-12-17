package github

import (
	"net/http"
	"strings"
	"testing"
)

func TestPullHeadRequiresOpenPRInSelectedRepository(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	const valid = `{"number":9,"state":"open","title":"Review this","head":{"sha":"` + sha + `","ref":"topic","repo":{"full_name":"fork/project"}},"base":{"ref":"release","repo":{"full_name":"team/project"}}}`
	body := valid
	s, _ := newTestService(t, nativeCredentials(), func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/user":
			return accountResponse(), nil
		case "/repos/team/project/pulls/9":
			return jsonResponse(200, body), nil
		case "/repos/team/project/pulls":
			if r.URL.Query().Get("page") != "2" || strings.Contains(r.URL.RawQuery, "topic") {
				t.Fatalf("PR search leaked the workspace query or lost the page: %s", r.URL)
			}
			resp := jsonResponse(200, "["+body+"]")
			resp.Header.Set("Link", `<https://api.github.com/repos/team/project/pulls?page=3>; rel="next"`)
			return resp, nil
		}
		t.Fatalf("unexpected API path: %s", r.URL.Path)
		return nil, nil
	})
	pr, tip, err := s.PullHead(t.Context(), "member-1", "team/project", 9)
	if err != nil || tip != sha || pr.HeadRepository != "fork/project" || pr.HeadBranch != "topic" || pr.BaseBranch != "release" {
		t.Fatalf("fork PR = %+v, %q, %v", pr, tip, err)
	}
	page, more, err := s.OpenPulls(t.Context(), "member-1", "team/project", "topic", 2)
	if err != nil || !more || len(page) != 1 || page[0] != pr {
		t.Fatalf("search = %+v, more %v, %v", page, more, err)
	}
	for _, bad := range []string{strings.Replace(valid, "open", "closed", 1), strings.Replace(valid, "team/project", "other/project", 1), strings.Replace(valid, sha, "main", 1)} {
		body = bad
		if _, _, err := s.PullHead(t.Context(), "member-1", "team/project", 9); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
