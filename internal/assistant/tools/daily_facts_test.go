package tools

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

// dailyCase is one method's card for TestDailyMethodsHaveTheirOwnCard:
// the card a call with params gets over caller, which answers the server's
// reads. Each method's own test file adds its row from init.
type dailyCase struct {
	params any
	caller Caller
	want   protocol.DailyCard
}

var dailyCases = map[string]dailyCase{}

// TestDailyMethodsHaveTheirOwnCard: every method behind assistant-actions
// gets the card its case names, within the limits, with its facts, with
// no line that repeats its label, and never with the assistant's reason
// in it.
func TestDailyMethodsHaveTheirOwnCard(t *testing.T) {
	for method := range dailyMethods {
		tc, ok := dailyCases[method]
		if !ok {
			t.Errorf("%s has no row in dailyCases", method)
			continue
		}
		params, err := json.Marshal(tc.params)
		if err != nil {
			t.Fatal(err)
		}
		s := &Server{Caller: tc.caller, Member: "m1", Access: true, Actions: true}
		c := protocol.AssistantConfirmation{Method: method, Params: params, Reason: "reason-the-assistant-wrote"}
		if rpcErr := s.Summarize(t.Context(), &c); rpcErr != nil {
			t.Errorf("%s: %v", method, rpcErr)
			continue
		}
		if c.Daily == nil || !reflect.DeepEqual(*c.Daily, tc.want) {
			t.Errorf("%s card = %+v, want %+v", method, c.Daily, tc.want)
			continue
		}
		if rpcErr := protocol.ValidateDailyCard(method, c.Daily); rpcErr != nil {
			t.Errorf("%s: %v", method, rpcErr)
		}
		for _, l := range c.Daily.Lines {
			if strings.HasPrefix(strings.ToLower(l.Value), strings.ToLower(l.Label)) {
				t.Errorf("%s line %q repeats its label: %q", method, l.Label, l.Value)
			}
		}
		raw, _ := json.Marshal(c.Daily)
		if strings.Contains(string(raw), c.Reason) {
			t.Errorf("%s card holds the assistant's reason: %s", method, raw)
		}
	}
}

// TestEveryDailyMethodDeclaresItsFacts: each method behind
// assistant-actions has a summary that writes its card and a fact reader.
func TestEveryDailyMethodDeclaresItsFacts(t *testing.T) {
	for method := range dailyMethods {
		if _, ok := actSummaries[method]; !ok {
			t.Errorf("%s has no summary", method)
		}
		if _, ok := dailyFacts[method]; !ok {
			t.Errorf("%s declares no facts", method)
		}
	}
}

// factsWorld is a test method whose one fact is head.
type factsWorld struct {
	head string
	err  error
}

func (w *factsWorld) read(context.Context) ([]protocol.DailyFact, error) {
	if w.err != nil {
		return nil, w.err
	}
	return []protocol.DailyFact{{Name: "head", Label: "Head commit", Value: w.head}}, nil
}

func TestRecheckNamesTheChangedFact(t *testing.T) {
	w := &factsWorld{head: "abc123"}
	t.Cleanup(DailyMethodForTest(testDaily, secretscreen.Shape{}, w.read))
	s := &Server{Caller: &fakeCaller{}, Member: "m1", Access: true, Actions: true}
	c := protocol.AssistantConfirmation{Method: testDaily, Params: json.RawMessage(`{"run_id":"run-1"}`)}
	if rpcErr := s.Summarize(t.Context(), &c); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if rpcErr := s.Recheck(t.Context(), c); rpcErr != nil {
		t.Fatalf("nothing changed, Recheck = %v", rpcErr)
	}
	w.head = "def456"
	rpcErr := s.Recheck(t.Context(), c)
	want := "Nothing was run: Head commit changed after the card was made. It was abc123; it is now def456."
	if rpcErr == nil || rpcErr.Code != protocol.CodeConflict || rpcErr.Message != want {
		t.Fatalf("Recheck after the head moved = %v, want %q", rpcErr, want)
	}
	w.err = errors.New("session run-1 not found")
	rpcErr = s.Recheck(t.Context(), c)
	want = "Nothing was run: Head commit could not be read again: session run-1 not found"
	if rpcErr == nil || rpcErr.Message != want {
		t.Fatalf("Recheck with the read failing = %v, want %q", rpcErr, want)
	}
}

// TestRecheckNamesAChangedDigestFactWithoutItsValues: a fact whose value
// is a digest, alone or with a count, is named and its values are not.
func TestRecheckNamesAChangedDigestFactWithoutItsValues(t *testing.T) {
	for _, value := range []func(string) string{
		func(text string) string { return cardDigest(text) },
		func(text string) string { return "2 (" + cardDigest(text) + ")" },
	} {
		w := &factsWorld{head: value("DB_PASSWORD=\"one\"\n")}
		restore := DailyMethodForTest(testDaily, secretscreen.Shape{}, w.read)
		s := &Server{Caller: &fakeCaller{}, Member: "m1", Access: true, Actions: true}
		c := protocol.AssistantConfirmation{Method: testDaily, Params: json.RawMessage(`{"run_id":"run-1"}`)}
		if rpcErr := s.Summarize(t.Context(), &c); rpcErr != nil {
			t.Fatal(rpcErr)
		}
		w.head = value("DB_PASSWORD=\"two\"\n")
		rpcErr := s.Recheck(t.Context(), c)
		if want := "Nothing was run: Head commit changed after the card was made."; rpcErr == nil || rpcErr.Message != want || !FactChanged(rpcErr) {
			t.Errorf("Recheck of a changed digest fact = %v, want %q", rpcErr, want)
		}
		restore()
	}
	if got := FactChangedMessage("Template version", "v7", "v8"); got != "Nothing was run: Template version changed after the card was made. It was v7; it is now v8." {
		t.Errorf("FactChangedMessage of plain values = %q", got)
	}
}

