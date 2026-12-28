package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// eventCallback is an Events API delivery of message.im, the one event
// the bot subscribes to.
type eventCallback struct {
	TeamID  string `json:"team_id"`
	EventID string `json:"event_id"`
	Event   struct {
		Type        string `json:"type"`
		Subtype     string `json:"subtype"`
		BotID       string `json:"bot_id"`
		User        string `json:"user"`
		Channel     string `json:"channel"`
		ChannelType string `json:"channel_type"`
		Text        string `json:"text"`
		TS          string `json:"ts"`
		ThreadTS    string `json:"thread_ts"`
	} `json:"event"`
}

// interaction is a block_actions payload: a button pressed on the message
// at MessageTS.
type interaction struct {
	Type string `json:"type"`
	User struct {
		ID string `json:"id"`
	} `json:"user"`
	Team struct {
		ID string `json:"id"`
	} `json:"team"`
	Container struct {
		ChannelID string `json:"channel_id"`
		MessageTS string `json:"message_ts"`
	} `json:"container"`
	Actions []struct {
		Value string `json:"value"`
	} `json:"actions"`
}

func (s *Service) event(ctx context.Context, cb eventCallback) {
	ev := cb.Event
	// The bot hears its own messages, and edits and other subtypes, too.
	if ev.Type != "message" || ev.ChannelType != "im" || ev.Subtype != "" || ev.BotID != "" || ev.User == "" {
		return
	}
	if ev.ThreadTS != "" && ev.ThreadTS != ev.TS {
		s.reply(ctx, ev.Channel, ev.ThreadTS, s.message(ctx, cb))
		return
	}
	s.reply(ctx, ev.Channel, "", s.link(ctx, cb))
}

func (s *Service) link(ctx context.Context, cb eventCallback) string {
	ev := cb.Event
	if !store.IsApprovalCode(ev.Text) {
		_, err := s.cfg.Store.SlackLinkByUser(ctx, cb.TeamID, ev.User)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return "To link your Cloudfield account, run `cloudfield slack link` and send me the code it prints."
		case err != nil:
			return err.Error()
		}
		return "Reply in a session's thread to message that session. I start nothing myself."
	}
	now := s.now()
	grant, ok := s.redeem(ev.Text, now)
	if !ok {
		return "That code is wrong, expired or already used. Run `cloudfield slack link` for a new one."
	}
	link := &store.SlackLink{Member: grant.Member, Device: grant.Device, TeamID: cb.TeamID, UserID: ev.User, Channel: ev.Channel, CreatedAt: now}
	if _, err := s.local(ctx, link); err != nil {
		return err.Error()
	}
	member, err := s.cfg.Store.GetMember(ctx, grant.Member)
	if err != nil {
		return "Linking failed: " + err.Error()
	}
	lastErr := s.farewellReplaced(ctx, link)
	if err = s.cfg.Store.PutSlackLink(ctx, link); err != nil {
		return "Linking failed: " + errors.Join(err, lastErr).Error()
	}
	reply := fmt.Sprintf("Linked to %s on %s. Sessions that need you arrive here; reply in a session's thread to message it. To unlink, run `cloudfield slack unlink`.",
		member.DisplayName, s.cfg.Name)
	if lastErr != nil {
		reply += "\nThe last message to the link this replaced failed: " + lastErr.Error()
	}
	return reply
}

