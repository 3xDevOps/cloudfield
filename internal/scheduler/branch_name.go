package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/linear"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// NameBranch renames run's branch to its workspace's prefix and name, with
// the session's id added when that name is taken, records source as who named
// it and returns the new name. It refuses, with a *protocol.Error that
// says why, a name gitengine.NormalizeBranchName refuses and a branch
// whose name is final: someone named it, its first turn ended, it was
// pushed to a remote, a pull request or a subsession was started from it,
// a member pulled it, or the session ended.
func (s *Scheduler) NameBranch(ctx context.Context, run domain.RunID, name string, source domain.BranchSource) (string, error) {
	entry := s.namingEntry(run)
	if entry == nil {
		return "", finalBranchError("the branch", "the session has ended", "")
	}
	entry.branchMu.Lock()
	defer entry.branchMu.Unlock()
	row, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return "", err
	}
	if err = s.settleBranch(ctx, entry, row); err != nil {
		return "", err
	}
	why, err := s.branchFinal(ctx, entry, row.Branch)
	if err != nil {
		return "", err
	}
	if why == "" && entry.branchFinal {
		why = "the session has ended"
	}
	if why != "" {
		ws, wsErr := s.cfg.Store.GetWorkspace(ctx, row.WorkspaceID)
		if wsErr != nil {
			return "", wsErr
		}
		if normalized, normErr := gitengine.NormalizeBranchName(name); normErr == nil && gitengine.RenamedTo(row.ID, ws.BranchPrefix, normalized, row.Branch) {
			return row.Branch, nil
		}
		return "", finalBranchError(row.Branch, why, row.BranchSource)
	}
	return s.renameBranch(ctx, entry, row, name, source)
}

func finalBranchError(branch, why string, source domain.BranchSource) *protocol.Error {
	message := fmt.Sprintf("Cannot rename %s because %s. Keep the name and describe the change in the pull request title.", branch, why)
	if source != domain.BranchByAgent && source != domain.BranchLaunch {
		message += " Next time, name the branch at launch or during the first turn."
	}
	return &protocol.Error{Code: protocol.CodeInvalidState, Message: message}
}

// FinalizeBranch makes run's branch name final as it stands, for a member
// who is about to fetch it.
func (s *Scheduler) FinalizeBranch(ctx context.Context, run domain.RunID) error {
	entry := s.namingEntry(run)
	if entry != nil {
		entry.branchMu.Lock()
		defer entry.branchMu.Unlock()
		row, err := s.cfg.Store.GetRun(ctx, run)
		if err != nil {
			return err
		}
		if err = s.settleBranch(ctx, entry, row); err != nil {
			return err
		}
		if entry.branchFinal {
			return nil
		}
	}
	why, err := s.cfg.Store.BranchFinal(ctx, run)
	if err != nil {
		return err
	}
	if why == "" {
		row, getErr := s.cfg.Store.GetRun(ctx, run)
		if getErr != nil {
			return getErr
		}
		if err = s.cfg.Store.SetRunBranch(ctx, run, row.Branch, domain.BranchFallback); err != nil {
			return err
		}
	}
	if entry != nil {
		entry.branchFinal = true
	}
	return nil
}

// namingEntry is run's entry while its session is live and not a spare.
func (s *Scheduler) namingEntry(run domain.RunID) *supervised {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil || entry.spare != nil || entry.status.Terminal() {
		return nil
	}
	return entry
}

