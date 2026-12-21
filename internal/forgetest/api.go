package forgetest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// PullRequest is a pull request as the forge holds it. HeadSHA is the head
// branch's commit at the last read, and stays fixed once merged.
type PullRequest struct {
	Number      int
	Title       string
	Body        string
	Head, Base  string
	HeadSHA     string
	Draft       bool
	Merged      bool
	MergeMethod string
	MergeSHA    string
	MergedAt    *time.Time
}

// PullRequests returns copies of fullName's pull requests, oldest first.
func (f *Forge) PullRequests(fullName string) []PullRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repos[fullName]
	if rp == nil {
		return nil
	}
	out := make([]PullRequest, 0, len(rp.pulls))
	for _, pr := range rp.pulls {
		out = append(out, *pr)
	}
	return out
}

// SetDraft marks fullName's pull request number as a draft or ready, as a
// person does on GitHub.
func (f *Forge) SetDraft(fullName string, number int, draft bool) {
	f.tb.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repos[fullName]
	if rp == nil || number < 1 || number > len(rp.pulls) {
		f.tb.Fatalf("forgetest: %s has no pull request %d", fullName, number)
	}
	rp.pulls[number-1].Draft = draft
}

var reviewMutations = []string{"addPullRequestReview", "submitPullRequestReview", "dismissPullRequestReview", "updatePullRequestReview", "deletePullRequestReview"}

// isReviewCall reports a request that writes a review: any non-GET under
// /repos/{o}/{r}/pulls/{n}/reviews, or a GraphQL review mutation. It reads
// and restores a GraphQL body.
func isReviewCall(r *http.Request) bool {
	if r.Method == http.MethodPost && r.URL.Path == "/graphql" {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		r.Body = io.NopCloser(bytes.NewReader(body))
		for _, mutation := range reviewMutations {
			if bytes.Contains(body, []byte(mutation)) {
				return true
			}
		}
		return false
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	return r.Method != http.MethodGet && len(parts) >= 6 && parts[0] == "repos" && parts[3] == "pulls" && parts[5] == "reviews"
}

func (f *Forge) serveAPI(w http.ResponseWriter, r *http.Request) {
	if isReviewCall(r) {
		f.tb.Errorf("forgetest: the forge received a review call %s %s", r.Method, r.URL.Path)
		writeMessage(w, http.StatusForbidden, "forgetest: review calls are refused")
		return
	}
	// GitHub answers an account's public profile to anyone.
	login, profile := strings.CutPrefix(r.URL.Path, "/users/")
	profile = profile && r.Method == http.MethodGet
	if !profile && !authorized(r.Header.Get("Authorization")) {
		writeMessage(w, http.StatusUnauthorized, "Bad credentials")
		return
	}
	f.mu.Lock()
	status, failing := f.failures[r.Method+" "+r.URL.Path]
	f.mu.Unlock()
	if failing {
		writeMessage(w, status, "forgetest: injected failure (authorization: "+r.Header.Get("Authorization")+")")
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case profile && strings.EqualFold(login, Login):
		writeJSON(w, http.StatusOK, map[string]any{"id": UserID, "login": Login, "type": "User"})
	case r.URL.Path == "/user" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"id": UserID, "login": Login, "type": "User"})
	case r.URL.Path == "/graphql" && r.Method == http.MethodPost:
		writeJSON(w, http.StatusOK, map[string]any{"data": nil, "errors": []map[string]string{{"message": "forgetest serves no GraphQL"}}})
	case len(parts) >= 3 && parts[0] == "repos":
		f.mu.Lock()
		rp := f.repos[parts[1]+"/"+parts[2]]
		f.mu.Unlock()
		if rp == nil {
			writeMessage(w, http.StatusNotFound, "Not Found")
			return
		}
		f.serveRepo(w, r, rp, parts[3:])
	default:
		writeMessage(w, http.StatusNotFound, "Not Found")
	}
}

