package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/repotoken"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// RepositoryTokens gives a token that reaches one GitHub repository for at
// most an hour, as a repotoken.Client does.
type RepositoryTokens interface {
	Token(ctx context.Context, repository string) (repotoken.Token, error)
}

const (
	// repositoryTokenMount is where a scoped session reads its token: gh
	// through GH_CONFIG_DIR, git through a credential store. It is outside
	// the home and the checkout, so nothing that copies either takes it.
	repositoryTokenMount = "/run/repository-token"
	repositoryTokenDir   = "repository-token"
	// repositoryTokenRecord, beside the mounted directory, says which
	// repository the session's token is for and when it expires.
	repositoryTokenRecord = "repository-token.json"
	// repositoryTokenRenew is how long before its expiry an awake
	// session's token is replaced.
	repositoryTokenRenew    = 20 * time.Minute
	repositoryTokenTimeout  = 15 * time.Second
	repositoryTokenLostNote = "This session's GitHub token for %s could not be renewed, so it has none until one can be had: %v"
	ghHosts                 = "hosts.yml"
	gitCredentials          = "git-credentials"
)

type repositoryTokenState struct {
	Repository string    `json:"repository"`
	ExpiresAt  time.Time `json:"expires_at"`
}

func (s *Scheduler) repositoryTokenState(run domain.RunID) (repositoryTokenState, error) {
	var state repositoryTokenState
	data, err := os.ReadFile(filepath.Join(s.accountConfigRoot(), string(run), repositoryTokenRecord))
	if err != nil {
		return state, err
	}
	if err = json.Unmarshal(data, &state); err != nil {
		return state, fmt.Errorf("scheduler: read the repository token record of %s: %w", run, err)
	}
	return state, nil
}

