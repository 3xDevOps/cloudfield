package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
)

// QueueRemoval is a merge queue removing a pull request without merging
// it. Reason is GitHub's, such as failed_checks or manual.
type QueueRemoval struct {
	At     time.Time
	Reason string
}

// MergeQueue is where a pull request stands with merging. Removal is the
// queue's last removal of it without merging, nil while it is queued, was
// never queued, or the queue merged it. CanMerge is GitHub's own answer that
// it can merge now: open, not a draft, no conflict, no review still required
// or changes requested, every check it counts passed, and not already set to
// merge by itself. Computing says
// GitHub has not worked that answer out yet, which it does on being asked:
// CanMerge is then false and means nothing.
type MergeQueue struct {
	// Head is the head commit the answers are about.
	Head      string
	Removal   *QueueRemoval
	Queued    bool
	CanMerge  bool
	Computing bool
}

const lastQueueEventQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    defaultBranchRef { name }
    viewerPermission
    pullRequest(number: $number) {
      state isDraft isInMergeQueue mergeable mergeStateStatus reviewDecision headRefOid baseRefName
      autoMergeRequest { enabledAt }
      reviewRequests { totalCount }
      timelineItems(itemTypes: [ADDED_TO_MERGE_QUEUE_EVENT, REMOVED_FROM_MERGE_QUEUE_EVENT], last: 1) {
        nodes { __typename ... on RemovedFromMergeQueueEvent { createdAt reason } }
      }
    }
  }
}`

// MergeQueueState reads repo#number's latest merge queue event and whether
// GitHub says it is queued and can merge. Only GraphQL says why the queue
// removed a pull request; the REST timeline records a removal before the
// merge that caused it.
func (s *Service) MergeQueueState(ctx context.Context, token, repo string, number int) (MergeQueue, error) {
	state, err := s.mergeQueueState(ctx, token, repo, number)
	if err != nil {
		return MergeQueue{}, err
	}
	return *state, nil
}

func (s *Service) mergeQueueState(ctx context.Context, token, repo string, number int) (*MergeQueue, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || !validFullName(repo) || number <= 0 {
		return nil, errors.New("github: pull request must be an owner/name on github.com and a positive number")
	}
	query, err := json.Marshal(map[string]any{
		"query":     lastQueueEventQuery,
		"variables": map[string]any{"owner": owner, "name": name, "number": number},
	})
	if err != nil {
		return nil, err
	}
	var answer struct {
		Data struct {
			Repository *struct {
				DefaultBranchRef *struct {
					Name string `json:"name"`
				} `json:"defaultBranchRef"`
				ViewerPermission string `json:"viewerPermission"`
				PullRequest      *struct {
					State            string `json:"state"`
					IsDraft          bool   `json:"isDraft"`
					IsInMergeQueue   bool   `json:"isInMergeQueue"`
					Mergeable        string `json:"mergeable"`
					MergeStateStatus string `json:"mergeStateStatus"`
					ReviewDecision   string `json:"reviewDecision"`
					HeadRefOid       string `json:"headRefOid"`
					BaseRefName      string `json:"baseRefName"`
					ReviewRequests   struct {
						TotalCount int `json:"totalCount"`
					} `json:"reviewRequests"`
					AutoMergeRequest *struct {
						EnabledAt time.Time `json:"enabledAt"`
					} `json:"autoMergeRequest"`
					TimelineItems struct {
						Nodes []struct {
							Type      string    `json:"__typename"`
							CreatedAt time.Time `json:"createdAt"`
							Reason    string    `json:"reason"`
						} `json:"nodes"`
					} `json:"timelineItems"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	header, _, err := s.request(ctx, token, http.MethodPost, "/graphql", query, "", &answer)
	if err != nil {
		return nil, err
	}
	if len(answer.Errors) > 0 {
		message := truncate(strings.ReplaceAll(answer.Errors[0].Message, token, "[redacted]"), errorMessageMax)
		// GraphQL answers its rate limit with HTTP 200.
		if answer.Errors[0].Type == "RATE_LIMITED" {
			return nil, &RateLimitError{Status: http.StatusOK, Message: message, RetryAt: retryAt(header, time.Now())}
		}
		return nil, errors.New("github: GraphQL: " + message)
	}
	if answer.Data.Repository == nil || answer.Data.Repository.PullRequest == nil {
		return nil, errors.New("github: GraphQL returned no pull request")
	}
	pr := answer.Data.Repository.PullRequest
	// CLEAN is GitHub's "mergeable and passing commit status"; the other
	// fields are checked too so that an answer GitHub has not finished
	// computing (UNKNOWN) is never read as yes.
	// What already says no is an answer, whatever GitHub is still computing.
	// A status GitHub has computed and that is not CLEAN is one of them.
	// A review somebody asked for is waited on though no rule requires it,
	// and a pull request into another one's branch is merged by retargeting
	// it once that one has merged.
	stacked := answer.Data.Repository.DefaultBranchRef != nil && pr.BaseRefName != answer.Data.Repository.DefaultBranchRef.Name
	// Merge or queue it is said to the session's owner, who must be able to.
	mayMerge := slices.Contains([]string{"", "WRITE", "MAINTAIN", "ADMIN"}, answer.Data.Repository.ViewerPermission)
	eligible := pr.State == "OPEN" && !pr.IsDraft && pr.AutoMergeRequest == nil && pr.ReviewRequests.TotalCount == 0 && !stacked && mayMerge &&
		pr.ReviewDecision != "REVIEW_REQUIRED" && pr.ReviewDecision != "CHANGES_REQUESTED" &&
		(pr.Mergeable == "MERGEABLE" || pr.Mergeable == "UNKNOWN") && (pr.MergeStateStatus == "CLEAN" || pr.MergeStateStatus == "UNKNOWN")
	state := &MergeQueue{
		Queued:   pr.IsInMergeQueue,
		Head:     pr.HeadRefOid,
		CanMerge: eligible && pr.Mergeable == "MERGEABLE" && pr.MergeStateStatus == "CLEAN",
	}
	state.Computing = eligible && !state.CanMerge
	if nodes := pr.TimelineItems.Nodes; len(nodes) == 1 && nodes[0].Type == "RemovedFromMergeQueueEvent" && nodes[0].Reason != "merged" {
		state.Removal = &QueueRemoval{At: nodes[0].CreatedAt, Reason: truncate(nodes[0].Reason, errorMessageMax)}
	}
	return state, nil
}
