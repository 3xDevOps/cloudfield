package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/wake"
)

// needFacts are question q-1 as Needs you and the store hold it, and
// whether the member uses grants.
type needFacts struct {
	run      domain.RunID
	version  int
	inPerson bool
	grants   bool
}

type sharedNeed struct {
	mu sync.Mutex
	f  needFacts
}

func (n *sharedNeed) get() needFacts {
	n.mu.Lock()
	defer n.mu.Unlock()
	f := n.f
	f.run = cmp.Or(f.run, "run-1")
	return f
}

func (n *sharedNeed) set(f needFacts) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.f = f
}

// needCaller is actionServer whose Needs you holds q-1, whose run-1 is the
// member's and run-2 another member's, which lists agent claude and has
// no answer recorded.
type needCaller struct {
	*actionServer
	member domain.MemberID
	need   *sharedNeed
}

func (c needCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	f := c.need.get()
	switch method {
	case protocol.MethodAgentList, protocol.MethodAgentModels:
		return agentLister{}.Call(ctx, method, params)
	case protocol.MethodRunGet:
		if strings.Contains(string(params), "run-2") {
			return json.RawMessage(`{"run":{"id":"run-2","member_id":"m2","workspace_id":"ws-1","title":"Docs"}}`), nil
		}
		return json.RawMessage(`{"run":{"id":"run-1","member_id":"` + string(c.member) + `","workspace_id":"ws-1","title":"Fix login"}}`), nil
	case protocol.MethodQuestionAnswer:
		if strings.Contains(string(params), `"replay_only":true`) {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "no answer is recorded under that key"}
		}
	case protocol.MethodAttentionList:
		return json.RawMessage(`{"items":[{"kind":"ask","run_id":"` + string(f.run) + `","workspace_id":"ws-1","question":{"id":"q-1","version":` + strconv.Itoa(f.version) +
			`,"in_person":` + strconv.FormatBool(f.inPerson) + `,"text":"Merge #12 now?","source":"ask","answers":true,` +
			`"options":[{"id":"wait","label":"Wait"},{"id":"merge","label":"Merge now"}],"state":"open"}}]}`), nil
	}
	return c.actionServer.Call(ctx, method, params)
}

// needStore is a store whose member owns running run-1, run-2 being
// another member's, whose q-1 matches Needs you, and whose member uses a
// grant to answer questions, message and steer sessions in ws-1 when the
// facts say so.
type needStore struct {
	Store
	member domain.MemberID
	need   *sharedNeed
}

func (s needStore) GetRun(_ context.Context, id domain.RunID) (*domain.Run, error) {
	owner := s.member
	if id == "run-2" {
		owner = "m2"
	}
	return &domain.Run{ID: id, MemberID: owner, HomeMemberID: owner, WorkspaceID: "ws-1", Status: domain.RunStatus("running")}, nil
}

