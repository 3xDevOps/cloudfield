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

const (
	checkRunPath = "/repos/acme/app/check-runs/11"
	jobLogPath   = "/repos/acme/app/actions/jobs/11/logs"
	logLocation  = "https://results.example/job-11.log?sig=test-only"
)

// logRequest is a request the fake answered: its URL and the token it
// carried, "" for none.
type logRequest struct{ url, token string }

// logGitHub answers the API by path and query, the job log endpoint with a
// redirect to logLocation, and logLocation with log.
type logGitHub struct {
	t        *testing.T
	bodies   map[string]string
	log      string
	refuse   map[string]bool
	requests []logRequest
}

func newLogGitHub(t *testing.T, s *Service) *logGitHub {
	f := &logGitHub{t: t, refuse: map[string]bool{}, bodies: map[string]string{
		"/user":      `{"id":42,"login":"octocat"}`,
		detailsPath:  detailsBody(3),
		checkRunPath: checkRunBody(headSHA, "github-actions"),
	}}
	s.client.Transport = transportFunc(f.serve)
	return f
}

func checkRunBody(sha, slug string) string {
	return fmt.Sprintf(`{"id":11,"head_sha":%q,"name":"test","status":"completed","conclusion":"failure",`+
		`"details_url":"https://ci.example/runs/11","app":{"id":1,"slug":%q,"name":"CI"},`+
		`"output":{"title":"2 tests failed","summary":"see the log","annotations_count":0}}`, sha, slug)
}

func (f *logGitHub) serve(r *http.Request) (*http.Response, error) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.requests = append(f.requests, logRequest{url: r.URL.String(), token: token})
	if r.URL.Host != "api.github.com" {
		if r.URL.String() != logLocation {
			f.t.Fatalf("request to %s", r.URL.Redacted())
		}
		return jsonResponse(http.StatusOK, f.log), nil
	}
	if f.refuse[token] && r.URL.Path == jobLogPath {
		return jsonResponse(http.StatusForbidden, `{"message":"Resource not accessible by personal access token"}`), nil
	}
	if r.URL.Path == jobLogPath {
		response := jsonResponse(http.StatusFound, "")
		response.Header.Set("Location", logLocation)
		return response, nil
	}
	body, ok := f.bodies[r.URL.RequestURI()]
	if !ok {
		return jsonResponse(http.StatusNotFound, `{"message":"Not Found"}`), nil
	}
	return jsonResponse(http.StatusOK, body), nil
}

func (f *logGitHub) asked(path string) bool {
	for _, r := range f.requests {
		if strings.Contains(r.url, path) {
			return true
		}
	}
	return false
}

// TestCheckLogRefusesACheckNotOnThePRHead: a check run of another commit,
// or one GitHub does not find in the repository, is refused as not on the
// pull request's head, before its annotations or log are read.
func TestCheckLogRefusesACheckNotOnThePRHead(t *testing.T) {
	s, _ := newTestService(t, nativeCredentials(), nil)
	f := newLogGitHub(t, s)
	f.bodies[checkRunPath] = checkRunBody(strings.Repeat("f", 40), "github-actions")
	want := "not found: check run 11 is not on acme/app#7's head"
	for _, missing := range []bool{false, true} {
		if missing {
			delete(f.bodies, checkRunPath)
		}
		_, _, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 1024, pass)
		if err == nil || err.Error() != want || !errors.Is(err, ErrNotFound) {
			t.Fatalf("check log of a check run not on the head (missing %t) = %v; want %q", missing, err, want)
		}
	}
	if f.asked("/annotations") || f.asked("/logs") {
		t.Fatalf("requests = %+v; want no annotations or log read", f.requests)
	}
}

// TestCheckLogFollowsOneRedirectWithoutTheToken: the job log endpoint's
// redirect is followed once, to https, without the Authorization header.
func TestCheckLogFollowsOneRedirectWithoutTheToken(t *testing.T) {
	s, _ := newTestService(t, nativeCredentials(), nil)
	f := newLogGitHub(t, s)
	f.log = "step 1\nFAIL TestLogin\n"
	account, l, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 1024, pass)
	if err != nil {
		t.Fatal(err)
	}
	last := f.requests[len(f.requests)-1]
	if account.Login != "octocat" || l.Log != f.log || !l.OnActions || last.url != logLocation || last.token != "" {
		t.Fatalf("log %q as %+v, last request %+v; want the log read from the redirect without a token", l.Log, account, last)
	}
	for _, location := range []string{"http://results.example/job-11.log", "https://user:pw@results.example/job-11.log", "/relative.log"} {
		s.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != jobLogPath {
				return f.serve(r)
			}
			response := jsonResponse(http.StatusFound, "")
			response.Header.Set("Location", location)
			return response, nil
		})
		if _, _, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 1024, pass); err == nil {
			t.Fatalf("redirect to %s was followed", location)
		}
	}
	s.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.github.com" {
			response := jsonResponse(http.StatusFound, "")
			response.Header.Set("Location", "https://elsewhere.example/log")
			return response, nil
		}
		return f.serve(r)
	})
	if _, _, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 1024, pass); err == nil || f.asked("elsewhere.example") {
		t.Fatalf("second redirect = %v; want it refused and not followed", err)
	}
}

