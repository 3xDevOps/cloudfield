package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/wake"
)

// questionServer is actionServer whose Needs you holds question q-1 of
// run-1 at version, in person or not, which lists agent claude and has no
// answer recorded.
type questionServer struct {
	*actionServer
	version  int
	inPerson bool
}

func (a questionServer) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	switch method {
	case protocol.MethodAgentList:
		return agentLister{}.Call(ctx, method, params)
	case protocol.MethodQuestionAnswer:
		if strings.Contains(string(params), `"replay_only":true`) {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "no answer is recorded under that key"}
		}
	case protocol.MethodAttentionList:
		return json.RawMessage(`{"items":[{"kind":"ask","run_id":"run-1","workspace_id":"ws-1","question":{"id":"q-1","version":` + strconv.Itoa(a.version) +
			`,"in_person":` + strconv.FormatBool(a.inPerson) + `,"text":"Merge #12 now?","source":"ask","answers":true,` +
			`"options":[{"id":"wait","label":"Wait"},{"id":"merge","label":"Merge now"}],"state":"open"}}]}`), nil
	}
	return a.actionServer.Call(ctx, method, params)
}

// ownRunStore is memStore whose member owns running session run-1, which
// asked question q-1.
type ownRunStore struct{ *memStore }

func (ownRunStore) GetRun(_ context.Context, id domain.RunID) (*domain.Run, error) {
	return &domain.Run{ID: id, MemberID: "m1", HomeMemberID: "m1", WorkspaceID: "ws-1", Status: domain.RunStatus("running")}, nil
}

func (ownRunStore) QuestionByID(ctx context.Context, id string) (*store.Question, error) {
	return grantedStore{}.QuestionByID(ctx, id)
}

// actingGrantStore is ownRunStore whose member uses grants and holds one
// in ws-1 to answer questions, message and steer sessions.
type actingGrantStore struct{ ownRunStore }

func (actingGrantStore) DelegateEngaged(context.Context, domain.MemberID) (bool, error) {
	return true, nil
}

func (actingGrantStore) DelegateAuthority(context.Context, domain.MemberID, domain.WorkspaceID) (*store.Authority, error) {
	caps := []store.GrantCapability{store.CapAnswerQuestions, store.CapActMessage, store.CapActSteer}
	return &store.Authority{Grant: &store.Grant{ID: "grant-1", Version: 1, Capabilities: caps}, Ceiling: &store.Ceiling{Capabilities: caps}}, nil
}

type actionsWorld struct {
	svc    *Service
	m      *member
	log    *pickLog
	server *actionServer
	sock   string
}

// newActionsWorld serves m1's tool socket with assistant-access and
// assistant-actions on, as a one-off of wake wkb-1 serves it, or as a
// person's turn does when oneOff is false. m1 has an approval rule for
// run.kill in ws-1 and auto-approval on; with grants, m1 uses an acting
// grant.
func newActionsWorld(t *testing.T, grants, oneOff bool, q questionServer) *actionsWorld {
	t.Helper()
	st := newMemStore()
	if _, err := st.AddAssistantRule(t.Context(), "m1", store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: "ws-1"}, "w", "s"); err != nil {
		t.Fatal(err)
	}
	if err := st.PutAssistantSettings(t.Context(), "m1", store.AssistantSettings{AutoApprove: true, ShareView: true, PreferencesEnabled: true}); err != nil {
		t.Fatal(err)
	}
	var s Store = ownRunStore{st}
	if grants {
		s = actingGrantStore{ownRunStore{st}}
	}
	log := &pickLog{}
	q.actionServer = &actionServer{}
	svc := New(Config{Dir: t.TempDir(), Store: s, Wake: true, Sandbox: true, Access: true, Actions: true,
		Caller: func(domain.MemberID) tools.Caller { return q }, WakeReads: batchEvents{}, Picks: log, NoteWakeCall: log.note})
	svc.doors.Facts = doorFacts{}
	t.Cleanup(func() { _ = svc.Close() })
	m := svc.member("m1")
	ctx := t.Context()
	srv := svc.toolServer(m)
	if oneOff {
		origin := WakeOrigin("wkb-1")
		ctx = context.WithValue(ctx, oneOffKey{}, oneOffBinding{Kind: OneOffWake, Ref: "wkb-1", Origin: origin})
		srv.Offered = wake.Methods
		srv.Wake, srv.Note = true, svc.wakeNote(origin)
	} else {
		m.mu.Lock()
		m.running, m.origin = "entry-1", Door(protocol.AssistantDoorDashboard)
		m.mu.Unlock()
	}
	sock := filepath.Join(t.TempDir(), "t.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	serveCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(serveCtx, ln) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return &actionsWorld{svc: svc, m: m, log: log, server: q.actionServer, sock: sock}
}

