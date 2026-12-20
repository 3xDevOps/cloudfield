package sshd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	githubservice "github.com/3xDevOps/cloudfield/internal/github"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	// defaultPRSearchEvery is how often a session's pull requests are
	// searched for at most, and how long one search may take.
	defaultPRSearchEvery = time.Minute
	// prSearchesPerMinute is a third of the 30 searches a minute GitHub
	// allows a login, which the member's own gh shares.
	prSearchesPerMinute = 10
	// prBranchReadsPerSearch bounds the pull requests one search reads the
	// branches of, which search results leave out; a session with more
	// fills them over its next searches.
	prBranchReadsPerSearch = 10
)

// newPRSearchLimiter allows a login prSearchesPerMinute searches in any
// minute: half at once, the other half spread over the minute.
func newPRSearchLimiter() *rate.Limiter {
	return rate.NewLimiter(rate.Every(2*time.Minute/prSearchesPerMinute), prSearchesPerMinute/2)
}

// followReports has every report of a session's agent search for the
// pull requests it opened, since a report is when it has opened one.
func (s *Server) followReports(ctx context.Context) {
	sub, err := s.cfg.Bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeTimeline}}})
	if err != nil {
		slog.Warn("sshd: follow agent reports; the pull requests agents open are found on close checks only", "error", err)
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer sub.Close() //nolint:errcheck // shutdown
		for {
			select {
			case <-ctx.Done():
				return
			case e, ok := <-sub.Events():
				if !ok {
					return
				}
				if p, timeline := e.Payload.(events.TimelinePayload); timeline && p.Kind == events.TimelineReport {
					s.discoverPullRequests(e.RunID)
				}
			}
		}
	}()
}

// discoverPullRequests records, in the background, the pull requests the
// agent of run opened with its own gh. They are searched for with the
// GitHub login of the run's home, the one gh used there. A run asked
// again within prSearchEvery of its search is searched once more when
// that ends.
func (s *Server) discoverPullRequests(run domain.RunID) {
	if s.cfg.Services.GitHub == nil {
		return
	}
	s.prMu.Lock()
	_, searching := s.prSearched[run]
	s.prSearched[run] = searching
	s.prMu.Unlock()
	if searching || !s.beginHandler() {
		return
	}
	go func() {
		defer s.wg.Done()
		base := s.authCtx()
		for again := true; again; {
			minute := time.NewTimer(s.cfg.prSearchEvery)
			ctx, cancel := context.WithTimeout(base, defaultPRSearchEvery)
			if err := s.searchPullRequests(ctx, run); err != nil {
				slog.Warn("sshd: find the pull requests a session's agent opened", "run", run, "error", err)
			}
			cancel()
			select {
			case <-minute.C:
			case <-base.Done():
				return
			}
			s.prMu.Lock()
			if again = s.prSearched[run]; again {
				s.prSearched[run] = false
			} else {
				delete(s.prSearched, run)
			}
			s.prMu.Unlock()
		}
	}()
}

func (s *Server) searchPullRequests(ctx context.Context, id domain.RunID) error {
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	recorded, err := s.cfg.Store.RunPullRequests(ctx, id)
	if err != nil {
		return err
	}
	// Commits of extra repositories do not move run.LastCommit.
	if len(run.Extras) == 0 && (run.LastCommit == "" || run.LastCommit == run.BaseCommit) && len(recorded) == 0 {
		return nil
	}
	repos := map[string]domain.WorkspaceID{}
	// The run's own repository comes last, so it keeps one an extra shares.
	for _, ws := range append(run.ExtraWorkspaces(), run.WorkspaceID) {
		repo, repoErr := s.pullRequestRepository(ctx, ws)
		if repoErr != nil {
			return repoErr
		}
		if repo != "" {
			repos[repo] = ws
		}
	}
	if len(repos) == 0 {
		return nil
	}
	home := run.HomeMember()
	limiter, _ := s.prSearches.LoadOrStore(home, newPRSearchLimiter())
	if !limiter.(*rate.Limiter).Allow() {
		s.prMu.Lock()
		s.prSearched[id] = true
		s.prMu.Unlock()
		return nil
	}
	prs, err := s.cfg.Services.GitHub.SessionPullRequests(ctx, home, id)
	if errors.Is(err, githubservice.ErrNoLogin) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("search GitHub with the login of %s: %w", home, err)
	}
	var errs []error
	branchReads := 0
	for _, pr := range prs {
		ws, ok := repos[pr.Repository]
		if !ok {
			continue
		}
		owner := ws
		if ws == run.WorkspaceID {
			owner = ""
		}
		found := &store.RunPullRequest{RunID: id, RepoWorkspace: owner, Repository: pr.Repository, Number: pr.Number,
			URL: pr.URL, State: pr.State, Title: pr.Title, MergedAt: pr.MergedAt, ObservedAt: time.Now().UTC(), CreatedAt: pr.CreatedAt}
		if branchReads < prBranchReadsPerSearch && !slices.ContainsFunc(recorded, func(r *store.RunPullRequest) bool {
			return r.Repository == pr.Repository && r.Number == pr.Number && r.HeadBranch != ""
		}) {
			branchReads++
			if _, read, readErr := s.cfg.Services.GitHub.PullRequest(ctx, home, pr.Repository, pr.Number); readErr != nil {
				errs = append(errs, fmt.Errorf("read %s#%d with the login of %s: %w", pr.Repository, pr.Number, home, readErr))
			} else {
				found.HeadBranch, found.BaseBranch, found.Draft = read.HeadRef, read.BaseRef, &read.Draft
			}
		}
		s.recordRunPR(ctx, *run, found, true)
	}
	return errors.Join(errs...)
}

// pullRequestRepository is the owner/name, in lower case, of the GitHub
// repository that pull requests from ws go to, as prDefaults proposes:
// its mirror's source, else its origin. It is "" for neither.
func (s *Server) pullRequestRepository(ctx context.Context, ws domain.WorkspaceID) (string, error) {
	workspace, err := s.cfg.Store.GetWorkspace(ctx, ws)
	if err != nil {
		return "", err
	}
	source := ""
	mirror, err := s.cfg.Store.GetWorkspaceMirror(ctx, ws)
	switch {
	case err == nil:
		source = mirror.SourceURL
	case !errors.Is(err, store.ErrNotFound):
		return "", err
	}
	return strings.ToLower(cmp.Or(protocol.GitHubRemoteRepository(source), protocol.GitHubRemoteRepository(workspace.Origin))), nil
}