// farewellReplaced sends the last message of each link that link
// replaces: its member's own to another Slack user, and another member's
// to this Slack user.
func (s *Service) farewellReplaced(ctx context.Context, link *store.SlackLink) error {
	from := fmt.Sprintf("Slack, where Slack user %s sent a link code", link.UserID)
	var errs []error
	old, err := s.cfg.Store.GetSlackLink(ctx, link.Member)
	switch {
	case err == nil && (old.TeamID != link.TeamID || old.UserID != link.UserID):
		errs = append(errs, s.Farewell(ctx, link.Member, nil, "your Cloudfield member was linked to another Slack user", from))
	case err != nil && !errors.Is(err, store.ErrNotFound):
		errs = append(errs, err)
	}
	other, err := s.cfg.Store.SlackLinkByUser(ctx, link.TeamID, link.UserID)
	switch {
	case err == nil && other.Member != link.Member:
		errs = append(errs, s.Farewell(ctx, other.Member, nil, "this Slack user was linked to another Cloudfield member", from))
	case err != nil && !errors.Is(err, store.ErrNotFound):
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (s *Service) message(ctx context.Context, cb eventCallback) string {
	ev := cb.Event
	last, err := s.cfg.Store.SlackMessageAt(ctx, ev.Channel, ev.ThreadTS)
	if errors.Is(err, store.ErrNotFound) {
		return "This thread is not a session's. Reply in the thread of a session's message to message that session."
	}
	if err != nil {
		return err.Error()
	}
	c, err := s.acting(ctx, cb.TeamID, ev.User)
	if err != nil {
		return err.Error()
	}
	var res protocol.RunRoomPostResult
	if err := call(ctx, c, protocol.MethodRunInject, protocol.RunInjectParams{RunID: string(last.RunID), Message: strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(ev.Text),
		IdempotencyKey: "slack-" + cb.EventID}, &res); err != nil {
		return err.Error()
	}
	switch m := res.Message; {
	case m.State == protocol.RoomMessageQueued && m.DeliverAfter != nil:
		return fmt.Sprintf("Queued: the member in control can approve or deny it, else it is delivered at %s.", *m.DeliverAfter)
	case m.State == protocol.RoomMessageSent && m.Cause == protocol.RoomCauseSandbox:
		return "Sent. The session's agent gets it once its sandbox is up."
	case m.State == protocol.RoomMessageSent && m.Cause == protocol.RoomCauseAgentNotRunning:
		return "Sent. The session's agent is not running: it gets the message once someone resumes it or starts a new conversation on the session's page."
	case m.State == protocol.RoomMessageSent && m.Cause == protocol.RoomCauseConversationNotOpen:
		return "Sent. The session has no conversation open: its agent gets the message once someone chooses Retry or Start a new conversation on the session's page."
	case m.State == protocol.RoomMessageSent:
		return "Sent to the session."
	case m.Failure != nil:
		return fmt.Sprintf("The message is %s: %s.", strings.ReplaceAll(string(m.State), "_", " "), m.Failure.Message)
	default:
		return fmt.Sprintf("The message is %s.", m.State)
	}
}

func (s *Service) interact(ctx context.Context, in interaction) {
	if in.Type != "block_actions" || len(in.Actions) != 1 {
		return
	}
	s.reply(ctx, in.Container.ChannelID, in.Container.MessageTS, s.press(ctx, in))
}

func (s *Service) press(ctx context.Context, in interaction) string {
	var a answer
	if err := json.Unmarshal([]byte(in.Actions[0].Value), &a); err != nil {
		return "This button answers nothing: " + err.Error()
	}
	last, err := s.cfg.Store.SlackMessageAt(ctx, in.Container.ChannelID, in.Container.MessageTS)
	if errors.Is(err, store.ErrNotFound) || (err == nil && string(last.RunID) != a.Run) {
		return "This message no longer follows the session; answer it in the Cloudfield dashboard."
	}
	if err != nil {
		return err.Error()
	}
	c, err := s.acting(ctx, in.Team.ID, in.User.ID)
	if err != nil {
		return err.Error()
	}
	it, err := pending(ctx, c, last.RunID, "", a.Answer)
	if err != nil {
		return err.Error()
	}
	if it == nil {
		return "Already answered, or no longer pending."
	}
	var picked *choice
	for _, ch := range choices(it) {
		if ch.option == a.Option {
			picked = &ch
		}
	}
	if picked == nil {
		return "The request changed; answer it in the Cloudfield dashboard."
	}
	var res protocol.RunInputRespondResult
	if err := call(ctx, c, protocol.MethodRunInputRespond, protocol.RunInputRespondParams{RunID: a.Run, RequestID: a.Answer,
		OptionID: a.Option}, &res); err != nil {
		var perr *protocol.Error
		var data struct {
			Reason string `json:"reason"`
		}
		if errors.As(err, &perr) && perr.Code == protocol.CodeConflict && json.Unmarshal(perr.Data, &data) == nil &&
			data.Reason == protocol.ErrorReasonControlHeld {
			return strings.TrimSuffix(perr.Message, ".") + "; ask the member in control to answer, or reply in this thread to tell the agent"
		}
		return err.Error()
	}
	if res.Status == protocol.RunInputRespondAlreadyAnswered {
		return "Already answered."
	}
	return "Answered: " + picked.label + "."
}

// acting is the client the Slack user acts through, once one of their
// actions is taken.
func (s *Service) acting(ctx context.Context, team, user string) (Caller, error) {
	link, err := s.cfg.Store.SlackLinkByUser(ctx, team, user)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errors.New("your Slack account is not linked to Cloudfield; run `cloudfield slack link` and send me the code")
	}
	if err != nil {
		return nil, err
	}
	c, err := s.local(ctx, link)
	if err != nil {
		return nil, err
	}
	if err := s.allowWrite(link, s.now()); err != nil {
		return nil, err
	}
	return c, nil
}
