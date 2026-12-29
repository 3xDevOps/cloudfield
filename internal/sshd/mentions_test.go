package sshd

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// mentionWorld is scopeWorld with the room service a server runs, V, a
// viewer granted wsA, and P, pending and granted wsA too.
func mentionWorld(t *testing.T) (*scopeWorld, *domain.Member) {
	t.Helper()
	w := newScopeWorld(t)
	rooms, err := collab.New(collab.Config{Store: w.e.db, Runs: w.e.db, Workspaces: w.e.db, Bus: w.bus, Inject: w.e.runs.Inject})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rooms.Close() })
	w.e.srv.cfg.Services.Rooms = rooms
	signer, viewer := addMember(t, w.e, "V", domain.RoleViewer, false)
	_, pending := addMember(t, w.e, "P", domain.RoleCollaborator, true)
	for _, m := range []*domain.Member{viewer, pending} {
		if err := w.e.db.GrantWorkspace(t.Context(), w.wsA.ID, m.ID, w.a.ID); err != nil {
			t.Fatal(err)
		}
	}
	w.signers["V"], w.clients["V"] = signer, controlAs(t, w.e, signer)
	return w, viewer
}

func (w *scopeWorld) mention(t *testing.T, who string, run *domain.Run, kind protocol.RoomMessageKind, body string, mentions ...protocol.RoomMention) protocol.RoomMessage {
	t.Helper()
	var out protocol.RunRoomPostResult
	if err := w.call(t, who, protocol.MethodRunRoomPost, protocol.RunRoomPostParams{WorkspaceID: string(run.WorkspaceID), RunID: string(run.ID),
		Kind: kind, Body: body, Mentions: mentions, IdempotencyKey: body}, &out); err != nil {
		t.Fatalf("%s run.room.post: %v", who, err)
	}
	return out.Message
}

func (w *scopeWorld) mentioned(t *testing.T, who string, p protocol.AttentionListParams) []protocol.AttentionMention {
	t.Helper()
	var out protocol.AttentionListResult
	if err := w.call(t, who, protocol.MethodAttentionList, p, &out); err != nil {
		t.Fatalf("%s attention.list: %v", who, err)
	}
	if slices.ContainsFunc(out.Items, func(it protocol.AttentionItem) bool { return it.Message != nil }) {
		t.Fatalf("%s attention.list items = %+v, want no message among them", who, out.Items)
	}
	return out.Mentions
}

