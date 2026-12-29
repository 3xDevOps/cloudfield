package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// carrySessions is carrytest.Sessions whose Needs you items are the fake
// scheduler's pending inputs, as the real scheduler's are: one shown again
// to another member moves to them.
type carrySessions struct {
	*carrytest.Sessions
	runs *fakeRuns
}

func (c carrySessions) ShowRequest(ctx context.Context, run domain.RunID, id, title string, to domain.MemberID, since time.Time) error {
	c.runs.mu.Lock()
	if c.runs.sudo == nil {
		c.runs.sudo = map[domain.RunID][]domain.RunInputRequest{}
	}
	if i := slices.IndexFunc(c.runs.sudo[run], func(in domain.RunInputRequest) bool { return in.ID == id }); i >= 0 {
		c.runs.sudo[run][i].For = to
	} else {
		c.runs.sudo[run] = append(c.runs.sudo[run], domain.RunInputRequest{ID: id, SessionID: domain.CarrySessionID, Kind: "permission", Title: title, For: to})
	}
	c.runs.mu.Unlock()
	return c.Sessions.ShowRequest(ctx, run, id, title, to, since)
}

func (c carrySessions) HideRequest(ctx context.Context, run domain.RunID, id string) error {
	c.runs.mu.Lock()
	c.runs.sudo[run] = slices.DeleteFunc(c.runs.sudo[run], func(in domain.RunInputRequest) bool { return in.ID == id })
	c.runs.mu.Unlock()
	return c.Sessions.HideRequest(ctx, run, id)
}

type liftEnv struct {
	*testEnv
	svc      *carry.Service
	marks    *carrytest.Marks
	sessions carrySessions
}

func newLiftEnv(t *testing.T) *liftEnv {
	t.Helper()
	c := &liftEnv{marks: &carrytest.Marks{}}
	c.testEnv = newTestEnv(t, func(cfg *Config) {
		cfg.Control = control.New(control.Config{})
	})
	c.svc = carry.NewService(c.db, c.marks, &carrytest.Sink{})
	c.sessions = carrySessions{Sessions: &carrytest.Sessions{Read: c.db.GetRun, Names: map[domain.MemberID]string{c.member.ID: "Ada"}}, runs: c.runs}
	c.svc.SetSessions(c.sessions)
	c.svc.SetMerger(&carrytest.Merger{Result: "merged"})
	c.srv.cfg.Carry = c.svc
	return c
}

