package grant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type fakeWakes struct {
	running  bool
	stopped  string
	requests map[string]*PendingRequest
	err      error
}

func (f *fakeWakes) WakeRunning(context.Context, domain.MemberID, string) (bool, error) {
	return f.running, f.err
}

func (f *fakeWakes) AssistantStopped(context.Context, domain.MemberID) (string, error) {
	return f.stopped, f.err
}

func (f *fakeWakes) PendingRequest(_ context.Context, run domain.RunID, request string) (*PendingRequest, error) {
	if f.err != nil {
		return nil, f.err
	}
	r, ok := f.requests[string(run)+"/"+request]
	if !ok {
		return nil, store.ErrNotFound
	}
	return r, nil
}

// everyGrant holds every capability, so nothing but the door stops a call.
func everyGrant() *fakeStore {
	f := covered()
	f.engaged = true
	f.authority.Grant.Capabilities = append(store.DefaultCeiling(), store.CapAnswerQuestions, store.CapActLaunch)
	f.authority.Ceiling.Capabilities = f.authority.Grant.Capabilities
	return f
}

func wakeDoor(f *fakeStore) (*WakeDoor, *fakeWakes) {
	w := &fakeWakes{running: true, requests: map[string]*PendingRequest{
		"run-1/req-1": {Open: true, Kind: RequestPermission, Options: []string{"allow_once", "reject_once"}},
	}}
	return &WakeDoor{Store: f, Wakes: w, On: true, Now: func() time.Time { return now }}, w
}

func wakeCall(method, params string) WakeCall {
	return WakeCall{Door: DoorWake, Wake: "wb-1", Member: "m1", Method: method, Params: json.RawMessage(params)}
}

const permission = `{"run_id":"run-1","request_id":"req-1","option_id":"allow_once"}`

func decideWake(t *testing.T, d *WakeDoor, c WakeCall) Decision {
	t.Helper()
	got, _ := d.Decide(context.Background(), c)
	return got
}

// wakeMethods are every method a decision knows, and two reads.
func wakeMethods() []string {
	var out []string
	for m := range capabilities {
		out = append(out, m)
	}
	out = append(out, restricted...)
	out = append(out, ungranted...)
	out = append(out, protocol.MethodRunGet, protocol.MethodRunList)
	slices.Sort(out)
	return slices.Compact(out)
}

func paramsFor(method string) string {
	switch method {
	case protocol.MethodQuestionAnswer:
		return answer
	case protocol.MethodRunInputRespond:
		return permission
	case protocol.MethodRunLaunch, protocol.MethodTemplateLaunch:
		return `{"workspace_id":"ws-1"}`
	}
	return `{"run_id":"run-1"}`
}

func TestWakeCallNeverPassesInReleaseW(t *testing.T) {
	t.Parallel()
	for _, m := range wakeMethods() {
		d, _ := wakeDoor(everyGrant())
		got := decideWake(t, d, wakeCall(m, paramsFor(m)))
		if got.Kind != Recorded && got.Kind != Park && got.Kind != Refuse {
			t.Errorf("%s from a wake = %v (%s); want recorded, park or refuse", m, got.Kind, got.Reason)
		}
		answers := m == protocol.MethodQuestionAnswer || m == protocol.MethodRunInputRespond
		if (got.Kind == Recorded) != answers {
			t.Errorf("%s from a wake = %v; only an answer is recorded", m, got.Kind)
		}
	}
}

func TestWakeAnswerOnOwnOpenItemIsRecorded(t *testing.T) {
	t.Parallel()
	d, _ := wakeDoor(covered())
	got := decideWake(t, d, wakeCall(protocol.MethodQuestionAnswer, answer))
	if got.Kind != Recorded || got.NeedKey != domain.QuestionNeed("q-1") {
		t.Fatalf("question answer = %+v; want recorded on question:q-1", got)
	}
	got = decideWake(t, d, wakeCall(protocol.MethodRunInputRespond, permission))
	if got.Kind != Recorded || got.NeedKey != domain.InputNeed("run-1", "req-1") {
		t.Fatalf("permission answer = %+v; want recorded on input:run-1:req-1", got)
	}
}

func TestPersonOnlyQuestionAnswerIsRecordedNeverPassed(t *testing.T) {
	t.Parallel()
	f := everyGrant()
	f.question.InPerson = true
	d, _ := wakeDoor(f)
	if got := decideWake(t, d, wakeCall(protocol.MethodQuestionAnswer, answer)); got.Kind != Recorded {
		t.Fatalf("an answer to a question for a person = %+v; want recorded, never a pass", got)
	}
}

func TestWakePickNeedsNoGrantAtTheDoor(t *testing.T) {
	t.Parallel()
	f := covered()
	f.authority = &store.Authority{}
	d, _ := wakeDoor(f)
	if got := decideWake(t, d, wakeCall(protocol.MethodQuestionAnswer, answer)); got.Kind != Recorded {
		t.Fatalf("a wake's answer with no grant = %+v; want recorded", got)
	}
}

