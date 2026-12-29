package forgewrite

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/github"
)

const (
	madeUpToken = "cf-made-up-token-not-a-real-format"
	pushedHead  = "1111111111111111111111111111111111111111"
)

type fakeLogins struct {
	token string
	err   error
}

func (f fakeLogins) Credentials(context.Context, domain.MemberID) (string, github.Account, error) {
	if f.err != nil {
		return f.token, github.Account{}, f.err
	}
	return f.token, github.Account{ID: 7, Login: "octocat"}, nil
}

type seenRequest struct {
	Method, Path, Query, Auth string
	Body                      map[string]any
}

// fakeAPI answers the REST calls forgewrite makes for one repository and
// fails the test on any review endpoint.
type fakeAPI struct {
	t    *testing.T
	mu   sync.Mutex
	seen []seenRequest
	open []map[string]any
	pull map[string]any
	tip  string
	made string
	fail map[string]int
	echo string
	// link is the html_url a created pull request carries; empty gives its own.
	link string
	url  string
	rt   http.RoundTripper
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{t: t, fail: map[string]int{}, tip: pushedHead, made: pushedHead}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	f.url, f.rt = server.URL, server.Client().Transport
	return f
}

func (f *fakeAPI) service(logins Logins) *Service { return New(logins, WithAPI(f.url, f.rt)) }

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{}
	if data, _ := io.ReadAll(r.Body); len(data) > 0 {
		if err := json.Unmarshal(data, &body); err != nil {
			f.t.Errorf("request body is not JSON: %v", err)
		}
	}
	f.mu.Lock()
	f.seen = append(f.seen, seenRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"), Body: body})
	f.mu.Unlock()
	if strings.Contains(r.URL.Path, "/reviews") || r.URL.Path == "/graphql" {
		f.t.Errorf("forge writer reached a review endpoint: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if status, ok := f.fail[r.Method+" "+r.URL.Path]; ok {
		w.WriteHeader(status)
		message := "refused for " + r.Header.Get("Authorization") + f.echo
		_ = json.NewEncoder(w).Encode(map[string]string{"message": message})
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/git/ref/heads/cloudfield/fix-it":
		_ = json.NewEncoder(w).Encode(map[string]any{"ref": "refs/heads/cloudfield/fix-it", "object": map[string]any{"sha": f.tip, "type": "commit"}})
	case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls":
		_ = json.NewEncoder(w).Encode(f.open)
	case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/pulls":
		w.WriteHeader(http.StatusCreated)
		created := pullJSON(body["head"].(string), "open", f.made)
		if f.link != "" {
			created["html_url"] = f.link
		}
		_ = json.NewEncoder(w).Encode(created)
	case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls/12":
		_ = json.NewEncoder(w).Encode(f.pull)
	case r.Method == http.MethodPut && r.URL.Path == "/repos/acme/app/pulls/12/merge":
		_ = json.NewEncoder(w).Encode(map[string]any{"merged": true, "sha": "2222222222222222222222222222222222222222"})
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeAPI) requests() []seenRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seenRequest(nil), f.seen...)
}

func pullJSON(head, state, sha string) map[string]any {
	_, branch, _ := strings.Cut(head, ":")
	return map[string]any{
		"number": 12, "html_url": "https://github.com/acme/app/pull/12", "state": state, "title": "Fix it", "draft": false,
		"head": map[string]any{"ref": branch, "sha": sha, "repo": map[string]any{"full_name": "acme/app"}},
		"base": map[string]any{"ref": "main", "repo": map[string]any{"full_name": "acme/app"}},
	}
}

func target() Target {
	return Target{Repository: "acme/app", HeadBranch: "cloudfield/fix-it", BaseBranch: "main", Head: pushedHead, Member: "mem-1", Run: "run-abc"}
}