// writeRepositoryToken replaces what run's session reads at
// repositoryTokenMount: token's files, or with a zero token nothing, as
// for a session that is stopped or was refused one.
func (s *Scheduler) writeRepositoryToken(run domain.RunID, repository string, token repotoken.Token) error {
	dir := filepath.Join(s.accountConfigRoot(), string(run))
	if err := os.MkdirAll(filepath.Join(dir, repositoryTokenDir), 0o700); err != nil {
		return fmt.Errorf("scheduler: create the session's repository token directory: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("scheduler: open the session's repository token directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	files := map[string]string{
		ghHosts:        "github.com:\n    oauth_token: " + token.Value + "\n    user: x-access-token\n    git_protocol: https\n",
		gitCredentials: "https://x-access-token:" + token.Value + "@github.com\n",
	}
	for name, content := range files {
		name = path.Join(repositoryTokenDir, name)
		if token.Value == "" {
			if err = root.Remove(name); errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
		} else {
			err = writeFileAtomic(root, name, []byte(content))
		}
		if err != nil {
			return fmt.Errorf("scheduler: write the session's repository token: %w", err)
		}
	}
	record, _ := json.Marshal(repositoryTokenState{Repository: repository, ExpiresAt: token.ExpiresAt})
	if err = writeFileAtomic(root, repositoryTokenRecord, record); err != nil {
		return fmt.Errorf("scheduler: record the session's repository token: %w", err)
	}
	return nil
}

// fetchRepositoryToken asks for a token for repository and gives it to
// run's session. A refusal leaves the session without one, never with
// another credential.
func (s *Scheduler) fetchRepositoryToken(ctx context.Context, run domain.RunID, repository string) error {
	ctx, cancel := context.WithTimeout(ctx, repositoryTokenTimeout)
	defer cancel()
	token, err := s.cfg.RepositoryTokens.Token(ctx, repository)
	if err != nil {
		token = repotoken.Token{}
	}
	return errors.Join(err, s.writeRepositoryToken(run, repository, token))
}

// repositoryTokenMounts gives a scoped session a token for its workspace's
// GitHub repository, in place of the member's own GitHub login, which its
// home does not hold. A workspace with no GitHub repository, and a server
// with no RepositoryTokens, give it none. A token that could not be had
// is noted on the timeline and asked for again while the session is awake.
func (s *Scheduler) repositoryTokenMounts(ctx context.Context, run *domain.Run, ws *domain.Workspace, env map[string]string) ([]runtime.Mount, error) {
	repository, ok := carry.GitHubRepository(ws.Origin)
	if s.cfg.RepositoryTokens == nil || !ok {
		return nil, nil
	}
	if err := s.fetchRepositoryToken(ctx, run.ID, repository); err != nil {
		if _, stateErr := s.repositoryTokenState(run.ID); stateErr != nil {
			return nil, err
		}
		s.publishTimeline(ctx, ws.ID, run.ID, "", events.TimelineNote, fmt.Sprintf("This session has no GitHub token for %s: %v", repository, err))
	}
	n, _ := strconv.Atoi(env["GIT_CONFIG_COUNT"])
	// An empty helper drops the helpers of every file read before it.
	for _, helper := range []string{"", "store --file=" + path.Join(repositoryTokenMount, gitCredentials)} {
		env["GIT_CONFIG_KEY_"+strconv.Itoa(n)] = "credential.https://github.com.helper"
		env["GIT_CONFIG_VALUE_"+strconv.Itoa(n)] = helper
		n++
	}
	env["GIT_CONFIG_COUNT"] = strconv.Itoa(n)
	env["GH_CONFIG_DIR"] = repositoryTokenMount
	dir := filepath.Join(s.accountConfigRoot(), string(run.ID), repositoryTokenDir)
	return []runtime.Mount{{HostPath: dir, ContainerPath: repositoryTokenMount, ReadOnly: true}}, nil
}

// freshRepositoryToken gives run's scoped session a token with more than
// repositoryTokenRenew to live, where its plan gave it one. A token that
// cannot be had leaves it none. Caller holds the run's lifecycleMu.
func (s *Scheduler) freshRepositoryToken(ctx context.Context, run domain.RunID) error {
	if s.cfg.RepositoryTokens == nil || !s.cfg.ScopedSessions {
		return nil
	}
	state, err := s.repositoryTokenState(run)
	if errors.Is(err, fs.ErrNotExist) || err == nil && time.Until(state.ExpiresAt) > repositoryTokenRenew {
		return nil
	}
	if err != nil {
		return err
	}
	return s.fetchRepositoryToken(ctx, run, state.Repository)
}

// dropRepositoryToken removes the token run's session reads. Caller holds
// the run's lifecycleMu.
func (s *Scheduler) dropRepositoryToken(run domain.RunID) error {
	state, err := s.repositoryTokenState(run)
	if errors.Is(err, fs.ErrNotExist) || err == nil && state.ExpiresAt.IsZero() {
		return nil
	}
	if err != nil {
		return err
	}
	return s.writeRepositoryToken(run, state.Repository, repotoken.Token{})
}

// renewRepositoryTokens keeps the token of each awake scoped session
// fresh, and removes one a stopped VM was left with. A wake and a stop do
// both themselves; a session one of them holds is left to it.
func (s *Scheduler) renewRepositoryTokens(ctx context.Context) {
	if s.cfg.RepositoryTokens == nil || !s.cfg.ScopedSessions || !s.repositoryTokensRenewing.CompareAndSwap(false, true) {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer s.repositoryTokensRenewing.Store(false)
		s.mu.Lock()
		entries := slices.Collect(maps.Values(s.runs))
		s.mu.Unlock()
		for _, entry := range entries {
			if !entry.lifecycleMu.TryLock() {
				continue
			}
			s.mu.Lock()
			asleep, running := !entry.asleepSince.IsZero(), entry.asleepRunning
			s.mu.Unlock()
			var err error
			switch {
			case !asleep:
				had, _ := s.repositoryTokenState(entry.runID)
				err = s.freshRepositoryToken(ctx, entry.runID)
				// A token that could not be had leaves none, so the next
				// sweep's failure is not noted again.
				if err != nil && !had.ExpiresAt.IsZero() {
					s.publishTimeline(ctx, entry.workspaceID, entry.runID, "", events.TimelineNote, fmt.Sprintf(repositoryTokenLostNote, had.Repository, err))
				}
			case !running:
				err = s.dropRepositoryToken(entry.runID)
			}
			entry.lifecycleMu.Unlock()
			if err != nil {
				slog.Warn("scheduler: renew a session's repository token", "run", entry.runID, "error", err)
			}
		}
	}()
}
