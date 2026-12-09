package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
)

const (
	// briefMessages and briefMessageText bound the conversation a
	// continuation brief quotes: the last messages, each cut to its start.
	briefMessages    = 10
	briefMessageText = 1500
	// briefScan is how many of the newest stored items a brief reads to
	// find them.
	briefScan = 1000
)

// ContinueBase commits the work of run, uncommitted changes included, and
// publishes its branch, for a session that continues it in another agent.
// It answers the commit that session starts from and the branch run itself
// started from. It asks nothing of run's agent, so a session stopped on its
// usage limit can be continued. A running sandbox is paused first, so its
// agent changes nothing after the commit; resume thaws it again, for a
// launch that failed, and does nothing when ContinueBase paused nothing.
func (s *Scheduler) ContinueBase(ctx context.Context, id domain.RunID, actor domain.MemberID) (commit, branch string, resume func() error, err error) {
	resume = func() error { return nil }
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return "", "", resume, err
	}
	if run.ParentRunID != "" {
		return "", "", resume, fmt.Errorf("%w: session %s is a subsession; its parent takes its work", ErrInvalidTransition, id)
	}
	s.mu.Lock()
	pending, live := s.pending[id] != nil, s.runs[id] != nil
	s.mu.Unlock()
	if pending {
		return "", "", resume, fmt.Errorf("%w: session %s is still provisioning", ErrInvalidTransition, id)
	}
	if !live {
		commit, err = s.cfg.Git.PublishRunBranch(ctx, id)
		// A session whose checkout is gone published its last commit.
		if errors.Is(err, gitengine.ErrCheckoutNotFound) && run.LastCommit != "" {
			return run.LastCommit, run.BaseBranch, resume, nil
		}
		if err != nil {
			return "", "", resume, fmt.Errorf("publish the branch of session %s: %w", id, err)
		}
		return commit, run.BaseBranch, resume, nil
	}
	// An asleep sandbox wakes to commit in; one already paused or ending
	// runs no agent to stop.
	s.mu.Lock()
	asleep := s.runs[id] != nil && !s.runs[id].asleepSince.IsZero() && !s.runs[id].retained
	s.mu.Unlock()
	if asleep {
		if err := s.WakeRun(ctx, id, actor); err != nil {
			return "", "", resume, fmt.Errorf("wake session %s to take its work: %w", id, err)
		}
	}
	switch err := s.Pause(ctx, id, actor); {
	case err == nil:
		// Every failure path of the launch may resume; only the first does.
		resume = sync.OnceValue(func() error { return s.Resume(context.WithoutCancel(ctx), id, actor) })
	case !errors.Is(err, ErrInvalidTransition):
		return "", "", resume, fmt.Errorf("pause session %s before taking its work: %w", id, err)
	}
	res := s.commitAndPublish(ctx, id, "wip: "+taskLine(run.Task))
	switch {
	case res.commitErr != nil:
		return "", "", resume, errors.Join(fmt.Errorf("commit the work of session %s: %w", id, res.commitErr), resume())
	case res.publishErr != nil:
		return "", "", resume, errors.Join(fmt.Errorf("publish the branch of session %s: %w", id, res.publishErr), resume())
	}
	return res.published, run.BaseBranch, resume, nil
}

// CloseContinued closes run, which session next continues in agent, as
// completed, with a timeline note naming next. A run already ended is left
// as it is, and one no longer owner's, handed to another member since it
// was continued, stays open.
func (s *Scheduler) CloseContinued(ctx context.Context, id domain.RunID, actor, owner domain.MemberID, next domain.RunID, agent string) error {
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	if !run.Status.Live() {
		return nil
	}
	stillOwned := func() error {
		current, err := s.cfg.Store.GetRun(ctx, id)
		if err != nil {
			return err
		}
		if current.MemberID != owner {
			return fmt.Errorf("%w: session %s was handed to another member while session %s started", ErrInvalidTransition, id, next)
		}
		return nil
	}
	note := fmt.Sprintf("Continued in session %s with %s", next, agent)
	if err := s.closeRun(ctx, id, closeSpec{outcome: domain.RunCompleted, actor: actor, reason: "closed", retained: retainedCloseReason, note: note, allowed: stillOwned}); err != nil {
		return err
	}
	return s.dismissFinished(ctx, id, actor)
}

// ContinueBrief is the task of a session that continues run in another
// agent: what run was asked, its branch, and the end of its conversation,
// read from what the server stored, never from run's agent.
func (s *Scheduler) ContinueBrief(ctx context.Context, id domain.RunID) (string, error) {
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return "", err
	}
	page, err := s.ACPHistory(id, 0, briefScan)
	if err != nil {
		return "", fmt.Errorf("read the conversation of session %s: %w", id, err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "You are continuing Cloudfield session %s, which worked on this with %s. ", run.ID, run.Harness)
	fmt.Fprintf(&b, "Your checkout starts from its last commit on its branch %s, so its work, including what it had not committed, is already here.", run.Branch)
	if run.BaseCommit != "" {
		fmt.Fprintf(&b, " Read what it changed with `git log --stat %s..HEAD`.", run.BaseCommit)
	}
	b.WriteString("\n\nIts task:\n")
	b.WriteString(taskOrNone(run.Task))
	if messages := lastMessages(page.Items, briefMessages); len(messages) > 0 {
		b.WriteString("\n\nThe end of its conversation:\n")
		for _, m := range messages {
			b.WriteString("\n")
			b.WriteString(m)
			b.WriteString("\n")
		}
	}
	b.WriteString("\nContinue the task from where it stopped.")
	return b.String(), nil
}

func taskOrNone(task string) string {
	if strings.TrimSpace(task) == "" {
		return "(none: it was opened without a task)"
	}
	return task
}

// lastMessages joins the segments of the main agent's and the person's
// messages in items and returns the last n, oldest first, each labelled
// and cut to briefMessageText characters.
func lastMessages(items []acphost.Item, n int) []string {
	type message struct {
		role string
		text strings.Builder
	}
	var all []*message
	byID := map[string]*message{}
	for _, it := range items {
		m := it.Message
		if it.Kind != acphost.KindMessage || m == nil || m.ParentID != "" || (m.Role != "user" && m.Role != "assistant") {
			continue
		}
		got := byID[m.MessageID]
		if got == nil || m.MessageID == "" {
			got = &message{role: m.Role}
			all = append(all, got)
			if m.MessageID != "" {
				byID[m.MessageID] = got
			}
		}
		got.text.WriteString(m.Text)
	}
	out := []string{}
	for _, m := range all[max(0, len(all)-n):] {
		text := strings.TrimSpace(m.text.String())
		if text == "" {
			continue
		}
		if r := []rune(text); len(r) > briefMessageText {
			text = string(r[:briefMessageText]) + " […]"
		}
		label := "Agent"
		if m.role == "user" {
			label = "Person"
		}
		out = append(out, label+": "+text)
	}
	return out
}
