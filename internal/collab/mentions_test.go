package collab

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// mentionFixture is a session of Ada's in which Lin may post, over a bus
// whose room.mention events told reads.
type mentionFixture struct {
	*heldFixture
	svc *Service
	sub events.Subscription
}

func newMentionFixture(t *testing.T) *mentionFixture {
	t.Helper()
	f := &mentionFixture{heldFixture: newHeldFixture(t)}
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	f.bus = bus
	if f.sub, err = bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRoomMention}}}); err != nil {
		t.Fatal(err)
	}
	f.svc = f.service(t)
	return f
}

func (f *mentionFixture) input(kind store.RoomMessageKind, key, body string, mentions ...store.RoomMention) MessageInput {
	return MessageInput{WorkspaceID: f.ws.ID, RunID: f.run.ID, ActorID: f.owner.ID, Kind: kind, Body: body, Mentions: mentions, IdempotencyKey: key}
}

func (f *mentionFixture) post(t *testing.T, in MessageInput) *store.RoomMessage {
	t.Helper()
	result, err := f.svc.Post(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return result.Message
}

func (f *mentionFixture) told(t *testing.T, want ...domain.MemberID) {
	t.Helper()
	for _, member := range want {
		select {
		case ev := <-f.sub.Events():
			if p, ok := ev.Payload.(events.RoomMentionPayload); !ok || p.MemberID != member {
				t.Fatalf("told %+v, want a room.mention for %s", ev.Payload, member)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s was not told their mentions changed", member)
		}
	}
	select {
	case ev := <-f.sub.Events():
		t.Fatalf("told %+v too", ev.Payload)
	default:
	}
}

func (f *mentionFixture) unseen(t *testing.T, member *domain.Member) []string {
	t.Helper()
	messages, err := f.db.ListUnseenMentions(t.Context(), member.ID, []domain.RunID{f.run.ID}, 10)
	if err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, m := range messages {
		bodies = append(bodies, m.Body)
	}
	return bodies
}

// A mention is stored with its message in body order and read back on a
// page, and a retry returns the stored message even once the person
// mentioned lost the session.
func TestAMentionIsStoredWithItsMessage(t *testing.T) {
	f := newMentionFixture(t)
	const body = "\U0001F389 Lin and Lin"
	first, second := store.RoomMention{MemberID: f.other.ID, Start: 3, Length: 3}, store.RoomMention{MemberID: f.other.ID, Start: 11, Length: 3}
	in := f.input(store.RoomMessageComment, "k", body, second, first)
	msg := f.post(t, in)
	if !slices.Equal(msg.Mentions, []store.RoomMention{first, second}) {
		t.Fatalf("posted mentions = %+v, want them in body order", msg.Mentions)
	}
	f.told(t, f.other.ID)
	plain := f.post(t, f.input(store.RoomMessageComment, "plain", "nobody"))
	f.told(t)
	page, err := f.svc.List(t.Context(), f.ws.ID, f.run.ID, "", 10)
	if err != nil || len(page.Items) != 2 || page.Items[0].ID != plain.ID || page.Items[0].Mentions != nil || !slices.Equal(page.Items[1].Mentions, msg.Mentions) {
		t.Fatalf("page = %+v, %v; want each message with its own mentions", page, err)
	}

	if err := f.db.RevokeWorkspaceGrant(t.Context(), f.ws.ID, f.other.ID, ""); err != nil {
		t.Fatal(err)
	}
	if again := f.post(t, in); again.ID != msg.ID || !slices.Equal(again.Mentions, msg.Mentions) {
		t.Fatalf("retry = %+v, want the stored message", again)
	}
	in.IdempotencyKey = "new"
	if _, err := f.svc.Post(t.Context(), in); !errors.Is(err, ErrInvalidMention) {
		t.Fatalf("a new mention of someone without access = %v", err)
	}
}

func TestMentionsAMessageMayNotCarry(t *testing.T) {
	f := newMentionFixture(t)
	pending := &domain.Member{DisplayName: "Pat", TailnetLogin: "pat@example.com", Role: domain.RoleCollaborator, Pending: true}
	stranger := &domain.Member{DisplayName: "Sam", TailnetLogin: "sam@example.com", Role: domain.RoleCollaborator}
	for _, m := range []*domain.Member{pending, stranger} {
		if err := f.db.CreateMember(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.GrantWorkspace(t.Context(), f.ws.ID, pending.ID, ""); err != nil {
		t.Fatal(err)
	}
	lin := func(start, length int) store.RoomMention {
		return store.RoomMention{MemberID: f.other.ID, Start: start, Length: length}
	}
	who := func(m domain.MemberID) []store.RoomMention {
		return []store.RoomMention{{MemberID: m, Start: 0, Length: 1}}
	}
	var many []store.RoomMention
	for i := range MaxMentions + 1 {
		many = append(many, lin(i, 1))
	}
	const ranges, gone, renamed = "do not mark whole characters", "one of the people mentioned can no longer open this session", "one of the people mentioned was renamed; pick them again"
	// The party popper at 4 is two UTF-16 units; the body is 27 long.
	const body = "Lin \U0001F389 abcdefghijklmnopqrst"
	for name, c := range map[string]struct {
		mentions []store.RoomMention
		want     string
	}{
		"too many":          {many, "at most 20 people"},
		"before the body":   {[]store.RoomMention{lin(-1, 2)}, ranges},
		"past the body":     {[]store.RoomMention{lin(26, 2)}, ranges},
		"starts past it":    {[]store.RoomMention{lin(40, 1)}, ranges},
		"empty":             {[]store.RoomMention{lin(2, 0)}, ranges},
		"overlapping":       {[]store.RoomMention{lin(1, 2), lin(0, 3)}, ranges},
		"ends in a pair":    {[]store.RoomMention{lin(3, 2)}, ranges},
		"starts in a pair":  {[]store.RoomMention{lin(5, 2)}, ranges},
		"the author":        {who(f.owner.ID), "you cannot mention yourself"},
		"a pending member":  {who(pending.ID), gone},
		"no access":         {who(stranger.ID), gone},
		"no such member":    {who("mem-none"), gone},
		"another name":      {[]store.RoomMention{lin(7, 3)}, renamed},
		"part of the name":  {[]store.RoomMention{lin(0, 2)}, renamed},
		"one of two unable": {[]store.RoomMention{lin(0, 3), {MemberID: stranger.ID, Start: 7, Length: 2}}, gone},
	} {
		for _, kind := range []store.RoomMessageKind{store.RoomMessageComment, store.RoomMessageSteerRequest} {
			if _, err := f.svc.Post(t.Context(), f.input(kind, name, body, c.mentions...)); !errors.Is(err, ErrInvalidMention) || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s in a %s = %v, want it refused with %q", name, kind, err, c.want)
			}
		}
	}
	page, err := f.svc.List(t.Context(), f.ws.ID, f.run.ID, "", 10)
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("refused messages stored: %+v, %v", page, err)
	}
	whole := f.input(store.RoomMessageComment, "whole", "Lin\U0001F389Lin", lin(0, 3), lin(5, 3))
	f.post(t, whole)
	f.told(t, f.other.ID)

	// The text of a mention is the member's name now; a stored post is not
	// checked again.
	if err = f.db.UpdateMemberDisplayName(t.Context(), f.other.ID, "Lin  \u00d6zg\u00fcr"); err != nil {
		t.Fatal(err)
	}
	f.post(t, whole)
	whole.IdempotencyKey = "after the rename"
	if _, err = f.svc.Post(t.Context(), whole); !errors.Is(err, ErrInvalidMention) || !strings.Contains(err.Error(), renamed) {
		t.Fatalf("a mention by the old name = %v, want it refused with %q", err, renamed)
	}
	f.post(t, f.input(store.RoomMessageComment, "new name", "Lin  \u00d6zg\u00fcr, look", lin(0, 10)))
	f.told(t, f.other.ID)
}

// A mention is unseen until its member sees it, and goes away with a note
// done or deleted and a message its author took back. It stands when the
// message was denied, still waits for approval, or was cancelled because
// the session was protected.
func TestAMentionGoesAwayOnlyWithItsMessage(t *testing.T) {
	f := newMentionFixture(t)
	ctx := t.Context()
	mention := store.RoomMention{MemberID: f.other.ID, Start: 0, Length: 3}
	expect := func(want ...string) {
		t.Helper()
		if got := f.unseen(t, f.other); !slices.Equal(got, want) {
			t.Fatalf("unseen = %q, want %q", got, want)
		}
	}
	for key, outcome := range map[string]store.RoomResolution{"Lin done": store.RoomResolutionDone, "Lin deleted": store.RoomResolutionDeleted} {
		note := f.post(t, f.input(store.RoomMessageComment, key, key, mention))
		f.told(t, f.other.ID)
		expect(key)
		if _, err := f.svc.Resolve(ctx, note.ID, f.owner.ID, outcome); err != nil {
			t.Fatal(err)
		}
		f.told(t, f.other.ID)
		expect()
	}

	held := f.post(t, f.input(store.RoomMessageSteerRequest, "held", "Lin held", mention))
	f.told(t, f.other.ID)
	expect("Lin held")
	if _, err := f.svc.TakeBack(ctx, f.ws.ID, f.run.ID, held.ID, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	f.told(t, f.other.ID)
	expect()

	// Lin's messages wait for approval, as they control nothing here; one
	// is denied and the other cancelled by protecting the session.
	ada := store.RoomMention{MemberID: f.owner.ID, Start: 0, Length: 3}
	for _, body := range []string{"Ada denied", "Ada protected"} {
		in := f.input(store.RoomMessageSteerRequest, body, body, ada)
		in.ActorID = f.other.ID
		msg := f.post(t, in)
		if msg.State != store.RoomMessageQueued {
			t.Fatalf("%s is %s, want it waiting for approval", body, msg.State)
		}
		f.told(t, f.owner.ID)
		if body == "Ada denied" {
			if ok, err := f.db.DecideRoomMessage(ctx, msg.ID, store.RoomMessageQueued, store.RoomMessageDenied, string(f.owner.ID), time.Now()); err != nil || !ok {
				t.Fatalf("deny = %v, %v", ok, err)
			}
		}
	}
	if err := f.svc.Protect(ctx, f.run.ID, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.unseen(t, f.owner); !slices.Equal(got, []string{"Ada denied", "Ada protected"}) {
		t.Fatalf("Ada's unseen mentions = %q, want both of Lin's messages", got)
	}
}

// Each member sees their own mentions: one named twice in a message has one
// entry, which one look clears, and another member's stays.
func TestSeeingAMentionLeavesAnotherMembers(t *testing.T) {
	f := newMentionFixture(t)
	ctx := t.Context()
	third := &domain.Member{DisplayName: "Kim", TailnetLogin: "kim@example.com", Role: domain.RoleViewer}
	if err := f.db.CreateMember(ctx, third); err != nil {
		t.Fatal(err)
	}
	if err := f.db.GrantWorkspace(ctx, f.ws.ID, third.ID, ""); err != nil {
		t.Fatal(err)
	}
	msg := f.post(t, f.input(store.RoomMessageComment, "k", "Lin Kim Lin", store.RoomMention{MemberID: f.other.ID, Length: 3},
		store.RoomMention{MemberID: third.ID, Start: 4, Length: 3}, store.RoomMention{MemberID: f.other.ID, Start: 8, Length: 3}))
	f.told(t, f.other.ID, third.ID)
	if got := f.unseen(t, f.other); len(got) != 1 {
		t.Fatalf("Lin's unseen mentions = %q, want the message once", got)
	}
	if err := f.svc.SeeMentions(ctx, f.owner.ID, []string{msg.ID, "room-none"}); err != nil {
		t.Fatal(err)
	}
	f.told(t)
	if err := f.svc.SeeMentions(ctx, f.other.ID, []string{msg.ID}); err != nil {
		t.Fatal(err)
	}
	f.told(t, f.other.ID)
	if err := f.svc.SeeMentions(ctx, f.other.ID, []string{msg.ID}); err != nil {
		t.Fatal(err)
	}
	f.told(t)
	if lin, kim := f.unseen(t, f.other), f.unseen(t, third); len(lin) != 0 || len(kim) != 1 {
		t.Fatalf("after Lin saw it: Lin %q, Kim %q; want only Kim's left", lin, kim)
	}
}

// The teammate is told before the message reaches the agent, however long
// that takes.
func TestAMentionIsToldBeforeTheAgentHasTheMessage(t *testing.T) {
	f := newMentionFixture(t)
	reached, release := make(chan struct{}), make(chan struct{})
	svc := f.serviceWith(t, func(c *Config) {
		c.Inject = func(context.Context, domain.RunID, domain.MemberID, domain.AgentPrompt, bool, func(error)) (string, error) {
			close(reached)
			<-release
			return "", nil
		}
	})
	done := make(chan error, 1)
	go func() {
		_, err := svc.Post(context.Background(), f.input(store.RoomMessageSteerRequest, "k", "Lin look", store.RoomMention{MemberID: f.other.ID, Length: 3}))
		done <- err
	}()
	<-reached
	f.told(t, f.other.ID)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