func TestWakeDoorRefusesRestrictedReversibleAndUngranted(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		protocol.MethodEnvSave:           "env.save is never done from a wake turn",
		protocol.MethodTemplateLaunch:    "template.launch is never done from a wake turn",
		protocol.MethodAssistantRemember: "assistant.remember is never done from a wake turn",
		protocol.MethodMemoryAdd:         "memory.add has no rule for wake turns",
		protocol.MethodRunGet:            "run.get has no rule for wake turns",
		protocol.MethodRunPause:          "a wake turn changes nothing without a card, and run.pause has none",
		protocol.MethodRunResume:         "a wake turn changes nothing without a card, and run.resume has none",
		protocol.MethodWatchCreate:       "a wake turn changes nothing without a card, and watch.create has none",
		protocol.MethodWatchUpdate:       "a wake turn changes nothing without a card, and watch.update has none",
	}
	for m, want := range cases {
		d, _ := wakeDoor(everyGrant())
		if got := decideWake(t, d, wakeCall(m, paramsFor(m))); got.Kind != Refuse || got.Reason != want {
			t.Errorf("%s = %+v; want refuse %q", m, got, want)
		}
	}
}

func TestWakeDoorParksWhatACardCouldPass(t *testing.T) {
	t.Parallel()
	for _, m := range []string{protocol.MethodRunInject, protocol.MethodRunRoomPost, protocol.MethodRunLaunch, protocol.MethodRunRelaunch,
		protocol.MethodRunModeSwitch, protocol.MethodRunKill, protocol.MethodRunClose, protocol.MethodRunArchive, protocol.MethodRunPRCreate,
		protocol.MethodRunPRMerge, protocol.MethodWatchDelete} {
		d, _ := wakeDoor(everyGrant())
		if got := decideWake(t, d, wakeCall(m, paramsFor(m))); got.Kind != Park {
			t.Errorf("%s on an own session = %+v; want park", m, got)
		}
	}
}

func TestWakeDoorRefusesAnotherMembersSession(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*fakeStore){
		"another member's":      func(f *fakeStore) { f.run.MemberID = "m2" },
		"received, not adopted": func(f *fakeStore) { f.run.AdoptionNeeded = true },
	} {
		for _, c := range []WakeCall{
			wakeCall(protocol.MethodRunKill, `{"run_id":"run-1"}`),
			wakeCall(protocol.MethodQuestionAnswer, answer),
			wakeCall(protocol.MethodRunInputRespond, permission),
		} {
			f := everyGrant()
			change(f)
			d, _ := wakeDoor(f)
			if got := decideWake(t, d, c); got.Kind != Refuse || got.Reason != "session run-1 is not your own" {
				t.Errorf("%s %s = %+v; want refused as not your own", name, c.Method, got)
			}
		}
	}
	d, _ := wakeDoor(everyGrant())
	if got := decideWake(t, d, wakeCall(protocol.MethodRunKill, `{"run_id":"run-9"}`)); got.Kind != Refuse || got.Reason != "session run-9 is not your own" {
		t.Errorf("an unknown session = %+v; want refused", got)
	}
	if got := decideWake(t, d, wakeCall(protocol.MethodQuestionAnswer, `{"question_id":"q-9","option_id":"yes"}`)); got.Kind != Refuse {
		t.Errorf("an unknown question = %+v; want refused", got)
	}
}

func TestWakeDoorRefusesWhileOffHeldPausedOrRevoked(t *testing.T) {
	t.Parallel()
	off := func(d *WakeDoor, _ *fakeWakes, _ *fakeStore) { d.On = false }
	ended := func(_ *WakeDoor, w *fakeWakes, _ *fakeStore) { w.running = false }
	stopped := func(_ *WakeDoor, w *fakeWakes, _ *fakeStore) { w.stopped = "the Assistant is off" }
	paused := func(_ *WakeDoor, _ *fakeWakes, f *fakeStore) { f.pause = &store.Pause{PausedAt: now, Via: "phone"} }
	revoked := func(_ *WakeDoor, _ *fakeWakes, f *fakeStore) { f.revokedIn = []domain.WorkspaceID{"ws-1"} }
	cases := []struct {
		name   string
		change func(*WakeDoor, *fakeWakes, *fakeStore)
		want   string
	}{
		{"wake option off", off, "the wake turn that asked for it has ended"},
		{"wake ended", ended, "the wake turn that asked for it has ended"},
		{"Assistant off", stopped, "the Assistant is off"},
		{"paused", paused, "paused at 2026-12-05T03:20:00Z from phone"},
		{"revoked", revoked, "your grant in workspace ws-1 is revoked"},
	}
	for _, c := range cases {
		for _, call := range []WakeCall{wakeCall(protocol.MethodQuestionAnswer, answer), wakeCall(protocol.MethodRunKill, `{"run_id":"run-1"}`)} {
			f := everyGrant()
			d, w := wakeDoor(f)
			c.change(d, w, f)
			if got := decideWake(t, d, call); got.Kind != Refuse || got.Reason != c.want {
				t.Errorf("%s, %s = %+v; want refuse %q", c.name, call.Method, got, c.want)
			}
		}
	}
}

