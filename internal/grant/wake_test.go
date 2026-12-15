package grant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type fakeFacts struct {
	state    string
	stateErr error
	off      bool
	offErr   error
	held     bool
	heldErr  error
	// requests are the input requests of run-1 by id.
	requests   map[string]*InputRequest
	requestErr error
	// owned are the workspaces m1 owns.
	owned    []domain.WorkspaceID
	ownedErr error
	watches  map[string]*store.Watch
	prs      []*store.RunPullRequest
	prsErr   error
}

func (f *fakeFacts) OwnsWorkspace(_ context.Context, m domain.MemberID, ws domain.WorkspaceID) (bool, error) {
	return m == "m1" && slices.Contains(f.owned, ws), f.ownedErr
}

func (f *fakeFacts) Watch(_ context.Context, id string) (*store.Watch, error) {
	w, ok := f.watches[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return w, nil
}

func (f *fakeFacts) RunPullRequests(context.Context, domain.RunID) ([]*store.RunPullRequest, error) {
	return f.prs, f.prsErr
}

func (f *fakeFacts) WakeState(context.Context, string) (string, error) { return f.state, f.stateErr }

func (f *fakeFacts) AssistantOff(context.Context, domain.MemberID) (bool, error) {
	return f.off, f.offErr
}

func (f *fakeFacts) AssistantHeld(context.Context, domain.MemberID) (bool, error) {
	return f.held, f.heldErr
}

func (f *fakeFacts) InputRequest(_ context.Context, run domain.RunID, id string) (*InputRequest, error) {
	if f.requestErr != nil {
		return nil, f.requestErr
	}
	r, ok := f.requests[id]
	if run != "run-1" || !ok {
		return nil, store.ErrNotFound
	}
	return r, nil
}

// faultStore is fakeStore with a fault on one of its reads.
type faultStore struct {
	*fakeStore
	pauseErr, runErr, questionErr error
}

func (f *faultStore) GetPause(ctx context.Context, m domain.MemberID) (*store.Pause, error) {
	if f.pauseErr != nil {
		return nil, f.pauseErr
	}
	return f.fakeStore.GetPause(ctx, m)
}

func (f *faultStore) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if f.runErr != nil {
		return nil, f.runErr
	}
	return f.fakeStore.GetRun(ctx, id)
}

func (f *faultStore) QuestionByID(ctx context.Context, id string) (*store.Question, error) {
	if f.questionErr != nil {
		return nil, f.questionErr
	}
	return f.fakeStore.QuestionByID(ctx, id)
}

// everything is a capability list naming every capability a method needs.
func everything() []store.GrantCapability {
	var out []store.GrantCapability
	for _, c := range capabilities {
		out = append(out, c)
	}
	return out
}

type wakeFixture struct {
	store *faultStore
	facts *fakeFacts
	doors *Doors
}

// wakeSetup is member m1 with a grant and a ceiling holding every
// capability, a running wake, an open question q-1 and an open permission
// request req-1 in their session run-1.
func wakeSetup() *wakeFixture {
	f := covered()
	f.authority.Grant.Capabilities = everything()
	f.authority.Ceiling.Capabilities = everything()
	s := &faultStore{fakeStore: f}
	facts := &fakeFacts{state: wakeRunning, requests: map[string]*InputRequest{
		"req-1": {Kind: "permission", State: protocol.QuestionOpen, Options: []InputOption{
			{ID: "allow-once", Kind: "allow_once"}, {ID: "allow-always", Kind: "allow_always"},
			{ID: "reject-once", Kind: "reject_once"}, {ID: "reject-always", Kind: "reject_always"},
		}},
	},
		owned:   []domain.WorkspaceID{"ws-1", "ws-2"},
		watches: map[string]*store.Watch{"w-1": {ID: "w-1", MemberID: "m1", RunID: "run-1"}},
		prs:     []*store.RunPullRequest{{RunID: "run-1", Repository: "team/app", Number: 7}},
	}
	return &wakeFixture{store: s, facts: facts, doors: &Doors{
		Decider: &Decider{Store: s, Scopes: scopes, QuestionScopes: questionScopes, Now: func() time.Time { return now }},
		Facts:   facts,
		WakeOn:  true,
	}}
}