func TestAPersonIsShownTheirMentionsUntilTheySeeThem(t *testing.T) {
	t.Parallel()
	w, viewer := mentionWorld(t)
	ctx, db, run := t.Context(), w.e.db, w.runUA
	all := protocol.AttentionListParams{}
	expect := func(who string, p protocol.AttentionListParams, want ...string) []protocol.AttentionMention {
		t.Helper()
		got := w.mentioned(t, who, p)
		var ids []string
		for _, m := range got {
			ids = append(ids, m.MessageID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("%s is shown mentions %v, want %v", who, ids, want)
		}
		return got
	}

	forA, forV := protocol.RoomMention{MemberID: w.a.ID, Length: 1}, protocol.RoomMention{MemberID: viewer.ID, Start: 6, Length: 1}
	question := w.mention(t, "U", run, protocol.RoomMessageQuestion, "A and V, which one?", forA, forV)
	note := w.mention(t, "S", run, protocol.RoomMessageComment, "A: a note", forA)
	other := w.mention(t, "S", w.runB, protocol.RoomMessageComment, "B: a note", protocol.RoomMention{MemberID: w.b.ID, Length: 1})

	got := expect("A", all, question.ID, note.ID)[0]
	if got.FirstMessageID != "" || got.Kind != protocol.RoomMessageQuestion || got.RunID != string(run.ID) || got.WorkspaceID != string(w.wsA.ID) || got.Harness != "claude" ||
		got.Title != "task in a" || got.From != string(w.u.ID) || got.Body != question.Body || got.Since != question.CreatedAt || !got.Ended ||
		!slices.Equal(got.Mentions, []protocol.RoomMention{forA, forV}) {
		t.Fatalf("A's mention = %+v", got)
	}
	expect("V", all, question.ID)
	expect("U", all)
	expect("N", all)
	expect("B", all, other.ID)
	expect("B", protocol.AttentionListParams{WorkspaceID: string(w.wsB.ID)}, other.ID)

	// Only a person's own client reads mentions, and only it marks them.
	agents := map[string]*Local{
		"the Assistant": w.e.srv.AssistantLocal(w.a.ID),
		"a connector":   w.e.srv.ConnectorLocal(ConnectorGrant{Member: w.a.ID}, "con-1", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}),
	}
	for name, l := range agents {
		raw, perr := l.Call(ctx, protocol.MethodAttentionList, json.RawMessage(`{}`))
		if perr != nil || strings.Contains(string(raw), "mentions") {
			t.Errorf("attention.list for %s = %s, %v; want no mentions", name, raw, perr)
		}
		if _, perr = l.Call(ctx, protocol.MethodRunRoomMentionSeen, json.RawMessage(`{"message_ids":["`+note.ID+`"]}`)); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("run.room.mention_seen from %s = %v, want it denied", name, perr)
		}
	}

	if err := db.RevokeWorkspaceGrant(ctx, w.wsA.ID, viewer.ID, w.a.ID); err != nil {
		t.Fatal(err)
	}
	expect("V", all)
	if err := db.GrantWorkspace(ctx, w.wsA.ID, viewer.ID, w.a.ID); err != nil {
		t.Fatal(err)
	}
	expect("V", all, question.ID)
	now := time.Now()
	for _, at := range []*time.Time{&now, nil} {
		if _, err := db.SetRunArchived(ctx, run.ID, at); err != nil {
			t.Fatal(err)
		}
		if at != nil {
			expect("A", all)
		}
	}

	seen := func(who string, ids ...string) error {
		return w.call(t, who, protocol.MethodRunRoomMentionSeen, protocol.RunRoomMentionSeenParams{MessageIDs: ids}, nil)
	}
	for _, ids := range [][]string{nil, make([]string, protocol.MentionSeenMaxMessages+1)} {
		if err := wireErrOf(t, seen("A", ids...)); err.Code != protocol.CodeInvalidParams {
			t.Errorf("run.room.mention_seen of %d messages = %v, want it refused", len(ids), err)
		}
	}
	for range 2 {
		if err := seen("A", question.ID, other.ID, "room-none"); err != nil {
			t.Fatal(err)
		}
	}
	expect("A", all, note.ID)
	expect("V", all, question.ID)
	expect("B", all, other.ID)
	if err := w.call(t, "S", protocol.MethodRunRoomResolve, protocol.RunRoomResolveParams{MessageID: note.ID, Outcome: protocol.RoomResolutionDone}, nil); err != nil {
		t.Fatal(err)
	}
	expect("A", all)

	// Each member is streamed their own room.mention events alone.
	w.endStream(t)
	for who, want := range map[string]struct {
		member *domain.Member
		events int
	}{"A": {w.a, 4}, "V": {viewer, 1}, "B": {w.b, 1}, "U": {w.u, 0}} {
		told := 0
		for _, line := range w.replay(t, who) {
			if payload, ok := strings.CutPrefix(line, "room.mention "); ok {
				told++
				if payload != `{"member_id":"`+string(want.member.ID)+`"}` {
					t.Errorf("%s is streamed %s", who, line)
				}
			}
		}
		if told != want.events {
			t.Errorf("%s is streamed %d room.mention events, want %d", who, told, want.events)
		}
	}
}

