package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// sessionServer is the server a member's assistant calls: run.get answers
// run-1 as run reads, launch.waiting.list run-9 as launch reads, and each
// session action is recorded with the card it ran from.
type sessionServer struct {
	mu     sync.Mutex
	member string
	run    string
	launch string
	ran    []sessionRan
}

type sessionRan struct{ method, params, card string }

func (f *sessionServer) set(run, launch string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.run, f.launch = run, launch
}

func (f *sessionServer) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case protocol.MethodRunGet:
		return json.RawMessage(`{"run":` + f.run + `}`), nil
	case protocol.MethodLaunchWaitingList:
		return json.RawMessage(`{"waiting":[` + f.launch + `]}`), nil
	case protocol.MethodMemberList:
		return json.RawMessage(`{"members":[{"id":"` + f.member + `","display_name":"Ada"},{"id":"m2","display_name":"Grace"}]}`), nil
	case protocol.MethodWorkspaceGet:
		return json.RawMessage(`{"workspace":{"id":"ws-1","name":"shop"}}`), nil
	}
	f.ran = append(f.ran, sessionRan{method, string(params), grant.VoucherOf(ctx).Card})
	if method == protocol.MethodRunRepublish {
		return json.RawMessage(`{"publish_refusals":[]}`), nil
	}
	return json.RawMessage(`{}`), nil
}

func (f *sessionServer) calls(method string) []sessionRan {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(f.ran), func(r sessionRan) bool { return r.method != method })
}

// sessionWorld is a member's assistant with both options on, in a turn,
// serving its tool socket over server.
type sessionWorld struct {
	t      *testing.T
	svc    *Service
	db     *store.DB
	member domain.MemberID
	server *sessionServer
	sock   string
}

func newSessionWorld(t *testing.T) *sessionWorld {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.Open(filepath.Join(dir, "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(t.Context(), ada); err != nil {
		t.Fatal(err)
	}
	w := &sessionWorld{t: t, db: db, member: ada.ID, server: &sessionServer{member: string(ada.ID)}}
	w.svc = New(Config{Dir: filepath.Join(dir, "assistant"), Store: db, Host: &fakeHost{},
		Caller: func(domain.MemberID) tools.Caller { return w.server }, Access: true, Actions: true})
	if err = w.svc.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	inTurn(w.svc.member(w.member))
	sockDir, err := os.MkdirTemp("", "session-")
	if err != nil {
		t.Fatal(err)
	}
	w.sock = filepath.Join(sockDir, "a.sock")
	ln, err := net.Listen("unix", w.sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	srv := w.svc.toolServer(w.svc.member(w.member))
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		<-done
		_ = os.RemoveAll(sockDir)
		_ = w.svc.Close()
	})
	return w
}

// run is run-1 as run.get returns it: a running Enhanced session of the
// member in a turn, with over's fields.
func (w *sessionWorld) run(over string) string {
	base := `"id":"run-1","title":"Fix login","member_id":"` + string(w.member) + `","status":"running","mode":"acp","acp":true,` +
		`"turn_started_at":"2026-12-01T10:00:00Z","model":"opus","effort":"high","conversation_error":"agent did not restore it",` +
		`"asleep_since":"2026-12-01T09:00:00Z","sandbox":{"state":"awake","instance":"0123456789abcdef0123456789abcdef"},"wait_conditions":[{"id":"w-1","spec":"pr:acme/shop#7 merged","state":"pending"}],` +
		`"publish_refusals":[{"branch":"fix-login","head":"0123abcd","outcome":"publish-failed","retry":true}]`
	if over != "" {
		base += "," + over
	}
	return "{" + base + "}"
}

const waitingLaunch = `{"id":"run-9","workspace_id":"ws-1","harness":"claude","task":"triage the flaky test","state":"waiting","created_at":"2026-12-01T08:00:00Z"}`

// call calls method through the tool socket and returns the card it raised
// and the call's outcome.
func (w *sessionWorld) call(method, params string) (protocol.AssistantConfirmation, <-chan error) {
	w.t.Helper()
	before, err := w.svc.openCards(w.t.Context(), w.member)
	if err != nil {
		w.t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- coordtransport.Call(w.t.Context(), w.sock, method, json.RawMessage(params), nil) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		cards, err := w.svc.openCards(w.t.Context(), w.member)
		if err != nil {
			w.t.Fatal(err)
		}
		for _, c := range cards {
			if c.State == protocol.AssistantCardPending && !slices.ContainsFunc(before, func(b protocol.AssistantConfirmation) bool { return b.ID == c.ID }) {
				return c, done
			}
		}
		select {
		case err := <-done:
			w.t.Fatalf("%s returned %v before a card showed", method, err)
		default:
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("%s showed no card", method)
		}
	}
}

func (w *sessionWorld) approve(id string) error {
	return w.svc.Confirm(context.WithoutCancel(w.t.Context()), w.member, id, true)
}

