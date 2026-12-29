package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// fakeTurns holds, per fakeRuns, the turn each run is in.
var fakeTurns sync.Map

func (f *fakeRuns) CurrentTurn(run domain.RunID) (time.Time, bool) {
	turns, _ := fakeTurns.Load(f)
	byRun, _ := turns.(map[domain.RunID]time.Time)
	at, ok := byRun[run]
	return at, ok
}

func (f *fakeRuns) setTurn(t *testing.T, run domain.RunID, at time.Time) {
	t.Helper()
	turns := map[domain.RunID]time.Time{}
	if !at.IsZero() {
		turns[run] = at
	}
	fakeTurns.Store(f, turns)
	t.Cleanup(func() { fakeTurns.Delete(f) })
}

// fakeShown holds, per fakeRuns, the branches each RetryPublishAsShown
// was given.
var fakeShown sync.Map

func (f *fakeRuns) RetryPublishAsShown(ctx context.Context, run *domain.Run, shown []protocol.RepublishBranch) ([]protocol.PublishRefusal, error) {
	got, _ := fakeShown.LoadOrStore(f, &[][]protocol.RepublishBranch{})
	all, _ := got.(*[][]protocol.RepublishBranch)
	f.mu.Lock()
	*all = append(*all, shown)
	f.mu.Unlock()
	return f.RetryPublish(ctx, run)
}

func assistantCall(t *testing.T, e *testEnv, member domain.MemberID, method string, params any) *protocol.Error {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	_, perr := e.srv.AssistantLocal(member).Call(t.Context(), method, raw)
	return perr
}

// TestDailyLaunchCancelOwnOnly: the Assistant cancels only its member's own
// waiting launch; a super admin's cancel of another member's is a person's.
func TestDailyLaunchCancelOwnOnly(t *testing.T) {
	scoped := newScopedTestEnv(t, nil)
	scoped.runs.admitInto = scoped.store
	scoped.setRoom(false)
	e := waitEnv{scoped, t}
	_, admin := addMember(t, e.testEnv, "Root", domain.RoleSuperAdmin, false)
	w, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", Wait: true})
	if perr != nil || w.Waiting == nil {
		t.Fatalf("launch = %+v, %v", w, perr)
	}
	cancel := protocol.LaunchWaitingCancelParams{ID: w.Waiting.ID}
	want := "launch.waiting.cancel: the Assistant cancels only your own waiting launches"
	if perr := assistantCall(t, e.testEnv, admin.ID, protocol.MethodLaunchWaitingCancel, cancel); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
		t.Fatalf("a super admin's Assistant cancelling another member's launch = %v, want %q", perr, want)
	}
	if list := e.listed(e.member.ID); len(list) != 1 || list[0].State != "waiting" {
		t.Fatalf("the launch after the refused cancel = %+v, want it still waiting", list)
	}
	if perr := assistantCall(t, e.testEnv, e.member.ID, protocol.MethodLaunchWaitingCancel, cancel); perr != nil {
		t.Fatalf("the member's own Assistant cancelling their launch = %v", perr)
	}
	if in := e.intent(w.Waiting.ID); in.State != domain.IntentCancelled {
		t.Fatalf("the launch after its member's cancel = %+v, want it cancelled", in)
	}
}

// TestDailyCancelLaunchShowsWholeTask: a waiting launch's whole task, as
// its request keeps it, is listed only to the member who made it.
func TestDailyCancelLaunchShowsWholeTask(t *testing.T) {
	scoped := newScopedTestEnv(t, nil)
	scoped.runs.admitInto = scoped.store
	scoped.setRoom(false)
	e := waitEnv{scoped, t}
	_, admin := addMember(t, e.testEnv, "Root", domain.RoleSuperAdmin, false)
	task := "triage the flaky test\n" + strings.Repeat("step ", 100)
	w, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: task, Wait: true})
	if perr != nil || w.Waiting == nil {
		t.Fatalf("launch = %+v, %v", w, perr)
	}
	whole := protocol.LaunchWaitingListParams{ID: w.Waiting.ID, WholeTask: true}
	raw, perr := callJSON(t, e.testEnv, e.member.ID, protocol.MethodLaunchWaitingList, whole)
	var got protocol.LaunchWaitingListResult
	if perr != nil || json.Unmarshal(raw, &got) != nil || len(got.Waiting) != 1 || got.Waiting[0].Task != task {
		t.Fatalf("the whole task for its member = %s, %v; want %q", raw, perr, task)
	}
	if _, perr = callJSON(t, e.testEnv, admin.ID, protocol.MethodLaunchWaitingList, whole); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("the whole task for a super admin = %v, want not found", perr)
	}
	if _, perr = callJSON(t, e.testEnv, e.member.ID, protocol.MethodLaunchWaitingList, protocol.LaunchWaitingListParams{WholeTask: true}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("the whole task of no launch = %v, want invalid params", perr)
	}
}

