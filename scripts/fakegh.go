// Command fakegh answers the GitHub REST requests a Cloudfield server makes
// for a pr: wait, for a made-up repository acme/app, over TLS on 127.0.0.1:443.
// Pull request 7 conflicts with its base and has no check; pull request 8 does
// not conflict and has a required check running. The answers copy the shapes
// of the fake in internal/watch/pr_test.go. Every request is logged.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
)

const (
	token    = "made-up-proof-credential-not-a-github-token"
	conflict = "1111111111111111111111111111111111111111"
	clean    = "2222222222222222222222222222222222222222"
)

func main() {
	logFile, err := os.OpenFile(os.Args[1], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		log.Fatal(err)
	}
	reqs := log.New(logFile, "", log.LUTC|log.Ldate|log.Ltime)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.RequestURI()
		status, body := answer(r, path)
		data, _ := json.Marshal(body)
		sum := sha256.Sum256(data)
		etag := `"` + hex.EncodeToString(sum[:8]) + `"`
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", etag)
		if status == http.StatusOK && r.Header.Get("If-None-Match") == etag {
			status = http.StatusNotModified
			data = nil
		}
		reqs.Printf("%s %s -> %d", r.Method, path, status)
		w.WriteHeader(status)
		_, _ = w.Write(data)
	})
	log.Fatal(http.ListenAndServeTLS("127.0.0.1:443", os.Args[2], os.Args[3], handler))
}

func pull(number int, head string, mergeable bool, state string) map[string]any {
	return map[string]any{"number": number, "title": "Fix login", "html_url": "https://github.com/acme/app/pull/" + itoa(number),
		"state": "open", "draft": false, "merged_at": nil, "closed_at": nil,
		"head": map[string]string{"sha": head}, "base": map[string]string{"ref": "main"},
		"mergeable": mergeable, "mergeable_state": state}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func answer(r *http.Request, path string) (int, any) {
	if r.Header.Get("Authorization") != "Bearer "+token {
		return http.StatusUnauthorized, map[string]any{"message": "Bad credentials"}
	}
	switch {
	case path == "/user":
		return 200, map[string]any{"id": 42, "login": "octocat"}
	case path == "/repos/acme/app/pulls/7":
		return 200, pull(7, conflict, false, "dirty")
	case path == "/repos/acme/app/pulls/8":
		return 200, pull(8, clean, true, "blocked")
	case strings.HasPrefix(path, "/repos/acme/app/commits/"+conflict+"/check-runs?"):
		return 200, map[string]any{"total_count": 0, "check_runs": []any{}}
	case strings.HasPrefix(path, "/repos/acme/app/commits/"+clean+"/check-runs?"):
		return 200, map[string]any{"total_count": 1, "check_runs": []any{map[string]any{
			"id": 501, "name": "CI gate", "status": "in_progress", "conclusion": nil, "html_url": "https://github.com/acme/app/runs/501",
			"check_suite": map[string]int64{"id": 9}, "app": map[string]string{"name": "GitHub Actions"}}}}
	case strings.Contains(path, "/check-suites?"):
		return 200, map[string]any{"total_count": 0, "check_suites": []any{}}
	case strings.Contains(path, "/status?"):
		return 200, map[string]any{"state": "pending", "statuses": []any{}}
	case path == "/repos/acme/app/branches/main":
		return 200, map[string]any{"name": "main", "protected": true, "protection": map[string]any{
			"enabled": true, "required_status_checks": map[string]any{"enforcement_level": "non_admins",
				"checks": []any{map[string]any{"context": "CI gate", "app_id": nil}}}}}
	case strings.HasPrefix(path, "/repos/acme/app/rules/branches/main?"):
		return 200, []any{}
	case strings.HasPrefix(path, "/repos/acme/app/actions/runs?"):
		return 200, map[string]any{"total_count": 0, "workflow_runs": []any{}}
	case strings.HasPrefix(path, "/repos/acme/app/pulls/") && strings.Contains(path, "/reviews?"):
		return 200, []any{}
	}
	return http.StatusNotFound, map[string]any{"message": "Not Found"}
}
