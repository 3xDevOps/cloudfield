package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// headFact is the one fact of testDaily's card in these tests.
type headFact struct {
	mu   sync.Mutex
	head string
	err  error
}

func (h *headFact) set(head string, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.head, h.err = head, err
}

func (h *headFact) read(context.Context) ([]protocol.DailyFact, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return nil, h.err
	}
	return []protocol.DailyFact{{Name: "head", Label: "Head commit", Value: h.head}}, nil
}

const dailyParams = `{"run_id":"run-1"}`

// dailyWorld is a member's assistant with both options on, offering
// testDaily, whose card is made on head.
func dailyWorld(t *testing.T) (*cardWorld, *headFact) {
	t.Helper()
	head := &headFact{head: "abc123"}
	t.Cleanup(tools.DailyMethodForTest(testDaily, secretscreen.Shape{Params: protocol.RunIDParams{}, Fields: []string{"state"}}, head.read))
	w := newCardWorld(t)
	w.access, w.actions = true, true
	w.restart()
	return w, head
}

// callDaily calls testDaily through the tool socket until ctx ends and
// returns the card it raised and the call's outcome.
func (w *cardWorld) callDaily(ctx context.Context) (protocol.AssistantConfirmation, <-chan error) {
	w.t.Helper()
	return w.callDailyMethod(ctx, testDaily)
}

// callDailyMethod is callDaily for method.
func (w *cardWorld) callDailyMethod(ctx context.Context, method string) (protocol.AssistantConfirmation, <-chan error) {
	w.t.Helper()
	before := len(pendingIDs(w))
	done := make(chan error, 1)
	go func() {
		done <- coordtransport.Call(ctx, w.sock, method, json.RawMessage(dailyParams), nil)
	}()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		cards, err := w.svc.openCards(w.t.Context(), w.member)
		if err != nil {
			w.t.Fatal(err)
		}
		cards = slices.DeleteFunc(cards, func(c protocol.AssistantConfirmation) bool { return c.State != protocol.AssistantCardPending })
		if len(cards) > before {
			return cards[len(cards)-1], done
		}
		select {
		case err := <-done:
			w.t.Fatalf("the call returned %v before a card showed", err)
		default:
		}
		if time.Now().After(deadline) {
			w.t.Fatal("no card was shown")
		}
	}
}

func (w *cardWorld) approve(id string) {
	w.t.Helper()
	if err := w.svc.Confirm(context.WithoutCancel(w.t.Context()), w.member, id, true); err != nil {
		w.t.Fatal(err)
	}
}

const headChanged = "Nothing was run: Head commit changed after the card was made. It was abc123; it is now def456."

func TestDailyCardRunsWhenNoFactChanged(t *testing.T) {
	w, _ := dailyWorld(t)
	c, done := w.callDaily(t.Context())
	if c.Daily == nil || len(c.Daily.Facts) != 1 || c.Daily.Facts[0].Value != "abc123" {
		t.Fatalf("card = %+v, want it made on head abc123", c.Daily)
	}
	w.approve(c.ID)
	if err := wait(t, done); err != nil {
		t.Fatalf("approved call = %v", err)
	}
	if !w.ranDaily() {
		t.Fatalf("%s did not run", testDaily)
	}
	if got := w.settled(c.ID); got.State != protocol.AssistantCardSucceeded {
		t.Fatalf("card = %s %q, want succeeded", got.State, got.Error)
	}
}

func TestApprovedDailyCardRefusesWhenAFactChangedWhileWaiting(t *testing.T) {
	w, head := dailyWorld(t)
	c, done := w.callDaily(t.Context())
	head.set("def456", nil)
	w.approve(c.ID)
	if err := wait(t, done); err == nil || !strings.Contains(err.Error(), headChanged) {
		t.Fatalf("approved call after the head moved = %v, want %q", err, headChanged)
	}
	if w.ranDaily() {
		t.Fatalf("%s ran", testDaily)
	}
	got := w.settled(c.ID)
	if got.State != protocol.AssistantCardFailed || got.Error != headChanged {
		t.Fatalf("card = %s %q, want failed: %q", got.State, got.Error, headChanged)
	}
	var a protocol.AssistantAction
	if err := json.Unmarshal([]byte(got.Result), &a); err != nil || !a.Again || a.Daily == nil || a.Daily.Facts[0].Value != "abc123" {
		t.Fatalf("the card's outcome = %s (%v), want again with the card it was made on", got.Result, err)
	}
}

