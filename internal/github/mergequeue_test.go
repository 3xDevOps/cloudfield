package github

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMergeQueueRemoval(t *testing.T) {
	reset := time.Now().Add(20 * time.Minute).Truncate(time.Second)
	for _, tc := range []struct {
		name, body string
		reset      bool
		want       *QueueRemoval
		err        string
	}{
		{"failed checks", `{"data":{"repository":{"pullRequest":{"timelineItems":{"nodes":[{"__typename":"RemovedFromMergeQueueEvent","createdAt":"2026-11-11T08:31:08Z","reason":"failed_checks"}]}}}}}`,
			false, &QueueRemoval{At: time.Date(2026, 11, 11, 8, 31, 8, 0, time.UTC), Reason: "failed_checks"}, ""},
		{"merged", `{"data":{"repository":{"pullRequest":{"timelineItems":{"nodes":[{"__typename":"RemovedFromMergeQueueEvent","createdAt":"2026-11-11T09:08:02Z","reason":"merged"}]}}}}}`, false, nil, ""},
		{"queued", `{"data":{"repository":{"pullRequest":{"timelineItems":{"nodes":[{"__typename":"AddedToMergeQueueEvent"}]}}}}}`, false, nil, ""},
		{"never queued", `{"data":{"repository":{"pullRequest":{"timelineItems":{"nodes":[]}}}}}`, false, nil, ""},
		{"no repository", `{"data":{"repository":null}}`, false, nil, "GraphQL returned no pull request"},
		{"refused", `{"data":null,"errors":[{"type":"FORBIDDEN","message":"Resource not accessible by integration"}]}`, false, nil, "github: GraphQL: Resource not accessible by integration"},
		{"rate limited", `{"data":null,"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`, true, nil, "rate limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent struct {
				Query     string         `json:"query"`
				Variables map[string]any `json:"variables"`
			}
			s, _ := newTestService(t, nativeCredentials(), func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodPost || r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer "+testToken {
					t.Fatalf("request = %s %s", r.Method, r.URL)
				}
				data, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(data, &sent); err != nil {
					t.Fatalf("body %q: %v", data, err)
				}
				response := jsonResponse(http.StatusOK, tc.body)
				if tc.reset {
					response.Header.Set("X-RateLimit-Remaining", "0")
					response.Header.Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
				}
				return response, nil
			})
			state, err := s.MergeQueueState(context.Background(), testToken, "acme/app", 7)
			got := state.Removal
			if sent.Variables["owner"] != "acme" || sent.Variables["name"] != "app" || sent.Variables["number"] != float64(7) ||
				!strings.Contains(sent.Query, "REMOVED_FROM_MERGE_QUEUE_EVENT") {
				t.Fatalf("sent = %+v", sent)
			}
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				var limited *RateLimitError
				if tc.reset && (!errors.As(err, &limited) || !limited.RetryAt.Equal(reset)) {
					t.Fatalf("err = %#v, want a rate limit until %s", err, reset)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if (got == nil) != (tc.want == nil) || got != nil && (!got.At.Equal(tc.want.At) || got.Reason != tc.want.Reason) {
				t.Fatalf("removal = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// GitHub's own answer decides whether a pull request can merge: every part
// of it must say yes, and one it has not finished computing says nothing.
func TestMergeQueueStateSaysWhetherThePullRequestCanMerge(t *testing.T) {
	pull := func(state string, draft, queued bool, mergeable, status, review string) string {
		repository := map[string]any{"defaultBranchRef": map[string]any{"name": "main"}, "viewerPermission": "WRITE"}
		fields := map[string]any{"baseRefName": "main", "reviewRequests": map[string]any{"totalCount": 0}, "state": state, "isDraft": draft, "isInMergeQueue": queued, "mergeable": mergeable, "mergeStateStatus": status, "headRefOid": "1111111",
			"reviewDecision": nil, "autoMergeRequest": nil, "timelineItems": map[string]any{"nodes": []any{}}}
		switch review {
		case "":
		case "review asked for":
			fields["reviewRequests"] = map[string]any{"totalCount": 1}
		case "read only":
			repository["viewerPermission"] = "READ"
		case "stacked":
			fields["baseRefName"] = "feature"
		case "auto-merge":
			fields["autoMergeRequest"] = map[string]any{"enabledAt": "2026-11-29T03:00:00Z"}
		default:
			fields["reviewDecision"] = review
		}
		repository["pullRequest"] = fields
		body, err := json.Marshal(map[string]any{"data": map[string]any{"repository": repository}})
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	for _, tc := range []struct {
		name, body       string
		canMerge, queued bool
	}{
		{"green and unqueued", pull("OPEN", false, false, "MERGEABLE", "CLEAN", ""), true, false},
		{"approved", pull("OPEN", false, false, "MERGEABLE", "CLEAN", "APPROVED"), true, false},
		{"queued", pull("OPEN", false, true, "MERGEABLE", "CLEAN", ""), true, true},
		// Each guard alone says no, whatever the rest says.
		{"draft", pull("OPEN", true, false, "MERGEABLE", "CLEAN", ""), false, false},
		{"review required", pull("OPEN", false, false, "MERGEABLE", "CLEAN", "REVIEW_REQUIRED"), false, false},
		{"changes requested", pull("OPEN", false, false, "MERGEABLE", "CLEAN", "CHANGES_REQUESTED"), false, false},
		{"a review asked for that no rule requires", pull("OPEN", false, false, "MERGEABLE", "CLEAN", "review asked for"), false, false},
		{"in a repository its owner cannot merge in", pull("OPEN", false, false, "MERGEABLE", "CLEAN", "read only"), false, false},
		{"into another pull request's branch", pull("OPEN", false, false, "MERGEABLE", "CLEAN", "stacked"), false, false},
		{"set to merge by itself", pull("OPEN", false, false, "MERGEABLE", "CLEAN", "auto-merge"), false, false},
		{"conflict, status clean", pull("OPEN", false, false, "CONFLICTING", "CLEAN", ""), false, false},
		{"checks failing or pending", pull("OPEN", false, false, "MERGEABLE", "BLOCKED", ""), false, false},
		{"unstable", pull("OPEN", false, false, "MERGEABLE", "UNSTABLE", ""), false, false},
		{"conflict", pull("OPEN", false, false, "CONFLICTING", "DIRTY", ""), false, false},
		{"behind", pull("OPEN", false, false, "MERGEABLE", "BEHIND", ""), false, false},
		{"not computed yet", pull("OPEN", false, false, "UNKNOWN", "UNKNOWN", ""), false, false},
		{"mergeable, status not computed", pull("OPEN", false, false, "MERGEABLE", "UNKNOWN", ""), false, false},
		// What already says no is an answer while the rest is computed.
		{"behind, mergeable not computed", pull("OPEN", false, false, "UNKNOWN", "BEHIND", ""), false, false},
		{"blocked, mergeable not computed", pull("OPEN", false, false, "UNKNOWN", "BLOCKED", ""), false, false},
		{"a draft, not computed", pull("OPEN", true, false, "UNKNOWN", "UNKNOWN", ""), false, false},
		{"review required, not computed", pull("OPEN", false, false, "UNKNOWN", "UNKNOWN", "REVIEW_REQUIRED"), false, false},
		{"set to merge by itself, not computed", pull("OPEN", false, false, "UNKNOWN", "UNKNOWN", "auto-merge"), false, false},
		{"closed", pull("CLOSED", false, false, "MERGEABLE", "CLEAN", ""), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var query string
			s, _ := newTestService(t, nativeCredentials(), func(r *http.Request) (*http.Response, error) {
				data, _ := io.ReadAll(r.Body)
				query = string(data)
				return jsonResponse(http.StatusOK, tc.body), nil
			})
			got, err := s.MergeQueueState(context.Background(), testToken, "acme/app", 7)
			if err != nil {
				t.Fatal(err)
			}
			if got.CanMerge != tc.canMerge || got.Queued != tc.queued || got.Removal != nil || got.Head != "1111111" ||
				got.Computing != (tc.name == "not computed yet" || tc.name == "mergeable, status not computed") {
				t.Fatalf("state = %+v, want can merge %v, queued %v", got, tc.canMerge, tc.queued)
			}
			for _, field := range []string{" state ", "baseRefName", "defaultBranchRef", "viewerPermission", "reviewRequests", "isInMergeQueue", "mergeStateStatus", "mergeable", "reviewDecision", "isDraft", "autoMergeRequest", "headRefOid"} {
				if !strings.Contains(query, field) {
					t.Fatalf("query %q does not ask for %s", query, field)
				}
			}
		})
	}
}

// queueGitHub answers the pull request, its merge queue state with
// stateBody and the queue's entries with entriesBody, as GraphQL does.
func queueGitHub(t *testing.T, entries func(*http.Request) *http.Response) *Service {
	t.Helper()
	s, _ := newTestService(t, nativeCredentials(), func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/user":
			return accountResponse(), nil
		case "/graphql":
			data, _ := io.ReadAll(r.Body)
			if strings.Contains(string(data), "timelineItems") {
				return jsonResponse(http.StatusOK, `{"data":{"repository":{"defaultBranchRef":{"name":"main"},"viewerPermission":"WRITE",`+
					`"pullRequest":{"state":"OPEN","isInMergeQueue":true,"mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","headRefOid":"`+headSHA+`",`+
					`"baseRefName":"main","timelineItems":{"nodes":[]}}}}}`), nil
			}
			return entries(r), nil
		}
		t.Fatalf("request to %s", r.URL)
		return nil, nil
	})
	return s
}

// TestMemberQueueReadsTheBaseBranchsEntries: a queue read gives the pull
// request's own state and its base branch's queue entries.
func TestMemberQueueReadsTheBaseBranchsEntries(t *testing.T) {
	s := queueGitHub(t, func(*http.Request) *http.Response {
		return jsonResponse(http.StatusOK, `{"data":{"repository":{"pullRequest":{"mergeQueue":{"entries":{"totalCount":2,"nodes":[`+
			`{"position":1,"state":"AWAITING_CHECKS","enqueuedAt":"2026-12-15T08:00:00Z","pullRequest":{"number":5,"title":"Add login"}},`+
			`{"position":2,"state":"QUEUED","enqueuedAt":"2026-12-15T08:05:00Z","pullRequest":{"number":7,"title":"Fix login"}}]}}}}}}`)
	})
	account, q, err := s.MemberMergeQueue(t.Context(), "member-1", "acme/app", 7, pass)
	if err != nil {
		t.Fatal(err)
	}
	want := []QueueEntry{{Position: 1, Number: 5, State: "AWAITING_CHECKS", EnqueuedAt: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC), Title: "Add login"},
		{Position: 2, Number: 7, State: "QUEUED", EnqueuedAt: time.Date(2026, 12, 15, 8, 5, 0, 0, time.UTC), Title: "Fix login"}}
	if account.Login != "octocat" || !q.Queued || q.Head != headSHA || q.EntriesTotal != 2 || len(q.Entries) != 2 ||
		q.Entries[0] != want[0] || q.Entries[1] != want[1] {
		t.Fatalf("queue = %+v as %+v; want queued and two entries", q, account)
	}
}