// carried marks run's tree and records a sandbox start, confined or not.
func (c *liftEnv) carried(t *testing.T, run domain.RunID, confined bool, code reason.Reason) {
	t.Helper()
	c.marks.Mark(run, true)
	if err := c.db.RecordCarrySandbox(t.Context(), store.CarrySandbox{
		RunID: run, Sandbox: "sb-" + string(run) + string(code), Confined: confined, Reason: string(code), StartedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
}

// held stops run as a launch held for its owner stops it: needs attention,
// with the reason of a start refused as a carried session.
func (c *liftEnv) held(t *testing.T, run domain.RunID) {
	t.Helper()
	refusal := domain.SandboxNotStartedReasonPrefix + (&carry.HeldError{Reason: reason.Machine}).Error()
	if _, err := c.db.UpdateRunStatus(t.Context(), run, domain.RunNeedsAttention, refusal, "", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func (c *liftEnv) lifted(t *testing.T, run domain.RunID) bool {
	t.Helper()
	lifted, err := c.svc.Lifted(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return lifted
}

func TestLiftGateWalk(t *testing.T) {
	c := newLiftEnv(t)
	run := c.run.ID
	c.carried(t, run, true, "")
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	_, ann := addMember(t, c.testEnv, "Ann", domain.RoleAdmin, false)
	params := protocol.RunIDParams{RunID: string(run)}
	call := func(member domain.MemberID, method string) *protocol.Error {
		_, perr := callJSON(t, c.testEnv, member, method, params)
		return perr
	}
	denied := func(what string, perr *protocol.Error, message string) {
		t.Helper()
		if perr == nil || perr.Code != protocol.CodeDenied || (message != "" && perr.Message != message) {
			t.Fatalf("%s = %v, want CodeDenied %q", what, perr, message)
		}
	}
	notOwner := "carry.lift: permission denied: only Ada, whose GitHub login this session uses, can let it merge"

	perr := call(bob.ID, protocol.MethodCarryLift)
	if perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("another member lifts = %v, want CodeDenied", perr)
	}
	denied("a workspace admin lifts", call(ann.ID, protocol.MethodCarryLift), notOwner)
	raw, _ := json.Marshal(params)
	connector := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: c.member.ID, connector: "conn-1", device: "dev-1"})
	_, perr = c.srv.dispatch(connector, c.member.ID, protocol.MethodCarryLift, raw)
	denied("a connector lifts", perr, "")
	_, perr = c.srv.AssistantLocal(c.member.ID).Call(t.Context(), protocol.MethodCarryLift, raw)
	denied("the Assistant lifts", perr, "")
	if c.lifted(t, run) {
		t.Fatal("a refused caller lifted the tree")
	}

	denied("the owner lifts with no signed-in device", call(c.member.ID, protocol.MethodCarryLift),
		"carry.lift: only you can allow merging, from the Cloudfield app or the cloudfield CLI on a signed-in device")
	if c.lifted(t, run) {
		t.Fatal("a lift with no signed-in device lifted the tree")
	}
	device := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: c.member.ID, device: "dev-laptop"})
	if _, perr = c.srv.dispatch(device, c.member.ID, protocol.MethodCarryLift, raw); perr != nil {
		t.Fatalf("the owner lifts: %v", perr)
	}
	if l, lifted, err := c.db.CarryLifted(t.Context(), c.member.ID, run); err != nil || !lifted || l.LiftedDevice != "dev-laptop" || l.LiftedBy != c.member.ID {
		t.Fatalf("lift row %+v lifted %v err %v", l, lifted, err)
	}
	_, perr = c.srv.dispatch(device, c.member.ID, protocol.MethodCarryLift, raw)
	denied("a second lift", perr, "carry.lift: session "+string(run)+" may already merge")
	denied("another member undoes", call(ann.ID, protocol.MethodCarryLiftUndo),
		"carry.lift.undo: permission denied: only Ada, whose GitHub login this session uses, can let it merge")
	_, perr = c.srv.AssistantLocal(c.member.ID).Call(t.Context(), protocol.MethodCarryLiftUndo, raw)
	denied("the Assistant undoes", perr, "")
	if !c.lifted(t, run) {
		t.Fatal("a refused undo ended the lift")
	}

	// Stopping needs no signed-in device.
	if perr = call(c.member.ID, protocol.MethodCarryLiftUndo); perr != nil {
		t.Fatalf("the owner undoes with no signed-in device: %v", perr)
	}
	denied("a second undo", call(c.member.ID, protocol.MethodCarryLiftUndo), "carry.lift.undo: session "+string(run)+" is not allowed to merge")
	if c.lifted(t, run) {
		t.Fatal("undo left the tree lifted")
	}
	id, err := c.svc.RequestMerge(t.Context(), *c.run, c.ws.ID, carry.Request{PRNumber: 4, Base: "main"})
	if err != nil || id == "" {
		t.Fatalf("a merge after undo is a request: %q %v", id, err)
	}

	unconfined := &domain.Run{WorkspaceID: c.ws.ID, MemberID: c.member.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := c.db.CreateRun(t.Context(), unconfined); err != nil {
		t.Fatal(err)
	}
	c.carried(t, unconfined.ID, false, reason.Machine)
	raw, _ = json.Marshal(protocol.RunIDParams{RunID: string(unconfined.ID)})
	_, perr = c.srv.dispatch(device, c.member.ID, protocol.MethodCarryLift, raw)
	denied("a lift of a carried session running ordinary", perr, "lift: session "+string(unconfined.ID)+
		" is carried but runs as an ordinary session, with your GitHub login, because its VM is on another machine; it merges with that login, so there is nothing to allow")

	before := &domain.Run{WorkspaceID: c.ws.ID, MemberID: c.member.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := c.db.CreateRun(t.Context(), before); err != nil {
		t.Fatal(err)
	}
	c.carried(t, before.ID, false, "")
	raw, _ = json.Marshal(protocol.RunIDParams{RunID: string(before.ID)})
	_, perr = c.srv.dispatch(device, c.member.ID, protocol.MethodCarryLift, raw)
	denied("a lift of a session whose sandbox started before its mark", perr, "lift: session "+string(before.ID)+" is not a carried session")
}

// A lift or its undo from a page that shows another version of the tree's
// mark is refused as the conflict assistant.carry.set gives, with the mark
// as it is, and changes nothing; the version the page shows goes through
// and advances it.
func TestALiftOrUndoOfAMarkSeenEarlierIsAConflict(t *testing.T) {
	c := newLiftEnv(t)
	run := c.run.ID
	c.carried(t, run, true, "")
	ctx := t.Context()
	at := time.Now()
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{run}, "dev-phone", at); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.SetCarriedTree(ctx, store.CarryWrite{Member: c.member.ID, Run: run, To: store.CarriedAskFirst,
		Source: store.CarrySourcePerson, Device: "dev-phone", Version: 1, At: at}); err != nil {
		t.Fatal(err)
	}
	device := context.WithValue(ctx, connIdentityKey{}, connIdentity{member: c.member.ID, device: "dev-laptop"})
	call := func(method string, seen int) *protocol.Error {
		raw, _ := json.Marshal(protocol.CarryLiftParams{RunID: string(run), ExpectedVersion: &seen})
		_, perr := c.srv.dispatch(device, c.member.ID, method, raw)
		return perr
	}
	conflict := func(what string, perr *protocol.Error, version int) {
		t.Helper()
		var data protocol.RunCarry
		if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != "changed on another device: it is now ask me first on this one" {
			t.Fatalf("%s = %v, want the conflict", what, perr)
		}
		if err := json.Unmarshal(perr.Data, &data); err != nil || data.Mark != store.CarriedAskFirst || data.Version != version || data.RootRunID != string(run) {
			t.Fatalf("%s carries %+v (%v), want ask_first at version %d", what, data, err, version)
		}
	}

	conflict("a lift seen at version 1", call(protocol.MethodCarryLift, 1), 2)
	if c.lifted(t, run) {
		t.Fatal("a lift of a mark seen earlier lifted the tree")
	}
	if perr := call(protocol.MethodCarryLift, 2); perr != nil {
		t.Fatalf("a lift seen at version 2: %v", perr)
	}
	conflict("a lift seen at version 2 of the tree it lifted", call(protocol.MethodCarryLift, 2), 3)
	conflict("an undo seen at version 2, before the lift", call(protocol.MethodCarryLiftUndo, 2), 3)
	if !c.lifted(t, run) {
		t.Fatal("an undo of a mark seen earlier ended the lift")
	}
	if perr := call(protocol.MethodCarryLiftUndo, 3); perr != nil {
		t.Fatalf("an undo seen at version 3: %v", perr)
	}
	if c.lifted(t, run) {
		t.Fatal("the undo left the tree lifted")
	}
}

// A launch held for its owner holds one Needs you item: the request to
// start it.
func TestAHeldLaunchIsOneItemItsStartRequest(t *testing.T) {
	c := newLiftEnv(t)
	run := c.run.ID
	id, err := c.svc.RequestStart(t.Context(), *c.run, reason.LFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.store.UpdateRunStatus(t.Context(), run, domain.RunNeedsAttention,
		domain.SandboxNotStartedReasonPrefix+domain.CarriedOnlyReasonPrefix+" It cannot right now: a repository uses Git LFS.",
		domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	item, ok := attentionItems(t, c.testEnv, c.member.ID, protocol.AttentionListParams{})[run]
	if !ok || item.Request == nil || item.Request.ID != id {
		t.Fatalf("owner's Needs you item = %+v (shown %v), want the request %s", item, ok, id)
	}
}

// A start request's item carries its title in parts for its owner's own
// read: the question, why the session cannot start carried and the error
// of the start allowed before. The Assistant's read and a connector's have
// only the title.
func TestAStartRequestItemCarriesItsTitleInParts(t *testing.T) {
	c := newLiftEnv(t)
	c.srv.cfg.CarryAnswers = true
	c.srv.cfg.CarryAnswersOn = func(context.Context) bool { return true }
	run := c.run.ID
	ctx := t.Context()
	first, err := c.svc.RequestStart(ctx, *c.run, reason.LFS)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.db.DecideCarryRequest(ctx, first, string(carry.RequestAllowed), c.member.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = c.db.ConsumeCarryStart(ctx, run, time.Time{}); err != nil {
		t.Fatal(err)
	}
	const failed = "git checkout: error: <b>overwritten</b>"
	if err = c.db.FailCarryStart(ctx, run, failed); err != nil {
		t.Fatal(err)
	}
	id, err := c.svc.RequestStart(ctx, *c.run, reason.LFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.store.UpdateRunStatus(ctx, run, domain.RunNeedsAttention,
		domain.SandboxNotStartedReasonPrefix+domain.CarriedOnlyReasonPrefix+" It cannot right now: a repository uses Git LFS.",
		domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	item, ok := attentionItems(t, c.testEnv, c.member.ID, protocol.AttentionListParams{})[run]
	if !ok || item.Request == nil || item.Request.ID != id {
		t.Fatalf("owner's Needs you item = %+v (shown %v), want the request %s", item, ok, id)
	}
	row, err := c.db.GetRun(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	want := protocol.AttentionRequest{
		CarryQuestion: `Start "` + cmp.Or(row.Title, string(row.ID)) + `" as an ordinary session, with your GitHub login?`,
		CarryReason:   "It cannot start as a carried session: " + reason.LFS.Words() + ".",
		CarryFailed:   failed,
	}
	if got := item.Request; got.CarryQuestion != want.CarryQuestion || got.CarryReason != want.CarryReason || got.CarryFailed != want.CarryFailed {
		t.Fatalf("the item's parts = %q, %q, %q; want %q, %q, %q", got.CarryQuestion, got.CarryReason, got.CarryFailed, want.CarryQuestion, want.CarryReason, want.CarryFailed)
	}
	for name, l := range map[string]*Local{
		"assistant": c.srv.AssistantLocal(c.member.ID),
		"connector": c.srv.ConnectorLocal(ConnectorGrant{Member: c.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead}),
	} {
		raw, perr := l.Call(ctx, protocol.MethodAttentionList, json.RawMessage(`{}`))
		if perr != nil {
			t.Fatalf("%s: %+v", name, perr)
		}
		if !strings.Contains(string(raw), id) {
			t.Fatalf("the %s's read lists no request %s: %s", name, id, raw)
		}
		for _, field := range []string{"carry_question", "carry_reason", "carry_failed"} {
			if strings.Contains(string(raw), field) {
				t.Fatalf("the %s's read has %s: %s", name, field, raw)
			}
		}
	}
}

// With carried answers off, an ordinary session that waits on its owner
// has an item with no part of a start request and a status write with no
// hold time for its event.
func TestAnOrdinarySessionsItemAndStatusCarryNoStartParts(t *testing.T) {
	e := newTestEnv(t, nil)
	stamp, err := e.db.UpdateRunStatus(t.Context(), e.run.ID, domain.RunNeedsAttention, "The tests need a database URL.", domain.ActivityNeedsYou, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stamp.HeldSince != nil {
		t.Fatalf("the status write's hold time = %s, want none", stamp.HeldSince)
	}
	id := askOwner(t, questionService(t, e), e.run.ID, "k1", protocol.CoordQuestionChoice{})
	card, err := json.Marshal(protocol.AssistantConfirmation{ID: "card-answer", Method: protocol.MethodQuestionAnswer,
		Daily: &protocol.DailyCard{Title: "Answer the question", Target: protocol.DailyTarget{Kind: protocol.DailyTargetQuestion, ID: id, Label: "Fix login"}}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err = e.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: "card-answer", MemberID: e.member.ID, Method: protocol.MethodQuestionAnswer, Params: "{}",
		Card: string(card), Origin: "{}", State: protocol.AssistantCardPending, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodAttentionList, protocol.AttentionListParams{})
	if perr != nil {
		t.Fatalf("attention.list: %v", perr)
	}
	if !strings.Contains(string(raw), string(e.run.ID)) || !strings.Contains(string(raw), id) {
		t.Fatalf("Needs you lists no %s or its question %s: %s", e.run.ID, id, raw)
	}
	for _, field := range []string{"carry_question", "carry_reason", "carry_failed", "not_alone"} {
		if strings.Contains(string(raw), field) {
			t.Fatalf("Needs you has %s: %s", field, raw)
		}
	}
}

// A carry request whose stored row no longer waits is no Needs you
// request, though it is still among the session's inputs.
func TestAWithdrawnCarryRequestIsNoNeedsYouRequest(t *testing.T) {
	c := newLiftEnv(t)
	run := c.run.ID
	id, err := c.svc.RequestStart(t.Context(), *c.run, reason.LFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.store.UpdateRunStatus(t.Context(), run, domain.RunNeedsAttention,
		domain.SandboxNotStartedReasonPrefix+domain.CarriedOnlyReasonPrefix+" It cannot right now: a repository uses Git LFS.",
		domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = c.db.WithdrawCarryStarts(t.Context(), run, time.Now()); err != nil {
		t.Fatal(err)
	}
	if item, ok := attentionItems(t, c.testEnv, c.member.ID, protocol.AttentionListParams{})[run]; ok && item.Request != nil && item.Request.ID == id {
		t.Fatalf("owner's Needs you item = %+v, want no withdrawn request", item)
	}
}

// A start request raised after a restart, for a launch held before it,
// waits on Needs you since the hold began, not since the request was
// written.
func TestAStartRequestRaisedAfterARestartWaitsSinceItsHold(t *testing.T) {
	c := newLiftEnv(t)
	run := c.run.ID
	ctx := t.Context()
	refusal := domain.SandboxNotStartedReasonPrefix + (&carry.HeldError{Reason: reason.LFS}).Error()
	if _, err := c.db.HoldRunForOwner(ctx, run, domain.RunNeedsAttention, refusal, domain.ActivityNeedsYou, nil, nil, string(reason.LFS)); err != nil {
		t.Fatal(err)
	}
	held, err := c.db.GetRun(ctx, run)
	if err != nil || held.HeldForOwnerAt == nil {
		t.Fatalf("the held launch: %+v, %v", held, err)
	}
	time.Sleep(10 * time.Millisecond)
	id, err := c.svc.RequestStart(ctx, *held, reason.LFS)
	if err != nil {
		t.Fatal(err)
	}
	item, ok := attentionItems(t, c.testEnv, c.member.ID, protocol.AttentionListParams{})[run]
	if !ok || item.Request == nil || item.Request.ID != id || item.Since != since(held.HeldForOwnerAt) {
		t.Fatalf("owner's Needs you item = %+v (shown %v), want the request %s waiting since %s", item, ok, id, since(held.HeldForOwnerAt))
	}
}

// The start request's wait on Needs you and the session's status age read
// the same stored hold time, through a later write with a new reason, and
// the session's age is its stop's once it is stopped.
func TestAHeldStartsCardAndSessionShowOneWait(t *testing.T) {
	c := newLiftEnv(t)
	run := c.run.ID
	ctx := t.Context()
	refusal := domain.SandboxNotStartedReasonPrefix + (&carry.HeldError{Reason: reason.LFS}).Error()
	if _, err := c.db.HoldRunForOwner(ctx, run, domain.RunNeedsAttention, refusal, domain.ActivityNeedsYou, nil, nil, string(reason.LFS)); err != nil {
		t.Fatal(err)
	}
	held, err := c.db.GetRun(ctx, run)
	if err != nil || held.HeldForOwnerAt == nil {
		t.Fatalf("the held launch: %+v, %v", held, err)
	}
	if _, err = c.svc.RequestStart(ctx, *held, reason.LFS); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if _, err = c.store.UpdateRunStatus(ctx, run, domain.RunNeedsAttention, refusal+" Again.", domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	age := func() string {
		t.Helper()
		raw, perr := callJSON(t, c.testEnv, c.member.ID, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run)})
		if perr != nil {
			t.Fatal(perr)
		}
		var got protocol.RunResult
		if jerr := json.Unmarshal(raw, &got); jerr != nil || got.Run.StatusChangedAt == nil {
			t.Fatalf("run.get = %s, %v", raw, jerr)
		}
		return *got.Run.StatusChangedAt
	}
	item, ok := attentionItems(t, c.testEnv, c.member.ID, protocol.AttentionListParams{})[run]
	if !ok || item.Request == nil {
		t.Fatalf("owner's Needs you item = %+v (shown %v), want the start request", item, ok)
	}
	// run.get's times are whole seconds.
	second := func(at string) time.Time {
		t.Helper()
		parsed, perr := time.Parse(time.RFC3339Nano, at)
		if perr != nil {
			t.Fatal(perr)
		}
		return parsed.Truncate(time.Second)
	}
	want := held.HeldForOwnerAt.Truncate(time.Second)
	if card, shown := second(item.Since), second(age()); !card.Equal(want) || !shown.Equal(want) {
		t.Fatalf("the card waits since %s and the session since %s, want both since the hold, %s", card, shown, want)
	}
	time.Sleep(time.Second)
	ended := time.Now()
	if _, err = c.store.UpdateRunStatus(ctx, run, domain.RunAbandoned, "killed", "", nil, &ended); err != nil {
		t.Fatal(err)
	}
	if shown := second(age()); shown.Equal(want) {
		t.Fatalf("the stopped session's age is still the hold's, %s", shown)
	}
}

func TestCarryRequestReachesAuthorizedResponder(t *testing.T) {
	c := newLiftEnv(t)
	run := c.run.ID
	c.carried(t, run, true, "")
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	// Bob controls the session; the request still goes to its tree's owner.
	if _, _, err := c.srv.cfg.Control.Acquire(string(run), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	labels := map[carry.RequestKind][2]string{
		carry.RequestMerge:       {"Merge", "Not now"},
		carry.RequestForcePush:   {"Force push", "Keep history"},
		carry.RequestGitHubLogin: {"Connect GitHub", "Not now"},
		carry.RequestPublish:     {"Publish myself", "Not now"},
		carry.RequestProtected:   {"Publish myself", "Not now"},
		carry.RequestStart:       {"Start with my GitHub login", "Keep it stopped"},
	}
	for _, kind := range []carry.RequestKind{carry.RequestMerge, carry.RequestForcePush, carry.RequestGitHubLogin, carry.RequestPublish, carry.RequestProtected, carry.RequestStart} {
		t.Run(string(kind), func(t *testing.T) {
			if kind == carry.RequestStart {
				c.held(t, run)
			}
			id, err := c.svc.Raise(t.Context(), carry.Request{RunID: run, WorkspaceID: c.ws.ID, Kind: kind,
				Ref: "refs/heads/" + c.run.Branch, Old: "o1", New: "n1", PRNumber: 3, Base: "main"})
			if err != nil {
				t.Fatal(err)
			}
			pushes := c.sessions.Pushes()
			if last := pushes[len(pushes)-1]; last.ID != id || last.To != c.member.ID {
				t.Fatalf("push = %+v, want %s to the owner", last, id)
			}
			item, ok := attentionItems(t, c.testEnv, c.member.ID, protocol.AttentionListParams{})[run]
			if !ok || item.Request == nil || item.Request.ID != id || len(item.Request.Options) != 2 ||
				item.Request.Options[0].ID != domain.SudoAllow || item.Request.Options[1].ID != domain.SudoDeny {
				t.Fatalf("owner's Needs you item = %+v (shown %v)", item, ok)
			}
			if !item.Request.Carry || item.Request.CarryKind != string(kind) {
				t.Fatalf("a carry request's item is not marked carry, with kind %s: %+v", kind, item.Request)
			}
			if got := [2]string{item.Request.Options[0].Label, item.Request.Options[1].Label}; got != labels[kind] {
				t.Fatalf("options %v, want %v", got, labels[kind])
			}
			if bobItem, ok := attentionItems(t, c.testEnv, bob.ID, protocol.AttentionListParams{})[run]; ok && bobItem.Request != nil && bobItem.Request.ID == id {
				t.Fatalf("the controller got the request to allow: %+v", bobItem)
			}
			respond := func(member domain.MemberID, option string) *protocol.Error {
				_, perr := carryCall(t, c.testEnv, fromDevice(t, member), member, protocol.MethodRunInputRespond,
					protocol.RunInputRespondParams{RunID: string(run), RequestID: id, OptionID: option})
				return perr
			}
			if perr := respond(bob.ID, domain.SudoAllow); perr == nil || perr.Code != protocol.CodeDenied {
				t.Fatalf("the controller allows = %v, want CodeDenied", perr)
			}
			raw, _ := json.Marshal(protocol.RunInputRespondParams{RunID: string(run), RequestID: id, OptionID: domain.SudoAllow})
			if _, perr := c.srv.AssistantLocal(c.member.ID).Call(t.Context(), protocol.MethodRunInputRespond, raw); perr == nil {
				t.Fatal("the Assistant answered a carried session's request")
			}
			denier := bob.ID
			if kind == carry.RequestStart {
				if perr := respond(bob.ID, domain.SudoDeny); perr == nil || perr.Code != protocol.CodeDenied {
					t.Fatalf("the controller keeps the session stopped = %v, want CodeDenied", perr)
				}
				denier = c.member.ID
			}
			if perr := respond(denier, domain.SudoDeny); perr != nil {
				t.Fatalf("%s says not now: %v", denier, perr)
			}
			if _, still := attentionItems(t, c.testEnv, c.member.ID, protocol.AttentionListParams{})[run]; still {
				t.Fatal("a decided request still shows")
			}
		})
	}

	t.Run("two waiting requests are two items", func(t *testing.T) {
		var ids []string
		for _, kind := range []carry.RequestKind{carry.RequestForcePush, carry.RequestPublish} {
			id, err := c.svc.Raise(t.Context(), carry.Request{RunID: run, WorkspaceID: c.ws.ID, Kind: kind,
				Ref: "refs/heads/" + c.run.Branch, Old: "o1", New: "n1"})
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		raw, perr := callJSON(t, c.testEnv, c.member.ID, protocol.MethodAttentionList, protocol.AttentionListParams{})
		if perr != nil {
			t.Fatalf("attention.list: %v", perr)
		}
		var result protocol.AttentionListResult
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		var shown []string
		for _, item := range result.Items {
			if item.RunID == string(run) && item.Request != nil && item.Since != "" {
				shown = append(shown, item.Request.ID)
			}
		}
		slices.Sort(shown)
		slices.Sort(ids)
		if !slices.Equal(shown, ids) {
			t.Fatalf("items %v, want one each for %v", shown, ids)
		}
	})
}

// TestOnlyTheOwnerAnswersAStartRequest answers a request to start a carried
// session on each path a person or a connector answers by: run.input.respond
// from a signed-in device, the CLI on a device with no sign-in of its own,
// which only keeps the session stopped, a push action, which only keeps
// the session stopped, and a connector, which answers for nobody. Only the
// tree's owner answers, and starts it only from a signed-in device.
func TestOnlyTheOwnerAnswersAStartRequest(t *testing.T) {
	c := newLiftEnv(t)
	run := c.run.ID
	c.carried(t, run, true, "")
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	_, ann := addMember(t, c.testEnv, "Ann", domain.RoleAdmin, false)
	if _, _, err := c.srv.cfg.Control.Acquire(string(run), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	c.held(t, run)
	ctxOf := func(id connIdentity) func(domain.MemberID) context.Context {
		return func(member domain.MemberID) context.Context {
			id.member = member
			return context.WithValue(t.Context(), connIdentityKey{}, id)
		}
	}
	for _, path := range []struct {
		name    string
		ctx     func(domain.MemberID) context.Context
		options []string
		owner   bool
	}{
		{"run.input.respond", ctxOf(connIdentity{device: "dev-laptop"}), []string{domain.SudoAllow, domain.SudoDeny}, true},
		{"the CLI on an unsigned device, starting it", ctxOf(connIdentity{}), []string{domain.SudoAllow}, false},
		{"the CLI on an unsigned device, keeping it stopped", ctxOf(connIdentity{}), []string{domain.SudoDeny}, true},
		{"a push action", ctxOf(connIdentity{device: "dev-phone"}), []string{domain.SudoDeny}, true},
		{"a connector", ctxOf(connIdentity{connector: "conn-1", device: "dev-1",
			scopes: []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}}), []string{domain.SudoAllow, domain.SudoDeny}, false},
	} {
		t.Run(path.name, func(t *testing.T) {
			for _, option := range path.options {
				id, err := c.svc.RequestStart(t.Context(), *c.run, reason.Machine)
				if err != nil {
					t.Fatal(err)
				}
				answer := func(member domain.MemberID) *protocol.Error {
					raw, _ := json.Marshal(protocol.RunInputRespondParams{RunID: string(run), RequestID: id, OptionID: option})
					_, perr := c.srv.dispatch(path.ctx(member), member, protocol.MethodRunInputRespond, raw)
					return perr
				}
				for _, who := range []*domain.Member{bob, ann} {
					if perr := answer(who.ID); perr == nil || path.owner && perr.Code != protocol.CodeDenied {
						t.Fatalf("%s answers %s = %v, want a refusal", who.DisplayName, option, perr)
					}
				}
				perr := answer(c.member.ID)
				switch {
				case path.owner && perr != nil:
					t.Fatalf("the owner answers %s: %v", option, perr)
				case !path.owner && perr == nil:
					t.Fatalf("the owner answers %s through %s, want a refusal", option, path.name)
				}
				row, err := c.db.GetCarryRequest(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				if answered := row.State != string(carry.RequestWaiting); answered != path.owner || answered && row.DecidedBy != c.member.ID {
					t.Fatalf("request %+v after the answers, want it answered by the owner only on a path that answers", row)
				}
				if !path.owner {
					if _, err = c.svc.Decide(t.Context(), run, id, false, carry.Caller{Member: c.member.ID, Device: "dev-laptop", Person: true}); err != nil {
						t.Fatal(err)
					}
				}
				// The start the owner allowed takes its allowance, as a
				// start of the session does, before the next request.
				if row.State == string(carry.RequestAllowed) {
					if ok, terr := c.svc.TakeStart(t.Context(), run); terr != nil || !ok {
						t.Fatalf("the allowed start takes its allowance: %v, %v", ok, terr)
					}
				}
			}
		})
	}
}

func TestCarryAttentionShowsBoundTarget(t *testing.T) {
	c := newLiftEnv(t)
	run := c.run.ID
	c.carried(t, run, true, "")
	id, err := c.svc.RequestMerge(t.Context(), *c.run, c.ws.ID, carry.Request{PRNumber: 7, Repository: "acme/app",
		Head: "0123456789abcdef", Base: "main", Login: "ada-gh", MergeMethod: "squash"})
	if err != nil {
		t.Fatal(err)
	}
	item, ok := attentionItems(t, c.testEnv, c.member.ID, protocol.AttentionListParams{})[run]
	if !ok || item.Request == nil || item.Request.ID != id {
		t.Fatalf("owner's Needs you item = %+v (shown %v)", item, ok)
	}
	if want := "Merge acme/app#7 at 0123456 into main (squash, as ada-gh)"; item.Request.Title != want {
		t.Fatalf("title %q, want %q", item.Request.Title, want)
	}
}

// A held start held again for another reason replaces its waiting start
// request: the new one says the newest reason in its item, its push title
// and the note of its allow, and waits since the first; an allow of the
// one it replaced is refused, and an allow of the new one starts the
// session. Held again for the same reason, nothing is shown again.
func TestAStartRequestShowsTheReasonOfTheNewestHeldStart(t *testing.T) {
	c := newLiftEnv(t)
	c.srv.cfg.CarryAnswers = true
	c.srv.cfg.CarryAnswersOn = func(context.Context) bool { return true }
	started := startedRuns{started: make(chan domain.RunID, 1)}
	c.svc.SetStarter(started)
	run := c.run.ID
	ctx := t.Context()
	first, err := c.svc.RequestStart(ctx, *c.run, reason.CIUnknown)
	if err != nil {
		t.Fatal(err)
	}
	waited, err := c.svc.Get(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	id, err := c.svc.RequestStart(ctx, *c.run, reason.LFS)
	if err != nil {
		t.Fatal(err)
	}
	if id == first {
		t.Fatalf("held again for another reason, the start request is still %s", first)
	}
	if _, err = c.store.UpdateRunStatus(ctx, run, domain.RunNeedsAttention,
		domain.SandboxNotStartedReasonPrefix+domain.CarriedOnlyReasonPrefix+" It cannot right now: a repository uses Git LFS.",
		domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	newest := "It cannot start as a carried session: " + reason.LFS.Words() + "."
	item, ok := attentionItems(t, c.testEnv, c.member.ID, protocol.AttentionListParams{})[run]
	if !ok || item.Request == nil || item.Request.ID != id || item.Request.CarryReason != newest || item.Since != since(&waited.CreatedAt) {
		t.Fatalf("owner's Needs you item = %+v (shown %v); want the request %s saying %q, waiting since %s", item, ok, id, newest, since(&waited.CreatedAt))
	}
	var titles []string
	for _, in := range c.runs.PendingInputs(run) {
		if in.SessionID == domain.CarrySessionID {
			titles = append(titles, in.ID+": "+in.Title)
		}
	}
	if len(titles) != 1 || !strings.HasPrefix(titles[0], id+": ") || !strings.Contains(titles[0], newest) {
		t.Fatalf("the shown carry requests are %q; want only %s, titled with %q", titles, id, newest)
	}
	shown := len(c.sessions.Pushes())
	if again, err := c.svc.RequestStart(ctx, *c.run, reason.LFS); err != nil || again != id || len(c.sessions.Pushes()) != shown {
		t.Fatalf("held again for the same reason: request %s, %v, %d shows; want %s and no new show", again, err, len(c.sessions.Pushes())-shown, id)
	}
	answer := func(request string) *protocol.Error {
		raw, _ := json.Marshal(protocol.RunInputRespondParams{RunID: string(run), RequestID: request, OptionID: domain.SudoAllow})
		answerCtx := context.WithValue(ctx, connIdentityKey{}, connIdentity{member: c.member.ID, device: "dev-laptop"})
		_, perr := c.srv.dispatch(answerCtx, c.member.ID, protocol.MethodRunInputRespond, raw)
		return perr
	}
	if perr := answer(first); perr == nil {
		t.Fatal("an allow of the replaced start request was taken")
	}
	select {
	case <-started.started:
		t.Fatal("an allow of the replaced start request started the session")
	default:
	}
	if perr := answer(id); perr != nil {
		t.Fatalf("allow the newest start request: %v", perr)
	}
	select {
	case got := <-started.started:
		if got != run {
			t.Fatalf("the allow started %s; want %s", got, run)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the allow of the newest start request started nothing")
	}
	notes := c.sessions.Notes()
	if len(notes) == 0 || !strings.Contains(notes[len(notes)-1].Text, reason.LFS.Words()) {
		t.Fatalf("the timeline notes are %+v; want the allow's note to name %q", notes, reason.LFS.Words())
	}
}