func wakeCall(method, params string) DoorCall {
	return DoorCall{Door: DoorWake, Batch: "wake-1", Call: Call{
		Origin: Origin{Name: "wake:wake-1", Running: true}, Member: "m1", Method: method, Params: []byte(params), Confirmed: true,
	}}
}

const permissionAnswer = `{"run_id":"run-1","request_id":"req-1","option_id":"allow-once"}`

// decide runs the door and checks what every wake decision holds: never a
// Pass, and no reason a person reads says "wake".
func (w *wakeFixture) decide(t *testing.T, c DoorCall) (DoorDecision, error) {
	t.Helper()
	d, err := w.doors.Decide(context.Background(), c)
	if c.Door == DoorWake && d.Kind != Recorded && d.Kind != Park && d.Kind != Refuse {
		t.Fatalf("%s from a wake: kind %d, want Recorded, Park or Refuse", c.Method, d.Kind)
	}
	if strings.Contains(strings.ToLower(d.Reason), "wake") {
		t.Fatalf("%s: reason %q says wake", c.Method, d.Reason)
	}
	return d, err
}

func (w *wakeFixture) wantRefused(t *testing.T, c DoorCall, reason string) {
	t.Helper()
	d, err := w.decide(t, c)
	if err != nil {
		t.Fatalf("%s: %v", c.Method, err)
	}
	if d.Kind != Refuse || d.Reason != reason {
		t.Fatalf("%s: got kind %d %q, want Refuse %q", c.Method, d.Kind, d.Reason, reason)
	}
}

func (w *wakeFixture) wantRecorded(t *testing.T, c DoorCall, key string) {
	t.Helper()
	d, err := w.decide(t, c)
	if err != nil {
		t.Fatalf("%s: %v", c.Method, err)
	}
	if d.Kind != Recorded || d.ItemKey != key {
		t.Fatalf("%s: got kind %d %q key %q, want Recorded %q", c.Method, d.Kind, d.Reason, d.ItemKey, key)
	}
}

func TestWakeCallNeverPassesInReleaseW(t *testing.T) {
	t.Parallel()
	recorded := map[string]string{protocol.MethodQuestionAnswer: answer, protocol.MethodRunInputRespond: permissionAnswer}
	parked := []string{
		protocol.MethodRunInject, protocol.MethodRunRoomPost, protocol.MethodRunLaunch, protocol.MethodRunRelaunch,
		protocol.MethodRunModeSwitch, protocol.MethodRunKill, protocol.MethodRunClose, protocol.MethodRunArchive,
		protocol.MethodRunPRCreate, protocol.MethodRunPRMerge, protocol.MethodWatchDelete,
	}
	methods := append([]string{protocol.MethodRunList, protocol.MethodRunGet, protocol.MethodAttentionList}, restricted...)
	methods = append(methods, ungranted...)
	for m := range capabilities {
		methods = append(methods, m)
	}
	for _, m := range methods {
		w := wakeSetup()
		params := `{"run_id":"run-1","workspace_id":"ws-1"}`
		switch m {
		case protocol.MethodRunLaunch:
			params = `{"workspace_id":"ws-1","no_fallback":true}`
		case protocol.MethodWatchDelete:
			params = `{"watch_id":"w-1"}`
		}
		if p, ok := recorded[m]; ok {
			params = p
		}
		d, err := w.decide(t, wakeCall(m, params))
		if err != nil {
			t.Fatalf("%s: %v", m, err)
		}
		want := Refuse
		if _, ok := recorded[m]; ok {
			want = Recorded
		}
		for _, p := range parked {
			if p == m {
				want = Park
			}
		}
		if d.Kind != want {
			t.Errorf("%s: got kind %d %q, want %d", m, d.Kind, d.Reason, want)
		}
	}
}