func (f *Forge) serveRepo(w http.ResponseWriter, r *http.Request, rp *repo, rest []string) {
	route := r.Method + " " + strings.Join(rest, "/")
	if len(rest) >= 2 && rest[0] == "pulls" {
		route = r.Method + " pulls/{n}" + strings.TrimPrefix(strings.Join(rest[1:], "/"), rest[1])
	}
	if len(rest) >= 3 && rest[0] == "rules" && rest[1] == "branches" && r.Method == http.MethodGet {
		f.serveBranchRules(w, rp, strings.Join(rest[2:], "/"))
		return
	}
	if len(rest) >= 2 && rest[0] == "branches" && r.Method == http.MethodGet {
		f.serveBranch(w, rp, strings.Join(rest[1:], "/"))
		return
	}
	if len(rest) >= 4 && rest[0] == "git" && rest[1] == "ref" && rest[2] == "heads" && r.Method == http.MethodGet {
		f.serveRef(w, rp, "refs/heads/"+strings.Join(rest[3:], "/"))
		return
	}
	if len(rest) == 3 && rest[0] == "commits" {
		route = r.Method + " commits/{sha}/" + rest[2]
	}
	switch route {
	case "GET ":
		owner, name, _ := strings.Cut(rp.fullName, "/")
		writeJSON(w, http.StatusOK, map[string]any{
			"id": rp.id, "full_name": rp.fullName, "name": name, "private": rp.opts.Private,
			"default_branch": rp.opts.DefaultBranch, "owner": map[string]any{"login": owner},
			"permissions": map[string]bool{"admin": false, "push": true, "pull": true},
			"html_url":    "https://github.com/" + rp.fullName, "clone_url": "https://github.com/" + rp.fullName + ".git",
		})
	case "GET actions/permissions/workflow":
		if rp.opts.WorkflowStatus != 0 {
			writeMessage(w, rp.opts.WorkflowStatus, http.StatusText(rp.opts.WorkflowStatus))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"default_workflow_permissions": rp.opts.WorkflowDefault, "can_approve_pull_request_reviews": false})
	case "GET actions/runs":
		writeJSON(w, http.StatusOK, map[string]any{"total_count": 0, "workflow_runs": []any{}})
	case "GET commits/{sha}/check-suites":
		writeJSON(w, http.StatusOK, map[string]any{"total_count": 0, "check_suites": []any{}})
	case "GET commits/{sha}/check-runs":
		writeJSON(w, http.StatusOK, map[string]any{"total_count": 0, "check_runs": []any{}})
	case "GET commits/{sha}/status":
		writeJSON(w, http.StatusOK, map[string]any{"state": "pending", "sha": rest[1], "total_count": 0, "statuses": []any{}})
	case "GET pulls":
		f.listPulls(w, r, rp)
	case "POST pulls":
		f.createPull(w, r, rp)
	case "GET pulls/{n}":
		f.withPull(w, rp, rest[1], func(pr *PullRequest) {
			f.mu.Lock()
			defer f.mu.Unlock()
			writeJSON(w, http.StatusOK, f.pullJSON(rp, pr))
		})
	case "GET pulls/{n}/reviews":
		f.withPull(w, rp, rest[1], func(*PullRequest) { writeJSON(w, http.StatusOK, []any{}) })
	case "PUT pulls/{n}/merge":
		f.withPull(w, rp, rest[1], func(pr *PullRequest) { f.mergePull(w, r, rp, pr) })
	default:
		writeMessage(w, http.StatusNotFound, "Not Found")
	}
}

// serveBranch answers a branch's name and whether it is protected, or 404
// when it does not exist.
func (f *Forge) serveBranch(w http.ResponseWriter, rp *repo, branch string) {
	if f.ref(rp, "refs/heads/"+branch) == "" {
		writeMessage(w, http.StatusNotFound, "Branch not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": branch, "protected": f.protected(rp, branch)})
}

// serveRef answers a ref and the commit it points at, or 404 when it does
// not exist.
func (f *Forge) serveRef(w http.ResponseWriter, rp *repo, ref string) {
	sha := f.ref(rp, ref)
	if sha == "" {
		writeMessage(w, http.StatusNotFound, "Not Found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ref": ref, "object": map[string]any{"sha": sha, "type": "commit"}})
}

func (f *Forge) protected(rp *repo, branch string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(rp.opts.Protected, branch)
}

// serveBranchRules answers GitHub's rules for a branch: an update rule and a
// pull request rule for a Protected branch, none for any other.
func (f *Forge) serveBranchRules(w http.ResponseWriter, rp *repo, branch string) {
	rules := []map[string]any{}
	if f.protected(rp, branch) {
		source := map[string]any{"ruleset_source_type": "Repository", "ruleset_source": rp.fullName, "ruleset_id": 1}
		update, pull := maps.Clone(source), maps.Clone(source)
		update["type"] = "update"
		pull["type"] = "pull_request"
		pull["parameters"] = map[string]any{"required_approving_review_count": 1, "dismiss_stale_reviews_on_push": false,
			"require_code_owner_review": false, "require_last_push_approval": false, "required_review_thread_resolution": false}
		rules = append(rules, update, pull)
	}
	writeJSON(w, http.StatusOK, rules)
}

func (f *Forge) listPulls(w http.ResponseWriter, r *http.Request, rp *repo) {
	query := r.URL.Query()
	state := query.Get("state")
	if state == "" {
		state = "open"
	}
	owner, _, _ := strings.Cut(rp.fullName, "/")
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []map[string]any{}
	for _, pr := range rp.pulls {
		open := !pr.Merged
		if state == "open" && !open || state == "closed" && open ||
			query.Get("head") != "" && query.Get("head") != owner+":"+pr.Head ||
			query.Get("base") != "" && query.Get("base") != pr.Base {
			continue
		}
		out = append(out, f.pullJSON(rp, pr))
	}
	writeJSON(w, http.StatusOK, out)
}