// Each mention carries its message's whole text, so one read holds the
// newest alone, counted among the sessions the member can open.
func TestAttentionHoldsTheNewestMentions(t *testing.T) {
	t.Parallel()
	w, _ := mentionWorld(t)
	forA := protocol.RoomMention{MemberID: w.a.ID, Length: 1}
	grant := func() {
		t.Helper()
		if err := w.e.db.GrantWorkspace(t.Context(), w.wsB.ID, w.a.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	grant()
	first := w.mention(t, "S", w.runUA, protocol.RoomMessageComment, "A: first", forA)
	var newer []string
	for i := range protocol.AttentionMaxMentions {
		newer = append(newer, w.mention(t, "S", w.runA, protocol.RoomMessageComment, fmt.Sprintf("A: %d", i), forA).ID)
	}
	expect := func(when string, want ...string) {
		t.Helper()
		var ids []string
		for _, m := range w.mentioned(t, "A", protocol.AttentionListParams{}) {
			ids = append(ids, m.MessageID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("%s A is shown %d mentions %v, want %d %v", when, len(ids), ids, len(want), want)
		}
	}
	expect("with every session open,", newer...)
	if err := w.e.db.RevokeWorkspaceGrant(t.Context(), w.wsB.ID, w.a.ID, ""); err != nil {
		t.Fatal(err)
	}
	expect("without the session that holds the newer ones,", first.ID)
	grant()
	if err := w.call(t, "A", protocol.MethodRunRoomMentionSeen, protocol.RunRoomMentionSeenParams{MessageIDs: newer[:1]}, nil); err != nil {
		t.Fatal(err)
	}
	expect("once one is seen,", append([]string{first.ID}, newer[1:]...)...)
}

// A session does not exist for a member who misses one of its repositories:
// they post no note there, and the answer names nobody who can open it.
func TestPostingNeedsEveryRepositoryOfTheSession(t *testing.T) {
	t.Parallel()
	w, _ := mentionWorld(t)
	for _, mentions := range [][]protocol.RoomMention{nil, {{MemberID: w.e.member.ID, Length: 1}}, {{MemberID: w.a.ID, Length: 1}}} {
		post := func(workspace, run string) protocol.RunRoomPostParams {
			return protocol.RunRoomPostParams{WorkspaceID: workspace, RunID: run, Kind: protocol.RoomMessageComment, Body: "A, look", Mentions: mentions, IdempotencyKey: "k"}
		}
		w.sameAsMissing(t, "U", protocol.MethodRunRoomPost, post(string(w.runA.WorkspaceID), string(w.runA.ID)), post(noWorkspace, noRun))
	}
}

// A mention a message sent again took over names the message it was made in.
func TestAMentionTakenOverNamesItsFirstMessage(t *testing.T) {
	t.Parallel()
	w, _ := mentionWorld(t)
	send := func(key string) string {
		t.Helper()
		m := &store.RoomMessage{WorkspaceID: w.wsA.ID, RunID: w.runUA.ID, ActorID: w.u.ID, Kind: store.RoomMessageSteerRequest, Body: "A look",
			Mentions: []store.RoomMention{{MemberID: w.a.ID, Length: 1}}, IdempotencyKey: key}
		if _, err := w.e.db.CreateClaimedRoomMessage(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if err := w.e.db.TransitionRoomMessage(t.Context(), m.ID, store.RoomMessageNotSent, nil, &store.RoomMessageFailure{Code: "wake_failed", Message: "no room"}); err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	first, again := send("first"), send("again")
	got := w.mentioned(t, "A", protocol.AttentionListParams{})
	if len(got) != 1 || got[0].MessageID != again || got[0].FirstMessageID != first {
		t.Fatalf("A is shown %+v, want %s made in %s", got, again, first)
	}
}

func TestMentionableNamesWhoCanOpenTheSession(t *testing.T) {
	t.Parallel()
	w, viewer := mentionWorld(t)
	super := w.e.member
	params := func(run *domain.Run) protocol.RunRoomMentionableParams {
		return protocol.RunRoomMentionableParams{WorkspaceID: string(run.WorkspaceID), RunID: string(run.ID)}
	}
	check := func(who string, run *domain.Run, want ...*domain.Member) {
		t.Helper()
		var out protocol.RunRoomMentionableResult
		if err := w.call(t, who, protocol.MethodRunRoomMentionable, params(run), &out); err != nil {
			t.Fatalf("%s run.room.mentionable: %v", who, err)
		}
		ids := make([]string, 0, len(want))
		for _, m := range want {
			ids = append(ids, string(m.ID))
		}
		slices.Sort(ids)
		slices.Sort(out.MemberIDs)
		if !slices.Equal(out.MemberIDs, ids) {
			t.Errorf("%s may mention %v in %s, want %v", who, out.MemberIDs, run.Task, ids)
		}
	}
	check("S", w.runUA, w.a, w.u, viewer)
	check("A", w.runUA, super, w.u, viewer)
	check("U", w.runUA, super, w.a, viewer)
	check("V", w.runUA, super, w.a, w.u)
	w.sameAsMissing(t, "N", protocol.MethodRunRoomMentionable, params(w.runUA), protocol.RunRoomMentionableParams{WorkspaceID: noWorkspace, RunID: noRun})

	// runA has a second repository in wsB, which none of wsA's members
	// reaches until one is granted it.
	check("S", w.runA)
	w.sameAsMissing(t, "U", protocol.MethodRunRoomMentionable, params(w.runA), protocol.RunRoomMentionableParams{WorkspaceID: noWorkspace, RunID: noRun})
	if err := w.e.db.GrantWorkspace(t.Context(), w.wsB.ID, w.a.ID, ""); err != nil {
		t.Fatal(err)
	}
	check("S", w.runA, w.a)
	check("A", w.runA, super)
}

// The server refuses a mention from the Assistant or a connector, and says
// in one sentence, alike for a stranger and a member who does not exist, why
// a person's own is refused.
func TestWhoMayMentionAndWhom(t *testing.T) {
	t.Parallel()
	w, _ := mentionWorld(t)
	post := func(member domain.MemberID, key string) json.RawMessage {
		raw, err := json.Marshal(protocol.RunRoomPostParams{WorkspaceID: string(w.wsA.ID), RunID: string(w.runUA.ID), Kind: protocol.RoomMessageComment,
			Body: "N, look", Mentions: []protocol.RoomMention{{MemberID: member, Length: 1}}, IdempotencyKey: key})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for name, l := range map[string]*Local{
		"assistant": w.e.srv.AssistantLocal(w.u.ID),
		"connector": w.e.srv.ConnectorLocal(ConnectorGrant{Member: w.u.ID}, "con-1", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite}),
	} {
		message, err := json.Marshal(protocol.RunInjectParams{RunID: string(w.runUA.ID), Message: "A, look", Mentions: []protocol.RoomMention{{MemberID: w.a.ID, Length: 1}}, IdempotencyKey: name})
		if err != nil {
			t.Fatal(err)
		}
		for method, raw := range map[string]json.RawMessage{protocol.MethodRunRoomPost: post(w.a.ID, name), protocol.MethodRunInject: message} {
			if _, perr := l.Call(t.Context(), method, raw); perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "only from a person's own client") {
				t.Errorf("%s: a mention from the %s = %v, want it denied", method, name, perr)
			}
		}
	}
	for _, member := range []domain.MemberID{w.n.ID, "mem-none"} {
		_, perr := w.e.srv.Local(w.u.ID).Call(t.Context(), protocol.MethodRunRoomPost, post(member, "person"))
		if perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != "invalid mentions: one of the people mentioned can no longer open this session" {
			t.Errorf("a mention of %s = %v", member, perr)
		}
	}
	page, err := w.e.db.ListRoomMessages(t.Context(), w.wsA.ID, w.runUA.ID, "", 10)
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("stored %+v, %v; want nothing", page, err)
	}

	// The key of a deleted note answers without its text, so without the
	// ranges of it.
	note := w.mention(t, "U", w.runUA, protocol.RoomMessageComment, "A: gone", protocol.RoomMention{MemberID: w.a.ID, Length: 1})
	if _, err = w.e.db.ResolveRoomMessage(t.Context(), note.ID, store.RoomResolutionDeleted, w.u.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	var byKey protocol.RoomMessageListResult
	if err = w.call(t, "U", protocol.MethodRunRoomList, protocol.RunRoomListParams{WorkspaceID: string(w.wsA.ID), RunID: string(w.runUA.ID), IdempotencyKey: note.IdempotencyKey}, &byKey); err != nil {
		t.Fatal(err)
	}
	if len(byKey.Messages) != 1 || byKey.Messages[0].Body != "" || byKey.Messages[0].Mentions != nil {
		t.Fatalf("the deleted note by its key = %+v", byKey.Messages)
	}
}

// A chat message that mentions someone is stored, and they find it, while
// its sleeping session still wakes; one that mentions nobody is stored once
// the session woke, as is one to an awake session. A session whose agent is
// not running is not woken, and a refused mention wakes nothing.
func TestAMentionInChatDoesNotWaitForTheWake(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		nobody, awake, stopped bool
		waits                  bool
	}{
		"a mention, asleep":        {},
		"a mention, awake":         {awake: true, waits: true},
		"nobody, asleep":           {nobody: true, waits: true},
		"a mention, agent stopped": {stopped: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, viewer := mentionWorld(t)
			run := &domain.Run{WorkspaceID: w.wsA.ID, MemberID: w.u.ID, Task: "chat", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
			if err := w.e.db.CreateRun(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			waking := make(chan struct{})
			w.e.runs.mu.Lock()
			w.e.runs.building = waking
			if !tc.awake {
				w.e.runs.asleep = map[domain.RunID]time.Time{run.ID: time.Now()}
			}
			if tc.stopped {
				w.e.runs.conversationErrs = map[domain.RunID]string{run.ID: "the agent exited with code 0"}
			}
			w.e.runs.mu.Unlock()
			woken := func() bool {
				w.e.runs.mu.Lock()
				defer w.e.runs.mu.Unlock()
				return slices.Contains(w.e.runs.woken, run.ID)
			}
			params := protocol.RunInjectParams{RunID: string(run.ID), Message: "V, look", IdempotencyKey: "k"}
			if !tc.nobody {
				refused := params
				refused.Mentions = []protocol.RoomMention{{MemberID: w.n.ID, Length: 1}}
				if !tc.awake {
					if perr := call(t, w.e, w.u.ID, protocol.MethodRunInject, refused, nil); perr == nil || perr.Code != protocol.CodeInvalidParams || woken() {
						t.Fatalf("a mention of a stranger = %v, woke the session: %t", perr, woken())
					}
				}
				params.Mentions = []protocol.RoomMention{{MemberID: viewer.ID, Length: 1}}
			}

			var out protocol.RunRoomPostResult
			posted := make(chan *protocol.Error, 1)
			go func() { posted <- call(t, w.e, w.u.ID, protocol.MethodRunInject, params, &out) }()
			if !tc.stopped {
				eventually(t, "the wake", woken)
				_, err := w.e.db.GetRoomMessageByIdempotency(t.Context(), w.u.ID, run.ID, "k")
				if stored := err == nil; stored == tc.waits {
					t.Errorf("stored while the session wakes: %t, want %t", stored, !tc.waits)
				}
				if found := len(w.mentioned(t, "V", protocol.AttentionListParams{})) == 1; found == tc.waits {
					t.Errorf("V finds the mention while the session wakes: %t, want %t", found, !tc.waits)
				}
				if calls := w.e.runs.Calls(); len(calls) != 0 {
					t.Errorf("scheduler calls before the wake ended = %v", calls)
				}
			}
			close(waking)
			if perr := <-posted; perr != nil || out.Receipt != string(collab.ReceiptSent) {
				t.Fatalf("run.inject = %+v, %v; want it sent", out, perr)
			}
			if tc.stopped == woken() {
				t.Errorf("woke the session: %t", woken())
			}
			if calls := w.e.runs.Calls(); len(calls) != 1 || !strings.HasPrefix(calls[0], "inject:") {
				t.Errorf("scheduler calls = %v, want one delivery", calls)
			}
			if got := w.mentioned(t, "V", protocol.AttentionListParams{}); (len(got) == 1) == tc.nobody || !tc.nobody && got[0].Kind != protocol.RoomMessageSteerRequest {
				t.Errorf("V's mentions = %+v", got)
			}
		})
	}
}
