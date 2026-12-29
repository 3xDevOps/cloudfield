package assistant

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type actionServer struct {
	mu    sync.Mutex
	calls []string
}

func (f *actionServer) Call(_ context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	f.mu.Lock()
	f.calls = append(f.calls, method)
	f.mu.Unlock()
	switch method {
	case protocol.MethodRunGet:
		if strings.Contains(string(params), "run-gone") {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "session run-gone not found"}
		}
		if strings.Contains(string(params), "run-2") {
			return json.RawMessage(`{"run":{"id":"run-2","member_id":"m2","workspace_id":"ws-1","title":"Docs"}}`), nil
		}
		return json.RawMessage(`{"run":{"id":"run-1","member_id":"m1","workspace_id":"ws-1","title":"Fix login"}}`), nil
	case protocol.MethodMemberList:
		return json.RawMessage(`{"members":[{"id":"m1","display_name":"Ari"},{"id":"m2","display_name":"Dana"}]}`), nil
	case protocol.MethodWorkspaceGet:
		return json.RawMessage(`{"workspace":{"id":"ws-1","name":"api"}}`), nil
	case protocol.MethodRunLaunch:
		return json.RawMessage(`{"run":{"id":"run-new","workspace_id":"ws-1"}}`), nil
	case protocol.MethodWatchGet:
		if strings.Contains(string(params), "w-relay") {
			return json.RawMessage(`{"watch":{"id":"w-relay","relay_to":["run-2"]}}`), nil
		}
	case protocol.MethodRunKill:
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: "session run-1 is not live: it finished at 12:04"}
	case testDailyPartial:
		return json.RawMessage(`{"created":true,"error":"mirror: the source refused the fetch"}`), nil
	}
	return json.RawMessage(`{}`), nil
}

func (f *actionServer) ran(method string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.calls, method)
}

// serveTools serves m's tool socket as a live session does.
func serveTools(t *testing.T, svc *Service, m *member) (string, *actionServer) {
	t.Helper()
	fake := &actionServer{}
	return serveCaller(t, svc, m, fake), fake
}

// serveCaller serves m's tool socket with fake as the server it calls.
func serveCaller(t *testing.T, svc *Service, m *member, fake tools.Caller) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	svc.cfg.Caller = func(domain.MemberID) tools.Caller { return fake }
	srv := &tools.Server{Caller: actionCaller{Caller: fake, s: svc, m: m}, Confirm: svc.approver(m), Member: string(m.id)}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return sock
}

// actions reads the action records in m's transcript, grouped by action in
// the order each began.
func actions(t *testing.T, svc *Service, m *member) [][]protocol.AssistantAction {
	t.Helper()
	f, err := os.Open(svc.logPath(m.id))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out [][]protocol.AssistantAction
	index := map[string]int{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var it acphost.Item
		if err := json.Unmarshal(sc.Bytes(), &it); err != nil {
			t.Fatal(err)
		}
		if it.Notice == nil || it.Notice.Action == nil {
			continue
		}
		a := *it.Notice.Action
		i, ok := index[a.ID]
		if !ok {
			i = len(out)
			index[a.ID] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], a)
	}
	return out
}

func outcomes(records []protocol.AssistantAction) []string {
	out := make([]string, len(records))
	for i, a := range records {
		out[i] = a.Outcome
	}
	return out
}

// callTool makes a tool call and, when answer is set, answers the card it
// shows with approve.
func callTool(t *testing.T, svc *Service, sock string, m *member, method string, params any, answer, approve bool) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- coordtransport.Call(t.Context(), sock, method, params, nil) }()
	if answer {
		decideFirst(t, svc, m, approve)
	}
	return wait(t, done)
}

func newActionService(t *testing.T) (*Service, *member, *memStore) {
	t.Helper()
	db := newMemStore()
	svc := New(Config{Dir: t.TempDir(), Store: db, Host: &fakeHost{}})
	t.Cleanup(func() { _ = svc.Close() })
	return svc, inTurn(svc.member("m1")), db
}

