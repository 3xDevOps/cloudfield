package push

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// mentionHarness is harness with the room service a server runs, and Cy,
// whose session Bob mentions people in.
type mentionHarness struct {
	*harness
	rooms *collab.Service
	cy    *domain.Member
	task  *domain.Run
	keys  int
}

func newMentionHarness(t *testing.T) *mentionHarness {
	t.Helper()
	h := &mentionHarness{harness: newHarness(t)}
	rooms, err := collab.New(collab.Config{Store: h.db, Runs: h.db, Bus: h.bus})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rooms.Close() })
	h.rooms, h.cy = rooms, h.member("Cy")
	h.task = h.run(h.cy, "Fix the login redirect", domain.LaunchACP)
	return h
}

// note is a note of Bob's that starts with a mention of each of members.
func (h *mentionHarness) note(text string, members ...*domain.Member) *store.RoomMessage {
	h.t.Helper()
	h.keys++
	in := collab.MessageInput{WorkspaceID: h.ws.ID, RunID: h.task.ID, ActorID: h.bob.ID, Kind: store.RoomMessageComment, IdempotencyKey: string(rune('a' + h.keys))}
	for _, m := range members {
		in.Mentions = append(in.Mentions, store.RoomMention{MemberID: m.ID, Start: len(in.Body), Length: len(m.DisplayName)})
		in.Body += m.DisplayName + " "
	}
	in.Body += text
	result, err := h.rooms.Post(h.ctx, in)
	if err != nil {
		h.t.Fatal(err)
	}
	return result.Message
}

func (h *mentionHarness) see(member *domain.Member, message *store.RoomMessage) {
	h.t.Helper()
	if err := h.rooms.SeeMentions(h.ctx, member.ID, []string{message.ID}); err != nil {
		h.t.Fatal(err)
	}
}

// toldAgain announces that member's mentions changed.
func (h *mentionHarness) toldAgain(member *domain.Member) {
	h.t.Helper()
	if _, err := h.bus.Publish(h.ctx, events.Event{WorkspaceID: events.ServerScope, Payload: events.RoomMentionPayload{MemberID: member.ID}}); err != nil {
		h.t.Fatal(err)
	}
}

// hold has member use a dashboard for the next hour, and leave ends that hour
// once every read before it is done.
func (h *mentionHarness) hold(member *domain.Member) {
	h.clock.advance(time.Hour)
	h.svc.Active(member.ID)
	h.clock.advance(-time.Hour)
}

func (h *mentionHarness) leave(member *domain.Member) {
	h.svc.waitingChanged(h.ctx, member.ID)
	h.clock.advance(time.Hour + testQuiet)
	h.svc.waitingChanged(h.ctx, member.ID)
}

func mentioned(body string) notification {
	return notification{Title: "Bob mentioned you", Body: "Fix the login redirect: " + body}
}

var seenMention = notification{Title: "Bob mentioned you", Body: clearedBody, Clear: true}

func TestAMentionIsPushedAtOnceAndWithdrawnOnceSeen(t *testing.T) {
	t.Parallel()
	h := newMentionHarness(t)
	h.level(h.ada, protocol.NotifyBlockers)
	h.bob.DisplayName = "\u202eBob"
	if err := h.db.UpdateMember(h.ctx, h.bob); err != nil {
		t.Fatal(err)
	}
	phone, bobs, cys := h.subscribe(h.ada), h.subscribe(h.bob), h.subscribe(h.cy)

	note := h.note("is this\nthe right table?", h.ada, h.ada)
	phone.expect(t, mentioned("Ada Ada is this the right table?"))
	if got, want := phone.url.Load(), "/?run="+string(h.task.ID)+"&message="+note.ID+"&kind=comment"; got != want {
		t.Errorf("url = %v, want %s", got, want)
	}
	if got, want := phone.topic.Load(), topicOf(mentionPrefix+note.ID); got != want {
		t.Errorf("topic = %v, want the mention's own %s", got, want)
	}
	if got := phone.urgency.Load(); got != urgencyHigh {
		t.Errorf("urgency = %v, want %s", got, urgencyHigh)
	}
	h.toldAgain(h.ada)
	phone.expectNone(t, testQuiet)

	h.see(h.ada, note)
	phone.expect(t, seenMention)
	if got, want := phone.topic.Load(), topicOf(mentionPrefix+note.ID); got != want {
		t.Errorf("topic of the withdrawal = %v, want %s", got, want)
	}
	bobs.expectNone(t, testQuiet)
	cys.expectNone(t, 0)
}