func TestCreatePRUsesOwnBranchAndMarker(t *testing.T) {
	api := newFakeAPI(t)
	s := api.service(fakeLogins{token: madeUpToken})
	pr, err := s.CreatePR(t.Context(), target(), "Fix it", "Body text", true)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 12 || !pr.Created || pr.HeadBranch != "cloudfield/fix-it" {
		t.Fatalf("pr = %+v", pr)
	}
	var create *seenRequest
	for _, r := range api.requests() {
		if r.Auth != "Bearer "+madeUpToken {
			t.Fatalf("request %s %s sent authorization %q", r.Method, r.Path, r.Auth)
		}
		if r.Method == http.MethodPost {
			create = &r
		}
	}
	if create == nil {
		t.Fatal("no pull request was created")
	}
	if create.Body["head"] != "acme:cloudfield/fix-it" || create.Body["base"] != "main" || create.Body["draft"] != true {
		t.Fatalf("create body = %v", create.Body)
	}
	if body := create.Body["body"].(string); !strings.HasSuffix(body, "\n\nOpened from Cloudfield session run-abc") {
		t.Fatalf("body has no marker line: %q", body)
	}

	marked := "Body\n\nOpened from Cloudfield session run-abc\n"
	if _, err := s.CreatePR(t.Context(), target(), "Fix it", marked, false); err != nil {
		t.Fatal(err)
	}
	last := api.requests()[len(api.requests())-1]
	if last.Body["body"] != marked {
		t.Fatalf("a body with the marker was changed: %q", last.Body["body"])
	}
}

func TestCreatePRReusesOpenPR(t *testing.T) {
	api := newFakeAPI(t)
	api.open = []map[string]any{pullJSON("acme:cloudfield/fix-it", "open", "1111111111111111111111111111111111111111")}
	s := api.service(fakeLogins{token: madeUpToken})
	pr, err := s.CreatePR(t.Context(), target(), "Fix it", "Body", false)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 12 || pr.Created {
		t.Fatalf("pr = %+v, want the open one, not created", pr)
	}
	for _, r := range api.requests() {
		if r.Method == http.MethodPost {
			t.Fatal("an open pull request for the head was duplicated")
		}
		if r.Method == http.MethodGet && r.Path == "/repos/acme/app/pulls" && !strings.Contains(r.Query, "head=acme%3Acloudfield%2Ffix-it") {
			t.Fatalf("lookup query = %q", r.Query)
		}
	}
}

func TestMergePRSendsExpectedHead(t *testing.T) {
	head := "1111111111111111111111111111111111111111"
	retargeted := pullJSON("acme:cloudfield/fix-it", "open", head)
	retargeted["base"] = map[string]any{"ref": "dev"}
	otherLogin := target()
	otherLogin.Login = "someone"
	for _, tc := range []struct {
		name   string
		pull   map[string]any
		target Target
		want   string
	}{
		{"own branch", pullJSON("acme:cloudfield/fix-it", "open", head), target(), ""},
		{"other branch", pullJSON("acme:someone-else", "open", head), target(), "not this session's branch"},
		{"closed", pullJSON("acme:cloudfield/fix-it", "closed", head), target(), "is closed"},
		{"head changed", pullJSON("acme:cloudfield/fix-it", "open", "3333333333333333333333333333333333333333"), target(), "head moved"},
		{"base changed", retargeted, target(), "now merges into dev"},
		{"login changed", pullJSON("acme:cloudfield/fix-it", "open", head), otherLogin, "login is now octocat"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newFakeAPI(t)
			api.pull = tc.pull
			s := api.service(fakeLogins{token: madeUpToken})
			pr, err := s.MergePR(t.Context(), tc.target, 12, "squash", head)
			var merges []seenRequest
			for _, r := range api.requests() {
				if r.Method == http.MethodPut {
					merges = append(merges, r)
				}
			}
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) || len(merges) != 0 ||
					strings.Contains(tc.name, "changed") != errors.Is(err, ErrShownChanged) {
					t.Fatalf("err = %v, merges = %d; want refusal %q and no merge", err, len(merges), tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(merges) != 1 || merges[0].Body["sha"] != head || merges[0].Body["merge_method"] != "squash" {
				t.Fatalf("merges = %+v", merges)
			}
			if pr.State != "merged" || pr.Number != 12 {
				t.Fatalf("pr = %+v", pr)
			}
		})
	}
	s := newFakeAPI(t).service(fakeLogins{token: madeUpToken})
	if _, err := s.MergePR(t.Context(), target(), 12, "squash", ""); err == nil {
		t.Fatal("a merge without an expected head was sent")
	}
	if _, err := s.MergePR(t.Context(), target(), 12, "octopus", head); err == nil {
		t.Fatal("an unknown merge method was sent")
	}
}

func TestForgeWriterHasNoReviewMethod(t *testing.T) {
	want := []string{"CreatePR", "FindOpenPR", "MergePR"}
	typ := reflect.TypeFor[*Service]()
	var got []string
	for i := range typ.NumMethod() {
		got = append(got, typ.Method(i).Name)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("forgewrite.Service methods = %v, want exactly %v", got, want)
	}
	for _, name := range got {
		lower := strings.ToLower(name)
		for _, word := range []string{"review", "approve", "dismiss"} {
			if strings.Contains(lower, word) {
				t.Fatalf("method %s acts on a review", name)
			}
		}
	}
}