func TestApprovedLaunchRecordsApprovalThenTheLaunchedRun(t *testing.T) {
	svc, m, _ := newActionService(t)
	sock, _ := serveTools(t, svc, m)
	launch := protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Task: "fix the login redirect"}
	if err := callTool(t, svc, sock, m, protocol.MethodRunLaunch, launch, true, true); err != nil {
		t.Fatal(err)
	}
	got := actions(t, svc, m)
	if len(got) != 1 || !slices.Equal(outcomes(got[0]), []string{protocol.AssistantActionApproved, protocol.AssistantActionSucceeded}) {
		t.Fatalf("records = %+v, want one action approved, then succeeded", got)
	}
	approved, done := got[0][0], got[0][1]
	if approved.Approval != "card" || approved.ConfirmationID == "" || approved.Method != protocol.MethodRunLaunch ||
		approved.Target.WorkspaceID != "ws-1" || approved.Summary == "" || approved.CreatedAt.IsZero() || approved.DecidedAt.IsZero() {
		t.Fatalf("approval = %+v, want the card, its target and times", approved)
	}
	if done.Result == nil || done.Result.RunID != "run-new" || done.Result.WorkspaceID != "ws-1" || done.FinishedAt.IsZero() ||
		done.ConfirmationID != approved.ConfirmationID || done.Approval != "card" {
		t.Fatalf("outcome = %+v, want the launched session and the approval kept", done)
	}
}

func TestAutoApprovedCallIsRecordedBeforeAndAfter(t *testing.T) {
	svc, m, db := newActionService(t)
	db.settings["m1"] = store.AssistantSettings{AutoApprove: true}
	sock, _ := serveTools(t, svc, m)
	if err := callTool(t, svc, sock, m, protocol.MethodRunInject, protocol.RunInjectParams{RunID: "run-1", Message: "rerun the tests", IdempotencyKey: "key-1"}, false, false); err != nil {
		t.Fatal(err)
	}
	got := actions(t, svc, m)
	if len(got) != 1 || !slices.Equal(outcomes(got[0]), []string{protocol.AssistantActionAutoApproved, protocol.AssistantActionSucceeded}) {
		t.Fatalf("records = %+v, want auto-approved, then succeeded", got)
	}
	if a := got[0][1]; a.Approval != "auto" || a.ConfirmationID != "" || a.Target.RunID != "run-1" || a.Result != nil || a.IdempotencyKey != "key-1" {
		t.Fatalf("outcome = %+v, want auto approval on run-1 under key-1 and no result", a)
	}
}

func TestRefusedCardsAreRecordedAndNeverRun(t *testing.T) {
	svc, m, _ := newActionService(t)
	sock, fake := serveTools(t, svc, m)
	stop := protocol.RunIDParams{RunID: "run-1"}
	if err := callTool(t, svc, sock, m, protocol.MethodRunKill, stop, true, false); err == nil {
		t.Fatal("a declined stop returned no error")
	}

	m.confirms.ttl = 20 * time.Millisecond
	if err := callTool(t, svc, sock, m, protocol.MethodRunKill, stop, false, false); err == nil {
		t.Fatal("an expired stop returned no error")
	}
	m.confirms.ttl = confirmTTL

	done := make(chan error, 1)
	go func() { done <- coordtransport.Call(t.Context(), sock, protocol.MethodEnvSave, nil, nil) }()
	pendingCards(t, svc, m)
	if _, err := svc.withdrawAll(t.Context(), m, errSessionEnded); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); err == nil {
		t.Fatal("a withdrawn save returned no error")
	}

	if fake.ran(protocol.MethodRunKill) || fake.ran(protocol.MethodEnvSave) {
		t.Fatal("a refused call ran")
	}
	got := actions(t, svc, m)
	want := []string{protocol.AssistantActionDeclined, protocol.AssistantActionExpired}
	if len(got) != len(want) {
		t.Fatalf("records = %+v, want %v", got, want)
	}
	for i, records := range got {
		a := records[0]
		if len(records) != 1 || a.Outcome != want[i] || a.ConfirmationID == "" || a.FinishedAt.IsZero() || a.Error != "" {
			t.Fatalf("action %d = %+v, want one %s record with its card", i, records, want[i])
		}
	}
	if got[0][0].Target.RunID != "run-1" {
		t.Fatalf("declined stop = %+v, want run-1 as its target", got[0][0])
	}
}