func TestWakeAnswerOnOwnOpenItemIsRecorded(t *testing.T) {
	t.Parallel()
	w := wakeSetup()
	w.wantRecorded(t, wakeCall(protocol.MethodQuestionAnswer, answer), "question:q-1")
	w.wantRecorded(t, wakeCall(protocol.MethodRunInputRespond, permissionAnswer), "permission:run-1:req-1")

	w.store.question.State = protocol.QuestionAnswered
	w.wantRefused(t, wakeCall(protocol.MethodQuestionAnswer, answer), "question q-1 is answered; nothing to prepare")
	w.facts.requests["req-1"].State = "answered"
	w.wantRefused(t, wakeCall(protocol.MethodRunInputRespond, permissionAnswer), "permission request req-1 is answered; nothing to prepare")
}

// TestPersonOnlyQuestionAnswerIsRecordedNeverPassed: the same answer a
// person's turn passes by the grant is only recorded from a wake, and a
// question for a person only is recorded too.
func TestPersonOnlyQuestionAnswerIsRecordedNeverPassed(t *testing.T) {
	t.Parallel()
	w := wakeSetup()
	person := wakeCall(protocol.MethodQuestionAnswer, answer)
	person.Door, person.Origin.Name = DoorPerson, "phone"
	if d, err := w.decide(t, person); err != nil || d.Kind != Pass {
		t.Fatalf("person turn: got %d %q %v, want Pass", d.Kind, d.Reason, err)
	}
	w.wantRecorded(t, wakeCall(protocol.MethodQuestionAnswer, answer), "question:q-1")
	w.store.question.InPerson = true
	w.store.question.Urgency = protocol.QuestionUrgencyBlocking
	w.wantRecorded(t, wakeCall(protocol.MethodQuestionAnswer, answer), "question:q-1")
}

func TestWakeDoorRefusesRestrictedReversibleAndUngranted(t *testing.T) {
	t.Parallel()
	w := wakeSetup()
	for _, m := range restricted {
		w.wantRefused(t, wakeCall(m, `{"run_id":"run-1"}`), m+" is never done in a turn your Assistant started on its own")
	}
	w.wantRefused(t, wakeCall(protocol.MethodMemoryAdd, `{}`), "memory.add has no rule for turns your Assistant starts on its own")
	for _, m := range []string{protocol.MethodRunPause, protocol.MethodRunResume, protocol.MethodWatchCreate, protocol.MethodWatchUpdate} {
		w.wantRefused(t, wakeCall(m, `{"run_id":"run-1"}`),
			"a turn your Assistant started on its own changes nothing without a card, and "+m+" has none")
	}
}

func TestWakeDoorRefusesAnotherMembersSession(t *testing.T) {
	t.Parallel()
	w := wakeSetup()
	other := wakeCall(protocol.MethodRunInject, `{"run_id":"run-1"}`)
	other.OtherMember = true
	w.wantRefused(t, other, "session run-1 is not your own")
	w.wantRefused(t, wakeCall(protocol.MethodRunKill, `{"run_id":"run-9"}`), "session run-9 is not your own")
	w.wantRefused(t, wakeCall(protocol.MethodQuestionAnswer, `{"question_id":"q-9","option_id":"yes"}`), "question q-9 is not your own")
	w.wantRefused(t, wakeCall(protocol.MethodRunInputRespond, `{"request_id":"req-1","option_id":"allow-once"}`), "the call names no session of your own")
	w.wantRefused(t, wakeCall(protocol.MethodRunInputRespond, `{"run_id":"run-1","request_id":"req-9","option_id":"allow-once"}`),
		"request req-9 is not your own")

	w.store.run.MemberID = "m2"
	w.wantRefused(t, wakeCall(protocol.MethodRunKill, `{"run_id":"run-1"}`), "session run-1 is not your own")
	w.wantRefused(t, wakeCall(protocol.MethodQuestionAnswer, answer), "session run-1 is not your own")
	w.wantRefused(t, wakeCall(protocol.MethodRunInputRespond, permissionAnswer), "session run-1 is not your own")

	w.store.run.MemberID = "m1"
	w.store.run.AdoptionNeeded = true
	w.wantRefused(t, wakeCall(protocol.MethodQuestionAnswer, answer), "session run-1 is not your own")
	w.wantRefused(t, wakeCall(protocol.MethodRunInject, `{"run_id":"run-1"}`), "session run-1 is not your own")
}