func TestForgeErrorsRedactToken(t *testing.T) {
	api := newFakeAPI(t)
	api.fail["POST /repos/acme/app/pulls"] = http.StatusUnprocessableEntity
	s := api.service(fakeLogins{token: madeUpToken})
	_, err := s.CreatePR(t.Context(), target(), "Fix it", "Body", false)
	var forgeErr *Error
	if !errors.As(err, &forgeErr) || forgeErr.Status != http.StatusUnprocessableEntity {
		t.Fatalf("err = %v, want a forge error with the status", err)
	}
	if !strings.HasPrefix(err.Error(), "github.com answered 422: ") {
		t.Fatalf("err = %q", err)
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + madeUpToken))
	if strings.Contains(err.Error(), madeUpToken) || strings.Contains(err.Error(), basic) {
		t.Fatalf("error carries the token: %q", err)
	}

	loginErr := errors.New("github: no native gh login found")
	_, err = api.service(fakeLogins{err: loginErr}).CreatePR(t.Context(), target(), "Fix it", "Body", false)
	var login *LoginError
	if !errors.As(err, &login) || !errors.Is(err, loginErr) {
		t.Fatalf("err = %v, want a login error", err)
	}
}

// TestCreatePROpensOnlyAtTheLiveTip: a pull request opens only while the
// branch on the forge is at the target's head. A pull request that exists
// at another head is returned with ErrOtherHead, never as at the head.
func TestCreatePROpensOnlyAtTheLiveTip(t *testing.T) {
	other := "4444444444444444444444444444444444444444"
	for _, tc := range []struct {
		name  string
		setup func(*fakeAPI)
		want  error
		posts int
	}{
		{"branch at another commit", func(f *fakeAPI) { f.tip = other }, ErrHeadNotPushed, 0},
		{"branch not on the forge", func(f *fakeAPI) { f.fail["GET /repos/acme/app/git/ref/heads/cloudfield/fix-it"] = http.StatusNotFound }, ErrHeadNotPushed, 0},
		{"open pull request at another commit", func(f *fakeAPI) {
			f.open = []map[string]any{pullJSON("acme:cloudfield/fix-it", "open", other)}
		}, ErrOtherHead, 0},
		{"opened at another commit", func(f *fakeAPI) { f.made = other }, ErrOtherHead, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newFakeAPI(t)
			tc.setup(api)
			pr, err := api.service(fakeLogins{token: madeUpToken}).CreatePR(t.Context(), target(), "Fix it", "Body", false)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v; want %v", err, tc.want)
			}
			if tc.want == ErrHeadNotPushed && pr.Number != 0 {
				t.Fatalf("a refusal returned a pull request: %+v", pr)
			}
			if tc.want == ErrOtherHead && (pr.Number != 12 || pr.HeadOID != other || pr.Created != (tc.posts == 1)) {
				t.Fatalf("pr = %+v; want #12 at %s", pr, other)
			}
			posts := 0
			for _, r := range api.requests() {
				if r.Method == http.MethodPost {
					posts++
				}
			}
			if posts != tc.posts {
				t.Fatalf("%d pull requests opened, want %d", posts, tc.posts)
			}
		})
	}
	noHead := target()
	noHead.Head = ""
	api := newFakeAPI(t)
	if _, err := api.service(fakeLogins{token: madeUpToken}).CreatePR(t.Context(), noHead, "Fix it", "Body", false); err == nil || len(api.requests()) != 0 {
		t.Fatalf("a pull request without a head: %v, %d requests", err, len(api.requests()))
	}
}

// TestMergeConflictIsAChangedPullRequest: a merge GitHub refuses with 409
// because the head moved after the last read is a changed pull request.
func TestMergeConflictIsAChangedPullRequest(t *testing.T) {
	head := "1111111111111111111111111111111111111111"
	api := newFakeAPI(t)
	api.pull = pullJSON("acme:cloudfield/fix-it", "open", head)
	api.fail["PUT /repos/acme/app/pulls/12/merge"] = http.StatusConflict
	_, err := api.service(fakeLogins{token: madeUpToken}).MergePR(t.Context(), target(), 12, "squash", head)
	var forge *Error
	if !errors.Is(err, ErrShownChanged) || !errors.As(err, &forge) || forge.Status != http.StatusConflict {
		t.Fatalf("err = %v; want a changed pull request with the 409", err)
	}
}