func TestFailedCallRecordsTheServersError(t *testing.T) {
	svc, m, _ := newActionService(t)
	sock, _ := serveTools(t, svc, m)
	err := callTool(t, svc, sock, m, protocol.MethodRunKill, protocol.RunIDParams{RunID: "run-1"}, true, true)
	const want = "session run-1 is not live: it finished at 12:04"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("the failed stop = %v, want the server's error", err)
	}
	got := actions(t, svc, m)
	if len(got) != 1 || !slices.Equal(outcomes(got[0]), []string{protocol.AssistantActionApproved, protocol.AssistantActionFailed}) {
		t.Fatalf("records = %+v, want approved, then failed", got)
	}
	if a := got[0][1]; a.Error != want || a.Result != nil {
		t.Fatalf("failure = %+v, want the server's error verbatim", a)
	}
}

func TestReversibleCallIsRecordedWithoutApproval(t *testing.T) {
	svc, m, _ := newActionService(t)
	sock, _ := serveTools(t, svc, m)
	if err := callTool(t, svc, sock, m, protocol.MethodRunPause, protocol.RunIDParams{RunID: "run-1"}, false, false); err != nil {
		t.Fatal(err)
	}
	if err := callTool(t, svc, sock, m, protocol.MethodRunGet, protocol.RunIDParams{RunID: "run-1"}, false, false); err != nil {
		t.Fatal(err)
	}
	got := actions(t, svc, m)
	if len(got) != 1 || len(got[0]) != 1 {
		t.Fatalf("records = %+v, want the pause alone", got)
	}
	if a := got[0][0]; a.Outcome != protocol.AssistantActionSucceeded || a.Approval != "" || a.Summary != "Pause session run-1" || a.Target.RunID != "run-1" {
		t.Fatalf("pause = %+v, want it succeeded with no approval", a)
	}

	// A watch only notifies the member, so creating or pausing one asks
	// nothing either.
	create := protocol.WatchCreateParams{Target: protocol.WatchTarget{Kind: protocol.WatchTargetRun, RunID: "run-1"}, Source: protocol.WatchSourceAssistant}
	if err := callTool(t, svc, sock, m, protocol.MethodWatchCreate, create, false, false); err != nil {
		t.Fatal(err)
	}
	if err := callTool(t, svc, sock, m, protocol.MethodWatchUpdate, protocol.WatchUpdateParams{WatchID: "w-1", Paused: new(true)}, false, false); err != nil {
		t.Fatal(err)
	}
	got = actions(t, svc, m)
	if len(got) != 3 || got[1][0].Summary != "Watch session run-1 for its default conditions" || got[2][0].Summary != "Pause watch w-1" ||
		got[1][0].Approval != "" || got[2][0].Approval != "" {
		t.Fatalf("records = %+v, want the watch created and paused with no approval", got)
	}
	if w := got[1][0].Target.Watch; w == nil || *w != create.Target || got[2][0].Target.WatchID != "w-1" {
		t.Fatalf("targets = %+v and %+v, want the created watch's target and the paused watch's id", got[1][0].Target, got[2][0].Target)
	}
}