func TestWakeDoorRefusesAfterItsTurnEnds(t *testing.T) {
	t.Parallel()
	const ended = "the turn your Assistant started on its own has ended"
	w := wakeSetup()
	w.facts.state = wakeStarting
	w.wantRecorded(t, wakeCall(protocol.MethodQuestionAnswer, answer), "question:q-1")
	w.facts.state = "finished"
	w.wantRefused(t, wakeCall(protocol.MethodQuestionAnswer, answer), ended)
	w = wakeSetup()
	w.doors.WakeOn = false
	w.wantRefused(t, wakeCall(protocol.MethodRunInject, `{"run_id":"run-1"}`), ended)
}

func TestWakeDoorRefusesWhileOffHeldPausedOrRevoked(t *testing.T) {
	t.Parallel()
	inject := wakeCall(protocol.MethodRunInject, `{"run_id":"run-1"}`)
	pick := wakeCall(protocol.MethodQuestionAnswer, answer)

	w := wakeSetup()
	w.facts.off = true
	w.wantRefused(t, inject, "the Assistant is off")
	w.wantRefused(t, pick, "the Assistant is off")

	w = wakeSetup()
	w.facts.held = true
	w.wantRefused(t, inject, heldText)
	w.wantRefused(t, pick, heldText)

	w = wakeSetup()
	w.store.pause = &store.Pause{Member: "m1", PausedAt: now, Via: "phone"}
	w.wantRefused(t, inject, "paused at 2026-12-05T03:20:00Z from phone")
	w.wantRefused(t, pick, "paused at 2026-12-05T03:20:00Z from phone")

	w = wakeSetup()
	w.store.revokedIn = []domain.WorkspaceID{"ws-1"}
	w.wantRefused(t, inject, "your grant in workspace ws-1 is revoked")
	w.wantRefused(t, pick, "your grant in workspace ws-1 is revoked")

	w = wakeSetup()
	w.store.revokedIn = []domain.WorkspaceID{"ws-2"}
	w.wantRefused(t, wakeCall(protocol.MethodRunLaunch, `{"workspace_id":"ws-1","extra_workspace_ids":["ws-2"],"no_fallback":true}`),
		"your grant in workspace ws-2 is revoked")

	w = wakeSetup()
	w.store.run.Extras = []domain.RunRepo{{WorkspaceID: "ws-2"}}
	w.store.revokedIn = []domain.WorkspaceID{"ws-2"}
	w.wantRefused(t, inject, "your grant in workspace ws-2 is revoked")
	w.wantRefused(t, pick, "your grant in workspace ws-2 is revoked")

	w = wakeSetup()
	w.store.authority.Pause = &store.Pause{Member: "m1", PausedAt: now, Via: "phone"}
	w.wantRefused(t, inject, "paused at 2026-12-05T03:20:00Z from phone")
	w.wantRefused(t, pick, "paused at 2026-12-05T03:20:00Z from phone")
}