func TestWakeDoorRefusesOnReadError(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*fakeWakes, *fakeStore){
		"wake state": func(w *fakeWakes, _ *fakeStore) { w.err = errors.New("wake table locked") },
		"grant":      func(_ *fakeWakes, f *fakeStore) { f.authErr = errors.New("grant table locked") },
	} {
		f := everyGrant()
		d, w := wakeDoor(f)
		change(w, f)
		got, err := d.Decide(context.Background(), wakeCall(protocol.MethodQuestionAnswer, answer))
		if got.Kind != Refuse || err == nil || !strings.Contains(got.Reason, "locked") {
			t.Errorf("%s read failing = %+v, %v; want refuse with the read error", name, got, err)
		}
	}
}

func TestUnknownDoorFailsClosed(t *testing.T) {
	t.Parallel()
	for _, door := range []Door{"", "robot", DoorPerson, DoorConnector} {
		d, _ := wakeDoor(everyGrant())
		c := wakeCall(protocol.MethodQuestionAnswer, answer)
		c.Door = door
		if got := decideWake(t, d, c); got.Kind != Refuse || got.Reason != "calls through door "+string(door)+" are never decided alone" {
			t.Errorf("door %q = %+v; want refused", door, got)
		}
	}
}

func TestMethodWithoutRowFailsClosedFromWake(t *testing.T) {
	t.Parallel()
	for _, m := range []string{"run.made_up", protocol.MethodRunDelete, ""} {
		d, _ := wakeDoor(everyGrant())
		if got := decideWake(t, d, wakeCall(m, `{"run_id":"run-1"}`)); got.Kind != Refuse || got.Reason != m+" has no rule for wake turns" {
			t.Errorf("%q = %+v; want refused with no rule", m, got)
		}
	}
}

func TestWakePickMustNameACurrentOption(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, method, params, want string
	}{
		{"unknown option", protocol.MethodQuestionAnswer, `{"question_id":"q-1","option_id":"maybe"}`, "maybe is not an option of question:q-1 now"},
		{"option only in an earlier version", protocol.MethodQuestionAnswer, `{"question_id":"q-1","option_id":"v1-only"}`, "v1-only is not an option of question:q-1 now"},
		{"answer in words", protocol.MethodQuestionAnswer, `{"question_id":"q-1","text":"yes"}`, "an answer with no option is not an option of question:q-1 now"},
		{"question option through run.input.respond", protocol.MethodRunInputRespond, `{"run_id":"run-1","request_id":"q-1","option_id":"yes"}`,
			"yes is not an option of permission:run-1:q-1 now"},
		{"unknown permission option", protocol.MethodRunInputRespond, `{"run_id":"run-1","request_id":"req-1","option_id":"allow_always"}`,
			"allow_always is not an option of permission:run-1:req-1 now"},
		{"form answer", protocol.MethodRunInputRespond, `{"run_id":"run-1","request_id":"form-1","values":{"x":1}}`,
			"an answer with no option is not an option of permission:run-1:form-1 now"},
	}
	for _, c := range cases {
		d, w := wakeDoor(covered())
		w.requests["run-1/form-1"] = &PendingRequest{Open: true, Kind: "form"}
		if got := decideWake(t, d, wakeCall(c.method, c.params)); got.Kind != Refuse || got.Reason != c.want {
			t.Errorf("%s = %+v; want refuse %q", c.name, got, c.want)
		}
	}
	d, _ := wakeDoor(covered())
	if got := decideWake(t, d, wakeCall(protocol.MethodQuestionAnswer, `{"question_id":"q-1","option_id":"no"}`)); got.Kind != Recorded {
		t.Fatalf("a current option = %+v; want recorded", got)
	}
}

func TestWakeAnswerOnAClosedItemIsRefused(t *testing.T) {
	t.Parallel()
	f := covered()
	f.question.State = protocol.QuestionDefaulted
	d, w := wakeDoor(f)
	if got := decideWake(t, d, wakeCall(protocol.MethodQuestionAnswer, answer)); got.Kind != Refuse || got.Reason != "question:q-1 is defaulted; nothing to prepare" {
		t.Fatalf("an answer to a defaulted question = %+v", got)
	}
	w.requests["run-1/req-1"].Open, w.requests["run-1/req-1"].State = false, "answered"
	if got := decideWake(t, d, wakeCall(protocol.MethodRunInputRespond, permission)); got.Kind != Refuse || got.Reason != "permission:run-1:req-1 is answered; nothing to prepare" {
		t.Fatalf("an answer to an answered request = %+v", got)
	}
}