// A chat message opens in the chat, and its mention is pushed while the
// message still waits for the agent. Its author taking it back withdraws it.
func TestAMentionInAWaitingChatMessageIsPushed(t *testing.T) {
	t.Parallel()
	h := newMentionHarness(t)
	phone := h.subscribe(h.ada)
	m := &store.RoomMessage{WorkspaceID: h.ws.ID, RunID: h.task.ID, ActorID: h.bob.ID, Kind: store.RoomMessageSteerRequest, Body: "Ada look",
		Mentions: []store.RoomMention{{MemberID: h.ada.ID, Length: 3}}, IdempotencyKey: "steer"}
	if _, err := h.db.CreateClaimedRoomMessage(h.ctx, m); err != nil {
		t.Fatal(err)
	}
	if ok, err := h.db.MarkRoomMessageWaiting(h.ctx, m.ID, h.clock.now(), store.CauseSandbox); err != nil || !ok {
		t.Fatalf("MarkRoomMessageWaiting = %v, %v", ok, err)
	}
	h.toldAgain(h.ada)
	phone.expect(t, mentioned("Ada look"))
	if got, want := phone.url.Load(), "/?run="+string(h.task.ID)+"&message="+m.ID+"&kind=steer_request&view=session"; got != want {
		t.Errorf("url = %v, want %s", got, want)
	}

	if err := h.db.TakeBackRoomMessage(h.ctx, m.ID, h.bob.ID, h.clock.now()); err != nil {
		t.Fatal(err)
	}
	h.toldAgain(h.ada)
	phone.expect(t, seenMention)
}

// A message that failed and is sent again takes over the mention its member was
// told of already, and withdraws that notification once it is seen.
func TestAMessageSentAgainNotifiesNobodyTwice(t *testing.T) {
	t.Parallel()
	h := newMentionHarness(t)
	phone := h.subscribe(h.ada)
	send := func(key string) *store.RoomMessage {
		t.Helper()
		m := &store.RoomMessage{WorkspaceID: h.ws.ID, RunID: h.task.ID, ActorID: h.bob.ID, Kind: store.RoomMessageSteerRequest,
			Body: "Ada look", Mentions: []store.RoomMention{{MemberID: h.ada.ID, Length: 3}}, IdempotencyKey: key}
		if _, err := h.db.CreateClaimedRoomMessage(h.ctx, m); err != nil {
			t.Fatal(err)
		}
		if err := h.db.TransitionRoomMessage(h.ctx, m.ID, store.RoomMessageNotSent, nil, &store.RoomMessageFailure{Code: "wake_failed", Message: "no room"}); err != nil {
			t.Fatal(err)
		}
		h.toldAgain(h.ada)
		return m
	}
	first := send("first")
	phone.expect(t, mentioned("Ada look"))
	h.recorded(h.ada.ID, map[string]bool{mentionPrefix + first.ID: true})
	again := send("again")
	h.svc.waitingChanged(h.ctx, h.ada.ID)
	phone.expectNone(t, testQuiet)

	h.see(h.ada, again)
	phone.expect(t, seenMention)
	if got, want := phone.topic.Load(), topicOf(mentionPrefix+first.ID); got != want {
		t.Errorf("topic of the withdrawal = %v, want the first message's %s", got, want)
	}
}

func TestAMentionWaitsWhileItsMemberUsesADashboard(t *testing.T) {
	t.Parallel()
	h := newMentionHarness(t)
	phone := h.subscribe(h.ada)
	used := time.Now()
	h.svc.Active(h.ada.ID)
	h.note("still there?", h.ada)
	phone.expect(t, mentioned("Ada still there?"))
	if waited := time.Since(used); waited < testQuiet {
		t.Errorf("pushed %v after the member used a dashboard, want it to wait %v", waited, testQuiet)
	}

	// One seen or deleted while it waits is never pushed.
	h.hold(h.ada)
	h.see(h.ada, h.note("seen", h.ada))
	if _, err := h.rooms.Resolve(h.ctx, h.note("deleted", h.ada).ID, h.bob.ID, store.RoomResolutionDeleted); err != nil {
		t.Fatal(err)
	}
	h.leave(h.ada)
	phone.expectNone(t, testQuiet)
}

// endingStore ends a mention between the read of the newest and that of all.
type endingStore struct {
	Store
	end func()
}

func (s endingStore) MentionOrigins(ctx context.Context, member domain.MemberID, runs []domain.RunID) (map[string]string, error) {
	s.end()
	return s.Store.MentionOrigins(ctx, member, runs)
}