func TestWakeDoorRefusesOnReadError(t *testing.T) {
	t.Parallel()
	fault := errors.New("database is locked")
	for _, tc := range []struct {
		name   string
		method string
		params string
		break_ func(*wakeFixture)
	}{
		{"wake state", protocol.MethodRunInject, `{"run_id":"run-1"}`, func(w *wakeFixture) { w.facts.stateErr = fault }},
		{"session", protocol.MethodRunInject, `{"run_id":"run-1"}`, func(w *wakeFixture) { w.store.runErr = fault }},
		{"question", protocol.MethodQuestionAnswer, answer, func(w *wakeFixture) { w.store.questionErr = fault }},
		{"request", protocol.MethodRunInputRespond, permissionAnswer, func(w *wakeFixture) { w.facts.requestErr = fault }},
		{"off", protocol.MethodRunInject, `{"run_id":"run-1"}`, func(w *wakeFixture) { w.facts.offErr = fault }},
		{"held", protocol.MethodQuestionAnswer, answer, func(w *wakeFixture) { w.facts.heldErr = fault }},
		{"pause", protocol.MethodRunInject, `{"run_id":"run-1"}`, func(w *wakeFixture) { w.store.pauseErr = fault }},
		{"grant", protocol.MethodQuestionAnswer, answer, func(w *wakeFixture) { w.store.authErr = fault }},
		{"workspace owner", protocol.MethodRunLaunch, `{"workspace_id":"ws-1","no_fallback":true}`, func(w *wakeFixture) { w.facts.ownedErr = fault }},
	} {
		w := wakeSetup()
		tc.break_(w)
		d, err := w.decide(t, wakeCall(tc.method, tc.params))
		if !errors.Is(err, fault) {
			t.Errorf("%s: error %v, want the read fault", tc.name, err)
		}
		if d.Kind != Refuse || d.Reason != fault.Error() {
			t.Errorf("%s: got kind %d %q, want Refuse %q", tc.name, d.Kind, d.Reason, fault.Error())
		}
	}
}

func TestUnknownDoorFailsClosed(t *testing.T) {
	t.Parallel()
	w := wakeSetup()
	for _, door := range []Door{"", "slack", "Person"} {
		c := wakeCall(protocol.MethodQuestionAnswer, answer)
		c.Door = door
		w.wantRefused(t, c, "calls through door "+string(door)+" are never decided alone")
	}
}

func TestMethodWithoutRowFailsClosedFromWake(t *testing.T) {
	t.Parallel()
	w := wakeSetup()
	for _, m := range []string{protocol.MethodRunList, "run.made_up"} {
		w.wantRefused(t, wakeCall(m, `{"run_id":"run-1"}`), m+" has no rule for turns your Assistant starts on its own")
	}
}

// TestWakePickMustNameACurrentOption is R-12-3.
func TestWakePickMustNameACurrentOption(t *testing.T) {
	t.Parallel()
	w := wakeSetup()
	w.wantRefused(t, wakeCall(protocol.MethodQuestionAnswer, `{"question_id":"q-1","option_id":"maybe"}`),
		"maybe is not an option of question q-1 now")
	w.wantRefused(t, wakeCall(protocol.MethodQuestionAnswer, `{"question_id":"q-1","text":"ship it"}`),
		"an answer in words is not an option of question q-1 now")
	w.wantRefused(t, wakeCall(protocol.MethodQuestionAnswer, `{"question_id":"q-1","option_id":"yes","text":"ship it"}`),
		"an answer in words is not an option of question q-1 now")

	// q-1 offered yes and no at its first version and offers merge and wait now.
	w.store.question.Options = []store.QuestionOption{{ID: "merge", Label: "Merge"}, {ID: "wait", Label: "Wait"}}
	w.wantRefused(t, wakeCall(protocol.MethodQuestionAnswer, answer), "yes is not an option of question q-1 now")
	w.wantRecorded(t, wakeCall(protocol.MethodQuestionAnswer, `{"question_id":"q-1","option_id":"merge"}`), "question:q-1")

	w.wantRefused(t, wakeCall(protocol.MethodRunInputRespond, `{"run_id":"run-1","request_id":"q-1","option_id":"merge"}`),
		"merge is not an option of question q-1 now")
	w.facts.requests["req-2"] = &InputRequest{Kind: "question", State: protocol.QuestionOpen, Options: []InputOption{{ID: "a"}}}
	w.wantRefused(t, wakeCall(protocol.MethodRunInputRespond, `{"run_id":"run-1","request_id":"req-2","option_id":"a"}`),
		"a is not an option of request req-2 now")
	w.wantRefused(t, wakeCall(protocol.MethodRunInputRespond, `{"run_id":"run-1","request_id":"req-1","option_id":"allow-sometimes"}`),
		"allow-sometimes is not an option of permission request req-1 now")
}