// nameBranchAtTurnEnd ends the time entry's agent may name its branch, at
// the end of a turn the server observed: unless its name is final
// already, the branch takes the Linear issue's key and the session's
// title, or the title alone, and keeps its name when there is no title.
func (s *Scheduler) nameBranchAtTurnEnd(entry *supervised) {
	entry.branchMu.Lock()
	defer entry.branchMu.Unlock()
	s.mu.Lock()
	skip := entry.spare != nil || entry.status.Terminal()
	s.mu.Unlock()
	if entry.branchFinal || skip {
		return
	}
	ctx, cancel := context.WithTimeout(s.superCtx, time.Minute)
	defer cancel()
	row, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err == nil {
		err = s.settleBranch(ctx, entry, row)
	}
	if err != nil {
		slog.Warn("scheduler: name the session's branch at the end of its turn", "run", entry.runID, "error", err)
		return
	}
	why, err := s.branchFinal(ctx, entry, row.Branch)
	if err != nil {
		slog.Warn("scheduler: name the session's branch at the end of its turn", "run", entry.runID, "error", err)
		return
	}
	if why == "" {
		if name := fallbackBranchName(row); name != "" {
			branch, renameErr := s.renameBranch(ctx, entry, row, name, domain.BranchFallback)
			if renameErr != nil {
				slog.Warn("scheduler: name the session's branch at the end of its turn", "run", entry.runID, "name", name, "error", renameErr)
			}
			if branch != "" {
				return
			}
		}
	}
	// A name that is final for what is outside the store is recorded too, so
	// nothing reads the checkout for it again.
	reason, err := s.cfg.Store.BranchFinal(ctx, entry.runID)
	if err == nil && reason == "" {
		err = s.cfg.Store.SetRunBranch(ctx, entry.runID, row.Branch, domain.BranchFallback)
	}
	if err != nil {
		slog.Warn("scheduler: keep the session's branch name", "run", entry.runID, "error", err)
		return
	}
	entry.branchFinal = true
}

// goNameBranchAtTurnEndLocked runs nameBranchAtTurnEnd for entry in the
// background. The caller holds s.mu.
func (s *Scheduler) goNameBranchAtTurnEndLocked(entry *supervised) {
	if s.superCtx.Err() != nil {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.nameBranchAtTurnEnd(entry)
	}()
}

// branchFinal is why branch, entry's, may no longer be renamed, or "".
// The caller holds entry.branchMu.
func (s *Scheduler) branchFinal(ctx context.Context, entry *supervised, branch string) (string, error) {
	why, err := s.cfg.Store.BranchFinal(ctx, entry.runID)
	if err != nil || why != "" {
		return why, err
	}
	s.mu.Lock()
	cid := entry.containerID
	s.mu.Unlock()
	code, tracked, err := s.checkoutGit(ctx, cid, "for-each-ref", "--count=1", "--format=%(refname)", "refs/remotes/*/"+branch)
	if err != nil {
		return "", err
	}
	if code == 0 && tracked != "" {
		why = "it was pushed to " + strings.TrimPrefix(tracked, "refs/remotes/")
	} else {
		if code, _, err = s.checkoutGit(ctx, cid, "config", "--get", "branch."+branch+".remote"); err != nil {
			return "", err
		}
		if code != 0 {
			return "", nil
		}
		why = "it tracks a remote branch"
	}
	// Recorded, so the name stays final once the checkout forgets the remote.
	if err = s.cfg.Store.SetRunBranch(ctx, entry.runID, branch, domain.BranchFallback); err != nil {
		return "", err
	}
	entry.branchFinal = true
	return why, nil
}

// renameBranch moves row's branch, entry's, to name and records it as
// source's, in the repository, in the session's checkout and in the store,
// and returns its new name. The caller holds entry.branchMu.
func (s *Scheduler) renameBranch(ctx context.Context, entry *supervised, row *domain.Run, name string, source domain.BranchSource) (string, error) {
	s.mu.Lock()
	cid := entry.containerID
	s.mu.Unlock()
	// Once the repository's branch moves, the checkout, a move back and the
	// store must follow even when the caller is cancelled.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finalizeTimeout)
	defer cancel()
	ws, err := s.cfg.Store.GetWorkspace(ctx, row.WorkspaceID)
	if err != nil {
		return "", err
	}
	branch, err := s.cfg.Git.RenameRunBranch(ctx, row.ID, ws.BranchPrefix, name, source == domain.BranchFallback, func(old, renamed string) error {
		return s.renameInCheckout(ctx, cid, old, renamed)
	})
	if branch == "" {
		return "", branchNameError(err)
	}
	if storeErr := s.cfg.Store.SetRunBranch(ctx, row.ID, branch, source); storeErr != nil {
		return branch, errors.Join(err, storeErr)
	}
	entry.branchFinal = true
	if branch != row.Branch {
		s.publish(ctx, events.Event{WorkspaceID: row.WorkspaceID, RunID: row.ID,
			Payload: events.GitBranchRenamedPayload{From: row.Branch, To: branch}})
	}
	return branch, err
}

// branchNameError is err as the caller who gave the name reads it: a
// *protocol.Error when gitengine refused the name.
func branchNameError(err error) error {
	if errors.Is(err, gitengine.ErrBranchName) {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: strings.TrimPrefix(err.Error(), "gitengine: ")}
	}
	return err
}

