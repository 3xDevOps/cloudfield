package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// testReview is a confirmed method only accessTiers lists, for the tests.
const testReview = "test.review"

// fixedReply answers every call with its result or error.
type fixedReply struct {
	result json.RawMessage
	err    *protocol.Error
}

func (f fixedReply) Call(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
	return f.result, f.err
}

// callOnCard runs method through the member's action caller, answered by
// reply, as the approved card id's call, and returns id.
func callOnCard(t *testing.T, w *cardWorld, id, method string, reply fixedReply) string {
	t.Helper()
	m := w.m()
	c := protocol.AssistantConfirmation{ID: id, Method: method, Params: json.RawMessage(`{"n":"` + id + `"}`),
		State: protocol.AssistantCardRunning, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	row, err := cardRow(w.member, c, Door(protocol.AssistantDoorDashboard))
	if err != nil {
		t.Fatal(err)
	}
	if err = w.db.AddAssistantCard(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	a := newAction(c)
	a.ConfirmationID = c.ID
	m.actions.hold(m.conversation(), a, c.Params, time.Now(), nil, "")
	_, _ = actionCaller{Caller: reply, s: w.svc, m: m}.Call(t.Context(), method, c.Params)
	return id
}

// TestAnAccessMethodsErrorIsScreenedBeforeItIsStored: what an access
// method of either tier fails with, as an error or as its result's listed
// error field, passes the screen before its card, its action record and
// the conversation's notice hold it.
func TestAnAccessMethodsErrorIsScreenedBeforeItIsStored(t *testing.T) {
	t.Cleanup(tools.AccessMethodForTest(testReview, true, secretscreen.Shape{Fields: []string{"state", "error"}}))
	t.Cleanup(tools.AccessMethodForTest(testRead, false, secretscreen.Shape{Fields: []string{"title", "error"}}))
	const leaked = "sampleXYZ"
	w := newCardWorld(t)
	var ids []string
	for i, reply := range []fixedReply{
		{err: &protocol.Error{Code: protocol.CodeInternal, Message: "load the settings: password=" + leaked}},
		{result: json.RawMessage(`{"error":"read the config: api_token=` + leaked + `"}`)},
	} {
		for _, method := range []string{testReview, testRead} {
			ids = append(ids, callOnCard(t, w, fmt.Sprintf("card-%s-%d", method, i), method, reply))
		}
	}
	for _, id := range ids {
		row := w.settled(id)
		if row.State != protocol.AssistantCardFailed || strings.Contains(row.Error+row.Result, leaked) || !strings.Contains(row.Error, "[secret]") {
			t.Errorf("card %s = %s, error %q, result %s; want failed with the error screened", id, row.State, row.Error, row.Result)
		}
	}
	log, err := os.ReadFile(w.svc.logPath(w.member))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(log), leaked) || strings.Count(string(log), "[secret]") < len(ids) {
		t.Errorf("conversation log = %s, want every recorded error screened", log)
	}
}

// TestOnlyWhatTheScreenPassesIsStored: of an access method's reply, of
// either tier, its card, its action record and the conversation's notice
// hold only what the method's Shape lists: no unlisted error field, no
// unlisted session, and nothing of a reply the screen refuses.
func TestOnlyWhatTheScreenPassesIsStored(t *testing.T) {
	t.Cleanup(tools.AccessMethodForTest(testReview, true, secretscreen.Shape{Fields: []string{"state"}}))
	t.Cleanup(tools.AccessMethodForTest(testRead, false, secretscreen.Shape{Fields: []string{"title"}}))
	t.Cleanup(tools.AccessMethodForTest(testRefused, true, secretscreen.Shape{}))
	const unlisted = "Unlisted7q"
	run := `"run":{"id":"run-` + unlisted + `","workspace_id":"ws-` + unlisted + `"}`
	w := newCardWorld(t)
	want := map[string]string{}
	for i, reply := range []string{`{"state":"ok","title":"t","error":"failed ` + unlisted + `",` + run + `}`, `{"state":"ok","title":"t",` + run + `}`} {
		for _, method := range []string{testReview, testRead, testRefused} {
			state := protocol.AssistantCardSucceeded
			if method == testRefused {
				state = protocol.AssistantCardFailed
			}
			want[callOnCard(t, w, fmt.Sprintf("card-%s-%d", method, i), method, fixedReply{result: json.RawMessage(reply)})] = state
		}
	}
	for id, state := range want {
		row := w.settled(id)
		if row.State != state || strings.Contains(row.Error+row.Result, unlisted) {
			t.Errorf("card %s = %s, error %q, result %s; want %s with nothing unlisted", id, row.State, row.Error, row.Result, state)
		}
	}
	log, err := os.ReadFile(w.svc.logPath(w.member))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(log), unlisted) {
		t.Errorf("conversation log = %s, want nothing unlisted", log)
	}
}