// TestDailyApprovedCardRunsRepublish: publish-again runs nothing while its
// card waits, runs once with the card's params when it is approved, and an
// approval of the same card again runs nothing.
func TestDailyApprovedCardRunsRepublish(t *testing.T) {
	w := newSessionWorld(t)
	w.server.set(w.run(`"status":"abandoned"`), "")
	c, done := w.call(protocol.MethodRunRepublish, `{"run_id":"run-1"}`)
	if got := w.server.calls(protocol.MethodRunRepublish); len(got) != 0 {
		t.Fatalf("publish-again ran %v before its card was approved", got)
	}
	if err := w.approve(c.ID); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); err != nil {
		t.Fatalf("approved publish-again = %v", err)
	}
	pinned := `{"run_id":"run-1","branches":[{"branch":"fix-login","head":"0123abcd","outcome":"publish-failed","retry":true}]}`
	if got := w.server.calls(protocol.MethodRunRepublish); len(got) != 1 || got[0].params != pinned || got[0].card != c.ID {
		t.Fatalf("approved publish-again ran %+v, want once with %s from card %s", got, pinned, c.ID)
	}
	if err := w.approve(c.ID); err == nil {
		t.Fatal("a second approval of the card was accepted")
	}
	if got := w.server.calls(protocol.MethodRunRepublish); len(got) != 1 {
		t.Fatalf("a second approval ran publish-again again: %+v", got)
	}
}

// TestStopTurnCardStopsOnlyTheTurnItShows: an approved stop-turn card stops
// the turn it shows, naming it to run.interrupt; once another turn runs,
// its approval stops nothing.
func TestStopTurnCardStopsOnlyTheTurnItShows(t *testing.T) {
	w := newSessionWorld(t)
	w.server.set(w.run(""), "")
	stale, done := w.call(protocol.MethodRunInterrupt, `{"run_id":"run-1"}`)
	w.server.set(w.run(`"turn_started_at":"2026-12-01T10:05:00Z"`), "")
	if err := w.approve(stale.ID); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); err == nil || !strings.Contains(err.Error(), "Current turn changed after the card was made") {
		t.Fatalf("approved stop of turn A while turn B runs = %v, want it refused", err)
	}
	if got := w.server.calls(protocol.MethodRunInterrupt); len(got) != 0 {
		t.Fatalf("a stop of an ended turn ran %+v", got)
	}
	c, done := w.call(protocol.MethodRunInterrupt, `{"run_id":"run-1"}`)
	if err := w.approve(c.ID); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); err != nil {
		t.Fatalf("approved stop of the current turn = %v", err)
	}
	want := `{"run_id":"run-1","turn":"2026-12-01T10:05:00Z"}`
	if got := w.server.calls(protocol.MethodRunInterrupt); len(got) != 1 || got[0].params != want || got[0].card != c.ID {
		t.Fatalf("approved stop ran %+v, want once with %s", got, want)
	}
}

// TestDailySessionCardRefusesChangedFact: every session action's card,
// approved after what it acts on changed, runs nothing and names the change.
func TestDailySessionCardRefusesChangedFact(t *testing.T) {
	w := newSessionWorld(t)
	for _, tc := range []struct {
		method, params, before, after, launchAfter, fact string
	}{
		{protocol.MethodRunInterrupt, `{"run_id":"run-1"}`, "", `"controller_member_id":"m2"`, "", "In control"},
		{protocol.MethodRunOptionSet, `{"run_id":"run-1","model":"sonnet"}`, "", `"model":"haiku"`, "", "Model"},
		{protocol.MethodRunWake, `{"run_id":"run-1"}`, "", `"asleep_since":null`, "", "Sandbox"},
		{protocol.MethodRunRelease, `{"run_id":"run-1"}`, "", `"sandbox":{"state":"none"}`, "", "Sandbox"},
		{protocol.MethodRunWaitCancel, `{"run_id":"run-1","wait_id":"w-1"}`, "", `"wait_conditions":[{"id":"w-1","state":"resolved"}]`, "", "Wait"},
		{protocol.MethodLaunchWaitingCancel, `{"id":"run-9"}`, "", "", strings.Replace(waitingLaunch, `"waiting"`, `"cancelled"`, 1), "Launch"},
		{protocol.MethodRunConversation, `{"run_id":"run-1","action":"retry"}`, "", `"conversation_error":""`, "", "Conversation"},
		{protocol.MethodRunChildrenAllow, `{"run_id":"run-1","children":"off"}`, "", `"children":"on"`, "", "Subsessions"},
		{protocol.MethodRunRepublish, `{"run_id":"run-1"}`, `"status":"abandoned"`,
			`"status":"abandoned","publish_refusals":[{"branch":"fix-login","head":"89abcdef","outcome":"publish-failed","retry":true}]`, "", "Unpublished branches"},
	} {
		w.server.set(w.run(tc.before), waitingLaunch)
		c, done := w.call(tc.method, tc.params)
		w.server.set(w.run(cmp.Or(tc.after, tc.before)), cmp.Or(tc.launchAfter, waitingLaunch))
		if err := w.approve(c.ID); err != nil {
			t.Fatalf("%s: %v", tc.method, err)
		}
		want := "Nothing was run: " + tc.fact + " changed after the card was made."
		if err := wait(t, done); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s approved after %s changed = %v, want %q", tc.method, tc.fact, err, want)
		}
		if got := w.server.calls(tc.method); len(got) != 0 {
			t.Errorf("%s ran %+v after %s changed", tc.method, got, tc.fact)
		}
		if row := w.settled(c.ID); row.State != protocol.AssistantCardFailed {
			t.Errorf("%s card = %s, want failed", tc.method, row.State)
		}
	}
}

func (w *sessionWorld) settled(id string) store.AssistantCard {
	w.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		row, err := w.db.AssistantCard(w.t.Context(), w.member, id)
		if err != nil {
			w.t.Fatal(err)
		}
		if !slices.Contains([]string{protocol.AssistantCardPending, protocol.AssistantCardApproved, protocol.AssistantCardRunning}, row.State) {
			return *row
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("card %s never settled: %s", id, row.State)
		}
	}
}