func TestAWatchThatRelaysIntoSessionsAsksFirst(t *testing.T) {
	svc, m, _ := newActionService(t)
	sock, _ := serveTools(t, svc, m)
	create := protocol.WatchCreateParams{Target: protocol.WatchTarget{Kind: protocol.WatchTargetRun, RunID: "run-1"}, RelayTo: []string{"run-1"}}
	if err := callTool(t, svc, sock, m, protocol.MethodWatchCreate, create, true, false); err == nil {
		t.Fatal("a refused relay watch was created")
	}
	got := actions(t, svc, m)
	if len(got) != 1 || got[0][0].Outcome != protocol.AssistantActionDeclined ||
		!strings.HasPrefix(got[0][0].Summary, `Write each notice of session run-1 into the inbox of session run-1 (`) {
		t.Fatalf("records = %+v, want the relay shown on a card and refused", got)
	}

	// Resuming a watch that relays starts writing into its sessions again.
	if err := callTool(t, svc, sock, m, protocol.MethodWatchUpdate, protocol.WatchUpdateParams{WatchID: "w-relay", Paused: new(false)}, true, false); err == nil {
		t.Fatal("a refused resume of a relaying watch ran")
	}
	got = actions(t, svc, m)
	if len(got) != 2 || got[1][0].Summary != `Write each notice of watch w-relay into the inbox of session run-2 ("Docs"), owned by Dana` {
		t.Fatalf("records = %+v, want the resume shown on a card naming the session and its owner", got)
	}
}

func TestReversibleWatchSummaryNamesWhatItCanRead(t *testing.T) {
	for _, tc := range []struct{ method, params, want string }{
		{protocol.MethodWatchCreate, `{"target":{"kind":"pr","repo":"acme/shop","number":7},"conditions":["ci"]}`, "Watch pull request acme/shop#7 for ci"},
		{protocol.MethodWatchCreate, `{"target":{"kind":"run"}}`, `Watch target {"kind":"run"} for its default conditions`},
		{protocol.MethodWatchCreate, `{"target":{"kind":"deploy","run_id":"run-1"}}`, `Watch target {"kind":"deploy","run_id":"run-1"} for its default conditions`},
		{protocol.MethodWatchCreate, `{"target":"run-1"}`, "Watch (unreadable parameters)"},
		{protocol.MethodWatchUpdate, `{"watch_id":7}`, "Watch (unreadable parameters)"},
		{protocol.MethodWatchUpdate, `{"watch_id":"w-1","paused":false}`, "Resume watch w-1"},
	} {
		if got := tools.ReversibleSummary(tc.method, json.RawMessage(tc.params), "", ""); got != tc.want {
			t.Errorf("%s %s = %q, want %q", tc.method, tc.params, got, tc.want)
		}
	}
}

func TestCreatedNamesOnlyNewIDs(t *testing.T) {
	target := protocol.AssistantActionTarget{RunID: "run-1"}
	for _, tc := range []struct {
		result string
		want   *protocol.AssistantActionTarget
	}{
		{`{"run":{"id":"run-2","workspace_id":"ws-1"}}`, &protocol.AssistantActionTarget{RunID: "run-2", WorkspaceID: "ws-1"}},
		{`{"run_id":"run-1","pr_url":"https://example.com/pr/4"}`, nil},
		{`{"run":{"id":"run-1"}}`, nil},
		{`null`, nil},
	} {
		got := created(json.RawMessage(tc.result), target)
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Errorf("created(%s) = %+v, want %+v", tc.result, got, tc.want)
		}
	}
}

func TestResumeOfAnotherMembersRunAsksOnACardNamingTheOwner(t *testing.T) {
	svc, m, _ := newActionService(t)
	sock, _ := serveTools(t, svc, m)
	if err := callTool(t, svc, sock, m, protocol.MethodRunResume, protocol.RunIDParams{RunID: "run-2"}, true, true); err != nil {
		t.Fatal(err)
	}
	got := actions(t, svc, m)
	if len(got) != 1 || !slices.Equal(outcomes(got[0]), []string{protocol.AssistantActionApproved, protocol.AssistantActionSucceeded}) ||
		got[0][0].Approval != "card" || got[0][0].OtherOwner != "Dana" || got[0][0].Summary != `Resume session run-2 ("Docs"), owned by Dana` {
		t.Fatalf("records = %+v, want the resume approved on a card naming Dana as the owner, then succeeded", got)
	}
}

