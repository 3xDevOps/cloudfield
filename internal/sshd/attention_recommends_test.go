package sshd

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/present"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A recommendation is its writer's: Bob's Assistant recommends on the
// question of a session Bob controls, and only Bob's own apps and Assistant
// see it, while the question stays at that version. The owner never sees
// it, during or after control or a handoff, nor does Bob's connector; a
// member who is not the question's recipient cannot recommend on it.
func TestControllerPickPrivate(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Control = control.New(control.Config{})
		cfg.AssistantMemory, cfg.AssistantScreens = true, true
	})
	svc := questionService(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	lease, _, err := e.srv.cfg.Control.Acquire(string(e.run.ID), string(bob.ID), "bob-tab", false)
	if err != nil {
		t.Fatal(err)
	}
	asked := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	screens := present.Service{Store: e.db, Memory: true, Screens: true,
		Record: func(context.Context, domain.MemberID, protocol.Screen) (int64, error) { return 1, nil }}
	recommend := func(member domain.MemberID, key string, version int) *protocol.Error {
		raw, _ := json.Marshal(map[string]any{"v": 1, "kind": "recommend", "key": key, "subject": map[string]string{"workspace": string(e.ws.ID)},
			"reason": "The review is done.", "body": map[string]any{"question": asked, "version": version, "option": "merge"}})
		_, perr := screens.Present(t.Context(), present.Call{Member: member, Caller: e.srv.AssistantLocal(member), Level: protocol.ContextLevelOwn}, raw)
		return perr
	}
	recommendsTo := func(caller *Local) (string, bool) {
		raw, perr := caller.Call(t.Context(), protocol.MethodAttentionList, json.RawMessage(`{}`))
		if perr != nil {
			t.Fatal(perr)
		}
		var list protocol.AttentionListResult
		if err := json.Unmarshal(raw, &list); err != nil {
			t.Fatal(err)
		}
		asks, _ := asksOf(list.Optional)
		it, ok := asks[asked]
		if !ok {
			return "", false
		}
		return it.Question.Recommends, true
	}

	if perr := recommend(bob.ID, "r1", 1); perr != nil {
		t.Fatalf("Bob's recommend while he controls the session: %v", perr)
	}
	for name, caller := range map[string]*Local{"Bob's app": e.srv.Local(bob.ID), "Bob's Assistant": e.srv.AssistantLocal(bob.ID)} {
		if got, _ := recommendsTo(caller); got != "merge" {
			t.Errorf("%s reads recommends %q, want merge", name, got)
		}
	}
	e.srv.cfg.AssistantScreens = false
	if got, _ := recommendsTo(e.srv.Local(bob.ID)); got != "" {
		t.Errorf("with screens off Bob's app reads recommends %q, want none", got)
	}
	e.srv.cfg.AssistantScreens = true
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: bob.ID}, "con-b", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	if got, listed := recommendsTo(connector); !listed || got != "" {
		t.Errorf("Bob's connector lists the question %v with recommends %q, want it listed with none", listed, got)
	}
	if got, listed := recommendsTo(e.srv.Local(e.member.ID)); listed || got != "" {
		t.Errorf("the owner lists the question %v with recommends %q while Bob controls it", listed, got)
	}

	if err := e.srv.cfg.Control.Release(string(e.run.ID), bob.ID, lease.SessionID, lease.Generation); err != nil {
		t.Fatal(err)
	}
	if got, listed := recommendsTo(e.srv.Local(e.member.ID)); !listed || got != "" {
		t.Errorf("after control ended the owner lists the question %v with recommends %q, want it listed with none", listed, got)
	}
	if perr := recommend(bob.ID, "r2", 1); perr == nil || perr.Message != "present: question "+asked+" not found" {
		t.Errorf("a recommend from Bob, no longer the recipient = %v, want not found", perr)
	}

	raw, _ := json.Marshal(protocol.RunHandoffParams{RunID: string(e.run.ID), ToMemberID: string(bob.ID)})
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodRunHandoff, raw); perr != nil {
		t.Fatalf("handoff to Bob: %v", perr)
	}
	if got, _ := recommendsTo(e.srv.Local(bob.ID)); got != "merge" {
		t.Errorf("after a handoff to Bob he reads recommends %q, want his own merge", got)
	}
	raw, _ = json.Marshal(protocol.RunHandoffParams{RunID: string(e.run.ID), ToMemberID: string(e.member.ID)})
	if _, perr := e.srv.Local(bob.ID).Call(t.Context(), protocol.MethodRunHandoff, raw); perr != nil {
		t.Fatalf("handoff back: %v", perr)
	}
	if got, listed := recommendsTo(e.srv.Local(e.member.ID)); !listed || got != "" {
		t.Errorf("after a handoff back the owner lists the question %v with recommends %q, want none", listed, got)
	}

	if _, perr := svc.Ask(t.Context(), e.run.ID, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: "Merge #12 now? (k1)", IdempotencyKey: "k1-2",
		Replaces: asked, CoordQuestionChoice: protocol.CoordQuestionChoice{Default: "wait",
			Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait for the review"}, {ID: "merge", Label: "Merge now"}}}}); perr != nil {
		t.Fatal(perr)
	}
	raw, _ = json.Marshal(protocol.RunHandoffParams{RunID: string(e.run.ID), ToMemberID: string(bob.ID)})
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodRunHandoff, raw); perr != nil {
		t.Fatalf("second handoff to Bob: %v", perr)
	}
	if got, listed := recommendsTo(e.srv.Local(bob.ID)); !listed || got != "" {
		t.Errorf("at version 2 Bob lists the question %v with recommends %q, want none", listed, got)
	}
}