// TestWakePickSetsNoStandingChoice: an answer that would also set a
// standing choice is refused, never recorded.
func TestWakePickSetsNoStandingChoice(t *testing.T) {
	t.Parallel()
	const refusal = "a choice that lasts is made only by a person"
	w := wakeSetup()
	w.wantRefused(t, wakeCall(protocol.MethodRunInputRespond,
		`{"run_id":"run-1","request_id":"req-1","option_id":"allow-once","always":"session"}`), refusal)
	w.wantRefused(t, wakeCall(protocol.MethodRunInputRespond,
		`{"run_id":"run-1","request_id":"req-1","option_id":"allow-once","values":{"remember":true}}`), refusal)
	w.wantRefused(t, wakeCall(protocol.MethodRunInputRespond,
		`{"run_id":"run-1","request_id":"req-1","option_id":"allow-always"}`), refusal)
	w.wantRefused(t, wakeCall(protocol.MethodRunInputRespond,
		`{"run_id":"run-1","request_id":"req-1","option_id":"reject-always"}`), refusal)
	w.wantRecorded(t, wakeCall(protocol.MethodRunInputRespond, permissionAnswer), "permission:run-1:req-1")
}

// TestWakeDoorRefusesATargetItCannotTellIsOwn: a call that names no
// session, no workspace, or a watch, whose owner the door does not read.
func TestWakeDoorRefusesATargetItCannotTellIsOwn(t *testing.T) {
	t.Parallel()
	w := wakeSetup()
	for _, m := range []string{protocol.MethodRunInject, protocol.MethodRunKill, protocol.MethodRunPRMerge, protocol.MethodRunRoomPost} {
		w.wantRefused(t, wakeCall(m, `{}`), "the call names no session of your own")
		w.wantRefused(t, wakeCall(m, `{"run_id":""}`), "the call names no session of your own")
	}
	w.wantRefused(t, wakeCall(protocol.MethodRunRoomPost, `{"workspace_id":"ws-1"}`), "the call names no session of your own")
	w.wantRefused(t, wakeCall(protocol.MethodRunLaunch, `{}`), "the call names no workspace of your own")
	w.wantRefused(t, wakeCall(protocol.MethodWatchDelete, `{"watch_id":"w-9"}`), "watch w-9 is not your own")
}

func (w *wakeFixture) wantParked(t *testing.T, c DoorCall) {
	t.Helper()
	d, err := w.decide(t, c)
	if err != nil || d.Kind != Park {
		t.Fatalf("%s: got kind %d %q %v, want Park", c.Method, d.Kind, d.Reason, err)
	}
}

func TestWakeLaunchStaysInOwnWorkspacesAndAccount(t *testing.T) {
	t.Parallel()
	w := wakeSetup()
	launch := func(params string) DoorCall { return wakeCall(protocol.MethodRunLaunch, params) }
	w.wantParked(t, launch(`{"workspace_id":"ws-1","extra_workspace_ids":["ws-2"],"no_fallback":true}`))
	w.wantParked(t, launch(`{"workspace_id":"ws-1","account_member_id":"m1","fallback_account_member_ids":["m1"]}`))

	w.facts.owned = []domain.WorkspaceID{"ws-1"}
	w.wantRefused(t, launch(`{"workspace_id":"ws-2","no_fallback":true}`), "workspace ws-2 is not your own")
	w.wantRefused(t, launch(`{"workspace_id":"ws-1","extra_workspace_ids":["ws-2"],"no_fallback":true}`), "workspace ws-2 is not your own")

	const account = "the launch may move to an account that is not your own"
	w.wantRefused(t, launch(`{"workspace_id":"ws-1","account_member_id":"m2","no_fallback":true}`), account)
	w.wantRefused(t, launch(`{"workspace_id":"ws-1","fallback_account_member_ids":["m1","m2"]}`), account)
	w.wantRefused(t, launch(`{"workspace_id":"ws-1","fallback_account_member_ids":["m2"],"no_fallback":true}`), account)
	w.wantRefused(t, launch(`{"workspace_id":"ws-1"}`), account)
}

