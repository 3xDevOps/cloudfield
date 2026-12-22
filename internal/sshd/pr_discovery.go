package sshd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/time/rate"

	"github.com/3xDevOps/cloudfield/internal/contain"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	githubservice "github.com/3xDevOps/cloudfield/internal/github"
	"github.com/3xDevOps/cloudfield/internal/permissions"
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
	// prRefreshReads bounds the pull requests one run.close_check reads
	// again and prRefreshAtOnce how many at a time; one is read at most
	// every prRefreshEvery.
	prRefreshReads  = 20
	prRefreshAtOnce = 5
	prRefreshEvery  = 30 * time.Second
	prTriedLimit    = 1024
	// prReadsAtOnce and prReadsPerMinute are the close check reads of a
	// login: two full checks at once, then a quarter of the 5000 requests an
	// hour GitHub allows it, at two a read. The member's own gh shares them.
	prReadsAtOnce    = 2 * prRefreshReads
	prReadsPerMinute = 10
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
			if err := contain.Call("find a session's pull requests", string(run), func() error { return s.searchPullRequests(ctx, run) }); err != nil {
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

type prKey struct {
	run        domain.RunID
	repository string
	number     int
}

func keyOf(pr *store.RunPullRequest) prKey { return prKey{pr.RunID, pr.Repository, pr.Number} }

// lastTry is when pr was last read, or a close check last started to.
// Callers hold s.prMu.
func (s *Server) lastTry(pr *store.RunPullRequest) time.Time {
	if at := s.prTried[keyOf(pr)]; at.After(pr.ObservedAt) {
		return at
	}
	return pr.ObservedAt
}

// claimPRRead reports whether a close check may read pr with home's GitHub
// login now, and counts it as tried, so no other check reads it meanwhile.
func (s *Server) claimPRRead(pr *store.RunPullRequest, home domain.MemberID) bool {
	limiter, _ := s.prReads.LoadOrStore(home, rate.NewLimiter(rate.Every(time.Minute/prReadsPerMinute), prReadsAtOnce))
	s.prMu.Lock()
	defer s.prMu.Unlock()
	if time.Since(s.lastTry(pr)) < prRefreshEvery {
		return false
	}
	if len(s.prTried) >= prTriedLimit {
		maps.DeleteFunc(s.prTried, func(_ prKey, at time.Time) bool { return time.Since(at) >= prRefreshEvery })
	}
	if len(s.prTried) >= prTriedLimit || !limiter.(*rate.Limiter).Allow() {
		return false
	}
	if s.prTried == nil {
		s.prTried = make(map[prKey]time.Time)
	}
	s.prTried[keyOf(pr)] = time.Now()
	return true
}

// refreshPullRequests reads again from GitHub the recorded pull requests of
// the runs ids, when own is set, and of their subsessions that actor reaches and that were neither
// merged nor closed, longest untried first, each with the login of its run's
// home, as claimPRRead allows. One it does not read in time, or at all,
// stays as last observed; a write still running then ends behind the caller.
// An error reading a run is left to the check, which reads it again.
func (s *Server) refreshPullRequests(ctx context.Context, actor permissions.Actor, ids []string, own bool) {
	if s.cfg.Services.GitHub == nil {
		return
	}
	type read struct {
		run   *domain.Run
		pr    *store.RunPullRequest
		tried time.Time
	}
	var open []read
	seen := map[domain.RunID]bool{}
	add := func(run *domain.Run) {
		if seen[run.ID] {
			return
		}
		seen[run.ID] = true
		prs, _ := s.cfg.Store.RunPullRequests(ctx, run.ID)
		for _, pr := range prs {
			if pr.State != "merged" && pr.State != "closed" {
				s.prMu.Lock()
				open = append(open, read{run, pr, s.lastTry(pr)})
				s.prMu.Unlock()
			}
		}
	}
	for _, id := range ids {
		run, deps, perr := s.closeTarget(ctx, actor, domain.RunID(id))
		if perr != nil {
			continue
		}
		if own {
			add(run)
		}
		for _, childID := range deps.Children {
			if child, err := s.cfg.Store.GetRun(ctx, childID); err == nil && reachesRun(actor, child) {
				add(child)
			}
		}
	}
	slices.SortStableFunc(open, func(a, b read) int { return a.tried.Compare(b.tried) })
	bounded, cancel := context.WithTimeout(ctx, s.cfg.closeLimits.pullRequests)
	defer cancel()
	if len(open) == 0 || !s.beginHandler() {
		return
	}
	done := make(chan struct{})
	go func() {
		defer s.wg.Done()
		defer close(done)
		var reads errgroup.Group
		reads.SetLimit(prRefreshAtOnce)
		left := prRefreshReads
		for _, r := range open {
			if left == 0 || bounded.Err() != nil {
				break
			}
			home := r.run.HomeMember()
			if !s.claimPRRead(r.pr, home) {
				continue
			}
			left--
			reads.Go(func() error {
				contain.Run("read a session's pull request", string(r.run.ID), func() {
					_, observed, err := s.cfg.Services.GitHub.PullRequest(bounded, home, r.pr.Repository, r.pr.Number)
					if err != nil {
						if !errors.Is(err, githubservice.ErrNoLogin) {
							slog.Warn("sshd: read a session's pull request for its close check", "run", r.run.ID, "repository", r.pr.Repository, "number", r.pr.Number, "home", home, "error", err)
						}
						return
					}
					setObserved(r.pr, observed)
					s.recordRunPR(ctx, *r.run, r.pr, false)
				}, nil)
				return nil
			})
		}
		_ = reads.Wait()
	}()
	select {
	case <-done:
	case <-bounded.Done():
	}
}

// setObserved puts what GitHub answers now in the recorded pull request pr.
func setObserved(pr *store.RunPullRequest, observed githubservice.PullRequest) {
	pr.URL, pr.State, pr.MergedAt, pr.ObservedAt = observed.URL, observed.State, observed.MergedAt, time.Now().UTC()
	pr.Title, pr.HeadBranch, pr.BaseBranch, pr.Draft = observed.Title, observed.HeadRef, observed.BaseRef, &observed.Draft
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