// call returns the message of the refusal or park method's call returns.
func (w *actionsWorld) call(t *testing.T, method string, params any) string {
	t.Helper()
	err := coordtransport.ProtocolError(coordtransport.Call(t.Context(), w.sock, method, params, nil))
	var pe *protocol.Error
	if !errors.As(err, &pe) {
		t.Fatalf("%s = %v, want a refusal or a park", method, err)
	}
	return pe.Message
}

// With assistant-actions on, a one-off's answer to its own need is
// recorded as its pick, as without the option, and reaches nothing.
func TestAOneOffsPickIsRecordedWithActionsOn(t *testing.T) {
	for _, tc := range []struct {
		name     string
		grants   bool
		question questionServer
		params   map[string]any
	}{
		{"with a reason", true, questionServer{version: 1}, map[string]any{"question_id": "q-1", "option_id": "merge", "reason": "the tests pass"}},
		{"for a member without grants", false, questionServer{version: 1}, map[string]any{"question_id": "q-1", "option_id": "merge"}},
		{"on an in-person question", true, questionServer{version: 1, inPerson: true}, map[string]any{"question_id": "q-1", "option_id": "merge"}},
		{"on a later version", true, questionServer{version: 2}, map[string]any{"question_id": "q-1", "option_id": "merge", "version": 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newActionsWorld(t, tc.grants, true, tc.question)
			if got, want := w.call(t, protocol.MethodQuestionAnswer, tc.params), fmt.Sprintf(recordedText, "question q-1"); got != want {
				t.Fatalf("pick = %q, want %q", got, want)
			}
			reason, _ := tc.params["reason"].(string)
			if len(w.log.calls) != 1 || w.log.calls[0].Pick != "merge" || w.log.calls[0].Reason != reason {
				t.Fatalf("recorded calls = %+v, want the pick merge with reason %q", w.log.calls, reason)
			}
			if w.server.ran(protocol.MethodQuestionAnswer) || len(pendingNow(t, w.svc, w.m)) != 0 {
				t.Fatal("the pick reached the session or raised a card")
			}
		})
	}
}

// With assistant-actions on, a one-off's call that a rule, a grant or
// auto-approval covers still parks on a card, and none runs.
func TestAOneOffsCoveredCallsParkWithActionsOn(t *testing.T) {
	w := newActionsWorld(t, true, true, questionServer{version: 1})
	for _, c := range []struct {
		method string
		params map[string]any
	}{
		{protocol.MethodRunKill, map[string]any{"run_id": "run-1"}},
		{protocol.MethodRunInject, map[string]any{"run_id": "run-1", "message": "rebase on main"}},
		{protocol.MethodRunModeSwitch, map[string]any{"run_id": "run-1", "mode": "plan"}},
	} {
		got := w.call(t, c.method, c.params)
		cards := pendingNow(t, w.svc, w.m)
		if len(cards) == 0 || got != fmt.Sprintf(parkedText, cards[len(cards)-1].ID) || cards[len(cards)-1].Method != c.method {
			t.Fatalf("%s = %q with cards %+v, want it parked", c.method, got, cards)
		}
		if w.server.ran(c.method) {
			t.Fatalf("%s ran", c.method)
		}
	}
}

// A one-off's launch is refused by the door that decides its calls, with
// or without permission_prompts.
func TestAOneOffsLaunchIsRefusedWithActionsOn(t *testing.T) {
	const want = "run.launch was not run: a turn your Assistant started on its own raises a card only for the one need of a session it prepares for"
	w := newActionsWorld(t, true, true, questionServer{version: 1})
	for _, params := range []map[string]any{
		{"workspace_id": "ws-1", "harness": "claude", "task": "fix", "no_fallback": true},
		{"workspace_id": "ws-1", "harness": "claude", "task": "fix", "no_fallback": true, "permission_prompts": "allow"},
	} {
		if got := w.call(t, protocol.MethodRunLaunch, params); got != want {
			t.Fatalf("launch %v = %q, want %q", params, got, want)
		}
	}
	if w.server.ran(protocol.MethodRunLaunch) || len(pendingNow(t, w.svc, w.m)) != 0 {
		t.Fatal("a launch ran or raised a card")
	}
}

// A person's turn with assistant-actions on answers on an answer card,
// which refuses an in-person question.
func TestAPersonsTurnAnswersOnACardWithActionsOn(t *testing.T) {
	w := newActionsWorld(t, false, false, questionServer{version: 1, inPerson: true})
	want := "question.answer: question q-1 is for a person, so the Assistant cannot answer it, even on a card; open it in Needs you: "
	if got := w.call(t, protocol.MethodQuestionAnswer, map[string]any{"question_id": "q-1", "option_id": "merge"}); !strings.HasPrefix(got, want) {
		t.Fatalf("answer from a person's turn = %q, want %q...", got, want)
	}
	if len(w.log.calls) != 0 {
		t.Fatalf("recorded calls = %+v, want none", w.log.calls)
	}
}