func TestParkedDailyCardRefusesWhenAFactChanged(t *testing.T) {
	w, head := dailyWorld(t)
	ctx, hangUp := context.WithCancel(t.Context())
	c, done := w.callDaily(ctx)
	hangUp()
	_ = wait(t, done)
	w.detached(c.ID)
	head.set("def456", nil)
	w.approve(c.ID)
	if got := w.settled(c.ID); got.State != protocol.AssistantCardFailed || got.Error != headChanged {
		t.Fatalf("parked card = %s %q, want failed: %q", got.State, got.Error, headChanged)
	}
	if w.ranDaily() {
		t.Fatalf("%s ran", testDaily)
	}
}

func TestRecheckReadErrorRunsNothing(t *testing.T) {
	w, head := dailyWorld(t)
	c, done := w.callDaily(t.Context())
	head.set("", errors.New("session run-1 not found"))
	w.approve(c.ID)
	want := "Nothing was run: Head commit could not be read again: session run-1 not found"
	if err := wait(t, done); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("approved call with the read failing = %v, want %q", err, want)
	}
	var a protocol.AssistantAction
	if err := json.Unmarshal([]byte(w.settled(c.ID).Result), &a); err != nil || a.Again {
		t.Fatalf("the outcome of a card whose facts could not be read = %+v (%v), want not again", a, err)
	}
	if w.ranDaily() {
		t.Fatalf("%s ran", testDaily)
	}
}

// TestFixedDriveRefusalsReachTheCardAsTheyAre: a read refused in the
// server's fixed words for the session as it is ends a waiting or a
// parked approval in those words.
func TestFixedDriveRefusalsReachTheCardAsTheyAre(t *testing.T) {
	for _, words := range []string{
		"daily.drive: this session is showing a desktop preview; the Assistant uses only the server browser. Switch the Browser tab to Server browser, then ask again",
		"daily.drive: Shell 2 has ended; start a new shell",
		"daily.drive: the session is not awake; wake or resume it, then ask again",
		"Someone is driving Shell 2. The Assistant waits until it is free.",
		"Someone is driving the browser. The Assistant waits until it is free.",
		"daily.drive: the browser is unavailable; the session's Browser tab says why",
	} {
		refusal := &protocol.Error{Code: protocol.CodeConflict, Data: protocol.ReasonData(protocol.ErrorReasonDailyRefusal), Message: words}
		t.Run("waiting", func(t *testing.T) {
			w, head := dailyWorld(t)
			c, done := w.callDaily(t.Context())
			head.set("", refusal)
			w.approve(c.ID)
			if err := wait(t, done); err == nil || !strings.HasPrefix(err.Error(), words+" [") {
				t.Fatalf("approved call = %v, want %q", err, words)
			}
			if got := w.settled(c.ID); got.State != protocol.AssistantCardFailed || got.Error != words {
				t.Fatalf("card = %s %q, want failed: %q", got.State, got.Error, words)
			}
			if w.ranDaily() {
				t.Fatalf("%s ran", testDaily)
			}
		})
		t.Run("parked", func(t *testing.T) {
			w, head := dailyWorld(t)
			ctx, hangUp := context.WithCancel(t.Context())
			c, done := w.callDaily(ctx)
			hangUp()
			_ = wait(t, done)
			w.detached(c.ID)
			head.set("", refusal)
			w.approve(c.ID)
			if got := w.settled(c.ID); got.State != protocol.AssistantCardFailed || got.Error != words {
				t.Fatalf("parked card = %s %q, want failed: %q", got.State, got.Error, words)
			}
			if w.ranDaily() {
				t.Fatalf("%s ran", testDaily)
			}
		})
	}
}

// drawn is what the test's daily card shows besides its params: one more
// line and a body, each changed on its own.
type drawn struct {
	mu         sync.Mutex
	line, body string
}

func (d *drawn) set(line, body string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.line, d.body = line, body
}

func (d *drawn) draw(c *protocol.DailyCard) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c.Lines = append(c.Lines, protocol.DailyLine{Label: "Branch", Value: d.line})
	c.Body = &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Message", Text: d.body}
}

// detached waits until no call waits on card id.
func (w *cardWorld) detached(id string) {
	w.t.Helper()
	r := w.m().confirms
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		r.mu.Lock()
		_, waiting := r.waiting[id]
		r.mu.Unlock()
		if !waiting {
			return
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("a call still waits on card %s", id)
		}
	}
}