func (s needStore) QuestionByID(_ context.Context, id string) (*store.Question, error) {
	f := s.need.get()
	return &store.Question{ID: id, RunID: f.run, Version: f.version, InPerson: f.inPerson, State: protocol.QuestionOpen,
		Options: []store.QuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge now"}}}, nil
}

func (s needStore) DelegateEngaged(context.Context, domain.MemberID) (bool, error) {
	return s.need.get().grants, nil
}

func (s needStore) DelegateAuthority(context.Context, domain.MemberID, domain.WorkspaceID) (*store.Authority, error) {
	if !s.need.get().grants {
		return &store.Authority{}, nil
	}
	caps := []store.GrantCapability{store.CapAnswerQuestions, store.CapActMessage, store.CapActSteer}
	return &store.Authority{Grant: &store.Grant{ID: "grant-1", Version: 1, Capabilities: caps}, Ceiling: &store.Ceiling{Capabilities: caps}}, nil
}

type oneOffWorld struct {
	*queueWorld
	log    *pickLog
	server *actionServer
	need   *sharedNeed
	socket string
	// cards names each card id in the order the one-off's calls left them.
	cards map[string]string
	// end stops the one-off and waits for it to end.
	end func()
}

// newOneOffWorld runs a one-off of wake wkb-1, prepared for q-1 of run-1,
// on a server with assistant-access on and assistant-actions as actions
// says. The member has an approval rule for run.kill in ws-1 and
// auto-approval on.
func newOneOffWorld(t *testing.T, actions bool) *oneOffWorld {
	t.Helper()
	w := newIdleWorld(t)
	o := &oneOffWorld{queueWorld: w, log: &pickLog{}, server: &actionServer{}, need: &sharedNeed{}, cards: map[string]string{}}
	if _, err := w.db.AddAssistantRule(t.Context(), w.member, store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: "ws-1"}, "w", "s"); err != nil {
		t.Fatal(err)
	}
	if err := w.db.PutAssistantSettings(t.Context(), w.member, store.AssistantSettings{AutoApprove: true, ShareView: true, PreferencesEnabled: true}); err != nil {
		t.Fatal(err)
	}
	w.access, w.actions = true, actions
	w.wrap = func(s Store) Store { return needStore{s, w.member, o.need} }
	w.caller = needCaller{o.server, w.member, o.need}
	w.configure = func(c *Config) {
		c.Wake, c.Sandbox = true, true
		c.WakeReads, c.Picks, c.NoteWakeCall = batchEvents{}, o.log, o.log.note
	}
	w.start()
	w.svc.doors.Facts = doorFacts{}
	ctx, cancel := context.WithCancel(t.Context())
	done := w.runAsync(ctx, OneOffSpec{Kind: OneOffWake, Ref: "wkb-1", Origin: WakeOrigin("wkb-1"), Prompt: acpmock.PromptWait,
		Instructions: Instructions, Methods: wake.Methods, Deadline: time.Minute})
	w.untilOneOff()
	o.end = sync.OnceFunc(func() {
		cancel()
		w.outcome(done)
	})
	t.Cleanup(o.end)
	o.socket = filepath.Join(scheduler.AssistantSocketDir(w.dir, w.member), scheduler.AssistantOneOffSocket)
	return o
}

// call makes method's call on the one-off's socket under facts f and
// returns what it left, with card ids replaced by their names and the
// member's id by MEMBER: the reply's message, and its code and data, the
// picks and counted calls it recorded and each card it left or names.
func (o *oneOffWorld) call(t *testing.T, f needFacts, method string, params any) (reply string, records string) {
	t.Helper()
	o.need.set(f)
	o.log.mu.Lock()
	calls, tries := len(o.log.calls), len(o.log.tries)
	o.log.mu.Unlock()
	err := coordtransport.ProtocolError(coordtransport.Call(t.Context(), o.socket, method, params, nil))
	var pe *protocol.Error
	if !errors.As(err, &pe) {
		t.Fatalf("%s = %v, want a refusal, a park or a record", method, err)
	}
	type card struct {
		Method  string
		Params  json.RawMessage
		Summary string
		Daily   *protocol.DailyCard
	}
	var cards []card
	for _, c := range pendingNow(t, o.svc, o.svc.member(o.member)) {
		_, seen := o.cards[c.ID]
		if !seen {
			o.cards[c.ID] = fmt.Sprintf("CARD-%d", len(o.cards)+1)
		}
		if !seen || strings.Contains(pe.Message, c.ID) {
			cards = append(cards, card{c.Method, c.Params, c.Summary, c.Daily})
		}
	}
	o.log.mu.Lock()
	b, jerr := json.Marshal(struct {
		Code  int
		Data  json.RawMessage
		Calls any
		Tries any
		Cards []card
	}{pe.Code, pe.Data, o.log.calls[calls:], o.log.tries[tries:], cards})
	o.log.mu.Unlock()
	if jerr != nil {
		t.Fatal(jerr)
	}
	reply, records = pe.Message, string(b)
	for id, name := range o.cards {
		reply, records = strings.ReplaceAll(reply, id, name), strings.ReplaceAll(records, id, name)
	}
	return reply, strings.ReplaceAll(records, string(o.member), "MEMBER")
}