// changedServer answers run.get of run-2 with later once it is set.
type changedServer struct {
	actionServer
	later atomic.Pointer[string]
}

func (f *changedServer) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if later := f.later.Load(); later != nil && method == protocol.MethodRunGet && strings.Contains(string(params), "run-2") {
		f.mu.Lock()
		f.calls = append(f.calls, method)
		f.mu.Unlock()
		return json.RawMessage(*later), nil
	}
	return f.actionServer.Call(ctx, method, params)
}

func TestApprovedResumeRunsOnlyWhileItsCardStillReadsTheSame(t *testing.T) {
	for _, tc := range []struct {
		name, later, refused string
	}{
		{name: "retitled", later: `{"run":{"id":"run-2","member_id":"m2","workspace_id":"ws-1","title":"Docs: tests pass"}}`},
		{name: "released", later: `{"run":{"id":"run-2","member_id":"m2","workspace_id":"ws-1","title":"Docs","sandbox":{"state":"none"}}}`, refused: "in a new sandbox"},
		{name: "new owner", later: `{"run":{"id":"run-2","member_id":"m3","workspace_id":"ws-1","title":"Docs"}}`, refused: `It now reads: Resume session run-2 ("Docs"), owned by m3`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, m, _ := newActionService(t)
			fake := &changedServer{}
			sock := serveCaller(t, svc, m, fake)
			done := make(chan error, 1)
			go func() {
				done <- coordtransport.Call(t.Context(), sock, protocol.MethodRunResume, protocol.RunIDParams{RunID: "run-2"}, nil)
			}()
			card := pendingCards(t, svc, m)[0]
			fake.later.Store(&tc.later)
			if err := svc.Confirm(t.Context(), m.id, card.ID, true); err != nil {
				t.Fatal(err)
			}
			err := wait(t, done)
			if tc.refused == "" {
				if err != nil || !fake.ran(protocol.MethodRunResume) {
					t.Fatalf("resume = %v, ran %v; want it run", err, fake.ran(protocol.MethodRunResume))
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "The card changed after you approved it, so nothing was run") || !strings.Contains(err.Error(), tc.refused) {
				t.Fatalf("resume = %v, want it refused with the card as it now reads", err)
			}
			if fake.ran(protocol.MethodRunResume) {
				t.Fatal("run.resume ran after its card changed")
			}
			got := actions(t, svc, m)
			if len(got) != 1 || got[0][len(got[0])-1].Outcome != protocol.AssistantActionFailed {
				t.Fatalf("records = %+v, want the resume recorded as failed", got)
			}
		})
	}
}