// TestDailyReleaseRefusedWhileOtherControls: the Assistant, which holds no
// control, frees a sandbox only while no other member holds the session's
// control; a person's release is unchanged.
func TestDailyReleaseRefusedWhileOtherControls(t *testing.T) {
	e, run := newACPEnv(t)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	released := fmt.Sprintf("release:%s:%s:sandbox-1", run.ID, e.member.ID)
	release := protocol.RunReleaseParams{RunID: string(run.ID), Sandbox: "sandbox-1"}
	if perr := assistantCall(t, e, e.member.ID, protocol.MethodRunRelease, release); perr != nil || e.runs.count(released) != 1 {
		t.Fatalf("the Assistant's release with nobody in control = %v, %d releases", perr, e.runs.count(released))
	}
	writer, _, err := e.srv.Local(bob.ID).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(run.ID), Write: true, ControlSessionID: "bob-tab"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	want := fmt.Sprintf("run.release: Bob controls session %s, so its sandbox is theirs to release; ask them, or take control in the dashboard", run.ID)
	if perr := assistantCall(t, e, e.member.ID, protocol.MethodRunRelease, release); perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want {
		t.Fatalf("the Assistant's release while Bob controls the session = %v, want %q", perr, want)
	}
	if e.runs.count(released) != 1 {
		t.Fatal("the refused release reached the scheduler")
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunRelease, protocol.RunIDParams{RunID: string(run.ID)}); perr != nil || e.runs.count(fmt.Sprintf("release:%s:%s", run.ID, e.member.ID)) != 1 {
		t.Fatalf("a person's release while Bob controls the session = %v; want it run as before", perr)
	}
}

// TestDailyReleaseNamesItsSandbox: the Assistant's release names the
// sandbox its card showed, and the scheduler frees only that one.
func TestDailyReleaseNamesItsSandbox(t *testing.T) {
	e, run := newACPEnv(t)
	want := "run.release: sandbox is required from the Assistant: it frees only the sandbox its card showed"
	if perr := assistantCall(t, e, e.member.ID, protocol.MethodRunRelease, protocol.RunIDParams{RunID: string(run.ID)}); perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != want {
		t.Fatalf("the Assistant's release naming no sandbox = %v, want %q", perr, want)
	}
	e.runs.setErr(scheduler.ErrSandboxChanged)
	want = fmt.Sprintf("run.release: session %s has another sandbox than the card showed; nothing was freed", run.ID)
	if perr := assistantCall(t, e, e.member.ID, protocol.MethodRunRelease, protocol.RunReleaseParams{RunID: string(run.ID), Sandbox: "sandbox-1"}); perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want {
		t.Fatalf("the Assistant's release of a replaced sandbox = %v, want %q", perr, want)
	}
}

// TestDailyInterruptStopsOnlyTheTurnItNames: run.get shows the turn a
// session is in; an interrupt naming a turn stops only that one, and the
// Assistant's always names one.
func TestDailyInterruptStopsOnlyTheTurnItNames(t *testing.T) {
	e, run := newACPEnv(t)
	turnA := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	startedA := turnA.Format(time.RFC3339Nano)
	e.runs.setTurn(t, run.ID, turnA)
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run.ID)})
	var got protocol.RunResult
	if perr != nil || json.Unmarshal(raw, &got) != nil || got.Run.TurnStartedAt == nil || *got.Run.TurnStartedAt != startedA {
		t.Fatalf("run.get = %s, %v; want turn_started_at %s", raw, perr, startedA)
	}
	stopped := fmt.Sprintf("interrupt:%s:%s", run.ID, e.member.ID)
	if perr := assistantCall(t, e, e.member.ID, protocol.MethodRunInterrupt, protocol.RunIDParams{RunID: string(run.ID)}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("the Assistant's interrupt naming no turn = %v, want it refused", perr)
	}
	e.runs.setTurn(t, run.ID, turnA.Add(time.Minute))
	if perr := assistantCall(t, e, e.member.ID, protocol.MethodRunInterrupt, protocol.RunInterruptParams{RunID: string(run.ID), Turn: startedA}); perr == nil || perr.Code != protocol.CodeConflict ||
		!strings.Contains(perr.Message, "not the turn started "+startedA) {
		t.Fatalf("an interrupt of turn A while turn B runs = %v, want a conflict", perr)
	}
	e.runs.setTurn(t, run.ID, time.Time{})
	if perr := assistantCall(t, e, e.member.ID, protocol.MethodRunInterrupt, protocol.RunInterruptParams{RunID: string(run.ID), Turn: startedA}); perr == nil || perr.Code != protocol.CodeInvalidState {
		t.Fatalf("an interrupt of turn A with no turn running = %v, want it refused", perr)
	}
	if e.runs.count(stopped) != 0 {
		t.Fatal("a refused interrupt reached the scheduler")
	}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodRunInterrupt, protocol.RunIDParams{RunID: string(run.ID)}); perr != nil || e.runs.count(stopped) != 1 {
		t.Fatalf("a person's interrupt naming no turn = %v, want it run as before", perr)
	}
	e.runs.setTurn(t, run.ID, turnA)
	if perr := assistantCall(t, e, e.member.ID, protocol.MethodRunInterrupt, protocol.RunInterruptParams{RunID: string(run.ID), Turn: startedA}); perr != nil || e.runs.count(stopped) != 2 {
		t.Fatalf("the Assistant's interrupt of the turn it names = %v", perr)
	}
}

