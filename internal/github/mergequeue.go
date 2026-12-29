package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
	Head string
	// EntryHead is the commit the queue tests the pull request as, empty
	// while it is not queued or the queue has not made it.
	EntryHead string
	// AddedAt is when the attempt the queue tests, or the one Removal ended,
	// was queued; zero when GitHub's last two queue events do not say.
	AddedAt   time.Time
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
      mergeQueueEntry { headCommit { oid } }
      reviewRequests { totalCount }
      timelineItems(itemTypes: [ADDED_TO_MERGE_QUEUE_EVENT, REMOVED_FROM_MERGE_QUEUE_EVENT], last: 2) {
        nodes { __typename ... on AddedToMergeQueueEvent { createdAt } ... on RemovedFromMergeQueueEvent { createdAt reason } }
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
	if !ok || !ValidFullName(repo) || number <= 0 {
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
					MergeQueueEntry *struct {
						HeadCommit *struct {
							OID string `json:"oid"`
						} `json:"headCommit"`
					} `json:"mergeQueueEntry"`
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
		return nil, graphQLError(answer.Errors[0].Type, answer.Errors[0].Message, token, header)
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
	// Merge or queue it is said of what the login the wait is read with may do.
	mayMerge := slices.Contains([]string{"WRITE", "MAINTAIN", "ADMIN"}, answer.Data.Repository.ViewerPermission)
	eligible := pr.State == "OPEN" && !pr.IsDraft && pr.AutoMergeRequest == nil && pr.ReviewRequests.TotalCount == 0 && !stacked && mayMerge &&
		pr.ReviewDecision != "REVIEW_REQUIRED" && pr.ReviewDecision != "CHANGES_REQUESTED" &&
		(pr.Mergeable == "MERGEABLE" || pr.Mergeable == "UNKNOWN") && (pr.MergeStateStatus == "CLEAN" || pr.MergeStateStatus == "UNKNOWN")
	state := &MergeQueue{
		Queued:   pr.IsInMergeQueue,
		Head:     pr.HeadRefOid,
		CanMerge: eligible && pr.Mergeable == "MERGEABLE" && pr.MergeStateStatus == "CLEAN",
	}
	state.Computing = eligible && !state.CanMerge
	if entry := pr.MergeQueueEntry; entry != nil && entry.HeadCommit != nil && validSHA(entry.HeadCommit.OID) {
		state.EntryHead = entry.HeadCommit.OID
	}
	nodes := pr.TimelineItems.Nodes
	if n := len(nodes) - 1; n >= 0 && nodes[n].Type == "RemovedFromMergeQueueEvent" {
		if nodes[n].Reason != "merged" {
			state.Removal = &QueueRemoval{At: nodes[n].CreatedAt, Reason: truncate(nodes[n].Reason, errorMessageMax)}
		}
		nodes = nodes[:n]
	}
	if n := len(nodes) - 1; n >= 0 && nodes[n].Type == "AddedToMergeQueueEvent" {
		state.AddedAt = nodes[n].CreatedAt
	}
	return state, nil
}

// graphQLError is a GraphQL answer's first error, with token redacted.
func graphQLError(typ, message, token string, header http.Header) error {
	message = truncate(strings.ReplaceAll(message, token, "[redacted]"), errorMessageMax)
	// GraphQL answers its rate limit with HTTP 200.
	if typ == "RATE_LIMITED" {
		return &RateLimitError{Status: http.StatusOK, Message: message, RetryAt: retryAt(header, time.Now())}
	}
	return errors.New("github: GraphQL: " + message)
}

// entriesMax is how many entries of a merge queue one read lists.
const entriesMax = 50

// QueueEntry is a pull request in a merge queue; Number and Title are
// empty when the reader cannot see its pull request.
type QueueEntry struct {
	Position, Number int
	State            string
	EnqueuedAt       time.Time
	Title            string
}

// PullQueue is a pull request's MergeQueue and the first entriesMax of
// EntriesTotal entries in its base branch's queue.
type PullQueue struct {
	MergeQueue
	Entries      []QueueEntry
	EntriesTotal int
}

const queueEntriesQuery = `query($owner: String!, $name: String!, $number: Int!, $first: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      mergeQueue {
        entries(first: $first) {
          totalCount
          nodes { position state enqueuedAt pullRequest { number title } }
        }
      }
    }
  }
}`

// MemberMergeQueue reads where fullName#number stands with merging and its
// base branch's queue entries, with member's own GitHub sign-in, read and
// verified again for this call. check runs before the sign-in is read and
// before every request.
func (s *Service) MemberMergeQueue(ctx context.Context, member domain.MemberID, fullName string, number int, check func(context.Context) error) (Account, PullQueue, error) {
	owner, name, ok := strings.Cut(fullName, "/")
	if !ok || !ValidFullName(fullName) || number <= 0 {
		return Account{}, PullQueue{}, errors.New("github: pull request must be an owner/name on github.com and a positive number")
	}
	if err := check(ctx); err != nil {
		return Account{}, PullQueue{}, err
	}
	token, account, err := s.existingCredentials(ctx, member)
	if err != nil {
		return Account{}, PullQueue{}, err
	}
	if err = check(ctx); err != nil {
		return Account{}, PullQueue{}, err
	}
	state, err := s.mergeQueueState(ctx, token, fullName, number)
	if err != nil {
		return Account{}, PullQueue{}, err
	}
	if err = check(ctx); err != nil {
		return Account{}, PullQueue{}, err
	}
	query, err := json.Marshal(map[string]any{
		"query":     queueEntriesQuery,
		"variables": map[string]any{"owner": owner, "name": name, "number": number, "first": entriesMax},
	})
	if err != nil {
		return Account{}, PullQueue{}, err
	}
	var answer struct {
		Data struct {
			Repository *struct {
				PullRequest *struct {
					MergeQueue *struct {
						Entries struct {
							TotalCount int `json:"totalCount"`
							Nodes      []struct {
								Position    int       `json:"position"`
								State       string    `json:"state"`
								EnqueuedAt  time.Time `json:"enqueuedAt"`
								PullRequest *struct {
									Number int    `json:"number"`
									Title  string `json:"title"`
								} `json:"pullRequest"`
							} `json:"nodes"`
						} `json:"entries"`
					} `json:"mergeQueue"`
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
		return Account{}, PullQueue{}, err
	}
	if len(answer.Errors) > 0 {
		return Account{}, PullQueue{}, graphQLError(answer.Errors[0].Type, answer.Errors[0].Message, token, header)
	}
	if answer.Data.Repository == nil || answer.Data.Repository.PullRequest == nil {
		return Account{}, PullQueue{}, errors.New("github: GraphQL returned no pull request")
	}
	q := PullQueue{MergeQueue: *state, Entries: []QueueEntry{}}
	if mq := answer.Data.Repository.PullRequest.MergeQueue; mq != nil {
		q.EntriesTotal = mq.Entries.TotalCount
		for _, n := range mq.Entries.Nodes[:min(len(mq.Entries.Nodes), entriesMax)] {
			e := QueueEntry{Position: n.Position, State: n.State, EnqueuedAt: n.EnqueuedAt}
			if n.PullRequest != nil {
				e.Number, e.Title = n.PullRequest.Number, n.PullRequest.Title
			}
			q.Entries = append(q.Entries, e)
		}
	}
	return account, q, nil
}