// TestApprovedReviewRunsOnlyOnTheReportItsCardShowed: an approved
// run.review card runs only while the session still has the reported
// success and the owner the card showed; a new title alone still runs it.
func TestApprovedReviewRunsOnlyOnTheReportItsCardShowed(t *testing.T) {
	const shown = `{"run":{"id":"run-2","member_id":"m2","workspace_id":"ws-1","title":"Docs","status":"completed","review":"ready","review_changed_at":"2026-12-15T04:00:00Z"}}`
	for _, tc := range []struct {
		name, later, refused string
	}{
		{name: "retitled", later: `{"run":{"id":"run-2","member_id":"m2","workspace_id":"ws-1","title":"Docs: done","status":"completed","review":"ready","review_changed_at":"2026-12-15T04:00:00Z"}}`},
		{name: "new report", later: `{"run":{"id":"run-2","member_id":"m2","workspace_id":"ws-1","title":"Docs","status":"running","review":"ready","review_changed_at":"2026-12-15T05:00:00Z"}}`,
			refused: "success reported 15 Dec 05:00:00 UTC"},
		{name: "new owner", later: `{"run":{"id":"run-2","member_id":"m3","workspace_id":"ws-1","title":"Docs","status":"completed","review":"ready","review_changed_at":"2026-12-15T04:00:00Z"}}`,
			refused: `It now reads: Mark session run-2 ("Docs"), owned by m3,`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, m, _ := newActionService(t)
			svc.cfg.Access = true
			fake := &changedServer{}
			first := shown
			fake.later.Store(&first)
			svc.cfg.Caller = func(domain.MemberID) tools.Caller { return fake }
			sock := filepath.Join(t.TempDir(), "a.sock")
			ln, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			served := make(chan error, 1)
			go func() { served <- svc.toolServer(m).Serve(ctx, ln) }()
			t.Cleanup(func() {
				cancel()
				if serveErr := <-served; serveErr != nil {
					t.Errorf("Serve: %v", serveErr)
				}
			})
			done := make(chan error, 1)
			go func() {
				done <- coordtransport.Call(t.Context(), sock, protocol.MethodRunReview, protocol.RunReviewParams{RunID: "run-2", Action: protocol.RunReviewComplete}, nil)
			}()
			card := pendingCards(t, svc, m)[0]
			if want := `Mark session run-2 ("Docs"), owned by Dana, complete, which closes it; success reported 15 Dec 04:00:00 UTC`; card.Summary != want {
				t.Fatalf("card %q, want %q", card.Summary, want)
			}
			fake.later.Store(&tc.later)
			if err = svc.Confirm(t.Context(), m.id, card.ID, true); err != nil {
				t.Fatal(err)
			}
			err = wait(t, done)
			if tc.refused == "" {
				if err != nil || !fake.ran(protocol.MethodRunReview) {
					t.Fatalf("review = %v, ran %v; want it run", err, fake.ran(protocol.MethodRunReview))
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "The card changed after you approved it, so nothing was run") || !strings.Contains(err.Error(), tc.refused) {
				t.Fatalf("review = %v, want it refused with the card as it now reads", err)
			}
			if fake.ran(protocol.MethodRunReview) {
				t.Fatal("run.review ran after its card changed")
			}
		})
	}
}

func TestPauseOfARunThatCannotBeReadIsRefusedWithoutRunning(t *testing.T) {
	svc, m, _ := newActionService(t)
	sock, fake := serveTools(t, svc, m)
	err := callTool(t, svc, sock, m, protocol.MethodRunPause, protocol.RunIDParams{RunID: "run-gone"}, false, false)
	if err == nil || !strings.Contains(err.Error(), "run.pause: read session run-gone: session run-gone not found") {
		t.Fatalf("pause = %v, want the session lookup's error", err)
	}
	if fake.ran(protocol.MethodRunPause) {
		t.Fatal("run.pause ran without its owner known")
	}
}

// failingSettings fails reading or writing the assistant settings.
type failingSettings struct {
	*memStore
	read, write error
}

func (f *failingSettings) AssistantSettings(ctx context.Context, id domain.MemberID) (store.AssistantSettings, error) {
	if f.read != nil {
		return store.AssistantSettings{}, f.read
	}
	return f.memStore.AssistantSettings(ctx, id)
}

func (f *failingSettings) PutAssistantSettings(ctx context.Context, id domain.MemberID, st store.AssistantSettings) error {
	if f.write != nil {
		return f.write
	}
	return f.memStore.PutAssistantSettings(ctx, id, st)
}