// A mention that ends while push reads what waits is not withdrawn and told
// of as new by the same read.
func TestAMentionThatEndsDuringAReadStillWaitsInIt(t *testing.T) {
	t.Parallel()
	h := newMentionHarness(t)
	h.hold(h.ada)
	note := h.note("look", h.ada)
	svc := &Service{store: endingStore{Store: h.db, end: func() { h.see(h.ada, note) }}}
	items, waits, err := svc.mentions(h.ctx, h.ada.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || !waits[items[0].id] {
		t.Fatalf("read %d items, waiting %v; want the one mention in both", len(items), waits)
	}
}

// A member with more unseen mentions than one read holds keeps the
// notification of an older one, and hears of it no second time when it is
// among the newest again.
func TestAMentionPastTheNewestIsStillWaiting(t *testing.T) {
	t.Parallel()
	h := newMentionHarness(t)
	phone := h.subscribe(h.ada)
	oldest := h.note("the oldest", h.ada)
	phone.expect(t, mentioned("Ada the oldest"))
	h.recorded(h.ada.ID, map[string]bool{mentionPrefix + oldest.ID: true})

	// Quiet hours send what is told of from here to the digest.
	now := h.clock.now().UTC()
	if err := h.db.PutNotifyPrefs(h.ctx, h.ada.ID, store.NotifyPrefs{
		Push: true, Level: protocol.NotifyAll, DigestAt: "09:00",
		QuietStart: now.Add(-time.Hour).Format("15:04"), QuietEnd: now.Add(time.Hour).Format("15:04"), QuietTZ: "UTC",
	}); err != nil {
		t.Fatal(err)
	}
	var newer []string
	for i := range protocol.AttentionMaxMentions {
		m := &store.RoomMessage{WorkspaceID: h.ws.ID, RunID: h.task.ID, ActorID: h.bob.ID, Kind: store.RoomMessageComment, Body: "Ada",
			Mentions: []store.RoomMention{{MemberID: h.ada.ID, Length: 3}}, IdempotencyKey: fmt.Sprint("newer ", i)}
		if err := h.db.CreateRoomMessage(h.ctx, m); err != nil {
			t.Fatal(err)
		}
		newer = append(newer, m.ID)
	}
	h.toldAgain(h.ada)
	h.eventuallyQueued(h.ada, len(newer))
	phone.expectNone(t, testQuiet)

	if err := h.rooms.SeeMentions(h.ctx, h.ada.ID, newer[:1]); err != nil {
		t.Fatal(err)
	}
	h.svc.waitingChanged(h.ctx, h.ada.ID)
	phone.expectNone(t, testQuiet)
	if n := len(h.digestItems(h.ada)); n != len(newer) {
		t.Fatalf("digest holds %d items, want the %d newer mentions alone", n, len(newer))
	}

	if err := h.rooms.SeeMentions(h.ctx, h.ada.ID, append(newer, oldest.ID)); err != nil {
		t.Fatal(err)
	}
	phone.expect(t, seenMention)
}

// What takes a session from the member, or away, withdraws its mentions.
func TestAMentionEndsWithItsSession(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(h *mentionHarness){
		"archived": func(h *mentionHarness) {
			if _, err := h.db.UpdateRunStatus(h.ctx, h.task.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
				h.t.Fatal(err)
			}
			now := time.Now()
			if archived, err := h.db.SetRunArchived(h.ctx, h.task.ID, &now); err != nil || !archived {
				h.t.Fatalf("SetRunArchived = %v, %v", archived, err)
			}
			at := now.Format(time.RFC3339Nano)
			h.publish(h.task, events.RunArchivedPayload{ArchivedAt: &at})
		},
		"deleted": func(h *mentionHarness) {
			if err := h.db.DeleteRun(h.ctx, h.task.ID); err != nil {
				h.t.Fatal(err)
			}
			h.publish(h.task, events.RunDeletedPayload{})
		},
		"lost access": func(h *mentionHarness) {
			if err := h.db.RevokeWorkspaceGrant(h.ctx, h.ws.ID, h.ada.ID, ""); err != nil {
				h.t.Fatal(err)
			}
			h.publish(h.task, events.MemberAccessPayload{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, Action: events.AccessRevoked})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newMentionHarness(t)
			phone := h.subscribe(h.ada)
			note := h.note("look", h.ada)
			phone.expect(t, mentioned("Ada look"))
			h.recorded(h.ada.ID, map[string]bool{mentionPrefix + note.ID: true})
			h.hold(h.ada)
			h.note("and here", h.ada)
			end(h)
			phone.expect(t, seenMention)
			h.leave(h.ada)
			phone.expectNone(t, testQuiet)
		})
	}
}

