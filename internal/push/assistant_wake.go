package push

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// AssistantLink opens the dashboard with the Assistant panel.
const AssistantLink = "/?assistant=1"

// The topics of a member's Assistant wake pushes, as recorded by
// store.AssistantBudgetStore.NoteOnce.
const (
	TopicWakeBudgetWarn = "budget:wake:warn"
	TopicWakeBudgetOver = "budget:wake:over"
)

// The topics of the pushes about a member's Assistant turns that could not
// start or run.
const (
	TopicWakeSignedOut   = "fault:signed_out"
	TopicWakeUsageLimit  = "fault:usage_limit"
	TopicWakeStartFailed = "fault:start"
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

// WakeSignedOut is the push when the member's Assistant is signed out.
func WakeSignedOut() AssistantWakePush {
	return AssistantWakePush{Topic: TopicWakeSignedOut, Title: "Assistant signed out",
		Body: "It cannot prepare picks until you sign it in again.", URL: AssistantLink}
}

// WakeUsageLimit is the push when the Assistant's account hit its usage
// limit; next is when it tries again.
func WakeUsageLimit(next time.Time) AssistantWakePush {
	return AssistantWakePush{Topic: TopicWakeUsageLimit, Title: "Assistant usage limit",
		Body: fmt.Sprintf("Your Assistant's account hit its usage limit. It tries again at %s; your sessions' questions come to you meanwhile.",
			next.UTC().Format("15:04 UTC")),
		URL: AssistantLink}
}

// WakeStartFailed is the push when a turn could not start. It carries no
// error text: the app shows the error.
func WakeStartFailed() AssistantWakePush {
	return AssistantWakePush{Topic: TopicWakeStartFailed, Title: "Assistant could not start", Body: "Open Cloudfield to see why.", URL: AssistantLink}
}

// ErrNotTaken is a notice that no device and no sink took, where every
// device that failed did so only for now: it can be sent again.
var ErrNotTaken = errors.New("push: nothing took the notice; it is sent again later")

// AssistantWake sends p to member's devices at once, as a notice, then
// through the sink, as Inform does: the caller has already limited it to
// once a day. A device that refused it is logged by count only: a push
// service's answer can name the subscription. A notice that no device
// took, each failing only for now or gone, and that the sink had no way
// to send, is ErrNotTaken.
func (s *Service) AssistantWake(ctx context.Context, member domain.MemberID, p AssistantWakePush) error {
	results, err := s.Deliver(ctx, member, Message{Title: p.Title, Body: p.Body, URL: p.URL, Topic: "assistant:" + p.Topic, Notice: true})
	if err != nil {
		return err
	}
	failed, invalid, taken, final := 0, 0, false, false
	for _, r := range results {
		switch {
		case r.Err == nil:
			taken = true
		case errors.Is(r.Err, ErrInvalid):
			invalid++
		default:
			failed++
			final = final || !errors.As(r.Err, new(busy))
		}
	}
	if failed+invalid > 0 {
		slog.Warn("push: notification not delivered", "member", member, "topic", p.Topic, "devices", failed, "invalid_subscriptions", invalid)
	}
	err = s.sink.Notice(ctx, member, Notice{Title: p.Title, Body: p.Body})
	switch {
	case errors.Is(err, ErrNoRecipient):
		if !taken && !final {
			return ErrNotTaken
		}
	case err != nil:
		return fmt.Errorf("push: tell %s of %s: %w", member, p.Topic, err)
	}
	return nil
}