// TestAnAccessErrorWithABeginLineIsRecordedAsRefused: an access method's
// error holding a BEGIN line is recorded as the screen's refusal alone, in
// its card, action record and the conversation's notice.
func TestAnAccessErrorWithABeginLineIsRecordedAsRefused(t *testing.T) {
	t.Cleanup(tools.AccessMethodForTest(testReview, true, secretscreen.Shape{Fields: []string{"state"}}))
	t.Cleanup(tools.AccessMethodForTest(testRead, false, secretscreen.Shape{Fields: []string{"title"}}))
	reply := fixedReply{err: &protocol.Error{Code: protocol.CodeInternal, Message: "Qp4before -----BEGIN TESTONLY KEY-----\nQp4body"}}
	w := newCardWorld(t)
	for _, method := range []string{testReview, testRead} {
		row := w.settled(callOnCard(t, w, "card-"+method, method, reply))
		if row.State != protocol.AssistantCardFailed || strings.Contains(row.Error+row.Result, "Qp4") || !strings.Contains(row.Error, "credential file: not read") {
			t.Errorf("card %s = %s, error %q, result %s; want failed with the refusal alone", row.ID, row.State, row.Error, row.Result)
		}
	}
	log, err := os.ReadFile(w.svc.logPath(w.member))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(log), "Qp4") {
		t.Errorf("conversation log = %s, want no text of the error", log)
	}
}

// testRefused is a confirmed method only accessTiers lists, whose Shape
// lists no fields, for the tests.
const testRefused = "test.refused"

// TestApprovedCardOfAnAccessMethodFailsWhileAccessIsOff: a card of a
// method behind assistant-access, approved and left for a restart, fails
// at the restart while the option is off, and its call never runs.
func TestApprovedCardOfAnAccessMethodFailsWhileAccessIsOff(t *testing.T) {
	t.Cleanup(tools.AccessMethodForTest(testReview, true, secretscreen.Shape{Fields: []string{"state"}}))
	w := newCardWorld(t)
	kill := w.leaveCard()
	row, err := w.db.AssistantCard(t.Context(), w.member, kill.ID)
	if err != nil {
		t.Fatal(err)
	}
	var c protocol.AssistantConfirmation
	if err = json.Unmarshal([]byte(row.Card), &c); err != nil {
		t.Fatal(err)
	}
	c.ID, c.Method = "card-review", testReview
	card, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	review := *row
	review.ID, review.Method, review.Card, review.State = c.ID, testReview, string(card), protocol.AssistantCardApproved
	if err = w.db.AddAssistantCard(t.Context(), &review); err != nil {
		t.Fatal(err)
	}
	w.restart()
	got := w.settled(review.ID)
	if got.State != protocol.AssistantCardFailed || !strings.Contains(got.Error, "method not found: "+testReview) {
		t.Fatalf("approved %s card after a restart with access off = %s %q, want failed: method not found", testReview, got.State, got.Error)
	}
	w.caller.mu.Lock()
	defer w.caller.mu.Unlock()
	for call := range w.caller.runs {
		if strings.HasPrefix(call, testReview+" ") {
			t.Fatalf("%s ran: %s", testReview, call)
		}
	}
}