// TestCheckLogKeepsOnlyTheTail: the log's last tail bytes come back, and
// a log past the read limit stops there and says so.
func TestCheckLogKeepsOnlyTheTail(t *testing.T) {
	s, _ := newTestService(t, nativeCredentials(), nil)
	f := newLogGitHub(t, s)
	f.log = strings.Repeat("x\n", 50_000) + "FAIL TestLogin\n"
	_, l, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 16, pass)
	if err != nil || l.Log != "FAIL TestLogin\n" || l.LogCut {
		t.Fatalf("tail = %q, cut %t, %v; want the whole lines of the last 16 bytes", l.Log, l.LogCut, err)
	}
	f.log = strings.Repeat("y\n", logLimit/2) + "after the limit"
	_, l, err = s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 16, pass)
	if err != nil || l.Log != strings.Repeat("y\n", 8) || !l.LogCut {
		t.Fatalf("tail of a log past the limit = %q, cut %t, %v; want the limit's last 16 bytes, cut", l.Log, l.LogCut, err)
	}
}

// TestCheckLogTailStartsOnAWholeLine: a tail that starts inside a key
// block or inside a line holding a token keeps nothing of either; it
// starts on the first whole line after them.
func TestCheckLogTailStartsOnAWholeLine(t *testing.T) {
	s, _ := newTestService(t, nativeCredentials(), nil)
	f := newLogGitHub(t, s)
	const last = "FAIL TestLogin\n"
	block := "-----BEGIN OPENSSH PRIVATE KEY-----\n" +
		"b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtzc2gtZW\n" +
		"QyNTUxOQAAACDtestonlytestonlytestonlytestonlytestonlytestonlyAAAA\n" +
		"-----END OPENSSH PRIVATE KEY-----\n"
	token := "push with ghp_" + strings.Repeat("T", 36) + "\n"
	for name, middle := range map[string]string{"key block": block, "token": token} {
		f.log = "step 1\n" + middle + last
		tail := len(last) + len(middle) - len("step 1\n") - 20
		if name == "token" {
			tail = len(last) + 20
		}
		_, l, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, tail, pass)
		if err != nil || l.Log != last {
			t.Fatalf("%s: tail of %d bytes = %q, %v; want %q", name, tail, l.Log, err, last)
		}
	}
	f.log = strings.Repeat("y\n", logLimit/2-10) + "ghp_" + strings.Repeat("T", 36)
	_, l, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 64, pass)
	if err != nil || l.Log != strings.Repeat("y\n", 22) || !l.LogCut {
		t.Fatalf("tail of a log cut inside a token = %q, cut %t, %v; want only the whole lines before it", l.Log, l.LogCut, err)
	}
	const stamp = "2026-12-15T05:04:26.0000000Z "
	body := stamp + "b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtzc2gtZW\n"
	for name, c := range map[string]struct {
		log string
		cut bool
	}{
		"END never arrives":       {log: stamp + "step 1\n" + stamp + "-----BEGIN OPENSSH PRIVATE KEY-----\n" + strings.Repeat(body, 50)},
		"END past the read limit": {log: stamp + "-----BEGIN OPENSSH PRIVATE KEY-----\n" + strings.Repeat(body, logLimit/len(body)+1) + stamp + "-----END OPENSSH PRIVATE KEY-----\n" + last, cut: true},
	} {
		f.log = c.log
		_, l, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 3*len(body)+10, pass)
		if err != nil || l.Log != "" || l.LogError != keyBlockTail || l.LogCut != c.cut {
			t.Fatalf("%s: tail = %q, log error %q, cut %t, %v; want no log, %q", name, l.Log, l.LogError, l.LogCut, err, keyBlockTail)
		}
	}
}