// TestQueueRateLimitNamesTheRetryTime: a rate-limited queue read fails
// with the time GitHub says to retry after.
func TestQueueRateLimitNamesTheRetryTime(t *testing.T) {
	reset := time.Now().Add(20 * time.Minute).Truncate(time.Second)
	s := queueGitHub(t, func(*http.Request) *http.Response {
		response := jsonResponse(http.StatusForbidden, `{"message":"API rate limit exceeded for user ID 42."}`)
		response.Header.Set("X-RateLimit-Remaining", "0")
		response.Header.Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		return response
	})
	_, _, err := s.MemberMergeQueue(t.Context(), "member-1", "acme/app", 7, pass)
	if err == nil || !strings.HasSuffix(err.Error(), "retry after "+reset.UTC().Format(time.RFC3339)) {
		t.Fatalf("rate-limited queue read = %v; want the retry time %s", err, reset.UTC().Format(time.RFC3339))
	}
}

// The queue tests a commit of its own, not the pull request's head.
func TestMergeQueueStateNamesTheCommitTheQueueTests(t *testing.T) {
	for entry, want := range map[string]string{
		`{"headCommit":{"oid":"` + headSHA + `"}}`: headSHA,
		`{"headCommit":null}`:                      "",
		`null`:                                     "",
	} {
		s, _ := newTestService(t, nativeCredentials(), func(*http.Request) (*http.Response, error) {
			return jsonResponse(http.StatusOK, `{"data":{"repository":{"pullRequest":{"isInMergeQueue":true,"mergeQueueEntry":`+entry+`,"timelineItems":{"nodes":[]}}}}}`), nil
		})
		got, err := s.MergeQueueState(t.Context(), testToken, "acme/app", 7)
		if err != nil || got.EntryHead != want {
			t.Fatalf("%s: entry head = %q, %v; want %q", entry, got.EntryHead, err, want)
		}
	}
}

func TestMergeQueueStateSaysWhenTheAttemptWasQueued(t *testing.T) {
	const added, removed = `{"__typename":"AddedToMergeQueueEvent","createdAt":"2026-12-23T02:00:00Z"}`,
		`{"__typename":"RemovedFromMergeQueueEvent","createdAt":"2026-12-23T02:05:00Z","reason":"failed_checks"}`
	for nodes, want := range map[string]struct{ known, removed bool }{
		added: {true, false}, removed + "," + added: {true, false}, added + "," + removed: {true, true}, removed: {false, true}, "": {false, false},
	} {
		s, _ := newTestService(t, nativeCredentials(), func(*http.Request) (*http.Response, error) {
			return jsonResponse(http.StatusOK, `{"data":{"repository":{"pullRequest":{"timelineItems":{"nodes":[`+nodes+`]}}}}}`), nil
		})
		got, err := s.MergeQueueState(t.Context(), testToken, "acme/app", 7)
		if err != nil || got.AddedAt.IsZero() == want.known || (got.Removal != nil) != want.removed {
			t.Fatalf("%s: state = %+v, %v; want added known %v, removed %v", nodes, got, err, want.known, want.removed)
		}
	}
}