// TestForgeWriteErrorsCarryNoCredential: whatever form of the token a forge
// error echoes, no error of any call carries it.
func TestForgeWriteErrorsCarryNoCredential(t *testing.T) {
	formsOf := func(token string) []string {
		return []string{token, url.QueryEscape(token), url.PathEscape(token), base64.StdEncoding.EncodeToString([]byte(token)),
			base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token)), base64.RawStdEncoding.EncodeToString([]byte("x-access-token:" + token)),
			base64.StdEncoding.EncodeToString([]byte(token + ":x-oauth-basic"))}
	}
	carries := func(t *testing.T, text string, forms []string) {
		t.Helper()
		for _, form := range forms {
			if strings.Contains(text, form) {
				t.Fatalf("output carries the token as %q: %s", form, text)
			}
		}
	}
	forms := formsOf(madeUpToken)
	head := "1111111111111111111111111111111111111111"
	calls := map[string]func(*Service) error{
		"GET /repos/acme/app/pulls": func(s *Service) error { _, err := s.FindOpenPR(t.Context(), target()); return err },
		"GET /repos/acme/app/git/ref/heads/cloudfield/fix-it": func(s *Service) error {
			_, err := s.CreatePR(t.Context(), target(), "Fix it", "Body", false)
			return err
		},
		"POST /repos/acme/app/pulls": func(s *Service) error {
			_, err := s.CreatePR(t.Context(), target(), "Fix it", "Body", false)
			return err
		},
		"GET /repos/acme/app/pulls/12":       func(s *Service) error { _, err := s.MergePR(t.Context(), target(), 12, "squash", head); return err },
		"PUT /repos/acme/app/pulls/12/merge": func(s *Service) error { _, err := s.MergePR(t.Context(), target(), 12, "squash", head); return err },
	}
	for _, token := range []string{madeUpToken, "cf made/up+token=not real"} {
		for endpoint, call := range calls {
			t.Run(token+" "+endpoint, func(t *testing.T) {
				api := newFakeAPI(t)
				api.pull = pullJSON("acme:cloudfield/fix-it", "open", head)
				api.fail[endpoint] = http.StatusForbidden
				api.echo = " " + strings.Join(formsOf(token), " ")
				err := call(api.service(fakeLogins{token: token}))
				if err == nil {
					t.Fatal("the refused call succeeded")
				}
				carries(t, err.Error(), formsOf(token))
			})
		}
	}

	t.Run("login lookup error", func(t *testing.T) {
		api := newFakeAPI(t)
		lookup := fmt.Errorf("gh auth token %s was refused (%s)", madeUpToken, strings.Join(forms, " "))
		_, err := api.service(fakeLogins{token: madeUpToken, err: lookup}).CreatePR(t.Context(), target(), "Fix it", "Body", false)
		var login *LoginError
		if !errors.As(err, &login) {
			t.Fatalf("err = %v, want a login error", err)
		}
		carries(t, err.Error(), forms)
		if len(api.requests()) != 0 {
			t.Fatal("a call without a login reached the forge")
		}
	})

	echoed := " " + strings.Join(forms, " ")
	t.Run("answer fields", func(t *testing.T) {
		api := newFakeAPI(t)
		pull := pullJSON("acme:cloudfield/fix-it", "open", head)
		pull["title"], pull["html_url"] = "Fix it"+echoed, "https://github.com/acme/app/pull/12"+echoed
		api.open = []map[string]any{pull}
		pr, err := api.service(fakeLogins{token: madeUpToken}).FindOpenPR(t.Context(), target())
		if err != nil || pr == nil {
			t.Fatalf("find: %+v, %v", pr, err)
		}
		for _, form := range forms {
			if strings.Contains(pr.Title+pr.URL, form) {
				t.Fatalf("answer carries the token as %q: %+v", form, pr)
			}
		}
	})
	t.Run("changed base in the error", func(t *testing.T) {
		api := newFakeAPI(t)
		api.pull = pullJSON("acme:cloudfield/fix-it", "open", head)
		api.pull["base"] = map[string]any{"ref": "dev" + echoed}
		_, err := api.service(fakeLogins{token: madeUpToken}).MergePR(t.Context(), target(), 12, "squash", head)
		if !errors.Is(err, ErrShownChanged) {
			t.Fatalf("retargeted merge: %v", err)
		}
		for _, form := range forms {
			if strings.Contains(err.Error(), form) {
				t.Fatalf("error carries the token as %q: %v", form, err)
			}
		}
	})
}
