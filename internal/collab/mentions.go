package collab

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"
	"unicode/utf16"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// MaxMentions bounds the mentions of one message.
const MaxMentions = 20

// ErrInvalidMention is a mention a new message may not carry; its text says
// why, for the person who sent it.
var ErrInvalidMention = errors.New("invalid mentions")

// CanOpen reports whether member may open run, and so be mentioned in it:
// they are admitted and reach every workspace it has.
func CanOpen(member *domain.Member, run *domain.Run) bool {
	return !member.Pending && permissions.Check(permissions.View, permissions.ActorOf(member), permissions.RunTarget(run, "")) == nil
}

// checkMentions puts in's mentions in body order and refuses those run's
// new message may not carry.
func (s *Service) checkMentions(ctx context.Context, in *MessageInput, run *domain.Run) error {
	if len(in.Mentions) > MaxMentions {
		return fmt.Errorf("%w: a message can mention at most %d people", ErrInvalidMention, MaxMentions)
	}
	in.Mentions = slices.SortedFunc(slices.Values(in.Mentions), func(a, b store.RoomMention) int { return cmp.Compare(a.Start, b.Start) })
	units := utf16.Encode([]rune(in.Body))
	splitsPair := func(at int) bool { return at < len(units) && units[at] >= 0xDC00 && units[at] <= 0xDFFF }
	end := 0
	for _, m := range in.Mentions {
		if m.Start < end || m.Length < 1 || m.Length > len(units)-m.Start || splitsPair(m.Start) || splitsPair(m.Start+m.Length) {
			return fmt.Errorf("%w: start %d and length %d do not mark whole characters of the text that no other mention marks", ErrInvalidMention, m.Start, m.Length)
		}
		end = m.Start + m.Length
		if m.MemberID == in.ActorID {
			return fmt.Errorf("%w: you cannot mention yourself", ErrInvalidMention)
		}
		member, err := s.cfg.Runs.GetMember(ctx, m.MemberID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err != nil || !CanOpen(member, run) {
			return fmt.Errorf("%w: one of the people mentioned can no longer open this session", ErrInvalidMention)
		}
		// The dashboard draws the range as the member's name.
		if !slices.Equal(units[m.Start:end], utf16.Encode([]rune(member.DisplayName))) {
			return fmt.Errorf("%w: one of the people mentioned was renamed; pick them again", ErrInvalidMention)
		}
	}
	return nil
}

// UnseenMention is a message that mentions a member who has not seen it, and
// its session. FirstID is the message the mention was made in, which Message
// took it over from when it repeats one that was not sent.
type UnseenMention struct {
	Message *store.RoomMessage
	FirstID string
	Run     *domain.Run
}

// UnseenMentions are member's newest limit unseen mentions in the sessions
// they can open now and that are not archived, in workspace alone when it is
// set, oldest first. origins maps every message with such a mention, those
// past limit too, to the message the mention was made in.
func UnseenMentions(ctx context.Context, st interface {
	GetMember(ctx context.Context, id domain.MemberID) (*domain.Member, error)
	ListRunsByID(ctx context.Context, ids []domain.RunID) ([]*domain.Run, error)
	UnseenMentionRuns(ctx context.Context, member domain.MemberID) ([]domain.RunID, error)
	ListUnseenMentions(ctx context.Context, member domain.MemberID, runs []domain.RunID, limit int) ([]*store.RoomMessage, error)
	MentionOrigins(ctx context.Context, member domain.MemberID, runs []domain.RunID) (map[string]string, error)
}, member domain.MemberID, workspace domain.WorkspaceID, limit int) (newest []UnseenMention, origins map[string]string, err error) {
	ids, err := st.UnseenMentionRuns(ctx, member)
	if err != nil || len(ids) == 0 {
		return nil, nil, err
	}
	reader, err := st.GetMember(ctx, member)
	if err != nil {
		return nil, nil, err
	}
	listed, err := st.ListRunsByID(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	runs := map[domain.RunID]*domain.Run{}
	for _, run := range listed {
		if run.ArchivedAt == nil && CanOpen(reader, run) && (workspace == "" || run.WorkspaceID == workspace) {
			runs[run.ID] = run
		}
	}
	open := slices.Collect(maps.Keys(runs))
	messages, err := st.ListUnseenMentions(ctx, member, open, limit)
	if err != nil {
		return nil, nil, err
	}
	if origins, err = st.MentionOrigins(ctx, member, open); err != nil {
		return nil, nil, err
	}
	newest = make([]UnseenMention, len(messages))
	for i, m := range messages {
		newest[i] = UnseenMention{Message: m, FirstID: cmp.Or(origins[m.ID], m.ID), Run: runs[m.RunID]}
	}
	return newest, origins, nil
}

// SeeMentions marks member's own mentions in messages seen. An id that
// holds no unseen mention of theirs is ignored.
func (s *Service) SeeMentions(ctx context.Context, member domain.MemberID, messages []string) error {
	seen, err := s.cfg.Store.SeeMentions(ctx, member, messages, s.now())
	if err != nil {
		return err
	}
	if seen {
		s.publishMentions(ctx, []store.RoomMention{{MemberID: member}})
	}
	return nil
}

// publishMentions tells each member of mentions that their mentions
// changed. What changed is stored by then and a steer may still be on its
// way to the agent, so a failure is logged and fails neither.
func (s *Service) publishMentions(ctx context.Context, mentions []store.RoomMention) {
	if s.cfg.Bus == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	told := map[domain.MemberID]bool{}
	for _, m := range mentions {
		if told[m.MemberID] {
			continue
		}
		told[m.MemberID] = true
		if _, err := s.cfg.Bus.Publish(ctx, events.Event{
			WorkspaceID: events.ServerScope, ActorID: m.MemberID, Payload: events.RoomMentionPayload{MemberID: m.MemberID},
		}); err != nil {
			slog.Warn("collab: announce a mention change", "member", m.MemberID, "error", err)
		}
	}
}