// settled is card id once it left pending, approved and running.
func (o *oneOffWorld) settled(t *testing.T, id string) store.AssistantCard {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		row, err := o.db.AssistantCard(t.Context(), o.member, id)
		if err != nil {
			t.Fatal(err)
		}
		switch row.State {
		case protocol.AssistantCardPending, protocol.AssistantCardApproved, protocol.AssistantCardRunning:
		default:
			return *row
		}
		if time.Now().After(deadline) {
			t.Fatalf("card %s is still %s", id, row.State)
		}
		time.Sleep(time.Millisecond)
	}
}

// A one-off's call gets the same reply and leaves the same records with
// assistant-actions on as with it off: an answer to its own need is
// recorded as its pick, a call a rule, grant or auto-approval covers parks
// on a card, and nothing reaches a session.
func TestAOneOffsCallIsTheSameWithActionsOn(t *testing.T) {
	off, on := newOneOffWorld(t, false), newOneOffWorld(t, true)
	answer := func(fields map[string]any) map[string]any {
		p := map[string]any{"question_id": "q-1", "option_id": "merge"}
		for k, v := range fields {
			p[k] = v
		}
		return p
	}
	launch := func(fields map[string]any) map[string]any {
		p := map[string]any{"workspace_id": "ws-1", "harness": "claude", "task": "fix", "no_fallback": true}
		for k, v := range fields {
			p[k] = v
		}
		return p
	}
	v1, v2 := needFacts{version: 1, grants: true}, needFacts{version: 2, grants: true}
	recorded := fmt.Sprintf(recordedText, "question q-1")
	parked := func(n int) string { return fmt.Sprintf(parkedText, fmt.Sprintf("CARD-%d", n)) }
	for _, tc := range []struct {
		name   string
		facts  needFacts
		method string
		params map[string]any
		want   string
	}{
		{"answer with a reason", v1, protocol.MethodQuestionAnswer, answer(map[string]any{"reason": "the tests pass"}), recorded},
		{"answer without a reason", v1, protocol.MethodQuestionAnswer, answer(nil), recorded},
		{"answer by a member without grants", needFacts{version: 1}, protocol.MethodQuestionAnswer, answer(map[string]any{"reason": "the tests pass"}), recorded},
		{"answer on an in-person question", needFacts{version: 1, inPerson: true, grants: true}, protocol.MethodQuestionAnswer, answer(nil), recorded},
		{"answer naming no version on a later version", v2, protocol.MethodQuestionAnswer, answer(nil), ""},
		{"answer naming the later version", v2, protocol.MethodQuestionAnswer, answer(map[string]any{"version": 2}), ""},
		{"answer naming an older version", v2, protocol.MethodQuestionAnswer, answer(map[string]any{"version": 1}), ""},
		{"answer naming version 1 of version 1", v1, protocol.MethodQuestionAnswer, answer(map[string]any{"version": 1}), ""},
		{"answer asking only for a replay", v1, protocol.MethodQuestionAnswer, answer(map[string]any{"replay_only": true}), ""},
		{"answer asking only for a replay on a later version", v2, protocol.MethodQuestionAnswer, answer(map[string]any{"replay_only": true}), ""},
		{"answer with an unknown option", v1, protocol.MethodQuestionAnswer, answer(map[string]any{"option_id": "ship"}), ""},
		{"answer on another session's question", needFacts{run: "run-2", version: 1, grants: true}, protocol.MethodQuestionAnswer, answer(nil), ""},
		{"launch", v1, protocol.MethodRunLaunch, launch(nil), ""},
		{"launch with permission_prompts", v1, protocol.MethodRunLaunch, launch(map[string]any{"permission_prompts": "allow", "run_id": "run-1"}), ""},
		{"launch on a branch", v1, protocol.MethodRunLaunch, launch(map[string]any{"branch": "topic", "run_id": "run-1"}), ""},
		{"stop covered by a rule", v1, protocol.MethodRunKill, map[string]any{"run_id": "run-1"}, parked(1)},
		{"message covered by a grant", v1, protocol.MethodRunInject, map[string]any{"run_id": "run-1", "message": "rebase on main"}, parked(2)},
		{"steer covered by auto-approval", v1, protocol.MethodRunModeSwitch, map[string]any{"run_id": "run-1", "mode": "plan"}, parked(3)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replyOff, recordsOff := off.call(t, tc.facts, tc.method, tc.params)
			replyOn, recordsOn := on.call(t, tc.facts, tc.method, tc.params)
			if replyOn != replyOff || recordsOn != recordsOff {
				t.Fatalf("with assistant-actions on = %q %s\nwith it off = %q %s", replyOn, recordsOn, replyOff, recordsOff)
			}
			switch {
			case tc.want != "" && replyOn != tc.want:
				t.Fatalf("reply = %q, want %q", replyOn, tc.want)
			case tc.want == "" && (replyOn == recorded || strings.HasPrefix(replyOn, strings.SplitN(parkedText, "%", 2)[0])):
				t.Fatalf("reply = %q, want a refusal", replyOn)
			}
			if tc.want == recorded {
				on.log.mu.Lock()
				last := on.log.calls[len(on.log.calls)-1]
				on.log.mu.Unlock()
				reason, _ := tc.params["reason"].(string)
				if last.Pick != "merge" || last.Reason != reason || last.Item.Version != tc.facts.version {
					t.Fatalf("recorded call = %+v, want the pick merge with reason %q on version %d", last, reason, tc.facts.version)
				}
			}
			if tc.want == "" && strings.Contains(recordsOn, `"Door"`) {
				t.Fatalf("records = %s, want no pick", recordsOn)
			}
			if on.server.ran(tc.method) || off.server.ran(tc.method) {
				t.Fatalf("%s reached the session", tc.method)
			}
		})
	}
}