// launchBranchError is branchNameError for run.launch's branch, with data
// naming the param.
func launchBranchError(err error) error {
	out := branchNameError(err)
	if perr, ok := out.(*protocol.Error); ok {
		perr.Data, _ = json.Marshal(protocol.BranchNameRefusal{Reason: protocol.ErrorReasonInvalidBranchName, Field: "branch"})
	}
	return out
}

// settleBranch brings the store and the checkout of row's session, entry's,
// to the branch name the repository records for it, which differs from
// row.Branch when a server stopped in a rename, and sets row.Branch to it.
// The caller holds entry.branchMu.
func (s *Scheduler) settleBranch(ctx context.Context, entry *supervised, row *domain.Run) error {
	branch, err := s.cfg.Git.RunBranch(ctx, row.ID)
	// A resumed session whose sandbox did not start has no checkout and no
	// identity: no rename to settle.
	if errors.Is(err, gitengine.ErrRunMetadataNotFound) {
		return nil
	}
	if err != nil || branch == row.Branch {
		return err
	}
	s.mu.Lock()
	cid := entry.containerID
	s.mu.Unlock()
	if err = s.renameInCheckout(ctx, cid, row.Branch, branch); err != nil {
		return fmt.Errorf("settle the rename of the session's branch %s to %s: %w", row.Branch, branch, err)
	}
	if err = s.cfg.Store.SetRunCheckout(ctx, row.ID, row.Worktree, branch); err != nil {
		return err
	}
	s.publish(ctx, events.Event{WorkspaceID: row.WorkspaceID, RunID: row.ID,
		Payload: events.GitBranchRenamedPayload{From: row.Branch, To: branch}})
	row.Branch = branch
	return nil
}

// renameInCheckout renames branch old to renamed in the checkout of the
// session in container cid and records it as the session's branch there.
// A checkout already on renamed, one a server renamed before it stopped,
// is only recorded.
func (s *Scheduler) renameInCheckout(ctx context.Context, cid runtime.ID, old, renamed string) error {
	code, _, err := s.checkoutGit(ctx, cid, "branch", "-m", old, renamed)
	if err == nil && code != 0 {
		err = fmt.Errorf("git branch -m %s %s exited %d", old, renamed, code)
	}
	if err != nil {
		if _, head, headErr := s.checkoutGit(ctx, cid, "symbolic-ref", "--short", "HEAD"); headErr != nil || head != renamed {
			return err
		}
	}
	if code, _, err = s.checkoutGit(ctx, cid, "config", "cloudfield.branch", renamed); err == nil && code != 0 {
		err = fmt.Errorf("git config cloudfield.branch %s exited %d", renamed, code)
	}
	return err
}

// checkoutGit runs git with args in the checkout of the session in
// container cid and returns its exit code and trimmed output.
func (s *Scheduler) checkoutGit(ctx context.Context, cid runtime.ID, args ...string) (int, string, error) {
	code, stdout, stderr, err := s.cfg.Runtime.Exec(ctx, cid, append([]string{"git"}, args...), s.cfg.WorktreeMount)
	if err != nil {
		return 0, "", fmt.Errorf("git %s in the session's checkout: %w", args[0], err)
	}
	if code > 1 {
		return code, "", fmt.Errorf("git %s in the session's checkout exited %d: %s", args[0], code, strings.TrimSpace(stderr))
	}
	return code, strings.TrimSpace(stdout), nil
}

// fallbackBranchName is the name the server gives r's branch when its
// agent gave none: the key of r's Linear issue and the slug of its title,
// or of its task without its links when it has no title, or the key alone,
// or the title's slug alone, or "" when r has neither an issue nor a title
// to slug.
func fallbackBranchName(r *domain.Run) string {
	slug := gitengine.Slugify(r.Title)
	if key, _, err := linear.ParseIssueURL(r.LinearIssueURL); r.LinearIssueURL != "" && err == nil {
		if slug == "" {
			slug = gitengine.Slugify(linear.RemoveLinks(r.Task))
		}
		slug = strings.Trim(strings.ToLower(key)+"-"+slug, "-")
	}
	if slug == "" {
		return ""
	}
	if len(slug) > gitengine.MaxBranchNameLen {
		slug = strings.TrimRight(slug[:gitengine.MaxBranchNameLen], "-")
	}
	return slug
}