func TestWakeDoorRefusesAMissingWorkspace(t *testing.T) {
	t.Parallel()
	w := wakeSetup()
	w.store.goneIn = []domain.WorkspaceID{"ws-2"}
	w.wantRefused(t, wakeCall(protocol.MethodRunLaunch, `{"workspace_id":"ws-1","extra_workspace_ids":["ws-2"],"no_fallback":true}`),
		"workspace ws-2 not found")
	w.store.run.Extras = []domain.RunRepo{{WorkspaceID: "ws-2"}}
	w.wantRefused(t, wakeCall(protocol.MethodQuestionAnswer, answer), "workspace ws-2 not found")
}

func TestWakeWatchDeleteNeedsOwnWatchOnOwnSession(t *testing.T) {
	t.Parallel()
	del := wakeCall(protocol.MethodWatchDelete, `{"watch_id":"w-1"}`)
	w := wakeSetup()
	w.wantParked(t, del)
	w.facts.watches["w-1"].MemberID = "m2"
	w.wantRefused(t, del, "watch w-1 is not your own")
	w = wakeSetup()
	w.facts.watches["w-1"].OwnerRunID = "run-1"
	w.wantRefused(t, del, "watch w-1 is not your own")
	w = wakeSetup()
	w.facts.watches["w-1"].RunID = ""
	w.wantRefused(t, del, "watch w-1 is not your own")
	w = wakeSetup()
	w.store.run.MemberID = "m2"
	w.wantRefused(t, del, "session run-1 is not your own")
}

func TestWakeRoomPostNamesItsSessionsWorkspace(t *testing.T) {
	t.Parallel()
	w := wakeSetup()
	const wrong = "the call does not name session run-1's workspace"
	w.wantParked(t, wakeCall(protocol.MethodRunRoomPost, `{"run_id":"run-1","workspace_id":"ws-1"}`))
	w.wantRefused(t, wakeCall(protocol.MethodRunRoomPost, `{"run_id":"run-1","workspace_id":"ws-2"}`), wrong)
	w.wantRefused(t, wakeCall(protocol.MethodRunRoomPost, `{"run_id":"run-1"}`), wrong)
}

func TestWakeMergeNamesItsSessionsPullRequest(t *testing.T) {
	t.Parallel()
	w := wakeSetup()
	w.wantParked(t, wakeCall(protocol.MethodRunPRMerge, `{"run_id":"run-1"}`))
	w.wantParked(t, wakeCall(protocol.MethodRunPRMerge, `{"run_id":"run-1","repository":"team/app","number":7}`))
	w.wantRefused(t, wakeCall(protocol.MethodRunPRMerge, `{"run_id":"run-1","repository":"team/other","number":8}`),
		"the call does not name a pull request of session run-1")
	w.wantRefused(t, wakeCall(protocol.MethodRunPRMerge, `{"run_id":"run-1","repository":"team/app","number":8}`),
		"the call does not name a pull request of session run-1")
	fault := errors.New("database is locked")
	w.facts.prsErr = fault
	if d, err := w.decide(t, wakeCall(protocol.MethodRunPRMerge, `{"run_id":"run-1","repository":"team/app","number":7}`)); !errors.Is(err, fault) || d.Kind != Refuse {
		t.Fatalf("merge on a read fault: got %d %q %v, want Refuse", d.Kind, d.Reason, err)
	}
}