// A launch a one-off parked, once the person approves its card, ends the
// same with assistant-actions on as with it off.
func TestAOneOffsParkedLaunchRunsTheSameWithActionsOn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		field string
		value any
	}{
		{"in two workspaces", "extra_workspace_ids", []string{"ws-2"}},
		{"linked to a Linear issue", "linear_issue_url", "https://linear.app/acme/issue/ENG-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			approved := func(actions bool) string {
				o := newOneOffWorld(t, actions)
				reply, _ := o.call(t, needFacts{version: 1, grants: true}, protocol.MethodRunLaunch, map[string]any{"workspace_id": "ws-1", "harness": "claude",
					"task": "fix", "no_fallback": true, "run_id": "run-1", tc.field: tc.value})
				if reply != fmt.Sprintf(parkedText, "CARD-1") {
					t.Fatalf("launch = %q, want it parked", reply)
				}
				card := pendingNow(t, o.svc, o.svc.member(o.member))[0]
				o.end()
				if err := o.svc.Confirm(t.Context(), o.member, card.ID, true); err != nil {
					t.Fatal(err)
				}
				row := o.settled(t, card.ID)
				return fmt.Sprintf("%s %q, launched: %t", row.State, row.Error, o.server.ran(protocol.MethodRunLaunch))
			}
			off, on := approved(false), approved(true)
			if on != off {
				t.Fatalf("with assistant-actions on = %s\nwith it off = %s", on, off)
			}
			if want := protocol.AssistantCardSucceeded + ` "", launched: true`; off != want {
				t.Fatalf("approved card = %s, want %s", off, want)
			}
		})
	}
}