// TestDailyRepublishRunsOnlyFromItsCard: the Assistant publishes a
// session's branches again only as the call of a running card a person
// approved for that session; with no card, another card, or a card not
// running, nothing is tried. A person's own call is unchanged.
func TestDailyRepublishRunsOnlyFromItsCard(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	ended := createRunWithStatus(t, e, domain.RunAbandoned)
	shown := []protocol.RepublishBranch{{Branch: "cloudfield/x", Head: "abc123", Outcome: "push-failed", Retry: true}}
	params, err := json.Marshal(protocol.RunRepublishParams{RunID: string(ended.ID), Branches: shown})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fakeShown.Delete(e.runs) })
	assistant := e.srv.AssistantLocal(e.member.ID)
	card := func(id, method, state, params string) context.Context {
		now := time.Now()
		if err := e.db.AddAssistantCard(ctx, &store.AssistantCard{ID: id, MemberID: e.member.ID, Method: method,
			Params: params, Card: "{}", Origin: "{}", State: state, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		return grants.WithVoucher(ctx, grants.Voucher{Card: id})
	}
	tried := func() int {
		e.runs.mu.Lock()
		defer e.runs.mu.Unlock()
		return len(e.runs.republished)
	}
	want := "run.republish: the Assistant runs this only from a card you approve in the Cloudfield app"
	for name, ctx := range map[string]context.Context{
		"no card":         ctx,
		"a running turn":  grants.WithVoucher(ctx, grants.Voucher{Turn: "entry-1"}),
		"an unknown card": grants.WithVoucher(ctx, grants.Voucher{Card: "card-none"}),
		"a pending card":  card("card-pending", protocol.MethodRunRepublish, protocol.AssistantCardPending, string(params)),
		"another session": card("card-other", protocol.MethodRunRepublish, protocol.AssistantCardRunning, `{"run_id":"run-other"}`),
		"another method":  card("card-discard", protocol.MethodRunDiscard, protocol.AssistantCardRunning, string(params)),
	} {
		if _, perr := assistant.Call(ctx, protocol.MethodRunRepublish, params); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
			t.Fatalf("the Assistant's run.republish with %s = %v; want %q", name, perr, want)
		}
	}
	if tried() != 0 {
		t.Fatalf("refused calls tried %d publishes", tried())
	}
	bare := `{"run_id":"` + string(ended.ID) + `"}`
	if _, perr := assistant.Call(card("card-bare", protocol.MethodRunRepublish, protocol.AssistantCardRunning, bare), protocol.MethodRunRepublish, json.RawMessage(bare)); perr == nil ||
		perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "branches is required") {
		t.Fatalf("the Assistant's run.republish naming no branches = %v, want it refused", perr)
	}
	if tried() != 0 {
		t.Fatalf("refused calls tried %d publishes", tried())
	}
	if _, perr := assistant.Call(card("card-running", protocol.MethodRunRepublish, protocol.AssistantCardRunning, string(params)), protocol.MethodRunRepublish, params); perr != nil || tried() != 1 {
		t.Fatalf("the Assistant's run.republish of its approved card = %v, %d tries", perr, tried())
	}
	got, _ := fakeShown.Load(e.runs)
	if all, _ := got.(*[][]protocol.RepublishBranch); all == nil || len(*all) != 1 || len((*all)[0]) != 1 || (*all)[0][0] != shown[0] {
		t.Fatalf("the branches the try was given = %v, want the card's %v", got, shown)
	}
	if _, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodRunRepublish, params); perr != nil || tried() != 2 {
		t.Fatalf("a person's run.republish = %v, %d tries", perr, tried())
	}
}