func TestAnApprovalThatCannotBeReadOrCountedIsRecordedAsFailed(t *testing.T) {
	db := &failingSettings{memStore: newMemStore()}
	svc := New(Config{Dir: t.TempDir(), Store: db, Host: &fakeHost{}})
	t.Cleanup(func() { _ = svc.Close() })
	m := inTurn(svc.member("m1"))
	sock, fake := serveTools(t, svc, m)
	stop := protocol.RunIDParams{RunID: "run-1"}

	db.write = errors.New("database is locked")
	done := make(chan error, 1)
	go func() { done <- coordtransport.Call(t.Context(), sock, protocol.MethodRunKill, stop, nil) }()
	if err := svc.Confirm(t.Context(), m.id, pendingCards(t, svc, m)[0].ID, true); err == nil || !strings.Contains(err.Error(), "database is locked") {
		t.Fatalf("approving a card that cannot be counted = %v, want the store's error", err)
	}
	if err := wait(t, done); err == nil || !strings.Contains(err.Error(), "database is locked") {
		t.Fatalf("a stop whose approval was not counted = %v, want the store's error", err)
	}
	db.write, db.read = nil, errors.New("disk I/O error")
	if err := callTool(t, svc, sock, m, protocol.MethodRunKill, stop, false, false); err == nil || !strings.Contains(err.Error(), "disk I/O error") {
		t.Fatalf("a stop whose setting was not read = %v, want the store's error", err)
	}
	if fake.ran(protocol.MethodRunKill) {
		t.Fatal("a call whose approval failed ran")
	}
	got := actions(t, svc, m)
	if len(got) != 2 {
		t.Fatalf("records = %+v, want both failures", got)
	}
	for i, want := range []string{"count the approval: database is locked", "disk I/O error"} {
		a := got[i][0]
		if len(got[i]) != 1 || a.Outcome != protocol.AssistantActionFailed || !strings.Contains(a.Error, want) || a.Target.RunID != "run-1" || a.FinishedAt.IsZero() {
			t.Fatalf("action %d = %+v, want one failed record with %q", i, got[i], want)
		}
	}
	if got[0][0].ConfirmationID == "" || got[1][0].ConfirmationID != "" {
		t.Fatalf("records = %+v, want the card only on the first", got)
	}
}

func TestAResetBetweenApprovalAndCallKeepsItsRecordsOutOfTheNewConversation(t *testing.T) {
	svc, m, _ := newActionService(t)
	c := protocol.AssistantConfirmation{Method: protocol.MethodEnvSave, Summary: "Save your environment", Params: json.RawMessage(`{}`), CreatedAt: time.Now()}
	if err := answerCard(t, svc, m, c, true); err != nil {
		t.Fatal(err)
	}
	m.op.Lock()
	err := svc.resetLocked(t.Context(), m, ReplaceNewConversation)
	m.op.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	fake := &actionServer{}
	call := actionCaller{Caller: fake, s: svc, m: m}
	if _, err := call.Call(t.Context(), c.Method, c.Params); err != nil {
		t.Fatal(err)
	}
	if got := actions(t, svc, m); len(got) != 0 {
		t.Fatalf("records after the reset = %+v, want none in the new conversation", got)
	}
	inTurn(m)

	if err := answerCard(t, svc, m, c, true); err != nil {
		t.Fatal(err)
	}
	if _, err := call.Call(t.Context(), c.Method, c.Params); err != nil {
		t.Fatal(err)
	}
	got := actions(t, svc, m)
	if len(got) != 1 || !slices.Equal(outcomes(got[0]), []string{protocol.AssistantActionApproved, protocol.AssistantActionSucceeded}) {
		t.Fatalf("records = %+v, want the new conversation's approval, then success", got)
	}
	if _, ok := m.actions.take(c.Method, c.Params); ok {
		t.Fatal("an approval is still held after its call")
	}
}

// resetCaller discards the conversation while a call is in flight.
type resetCaller struct {
	svc *Service
	m   *member
}

func (r resetCaller) Call(ctx context.Context, _ string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	r.m.op.Lock()
	defer r.m.op.Unlock()
	if err := r.svc.resetLocked(ctx, r.m, ReplaceNewConversation); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
	}
	return json.RawMessage(`{}`), nil
}