// TestDailyCardIsReusedOnlyWhenItsWholePayloadIsEqual: a call equal to a
// waiting card's, made on the same facts and drawing the same card, waits
// on that card; one that draws another line, another body or is made on
// other facts, with the same params and summary, gets its own.
func TestDailyCardIsReusedOnlyWhenItsWholePayloadIsEqual(t *testing.T) {
	w, head := dailyWorld(t)
	d := &drawn{line: "main", body: "Fix login"}
	t.Cleanup(tools.DailyDrawForTest(testDaily, d.draw))
	park := func() protocol.AssistantConfirmation {
		ctx, hangUp := context.WithCancel(t.Context())
		c, done := w.callDaily(ctx)
		hangUp()
		_ = wait(t, done)
		w.detached(c.ID)
		return c
	}
	first := park()
	again, cancelAgain := context.WithCancel(t.Context())
	doneAgain := make(chan error, 1)
	go func() {
		doneAgain <- coordtransport.Call(again, w.sock, testDaily, json.RawMessage(dailyParams), nil)
	}()
	r := w.m().confirms
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		r.mu.Lock()
		_, waiting := r.waiting[first.ID]
		r.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("an equal call on equal facts did not wait on the first card")
		}
	}
	cancelAgain()
	_ = wait(t, doneAgain)
	w.detached(first.ID)
	if ids := pendingIDs(w); len(ids) != 1 {
		t.Fatalf("an equal call on equal facts left cards %v, want the one", ids)
	}
	for _, c := range []struct{ name, line, body string }{
		{"line", "release", "Fix login"},
		{"body", "main", "Fix the login redirect"},
	} {
		d.set(c.line, c.body)
		own := park()
		if own.ID == first.ID || own.Summary != first.Summary || !reflect.DeepEqual(own.Daily.Facts, first.Daily.Facts) {
			t.Fatalf("a call drawing another %s got card %s %+v, want its own with the same summary and facts", c.name, own.ID, own.Daily)
		}
	}
	d.set("main", "Fix login")
	head.set("def456", nil)
	second, doneSecond := w.callDaily(t.Context())
	if second.ID == first.ID || second.Daily.Facts[0].Value != "def456" {
		t.Fatalf("a call on a moved head got card %s %+v, want its own made on def456", second.ID, second.Daily)
	}
	w.approve(second.ID)
	if err := wait(t, doneSecond); err != nil {
		t.Fatal(err)
	}
}

// approvedFacts shows every daily card as stored with head abc123, as a
// card the person approved before a waiting call's own card was made.
type approvedFacts struct{ Store }

func (a approvedFacts) AssistantCard(ctx context.Context, member domain.MemberID, id string) (*store.AssistantCard, error) {
	row, err := a.Store.AssistantCard(ctx, member, id)
	if err != nil || row.Method != testDaily {
		return row, err
	}
	var c protocol.AssistantConfirmation
	if err = json.Unmarshal([]byte(row.Card), &c); err != nil {
		return nil, err
	}
	c.Daily.Facts = []protocol.DailyFact{{Name: "head", Label: "Head commit", Value: "abc123"}}
	card, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	out := *row
	out.Card = string(card)
	return &out, nil
}

// TestRecheckReadsTheFactsOfTheApprovedCard: the waiting call is checked
// against the facts of the card as stored, not of its own call.
func TestRecheckReadsTheFactsOfTheApprovedCard(t *testing.T) {
	w, head := dailyWorld(t)
	w.wrap = func(st Store) Store { return approvedFacts{st} }
	w.restart()
	head.set("def456", nil)
	c, done := w.callDaily(t.Context())
	w.approve(c.ID)
	if err := wait(t, done); err == nil || !strings.Contains(err.Error(), headChanged) {
		t.Fatalf("approved call = %v, want %q", err, headChanged)
	}
	if w.ranDaily() {
		t.Fatalf("%s ran", testDaily)
	}
}