// TestDailyCardRefusesATokenInAURLPath: a URL whose path carries a
// token-shaped segment is refused on a card; an issue or pull request link
// is shown.
func TestDailyCardRefusesATokenInAURLPath(t *testing.T) {
	w := &factsWorld{head: "abc123"}
	t.Cleanup(DailyMethodForTest(testDaily, secretscreen.Shape{}, w.read))
	s := &Server{Caller: &fakeCaller{}, Member: "m1", Access: true, Actions: true}
	for note, refused := range map[string]bool{
		"https://api.telegram.org/bot123456789:" + strings.Repeat("aB3", 12) + "/sendMessage": true,
		"https://linear.app/acme/issue/ENG-123/fix-the-login-bug":                             false,
		"https://github.com/cloudfield-ai/cloudfield/pull/2750":                               false,
	} {
		c := protocol.AssistantConfirmation{Method: testDaily, Params: json.RawMessage(`{"note":"` + note + `"}`)}
		rpcErr := s.Summarize(t.Context(), &c)
		if refused && !reflect.DeepEqual(rpcErr, cardCannotShow(testDaily)) || !refused && rpcErr != nil {
			t.Errorf("card showing %s = %v, want refused %v", note, rpcErr, refused)
		}
	}
}

// TestDailyCardIsBuiltOnlyFromParamsAndServerReads: the same params over
// the same reads make the same card, whatever the assistant's reason, and
// a card over a limit is refused, not cut.
func TestDailyCardIsBuiltOnlyFromParamsAndServerReads(t *testing.T) {
	w := &factsWorld{head: "abc123"}
	t.Cleanup(DailyMethodForTest(testDaily, secretscreen.Shape{}, w.read))
	s := &Server{Caller: &fakeCaller{}, Member: "m1", Access: true, Actions: true}
	card := func(reason, params string) (*protocol.DailyCard, *protocol.Error) {
		c := protocol.AssistantConfirmation{Method: testDaily, Params: json.RawMessage(params), Reason: reason}
		rpcErr := s.Summarize(t.Context(), &c)
		return c.Daily, rpcErr
	}
	a, errA := card("one reason", `{"run_id":"run-1"}`)
	b, errB := card("another", `{"run_id":"run-1"}`)
	if errA != nil || errB != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("cards of one call = %+v (%v) and %+v (%v), want equal", a, errA, b, errB)
	}
	long := `{"note":"` + strings.Repeat("x", protocol.DailyLineMaxRunes) + `"}`
	if c, rpcErr := card("", long); rpcErr == nil || rpcErr.Code != protocol.CodeInvalidParams || !strings.Contains(rpcErr.Message, "at most 1000 characters") {
		t.Fatalf("a card over a limit = %+v, %v; want refused naming the limit", c, rpcErr)
	}
}

// TestDailyCardsAndPushRejectSecretText: a daily card any of whose text,
// its reason or its summary is shaped like a secret is refused with the
// one fixed sentence, never stored, and a changed fact shaped like a
// secret is named without its values.
func TestDailyCardsAndPushRejectSecretText(t *testing.T) {
	const token = "ghp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	w := &factsWorld{head: "abc123"}
	t.Cleanup(DailyMethodForTest(testDaily, secretscreen.Shape{}, w.read))
	s := &Server{Caller: &fakeCaller{}, Member: "m1", Access: true, Actions: true}
	want := cardCannotShow(testDaily)
	for name, c := range map[string]protocol.AssistantConfirmation{
		"line":   {Method: testDaily, Params: json.RawMessage(`{"note":"` + token + `"}`)},
		"reason": {Method: testDaily, Params: json.RawMessage(`{"run_id":"run-1"}`), Reason: "use " + token},
	} {
		if rpcErr := s.Summarize(t.Context(), &c); !reflect.DeepEqual(rpcErr, want) {
			t.Errorf("%s: Summarize = %v, want %q", name, rpcErr, want.Message)
		}
	}
	w.head = token
	c := protocol.AssistantConfirmation{Method: testDaily, Params: json.RawMessage(`{"run_id":"run-1"}`)}
	if rpcErr := s.Summarize(t.Context(), &c); !reflect.DeepEqual(rpcErr, want) {
		t.Errorf("fact: Summarize = %v, want %q", rpcErr, want.Message)
	}
	w.head = "abc123"
	if rpcErr := s.Summarize(t.Context(), &c); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	w.head = token
	rpcErr := s.Recheck(t.Context(), c)
	if msg := "Nothing was run: Head commit changed after the card was made."; rpcErr == nil || rpcErr.Message != msg || !FactChanged(rpcErr) {
		t.Errorf("Recheck to a secret-shaped fact = %v, want %q", rpcErr, msg)
	}

	card, perr, fc := dailyLaunchCard(t, true, protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Branch: "fix", Task: "push with " + token})
	if want = cardCannotShow(protocol.MethodRunLaunch); !reflect.DeepEqual(perr, want) || card != nil || ranLaunch(fc) {
		t.Errorf("launch with a token in its task = %v, card %v; want %q before any card", perr, card, want.Message)
	}
}
