package push

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// AssistantLink opens the dashboard with the Assistant panel.
const AssistantLink = "/?assistant=1"

// The topics of a member's Assistant wake pushes, as recorded by
// store.AssistantBudgetStore.NoteOnce.
const (
	TopicWakeBudgetWarn = "budget:wake:warn"
	TopicWakeBudgetOver = "budget:wake:over"
)

// AssistantWakePush is a push about a member's Assistant preparing picks
// while they are away. Topic tags it on the device; URL is what a tap opens.
type AssistantWakePush struct {
	Topic, Title, Body, URL string
}

// WakeBudgetWarning is the push at 80% of the wake budget.
func WakeBudgetWarning(used, limit int) AssistantWakePush {
	return AssistantWakePush{
		Topic: TopicWakeBudgetWarn,
		Title: "Assistant: 80% of its daily limit",
		Body:  fmt.Sprintf("Your Assistant prepared picks %d of %d times in 24 hours.", used, limit),
		URL:   AssistantLink,
	}
}

// WakeBudgetReached is the push when the wake budget is used; frees is
// when its oldest wake leaves the window.
func WakeBudgetReached(limit int, frees time.Time) AssistantWakePush {
	return AssistantWakePush{
		Topic: TopicWakeBudgetOver,
		Title: "Assistant: daily limit reached",
		Body: fmt.Sprintf("Your Assistant prepared picks %d times in 24 hours. Until %s your sessions' questions come to you without its pick.",
			limit, frees.UTC().Format("15:04 UTC")),
		URL: AssistantLink,
	}
}

// AssistantWake sends p to member's devices at once, as a notice, then
// through the sink, as Inform does: the caller has already limited it to
// once a day.
func (s *Service) AssistantWake(ctx context.Context, member domain.MemberID, p AssistantWakePush) error {
	results, err := s.Deliver(ctx, member, Message{Title: p.Title, Body: p.Body, URL: p.URL, Topic: "assistant:" + p.Topic, Notice: true})
	if err != nil {
		return err
	}
	for _, r := range results {
		if r.Err != nil {
			slog.Warn("push: notification not delivered", "member", member, "topic", p.Topic, "error", r.Err)
		}
	}
	if err = s.sink.Notice(ctx, member, Notice{Title: p.Title, Body: p.Body}); err != nil {
		return fmt.Errorf("push: tell %s of %s: %w", member, p.Topic, err)
	}
	return nil
}