// TestWaitingCardIsInNeedsYouAtOnceWithADashboardOpen: raising a daily
// card stores it waiting and announces the change to its member's devices
// at once, whether or not a dashboard is open, so an open dashboard lists
// it in Needs you without waiting for a push.
func TestWaitingCardIsInNeedsYouAtOnceWithADashboardOpen(t *testing.T) {
	w, _ := dailyWorld(t)
	bus, err := events.NewInProc(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Buffer: 16})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	w.bus = bus
	w.restart()
	c, _ := w.callDaily(t.Context())
	row, err := w.db.AssistantCard(t.Context(), w.member, c.ID)
	if err != nil || row.State != protocol.AssistantCardPending {
		t.Fatalf("the raised card = %+v, %v; want it stored waiting", row, err)
	}
	select {
	case e := <-sub.Events():
		if p, ok := e.Payload.(events.AssistantCardsPayload); !ok || p.MemberID != w.member {
			t.Fatalf("event %s %+v, want the member's cards changed", e.Type, e.Payload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("raising the card announced nothing")
	}
}

func (w *cardWorld) retitle(title string) {
	w.caller.mu.Lock()
	defer w.caller.mu.Unlock()
	w.caller.title = title
}

// TestRetitledSessionKeepsItsDailyCard: a daily card pins its session by
// id, so a new title of the session alone, on the waiting or the parked
// path, never refuses its run.
func TestRetitledSessionKeepsItsDailyCard(t *testing.T) {
	w, _ := dailyWorld(t)
	c, done := w.callDaily(t.Context())
	if c.Daily.Target.Label != "Fix login" {
		t.Fatalf("card target = %+v, want the session's title", c.Daily.Target)
	}
	w.retitle("Fix the login redirect")
	w.approve(c.ID)
	if err := wait(t, done); err != nil {
		t.Fatalf("approved call after the session was retitled = %v", err)
	}
	w.retitle("")
	ctx, hangUp := context.WithCancel(t.Context())
	parked, doneParked := w.callDaily(ctx)
	hangUp()
	_ = wait(t, doneParked)
	w.detached(parked.ID)
	w.retitle("Fix the login redirect")
	w.approve(parked.ID)
	if got := w.settled(parked.ID); got.State != protocol.AssistantCardSucceeded {
		t.Fatalf("parked card after the session was retitled = %s %q, want succeeded", got.State, got.Error)
	}
}

// TestChangedDailyCardWithTheSameTitleSaysWhatChanged: an approved daily
// card that now differs only below its title is refused naming the part
// that changed, not by printing the same title twice.
func TestChangedDailyCardWithTheSameTitleSaysWhatChanged(t *testing.T) {
	w, _ := dailyWorld(t)
	d := &drawn{line: "main", body: "Fix login"}
	t.Cleanup(tools.DailyDrawForTest(testDaily, d.draw))
	c, done := w.callDaily(t.Context())
	d.set("dev", "Fix login")
	w.approve(c.ID)
	const want = "The card changed after you approved it, so nothing was run.\nBranch changed after the card was made."
	if err := wait(t, done); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("approved call after its line changed = %v, want %q", err, want)
	}
	if got := w.settled(c.ID); got.State != protocol.AssistantCardFailed || got.Error != want {
		t.Fatalf("card = %s %q, want failed: %q", got.State, got.Error, want)
	}
	if w.ranDaily() {
		t.Fatalf("%s ran", testDaily)
	}
}

// TestDailyCardTitleIsShownNotPinned: an approved daily card whose
// unpinned line alone changed runs; one whose pinned line changed is
// refused naming that line.
func TestDailyCardTitleIsShownNotPinned(t *testing.T) {
	w, _ := dailyWorld(t)
	var mu sync.Mutex
	page, title := "http://localhost:3000/login", "Sign in"
	t.Cleanup(tools.DailyDrawForTest(testDaily, func(c *protocol.DailyCard) {
		mu.Lock()
		defer mu.Unlock()
		c.Lines = append(c.Lines, protocol.DailyLine{Label: "Page", Value: page}, protocol.DailyLine{Label: "Title", Value: title, Unpinned: true})
	}))
	set := func(p, t string) {
		mu.Lock()
		defer mu.Unlock()
		page, title = p, t
	}
	c, done := w.callDaily(t.Context())
	set("http://localhost:3000/login", "Sign in (2 new)")
	w.approve(c.ID)
	if err := wait(t, done); err != nil || !w.ranDaily() {
		t.Fatalf("approved card whose title alone changed = %v, ran %v; want it run", err, w.ranDaily())
	}
	c, done = w.callDaily(t.Context())
	set("http://localhost:3000/settings", "Sign in (2 new)")
	w.approve(c.ID)
	const want = "The card changed after you approved it, so nothing was run.\nPage changed after the card was made."
	if err := wait(t, done); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("approved card whose page changed = %v, want %q", err, want)
	}
}