// TestCheckLogChecksAuthorityAfterTheLog: authority the caller loses while
// the log streams fails the read, and no log comes back.
func TestCheckLogChecksAuthorityAfterTheLog(t *testing.T) {
	s, _ := newTestService(t, nativeCredentials(), nil)
	f := newLogGitHub(t, s)
	f.log = "FAIL TestLogin\n"
	denied := errors.New("permission denied")
	check := func(context.Context) error {
		if f.asked(logLocation) {
			return denied
		}
		return nil
	}
	_, l, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 1024, check)
	if !errors.Is(err, denied) || l.Log != "" {
		t.Fatalf("read whose authority ends during the log = %q, %v; want %v and no log", l.Log, err, denied)
	}
}

// TestCheckLogFetchesWithEachCallsToken: each call reads the log with the
// token of that call's sign-in; a new token of the same login that GitHub
// refuses for logs gets GitHub's error, though the last call read it.
func TestCheckLogFetchesWithEachCallsToken(t *testing.T) {
	const second = "gho_test_only_second_credential"
	s, home := newTestService(t, nativeCredentials(), nil)
	f := newLogGitHub(t, s)
	f.log = "FAIL TestLogin\n"
	f.refuse[second] = true
	if _, l, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 1024, pass); err != nil || l.Log != f.log {
		t.Fatalf("first read = %q, %v", l.Log, err)
	}
	if err := os.WriteFile(filepath.Join(home, credentialPath), []byte("github.com:\n  user: octocat\n  oauth_token: "+second+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.requests = nil
	_, _, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 1024, pass)
	want := "github: API request: HTTP 403 Forbidden: Resource not accessible by personal access token"
	if err == nil || err.Error() != want {
		t.Fatalf("read with the refused token = %v; want %q", err, want)
	}
	for _, r := range f.requests {
		if r.token == testToken || r.url == logLocation {
			t.Fatalf("requests %+v; want none with the first token and no log read", f.requests)
		}
	}
}

// TestActionsCheckWithoutAJobLogKeepsItsOutput: an Actions check run whose
// job log GitHub does not find or no longer keeps returns its output and
// annotations, with GitHub's answer as the reason it has no log.
func TestActionsCheckWithoutAJobLogKeepsItsOutput(t *testing.T) {
	s, _ := newTestService(t, nativeCredentials(), nil)
	f := newLogGitHub(t, s)
	f.bodies[checkRunPath] = strings.Replace(checkRunBody(headSHA, "github-actions"), `"annotations_count":0`, `"annotations_count":1`, 1)
	f.bodies[checkRunPath+"/annotations?per_page=50"] = `[{"path":"src/login.go","start_line":12,"message":"TestLogin failed"}]`
	for status, want := range map[int]string{
		http.StatusNotFound: "github: API request: HTTP 404 Not Found",
		http.StatusGone:     "github: API request: HTTP 410 Gone",
	} {
		s.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == jobLogPath {
				return jsonResponse(status, fmt.Sprintf(`{"message":%q}`, http.StatusText(status))), nil
			}
			return f.serve(r)
		})
		_, l, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 1024, pass)
		if err != nil || !l.OnActions || l.Log != "" || l.LogError != want || len(l.Annotations) != 1 || l.Title != "2 tests failed" {
			t.Fatalf("check log with job log HTTP %d = %+v, %v; want its output and annotations, log error %q", status, l, err, want)
		}
	}
}

// TestNonActionsCheckHasNoLog: a check run of another app returns its
// output, annotations and details link, and reads no log.
func TestNonActionsCheckHasNoLog(t *testing.T) {
	s, _ := newTestService(t, nativeCredentials(), nil)
	f := newLogGitHub(t, s)
	f.bodies[checkRunPath] = strings.Replace(checkRunBody(headSHA, "circleci-checks"), `"annotations_count":0`, `"annotations_count":1`, 1)
	f.bodies[checkRunPath+"/annotations?per_page=50"] = `[{"path":"src/login.go","start_line":12,"annotation_level":"failure","message":"` +
		strings.Repeat("m", 400) + `"}]`
	_, l, err := s.MemberCheckLog(t.Context(), "member-1", "acme/app", 7, 11, 1024, pass)
	if err != nil {
		t.Fatal(err)
	}
	if l.OnActions || l.Log != "" || f.asked("/logs") || l.DetailsURL != "https://ci.example/runs/11" || l.Title != "2 tests failed" ||
		len(l.Annotations) != 1 || l.Annotations[0].Path != "src/login.go" || l.Annotations[0].StartLine != 12 || len([]rune(l.Annotations[0].Message)) != annotationMax+1 {
		t.Fatalf("check log = %+v, requests %+v; want output and a clipped annotation, no log", l, f.requests)
	}
}
