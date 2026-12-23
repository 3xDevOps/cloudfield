package push

import (
	"cmp"
	"context"
	"log/slog"
	"net/url"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	mentionSource = "mention"
	// mentionPrefix and the id of the message a mention was made in are its
	// topic, and what the store records it announced under, beside cards.
	mentionPrefix = "mention:"
)

func isMention(id string) bool { return strings.HasPrefix(id, mentionPrefix) }

// mentions is an item for each message that mentions member and that they
// have not seen, however often it names them.
func (s *Service) mentions(ctx context.Context, member domain.MemberID) ([]waitingItem, error) {
	unseen, err := collab.UnseenMentions(ctx, s.store, member, "", protocol.AttentionMaxMentions)
	if err != nil || len(unseen) == 0 {
		return nil, err
	}
	origins, err := s.store.MentionOrigins(ctx, member)
	if err != nil {
		return nil, err
	}
	out := make([]waitingItem, len(unseen))
	for i, m := range unseen {
		topic := mentionPrefix + cmp.Or(origins[m.Message.ID], m.Message.ID)
		body := clip(clip(plain(RunTitle(m.Run)), digestTitleRunes)+": "+plain(m.Message.Body), maxBodyRunes)
		out[i] = waitingItem{
			id: topic, since: m.Message.CreatedAt, source: mentionSource, kind: KindNeed, line: body,
			push: Message{Title: m.Message.ActorDisplayName + " mentioned you", Body: body, URL: mentionLink(m.Message), Topic: topic, Urgent: true},
		}
	}
	return out, nil
}

// mentionLink opens the session at message, as openMention does in
// web/src/routes/needs-you/attention.ts.
func mentionLink(message *store.RoomMessage) string {
	link := "/?run=" + url.QueryEscape(string(message.RunID)) + "&message=" + url.QueryEscape(message.ID) + "&kind=" + url.QueryEscape(string(message.Kind))
	if message.Kind == store.RoomMessageSteerRequest {
		link += "&view=session"
	}
	return link
}

// recheckTold reads what waits again for every member told of a card or a
// mention: a session was archived or deleted, and its mentions with it.
func (s *Service) recheckTold(ctx context.Context) {
	told, err := s.store.PushedCards(ctx)
	if err != nil {
		slog.Warn("push: list the announced cards and mentions", "error", err)
		return
	}
	for member := range told {
		s.waitingChanged(ctx, member)
	}
}
