package forgetest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/forgetest"
)

func TestFakeForgeServesPushAndFetch(t *testing.T) {
	f := forgetest.New(t)
	initial := f.CreateRepo("acme/app", forgetest.RepoOptions{Private: true, Protected: []string{"release"}})
	f.CreateRepo("acme/open", forgetest.RepoOptions{})
	work := t.TempDir()
	auth := "http.extraHeader=Authorization: " + forgetest.BasicAuth(forgetest.Token)

	clone := filepath.Join(work, "clone")
	git(t, f, work, "-c", auth, "clone", "-q", f.GitURL("acme/app"), clone)
	if got := strings.TrimSpace(git(t, f, clone, "rev-parse", "HEAD")); got != initial {
		t.Fatalf("cloned HEAD = %s, want %s", got, initial)
	}
	if err := os.WriteFile(filepath.Join(clone, "work.txt"), []byte("work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, f, clone, "add", "work.txt")
	git(t, f, clone, "commit", "-q", "-m", "work")
	head := strings.TrimSpace(git(t, f, clone, "rev-parse", "HEAD"))
	git(t, f, clone, "-c", auth, "push", "-q", "origin", "HEAD:refs/heads/cloudfield/run-a")
	if got := f.Ref("acme/app", "refs/heads/cloudfield/run-a"); got != head {
		t.Fatalf("pushed branch = %q, want %s", got, head)
	}
	if got := f.Ref("acme/app", "refs/heads/main"); got != initial {
		t.Fatalf("main moved to %q", got)
	}

	again := filepath.Join(work, "again")
	git(t, f, work, "-c", auth, "clone", "-q", "--branch", "cloudfield/run-a", f.GitURL("acme/app"), again)
	if got := strings.TrimSpace(git(t, f, again, "rev-parse", "HEAD")); got != head {
		t.Fatalf("fetched branch = %s, want %s", got, head)
	}

	out, err := gitErr(f, work, "clone", "-q", f.GitURL("acme/app"), filepath.Join(work, "anonymous"))
	if err == nil {
		t.Fatalf("private clone without a token succeeded: %s", out)
	}
	git(t, f, work, "clone", "-q", f.GitURL("acme/open"), filepath.Join(work, "public"))

	out, err = gitErr(f, clone, "push", "origin", "HEAD:refs/heads/cloudfield/run-b")
	if err == nil {
		t.Fatalf("push without a token succeeded: %s", out)
	}
	wrong := "http.extraHeader=Authorization: " + forgetest.BasicAuth("forgetest-wrong-token")
	out, err = gitErr(f, clone, "-c", wrong, "push", "origin", "HEAD:refs/heads/cloudfield/run-b")
	if err == nil {
		t.Fatalf("push with a wrong token succeeded: %s", out)
	}
	if got := f.Ref("acme/app", "refs/heads/cloudfield/run-b"); got != "" {
		t.Fatalf("refused push created the branch at %s", got)
	}

	out, err = gitErr(f, clone, "-c", auth, "push", "origin", "HEAD:refs/heads/release")
	if err == nil {
		t.Fatalf("push to a protected branch succeeded: %s", out)
	}
	if !strings.Contains(out, "forgetest: refs/heads/release is protected") || !strings.Contains(out, forgetest.Token) && !strings.Contains(out, forgetest.BasicAuth(forgetest.Token)) {
		t.Fatalf("protected-branch refusal does not name the ref and echo the authorization header:\n%s", out)
	}
	if got := f.Ref("acme/app", "refs/heads/release"); got != "" {
		t.Fatalf("protected branch created at %s", got)
	}

	var pushes, anonymous int
	for _, r := range f.Requests() {
		if r.Listener != "forge" || r.Review {
			t.Errorf("unexpected request %+v", r)
		}
		if r.Method == http.MethodPost && r.Path == "/acme/app.git/git-receive-pack" && r.Authorization == forgetest.BasicAuth(forgetest.Token) {
			pushes++
		}
		if r.Path == "/acme/open.git/info/refs" && r.Authorization == "" {
			anonymous++
		}
	}
	if pushes != 2 {
		t.Errorf("recorded %d authorized receive-pack posts, want 2 (branch, protected branch)", pushes)
	}
	if anonymous == 0 {
		t.Error("the anonymous public fetch was not recorded without an authorization header")
	}
}

func TestFakeForgeServesPullRequestCalls(t *testing.T) {
	f := forgetest.New(t)
	f.CreateRepo("acme/app", forgetest.RepoOptions{WorkflowDefault: "write"})
	f.CreateRepo("acme/hidden", forgetest.RepoOptions{WorkflowStatus: http.StatusForbidden})
	work := t.TempDir()
	auth := "http.extraHeader=Authorization: " + forgetest.BasicAuth(forgetest.Token)
	clone := filepath.Join(work, "clone")
	git(t, f, work, "-c", auth, "clone", "-q", f.GitURL("acme/app"), clone)
	if err := os.WriteFile(filepath.Join(clone, "work.txt"), []byte("work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, f, clone, "add", "work.txt")
	git(t, f, clone, "commit", "-q", "-m", "work")
	head := strings.TrimSpace(git(t, f, clone, "rev-parse", "HEAD"))
	git(t, f, clone, "-c", auth, "push", "-q", "origin", "HEAD:refs/heads/cloudfield/run-a")
	base := f.Ref("acme/app", "refs/heads/main")

	var user struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	call(t, f, forgetest.Token, http.MethodGet, "/user", nil, http.StatusOK, &user)
	if user.Login != forgetest.Login || user.ID <= 0 {
		t.Fatalf("/user = %+v", user)
	}
	call(t, f, "", http.MethodGet, "/user", nil, http.StatusUnauthorized, nil)
	call(t, f, "forgetest-wrong-token", http.MethodGet, "/user", nil, http.StatusUnauthorized, nil)

	var repo struct {
		FullName      string `json:"full_name"`
		Name          string `json:"name"`
		DefaultBranch string `json:"default_branch"`
		Permissions   struct {
			Push bool `json:"push"`
		} `json:"permissions"`
	}
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app", nil, http.StatusOK, &repo)
	if repo.FullName != "acme/app" || repo.Name != "app" || repo.DefaultBranch != "main" || !repo.Permissions.Push {
		t.Fatalf("repository = %+v", repo)
	}
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/none", nil, http.StatusNotFound, nil)

	var workflow struct {
		Default string `json:"default_workflow_permissions"`
	}
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/actions/permissions/workflow", nil, http.StatusOK, &workflow)
	if workflow.Default != "write" {
		t.Fatalf("workflow default = %q, want write", workflow.Default)
	}
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/hidden/actions/permissions/workflow", nil, http.StatusForbidden, nil)

	type pull struct {
		Number    int    `json:"number"`
		URL       string `json:"html_url"`
		State     string `json:"state"`
		Body      string `json:"body"`
		Draft     bool   `json:"draft"`
		Merged    bool   `json:"merged"`
		Head      struct{ Ref, SHA string }
		Base      struct{ Ref string }
		Mergeable *bool `json:"mergeable"`
	}
	create := map[string]any{"title": "Work", "body": "Does work.\n\nOpened from Cloudfield session run-test", "head": "cloudfield/run-a", "base": "main", "draft": true}
	var opened pull
	call(t, f, forgetest.Token, http.MethodPost, "/repos/acme/app/pulls", create, http.StatusCreated, &opened)
	if opened.Number != 1 || opened.URL != "https://github.com/acme/app/pull/1" || opened.State != "open" || !opened.Draft ||
		opened.Head.Ref != "cloudfield/run-a" || opened.Head.SHA != head || opened.Base.Ref != "main" || !strings.HasSuffix(opened.Body, "run-test") {
		t.Fatalf("opened = %+v", opened)
	}
	call(t, f, forgetest.Token, http.MethodPost, "/repos/acme/app/pulls", create, http.StatusUnprocessableEntity, nil)
	missing := map[string]any{"title": "Missing", "head": "cloudfield/none", "base": "main"}
	call(t, f, forgetest.Token, http.MethodPost, "/repos/acme/app/pulls", missing, http.StatusUnprocessableEntity, nil)

	var found []pull
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/pulls?head=acme:cloudfield/run-a&state=open", nil, http.StatusOK, &found)
	if len(found) != 1 || found[0].Number != 1 {
		t.Fatalf("open pulls for head = %+v", found)
	}
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/pulls?head=acme:cloudfield/other", nil, http.StatusOK, &found)
	if len(found) != 0 {
		t.Fatalf("open pulls for another head = %+v", found)
	}

	var read pull
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/pulls/1", nil, http.StatusOK, &read)
	if read.Head.SHA != head || read.Mergeable == nil || !*read.Mergeable {
		t.Fatalf("read = %+v", read)
	}
	for _, path := range []string{
		"/repos/acme/app/commits/" + head + "/check-suites?per_page=100&page=1",
		"/repos/acme/app/commits/" + head + "/check-runs?per_page=100&page=1",
		"/repos/acme/app/commits/" + head + "/status?per_page=100&page=1",
		"/repos/acme/app/pulls/1/reviews?per_page=100&page=1",
		"/repos/acme/app/actions/runs?head_sha=" + head + "&per_page=100&page=1",
	} {
		var body json.RawMessage
		call(t, f, forgetest.Token, http.MethodGet, path, nil, http.StatusOK, &body)
	}

	draft := call(t, f, forgetest.Token, http.MethodPut, "/repos/acme/app/pulls/1/merge", map[string]any{"sha": head, "merge_method": "squash"}, http.StatusMethodNotAllowed, nil)
	if !strings.Contains(draft, "Pull Request is still a draft") || f.Ref("acme/app", "refs/heads/main") != base {
		t.Fatalf("merging a draft = %s, main = %s", draft, f.Ref("acme/app", "refs/heads/main"))
	}
	f.SetDraft("acme/app", 1, false)
	call(t, f, forgetest.Token, http.MethodPut, "/repos/acme/app/pulls/1/merge", map[string]any{"sha": base, "merge_method": "squash"}, http.StatusConflict, nil)
	if got := f.Ref("acme/app", "refs/heads/main"); got != base {
		t.Fatalf("a merge with a stale head moved main to %s", got)
	}
	var merged struct {
		SHA    string `json:"sha"`
		Merged bool   `json:"merged"`
	}
	call(t, f, forgetest.Token, http.MethodPut, "/repos/acme/app/pulls/1/merge", map[string]any{"sha": head, "merge_method": "squash"}, http.StatusOK, &merged)
	if !merged.Merged || f.Ref("acme/app", "refs/heads/main") != merged.SHA || merged.SHA == base {
		t.Fatalf("merge = %+v, main = %s", merged, f.Ref("acme/app", "refs/heads/main"))
	}
	tree := strings.TrimSpace(git(t, f, clone, "rev-parse", head+"^{tree}"))
	git(t, f, clone, "-c", auth, "fetch", "-q", "origin", "main")
	if got := strings.TrimSpace(git(t, f, clone, "rev-parse", "FETCH_HEAD^{tree}")); got != tree {
		t.Fatalf("merged tree = %s, want %s", got, tree)
	}
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/pulls/1", nil, http.StatusOK, &read)
	if read.State != "closed" || !read.Merged {
		t.Fatalf("after merge = %+v", read)
	}
	call(t, f, forgetest.Token, http.MethodPut, "/repos/acme/app/pulls/1/merge", map[string]any{"sha": head}, http.StatusMethodNotAllowed, nil)
	if prs := f.PullRequests("acme/app"); len(prs) != 1 || !prs[0].Merged || prs[0].Body != create["body"] {
		t.Fatalf("recorded pulls = %+v", prs)
	}

	f.Fail(http.MethodPost, "/repos/acme/app/pulls", http.StatusUnprocessableEntity)
	body := call(t, f, forgetest.Token, http.MethodPost, "/repos/acme/app/pulls", create, http.StatusUnprocessableEntity, nil)
	if !strings.Contains(body, forgetest.Token) {
		t.Fatalf("injected failure does not echo the authorization header: %s", body)
	}
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/pulls/2", nil, http.StatusNotFound, nil)
}

func TestFakeForgeRefusesReviewCalls(t *testing.T) {
	calls := []struct {
		method, path, body string
	}{
		{http.MethodPost, "/repos/acme/app/pulls/1/reviews", `{"event":"APPROVE"}`},
		{http.MethodPost, "/repos/acme/app/pulls/1/reviews/7/events", `{"event":"REQUEST_CHANGES"}`},
		{http.MethodPut, "/repos/acme/app/pulls/1/reviews/7/dismissals", `{"message":"no"}`},
		{http.MethodPut, "/repos/acme/app/pulls/1/reviews/7", `{"body":"edit"}`},
		{http.MethodDelete, "/repos/acme/app/pulls/1/reviews/7", ``},
		{http.MethodPost, "/graphql", `{"query":"mutation { addPullRequestReview(input: {pullRequestId: \"x\", event: APPROVE}) { clientMutationId } }"}`},
		{http.MethodPost, "/graphql", `{"query":"mutation { submitPullRequestReview(input: {}) { clientMutationId } }"}`},
		{http.MethodPost, "/graphql", `{"query":"mutation { dismissPullRequestReview(input: {}) { clientMutationId } }"}`},
	}
	for _, c := range calls {
		t.Run(c.method+" "+c.path+" "+c.body[:min(len(c.body), 30)], func(t *testing.T) {
			tb := &recordingTB{TB: t}
			f := forgetest.New(tb)
			f.CreateRepo("acme/app", forgetest.RepoOptions{})
			req, err := http.NewRequest(c.method, "https://api.github.com"+c.path, strings.NewReader(c.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+forgetest.Token)
			resp, err := f.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("status = %d, want 403", resp.StatusCode)
			}
			if errs := tb.errors(); len(errs) != 1 || !strings.Contains(errs[0], "review") {
				t.Errorf("test errors = %q, want one naming the review call", errs)
			}
			requests := f.Requests()
			if len(requests) != 1 || !requests[0].Review {
				t.Errorf("requests = %+v, want one marked Review", requests)
			}
		})
	}

	tb := &recordingTB{TB: t}
	f := forgetest.New(tb)
	f.CreateRepo("acme/app", forgetest.RepoOptions{})
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/pulls/1/reviews?per_page=100&page=1", nil, http.StatusNotFound, nil)
	resp, err := f.Client().Post("https://api.github.com/graphql", "application/json", strings.NewReader(`{"query":"{ viewer { login } }"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if errs := tb.errors(); len(errs) != 0 {
		t.Fatalf("a review read or a GraphQL read failed the test: %q", errs)
	}
	for _, r := range f.Requests() {
		if r.Review {
			t.Errorf("read marked as a review call: %+v", r)
		}
	}
}

func TestFakeForgeRecordsEveryRequestAndConnection(t *testing.T) {
	f := forgetest.New(t)
	if n := len(f.Requests()); n != 0 || f.Conns() != 0 {
		t.Fatalf("a new forge recorded %d requests and %d connections", n, f.Conns())
	}
	hosts := f.Hosts()
	for _, host := range []string{"github.com", "api.github.com", "raw.githubusercontent.com", "objects.githubusercontent.com"} {
		if !strings.HasPrefix(hosts[host], "127.0.0.1:") {
			t.Fatalf("host %s maps to %q, want a 127.0.0.1 address", host, hosts[host])
		}
	}
	if hosts["github.com"] != hosts["api.github.com"] || hosts["raw.githubusercontent.com"] == hosts["api.github.com"] {
		t.Fatalf("hosts = %v", hosts)
	}

	resp, err := f.Client().Get("https://raw.githubusercontent.com/acme/app/main/README.md")
	if err != nil {
		t.Fatal(err)
	}
	content, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(content), "/acme/app/main/README.md") {
		t.Fatalf("content = %d %q", resp.StatusCode, content)
	}
	if _, err := f.Client().Get("https://example.com/"); err == nil {
		t.Fatal("the forge's client reached a host the forge does not serve")
	}
	requests := f.Requests()
	if len(requests) != 1 || requests[0].Listener != "content" || requests[0].Host != "raw.githubusercontent.com" {
		t.Fatalf("requests = %+v", requests)
	}
	conns := f.Conns()
	if conns != 1 {
		t.Fatalf("connections = %d, want 1", conns)
	}
	f.ResetRequests()
	if len(f.Requests()) != 0 {
		t.Fatal("ResetRequests kept requests")
	}
}

func TestFakeForgeGitEnvReachesTheForgeByItsName(t *testing.T) {
	f := forgetest.New(t)
	initial := f.CreateRepo("acme/app", forgetest.RepoOptions{Private: true})
	work := t.TempDir()
	clone := filepath.Join(work, "clone")
	git(t, f, work, "-c", "http.extraHeader=Authorization: "+forgetest.BasicAuth(forgetest.Token), "clone", "-q", "https://github.com/acme/app.git", clone)
	if got := strings.TrimSpace(git(t, f, clone, "rev-parse", "HEAD")); got != initial {
		t.Fatalf("cloned HEAD = %s, want %s", got, initial)
	}
	pairs := f.GitConfig()
	if len(pairs) != 2 || !strings.HasPrefix(pairs[0], "http.sslCAInfo=") || pairs[1] != "url."+f.URL+"/.insteadOf=https://github.com/" {
		t.Fatalf("GitConfig = %q", pairs)
	}
	requests := f.Requests()
	if len(requests) == 0 || requests[0].Path != "/acme/app.git/info/refs" {
		t.Fatalf("requests = %+v", requests)
	}
}

func TestFakeForgeExpectOnlyFailsOnAnUnexpectedRequest(t *testing.T) {
	f := forgetest.New(t)
	f.CreateRepo("acme/app", forgetest.RepoOptions{})
	quiet := &recordingTB{TB: t}
	f.ExpectOnly(quiet)
	if errs := quiet.errors(); len(errs) != 0 {
		t.Fatalf("ExpectOnly with no requests failed: %q", errs)
	}
	call(t, f, forgetest.Token, http.MethodGet, "/user", nil, http.StatusOK, nil)
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app", nil, http.StatusOK, nil)

	none := &recordingTB{TB: t}
	f.ExpectOnly(none)
	if errs := none.errors(); len(errs) != 2 || !strings.Contains(errs[0], "GET /user") || !strings.Contains(errs[1], "GET /repos/acme/app") {
		t.Fatalf("ExpectOnly with nothing allowed = %q, want one error per request", errs)
	}
	some := &recordingTB{TB: t}
	f.ExpectOnly(some, forgetest.Route(http.MethodGet, "/user"))
	if errs := some.errors(); len(errs) != 1 || !strings.Contains(errs[0], "GET /repos/acme/app") {
		t.Fatalf("ExpectOnly with /user allowed = %q", errs)
	}
	all := &recordingTB{TB: t}
	f.ExpectOnly(all, forgetest.Route(http.MethodGet, "/user"), forgetest.Route(http.MethodGet, "/repos/acme/app"))
	if errs := all.errors(); len(errs) != 0 {
		t.Fatalf("ExpectOnly with both allowed = %q", errs)
	}
}

func TestFakeForgeRefusesAWrongTokenOnAPublicFetch(t *testing.T) {
	f := forgetest.New(t)
	f.CreateRepo("acme/open", forgetest.RepoOptions{})
	for _, header := range []string{"", forgetest.BasicAuth("forgetest-wrong-token")} {
		req, err := http.NewRequest(http.MethodGet, f.GitURL("acme/open")+"/info/refs?service=git-upload-pack", nil)
		if err != nil {
			t.Fatal(err)
		}
		want := http.StatusOK
		if header != "" {
			req.Header.Set("Authorization", header)
			want = http.StatusUnauthorized
		}
		resp, err := f.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("public fetch with Authorization %q = %d, want %d", header, resp.StatusCode, want)
		}
	}
}

func TestFakeForgeServesTheAPIAndGitOnTheirOwnHosts(t *testing.T) {
	f := forgetest.New(t)
	f.CreateRepo("acme/app", forgetest.RepoOptions{})
	for _, c := range []struct {
		url    string
		status int
	}{
		{"https://github.com/user", http.StatusNotFound},
		{"https://api.github.com/acme/app.git/info/refs?service=git-upload-pack", http.StatusNotFound},
		{"https://api.github.com/user", http.StatusOK},
		{"https://github.com/acme/app.git/info/refs?service=git-upload-pack", http.StatusOK},
		{f.URL + "/user", http.StatusOK},
		{f.GitURL("acme/app") + "/info/refs?service=git-upload-pack", http.StatusOK},
	} {
		req, err := http.NewRequest(http.MethodGet, c.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+forgetest.Token)
		resp, err := f.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != c.status {
			t.Errorf("GET %s = %d, want %d", c.url, resp.StatusCode, c.status)
		}
	}
}

func TestFakeForgeRecordsARequestWhenItArrives(t *testing.T) {
	f := forgetest.New(t)
	f.CreateRepo("acme/app", forgetest.RepoOptions{})
	body, writer := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.github.com/repos/acme/app/pulls", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+forgetest.Token)
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp, err := f.Client().Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for len(f.Requests()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	requests := f.Requests()
	cancel()
	_ = writer.CloseWithError(context.Canceled)
	<-done
	if len(requests) != 1 || requests[0].Path != "/repos/acme/app/pulls" || requests[0].Status != 0 {
		t.Fatalf("requests while the body is still arriving = %+v, want the request with no status yet", requests)
	}
	tb := &recordingTB{TB: t}
	f.ExpectOnly(tb)
	if errs := tb.errors(); len(errs) != 1 || !strings.Contains(errs[0], "POST /repos/acme/app/pulls") {
		t.Fatalf("ExpectOnly after the client went away = %q", errs)
	}
}

func TestFakeForgeServesBranchRules(t *testing.T) {
	f := forgetest.New(t)
	f.CreateRepo("acme/app", forgetest.RepoOptions{Protected: []string{"main", "release/v1"}})
	type rule struct {
		Type string `json:"type"`
	}
	for branch, want := range map[string][]string{
		"main":             {"update", "pull_request"},
		"release/v1":       {"update", "pull_request"},
		"cloudfield/run-a": nil,
	} {
		var rules []rule
		call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/rules/branches/"+branch, nil, http.StatusOK, &rules)
		var got []string
		for _, r := range rules {
			got = append(got, r.Type)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("rules for %s = %q, want %q", branch, got, want)
		}
	}
	f.Fail(http.MethodGet, "/repos/acme/app/rules/branches/main", http.StatusForbidden)
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/rules/branches/main", nil, http.StatusForbidden, nil)
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/none/rules/branches/main", nil, http.StatusNotFound, nil)
}

func TestFakeForgeServesBranchesAndTheirProtection(t *testing.T) {
	f := forgetest.New(t)
	f.CreateRepo("acme/app", forgetest.RepoOptions{})
	type branch struct {
		Name      string `json:"name"`
		Protected bool   `json:"protected"`
	}
	var got branch
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/branches/main", nil, http.StatusOK, &got)
	if got != (branch{Name: "main"}) {
		t.Fatalf("main = %+v, want unprotected", got)
	}
	f.SetProtected("acme/app", "main", true)
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/branches/main", nil, http.StatusOK, &got)
	if got != (branch{Name: "main", Protected: true}) {
		t.Fatalf("main after SetProtected = %+v", got)
	}
	var rules []json.RawMessage
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/rules/branches/main", nil, http.StatusOK, &rules)
	if len(rules) == 0 {
		t.Fatal("a branch set protected has no rules")
	}
	work := t.TempDir()
	auth := "http.extraHeader=Authorization: " + forgetest.BasicAuth(forgetest.Token)
	clone := filepath.Join(work, "clone")
	git(t, f, work, "-c", auth, "clone", "-q", f.GitURL("acme/app"), clone)
	git(t, f, clone, "commit", "-q", "--allow-empty", "-m", "more")
	if out, err := gitErr(f, clone, "-c", auth, "push", "origin", "HEAD:refs/heads/main"); err == nil {
		t.Fatalf("push to a branch set protected succeeded: %s", out)
	}
	f.SetProtected("acme/app", "main", false)
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/branches/main", nil, http.StatusOK, &got)
	if got.Protected {
		t.Fatal("main still protected after SetProtected false")
	}
	git(t, f, clone, "-c", auth, "push", "-q", "origin", "HEAD:refs/heads/main")
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/branches/none", nil, http.StatusNotFound, nil)
	call(t, f, "", http.MethodGet, "/repos/acme/app/branches/main", nil, http.StatusUnauthorized, nil)
}

func TestFakeForgeServesBranchRef(t *testing.T) {
	f := forgetest.New(t)
	initial := f.CreateRepo("acme/app", forgetest.RepoOptions{})
	type ref struct {
		Ref    string `json:"ref"`
		Object struct {
			SHA  string `json:"sha"`
			Type string `json:"type"`
		} `json:"object"`
	}
	var got ref
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/git/ref/heads/main", nil, http.StatusOK, &got)
	if got.Ref != "refs/heads/main" || got.Object.SHA != initial || got.Object.Type != "commit" {
		t.Fatalf("main = %+v, want refs/heads/main at %s", got, initial)
	}

	work := t.TempDir()
	auth := "http.extraHeader=Authorization: " + forgetest.BasicAuth(forgetest.Token)
	clone := filepath.Join(work, "clone")
	git(t, f, work, "-c", auth, "clone", "-q", f.GitURL("acme/app"), clone)
	git(t, f, clone, "commit", "-q", "--allow-empty", "-m", "work")
	head := strings.TrimSpace(git(t, f, clone, "rev-parse", "HEAD"))
	git(t, f, clone, "-c", auth, "push", "-q", "origin", "HEAD:refs/heads/cloudfield/run-a")
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/git/ref/heads/cloudfield/run-a", nil, http.StatusOK, &got)
	if got.Ref != "refs/heads/cloudfield/run-a" || got.Object.SHA != head {
		t.Fatalf("pushed branch = %+v, want refs/heads/cloudfield/run-a at %s", got, head)
	}

	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/git/ref/heads/cloudfield/run-b", nil, http.StatusNotFound, nil)
	call(t, f, forgetest.Token, http.MethodGet, "/repos/acme/app/git/ref/heads/cloudfield", nil, http.StatusNotFound, nil)
	call(t, f, "", http.MethodGet, "/repos/acme/app/git/ref/heads/main", nil, http.StatusUnauthorized, nil)
}

func TestWriteHostsYAMLHoldsTheMadeUpLogin(t *testing.T) {
	home := t.TempDir()
	forgetest.WriteHostsYAML(t, home)
	data, err := os.ReadFile(filepath.Join(home, ".config", "gh", "hosts.yml"))
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("github.com:\n    user: %s\n    oauth_token: %s\n", forgetest.Login, forgetest.Token)
	if !strings.HasPrefix(string(data), want) {
		t.Fatalf("hosts.yml =\n%s\nwant prefix\n%s", data, want)
	}
	for _, real := range []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_"} {
		if strings.HasPrefix(forgetest.Token, real) {
			t.Fatalf("token %q has the real prefix %q", forgetest.Token, real)
		}
	}
}

type recordingTB struct {
	testing.TB
	mu   sync.Mutex
	errs []string
}

func (r *recordingTB) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

func (r *recordingTB) errors() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.errs...)
}

func call(t *testing.T, f *forgetest.Forge, token, method, path string, payload any, status int, dst any) string {
	t.Helper()
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, "https://api.github.com"+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := f.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != status {
		t.Fatalf("%s %s = %d %s, want %d", method, path, resp.StatusCode, data, status)
	}
	if dst != nil {
		if err := json.Unmarshal(data, dst); err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, data)
		}
	}
	return string(data)
}

func git(t *testing.T, f *forgetest.Forge, dir string, args ...string) string {
	t.Helper()
	out, err := gitErr(f, dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func gitErr(f *forgetest.Forge, dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(f.GitEnv(), "HOME="+dir, "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid", "PATH="+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}