func TestAMentionInQuietHoursWaitsForTheDigestAndLeavesItOnceSeen(t *testing.T) {
	t.Parallel()
	h := newMentionHarness(t)
	phone := h.subscribe(h.ada)
	now := h.clock.now().UTC()
	if err := h.db.PutNotifyPrefs(h.ctx, h.ada.ID, store.NotifyPrefs{
		Push: true, Level: protocol.NotifyAll, DigestAt: "09:00",
		QuietStart: now.Add(-time.Hour).Format("15:04"), QuietEnd: now.Add(time.Hour).Format("15:04"), QuietTZ: "UTC",
	}); err != nil {
		t.Fatal(err)
	}
	seen := h.note("first", h.ada)
	h.note("second", h.ada)
	h.eventuallyQueued(h.ada, 2)
	phone.expectNone(t, testQuiet)

	h.see(h.ada, seen)
	h.clock.advance(time.Hour + time.Minute)
	if err := h.svc.sendDigest(h.ctx, h.ada.ID); err != nil {
		t.Fatal(err)
	}
	phone.expect(t, notification{Title: "Cloudfield · 1 need you", Body: "Overnight: Bob mentioned you: Fix the login redirect: Ada second  [Answer]", Notice: true})
	phone.expectNone(t, testQuiet)
}

// A restarted server pushes what the one before it had not, tells of
// nothing twice, and withdraws what was seen while no server ran.
func TestMentionsAcrossARestart(t *testing.T) {
	t.Parallel()
	h := newMentionHarness(t)
	phone := h.subscribe(h.ada)
	h.hold(h.ada)
	note := h.note("before the restart", h.ada)
	phone.expectNone(t, testQuiet)
	h.restart()
	phone.expect(t, mentioned("Ada before the restart"))
	h.recorded(h.ada.ID, map[string]bool{mentionPrefix + note.ID: true})

	h.restart()
	phone.expectNone(t, 2*testQuiet)

	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	h.see(h.ada, note)
	h.start()
	phone.expect(t, notification{Title: "Mention", Body: clearedBody, Clear: true})
	h.recorded(h.ada.ID, nil)
}

// A merge gives the survivor what the absorbed member's devices were told of,
// without telling it again, and what still waited to be told.
func TestAMergeKeepsTheMentionsOfTheAbsorbedMember(t *testing.T) {
	t.Parallel()
	h := newMentionHarness(t)
	dee := h.keyMember("Dee")
	phone := h.subscribe(dee)
	told := h.note("look", dee)
	phone.expect(t, mentioned("Dee look"))
	h.recorded(dee.ID, map[string]bool{mentionPrefix + told.ID: true})
	h.hold(dee)
	h.note("and here", dee)

	h.mergeInto(h.ada, dee)
	h.publish(h.task, events.MemberMergedPayload{MergeID: "mrg-1", SurvivorID: h.ada.ID, AbsorbedID: dee.ID})
	phone.expect(t, mentioned("Dee and here"))
	phone.expectNone(t, testQuiet)

	h.see(h.ada, told)
	phone.expect(t, notification{Title: "Mention", Body: clearedBody, Clear: true})
	if got, want := phone.topic.Load(), topicOf(mentionPrefix+told.ID); got != want {
		t.Errorf("topic of the withdrawal = %v, want %s", got, want)
	}
}

// A burst of mentions is one notification for each member, and one of them
// seeing a message changes only their own.
func TestMentionsOfTwoMembersJoinEachTheirOwnSummary(t *testing.T) {
	t.Parallel()
	h := newMentionHarness(t)
	phone, cys := h.subscribe(h.ada), h.subscribe(h.cy)
	// So the burst does not end however long the test takes.
	h.clock.freeze()
	first := h.note("one", h.ada, h.cy)
	phone.expect(t, mentioned("Ada Cy one"))
	cys.expect(t, mentioned("Ada Cy one"))
	h.note("two", h.ada, h.cy)
	const one, two = "Bob mentioned you: Fix the login redirect: Ada Cy one", "Bob mentioned you: Fix the login redirect: Ada Cy two"
	phone.expect(t, notification{Title: "2 things need you", Body: one + "\n" + two, Quiet: true})
	cys.expect(t, notification{Title: "2 things need you", Body: one + "\n" + two, Quiet: true})

	h.see(h.ada, first)
	phone.expect(t, notification{Title: "1 thing needs you", Body: two, Quiet: true})
	phone.expectNone(t, testQuiet)
	cys.expectNone(t, 0)
}

// A mention never takes the place of the session's own notification.
func TestAMentionLeavesTheSessionsNeedShown(t *testing.T) {
	t.Parallel()
	h := newMentionHarness(t)
	cys := h.subscribe(h.cy)
	h.status(h.task, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	cys.expect(t, notification{Title: "Fix the login redirect", Body: "which region?", Run: string(h.task.ID)})
	h.clock.advance(burstWindow)
	h.note("EU", h.cy)
	cys.expect(t, mentioned("Cy EU"))
	cys.expectNone(t, testQuiet)
}