func TestRecordsOfADiscardedConversationAreDropped(t *testing.T) {
	svc, m, _ := newActionService(t)
	done := make(chan error, 1)
	go func() {
		done <- svc.approver(m)(t.Context(), protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Summary: "Stop session run-1", CreatedAt: time.Now()})
	}()
	pendingCards(t, svc, m)
	m.op.Lock()
	err := svc.resetLocked(t.Context(), m, ReplaceNewConversation)
	m.op.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); !errors.Is(err, errSessionEnded) {
		t.Fatalf("withdrawn card = %v, want only the withdrawal", err)
	}
	if got := actions(t, svc, m); len(got) != 0 {
		t.Fatalf("records after the reset = %+v, want none in the new conversation", got)
	}

	call := actionCaller{Caller: resetCaller{svc: svc, m: m}, s: svc, m: m}
	if _, err := call.Call(t.Context(), protocol.MethodRunPause, json.RawMessage(`{"run_id":"run-1"}`)); err != nil {
		t.Fatal(err)
	}
	if got := actions(t, svc, m); len(got) != 0 {
		t.Fatalf("records after a reset during the call = %+v, want none", got)
	}
	after := actionCaller{Caller: &actionServer{}, s: svc, m: m}
	if _, err := after.Call(t.Context(), protocol.MethodRunPause, json.RawMessage(`{"run_id":"run-1"}`)); err != nil {
		t.Fatal(err)
	}
	if got := actions(t, svc, m); len(got) != 1 {
		t.Fatalf("records = %+v, want the pause made in the new conversation", got)
	}
}

// cardFailCaller fails every call with a failure whose card shows more than
// the Assistant is told: card.
type cardFailCaller struct{ card string }

func (f cardFailCaller) Call(context.Context, string, json.RawMessage) (json.RawMessage, *protocol.Error) {
	return nil, protocol.DailyCardFailure(protocol.CodeConflict, "Stopped at step 2: the page left the host the card showed.", f.card)
}

// TestACardFailureShowsThePersonMoreThanTheAssistant: a failure of an
// approved browser card whose card shows more is recorded with the card's
// words, through the screen; the call returns the Assistant's.
func TestACardFailureShowsThePersonMoreThanTheAssistant(t *testing.T) {
	svc, m, _ := newActionService(t)
	c := protocol.AssistantConfirmation{Method: protocol.MethodDailyDrive, Summary: "Use the browser",
		Params: json.RawMessage(`{"action":"browser_steps","run_id":"r1","steps":[{"kind":"scroll","delta_y":10}]}`), CreatedAt: time.Now()}
	if err := answerCard(t, svc, m, c, true); err != nil {
		t.Fatal(err)
	}
	_, rpcErr := actionCaller{Caller: cardFailCaller{"Stopped at step 2: the page went to sso.example.test, not localhost:3000."}, s: svc, m: m}.Call(t.Context(), c.Method, c.Params)
	if rpcErr == nil || rpcErr.Message != "Stopped at step 2: the page left the host the card showed." {
		t.Fatalf("call = %+v, want the Assistant's words", rpcErr)
	}
	got := actions(t, svc, m)
	if len(got) != 1 || got[0][len(got[0])-1].Error != "Stopped at step 2: the page went to sso.example.test, not localhost:3000." {
		t.Fatalf("records = %+v, want the card's words", got)
	}
	if err := answerCard(t, svc, m, c, true); err != nil {
		t.Fatal(err)
	}
	token := "ghp_" + strings.Repeat("Zx9Qw8Er7Ty6", 3)
	_, _ = actionCaller{Caller: cardFailCaller{"Stopped at step 2: the page went to sso.example.test/?t=" + token + ", not localhost:3000."}, s: svc, m: m}.Call(t.Context(), c.Method, c.Params)
	got = actions(t, svc, m)
	if last := got[len(got)-1]; strings.Contains(last[len(last)-1].Error, token) || !strings.HasPrefix(last[len(last)-1].Error, "Stopped at step 2: the page went to") {
		t.Fatalf("records = %+v, want the card's words through the screen", got)
	}
}