func (f *Forge) createPull(w http.ResponseWriter, r *http.Request, rp *repo) {
	var in struct {
		Title, Body, Head, Base string
		Draft                   bool
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeMessage(w, http.StatusBadRequest, "Problems parsing JSON")
		return
	}
	owner, _, _ := strings.Cut(rp.fullName, "/")
	head := strings.TrimPrefix(in.Head, owner+":")
	switch {
	case in.Title == "" || in.Base == "":
		writeMessage(w, http.StatusUnprocessableEntity, "Validation Failed")
		return
	case f.ref(rp, "refs/heads/"+head) == "" || f.ref(rp, "refs/heads/"+in.Base) == "":
		writeMessage(w, http.StatusUnprocessableEntity, "Validation Failed: head or base does not exist")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, pr := range rp.pulls {
		if !pr.Merged && pr.Head == head && pr.Base == in.Base {
			writeMessage(w, http.StatusUnprocessableEntity, "A pull request already exists for "+owner+":"+head+".")
			return
		}
	}
	pr := &PullRequest{Number: len(rp.pulls) + 1, Title: in.Title, Body: in.Body, Head: head, Base: in.Base, Draft: in.Draft}
	rp.pulls = append(rp.pulls, pr)
	writeJSON(w, http.StatusCreated, f.pullJSON(rp, pr))
}

func (f *Forge) withPull(w http.ResponseWriter, rp *repo, number string, serve func(*PullRequest)) {
	n, err := strconv.Atoi(number)
	f.mu.Lock()
	var pr *PullRequest
	if err == nil && n >= 1 && n <= len(rp.pulls) {
		pr = rp.pulls[n-1]
	}
	f.mu.Unlock()
	if pr == nil {
		writeMessage(w, http.StatusNotFound, "Not Found")
		return
	}
	serve(pr)
}

func (f *Forge) mergePull(w http.ResponseWriter, r *http.Request, rp *repo, pr *PullRequest) {
	var in struct {
		SHA         string `json:"sha"`
		MergeMethod string `json:"merge_method"`
		CommitTitle string `json:"commit_title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		writeMessage(w, http.StatusBadRequest, "Problems parsing JSON")
		return
	}
	if in.MergeMethod == "" {
		in.MergeMethod = "merge"
	}
	if in.MergeMethod != "merge" && in.MergeMethod != "squash" && in.MergeMethod != "rebase" {
		writeMessage(w, http.StatusUnprocessableEntity, "Validation Failed: merge_method")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if pr.Merged {
		writeMessage(w, http.StatusMethodNotAllowed, "Pull Request is not mergeable")
		return
	}
	if pr.Draft {
		writeMessage(w, http.StatusMethodNotAllowed, "Pull Request is still a draft")
		return
	}
	head := f.ref(rp, "refs/heads/"+pr.Head)
	if in.SHA != "" && in.SHA != head {
		writeMessage(w, http.StatusConflict, "Head branch was modified. Review and try the merge again.")
		return
	}
	if in.CommitTitle == "" {
		in.CommitTitle = pr.Title + " (#" + strconv.Itoa(pr.Number) + ")"
	}
	commit, err := f.merge(rp, pr.Base, head, in.MergeMethod, in.CommitTitle)
	switch {
	case errors.Is(err, errMergeConflict):
		writeMessage(w, http.StatusMethodNotAllowed, "Merge conflict")
		return
	case errors.Is(err, errBaseMoved):
		writeMessage(w, http.StatusConflict, "Base branch was modified. Review and try the merge again.")
		return
	case err != nil:
		writeMessage(w, http.StatusInternalServerError, err.Error())
		return
	}
	now := time.Now().UTC()
	pr.Merged, pr.MergeMethod, pr.MergeSHA, pr.MergedAt, pr.HeadSHA = true, in.MergeMethod, commit, &now, head
	writeJSON(w, http.StatusOK, map[string]any{"sha": commit, "merged": true, "message": "Pull Request successfully merged"})
}

// pullJSON is pr as GitHub's REST API returns it; the caller holds f.mu.
func (f *Forge) pullJSON(rp *repo, pr *PullRequest) map[string]any {
	if !pr.Merged {
		if head := f.ref(rp, "refs/heads/"+pr.Head); head != "" {
			pr.HeadSHA = head
		}
	}
	owner, _, _ := strings.Cut(rp.fullName, "/")
	state := "open"
	if pr.Merged {
		state = "closed"
	}
	return map[string]any{
		"number": pr.Number, "title": pr.Title, "body": pr.Body, "state": state, "draft": pr.Draft,
		"html_url": "https://github.com/" + rp.fullName + "/pull/" + strconv.Itoa(pr.Number),
		"user":     map[string]any{"login": Login},
		"head":     map[string]any{"ref": pr.Head, "sha": pr.HeadSHA, "label": owner + ":" + pr.Head, "repo": map[string]any{"full_name": rp.fullName}},
		"base":     map[string]any{"ref": pr.Base, "sha": f.ref(rp, "refs/heads/"+pr.Base), "repo": map[string]any{"full_name": rp.fullName}},
		"merged":   pr.Merged, "merged_at": pr.MergedAt, "closed_at": pr.MergedAt, "merge_commit_sha": pr.MergeSHA,
		"mergeable": true, "mergeable_state": "clean",
		"requested_reviewers": []any{}, "requested_teams": []any{},
	}
}

func writeMessage(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"message": message, "documentation_url": "https://docs.github.com/rest"})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
