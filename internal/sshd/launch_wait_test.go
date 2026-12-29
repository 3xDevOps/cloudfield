package sshd

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

var errTestNoRoom = fmt.Errorf("%w: 100 available bytes; reserve 200 bytes", scheduler.ErrMemoryPressure)

type waitEnv struct {
	*testEnv
	t *testing.T
}

func newWaitEnv(t *testing.T) waitEnv {
	e := newTestEnv(t, nil)
	e.runs.admitInto = e.store
	e.setRoom(false)
	return waitEnv{e, t}
}

func (e *testEnv) setRoom(room bool) {
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	e.runs.noRoom = errTestNoRoom
	if room {
		e.runs.noRoom = nil
	}
}

func (e waitEnv) launch(member domain.MemberID, p protocol.RunLaunchParams) (protocol.RunLaunchResult, *protocol.Error) {
	e.t.Helper()
	p.WorkspaceID, p.Harness = string(e.ws.ID), "claude"
	raw, perr := callJSON(e.t, e.testEnv, member, protocol.MethodRunLaunch, p)
	var result protocol.RunLaunchResult
	if perr == nil {
		if err := json.Unmarshal(raw, &result); err != nil {
			e.t.Fatal(err)
		}
	}
	return result, perr
}

func (e waitEnv) launches() int {
	n := 0
	for _, call := range e.runs.Calls() {
		if strings.HasPrefix(call, "launch:") {
			n++
		}
	}
	return n
}

func (e waitEnv) intent(id string) *domain.LaunchIntent {
	e.t.Helper()
	in, err := e.db.LaunchIntentRequest(e.t.Context(), domain.RunID(id))
	if err != nil {
		e.t.Fatal(err)
	}
	return in
}

func (e waitEnv) listed(member domain.MemberID) []protocol.LaunchWaiting {
	e.t.Helper()
	raw, perr := callJSON(e.t, e.testEnv, member, protocol.MethodLaunchWaitingList, protocol.LaunchWaitingListParams{})
	if perr != nil {
		e.t.Fatal(perr)
	}
	var out protocol.LaunchWaitingListResult
	if err := json.Unmarshal(raw, &out); err != nil {
		e.t.Fatal(err)
	}
	return out.Waiting
}

// A launch that asks to wait is kept when the server has no room, answers
// its key with the same waiting launch, and starts once there is room, as
// one session under the ID it was promised, from the base it was asked at.
func TestALaunchWithNoRoomWaitsAndStartsOnce(t *testing.T) {
	e := newWaitEnv(t)
	if _, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "no wait"}); perr == nil || perr.Code != protocol.CodeUnavailable || !strings.Contains(perr.Message, "insufficient host memory headroom") {
		t.Fatalf("a launch that does not ask to wait = %v, want the refusal it always got", perr)
	}
	first, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-1", Wait: true})
	if perr != nil || first.Waiting == nil || first.Run.ID != "" || first.Waiting.State != "waiting" || first.Waiting.Refusal != errTestNoRoom.Error() {
		t.Fatalf("a launch that asks to wait = %+v, %v; want it waiting with the refusal and no session", first, perr)
	}
	if _, err := e.db.GetRun(t.Context(), domain.RunID(first.Waiting.ID)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the reserved session ID before the start = %v, want no session", err)
	}
	tried := e.launches()
	again, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-1", Wait: true})
	if perr != nil || again.Waiting == nil || again.Waiting.ID != first.Waiting.ID {
		t.Fatalf("the same key again = %+v, %v; want the same waiting launch", again, perr)
	}
	// A caller that does not ask to wait never gets a result without a
	// session: it gets the refusal, and no second launch.
	if _, perr = e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-1"}); perr == nil || perr.Code != protocol.CodeUnavailable ||
		!strings.Contains(perr.Message, errTestNoRoom.Error()) || !strings.Contains(perr.Message, "is waiting for room") {
		t.Fatalf("the same key without wait = %v, want the refusal and that it waits", perr)
	}
	if e.launches() != tried {
		t.Fatalf("a retry of a waiting launch was tried %d more times, want none", e.launches()-tried)
	}
	if _, perr = e.launch(e.member.ID, protocol.RunLaunchParams{Task: "another", IdempotencyKey: "k-1", Wait: true}); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("the key with another task = %v, want a conflict", perr)
	}
	if list := e.listed(e.member.ID); len(list) != 1 || list[0].ID != first.Waiting.ID || list[0].Task != "wait" || list[0].IdempotencyKey != "k-1" {
		t.Fatalf("waiting launches listed = %+v", list)
	}

	// Still no room: it stays, with the latest refusal.
	created := e.intent(first.Waiting.ID).CreatedAt
	e.srv.startWaitingLaunches(t.Context(), created.Add(launchRetryEvery))
	if in := e.intent(first.Waiting.ID); in.State != domain.IntentWaiting || in.Attempts != 1 {
		t.Fatalf("after an attempt with no room = %+v, want it waiting, tried once", in)
	}

	e.setRoom(true)
	e.srv.startWaitingLaunches(t.Context(), created.Add(2*launchRetryEvery))
	in := e.intent(first.Waiting.ID)
	run, err := e.db.GetRun(t.Context(), in.ID)
	if err != nil || in.State != domain.IntentStarted || run.MemberID != e.member.ID || run.Task != "wait" || run.BaseCommit != in.Base.Commit {
		t.Fatalf("once there is room: intent %+v, session %+v, %v; want it started as that session from the kept base", in, run, err)
	}
	receipt, _, err := e.db.LaunchReceipt(t.Context(), e.member.ID, "k-1")
	if err != nil || receipt != in.ID {
		t.Fatalf("the key's receipt after the start = %q, %v; want the session", receipt, err)
	}
	counts, err := e.db.CapacityCounts(t.Context(), time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	counted := map[string]int64{}
	for _, c := range counts {
		counted[c.Kind+" "+c.Op+" "+c.Cause] += c.Count
	}
	if counted["wait launch "] != 1 || counted["wait-end launch started"] != 1 || len(counted) != 2 {
		t.Fatalf("counted = %v, want one wait and one wait that ended in a start", counted)
	}
	opts := e.runs.launchOptions[len(e.runs.launchOptions)-1]
	if !opts.Intent || opts.ReservedRunID != in.ID || !opts.Retry || opts.Queue || opts.Base == nil {
		t.Fatalf("the start's options = %+v, want the intent's ID, its base, and a retry", opts)
	}
	tried = e.launches()
	replay, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-1", Wait: true})
	if perr != nil || replay.Waiting != nil || replay.Run.ID != string(in.ID) || !replay.Replayed || e.launches() != tried {
		t.Fatalf("the key after the start = %+v, %v; want the session, replayed, and no second launch", replay, perr)
	}
	e.srv.startWaitingLaunches(t.Context(), created.Add(3*launchRetryEvery))
	if e.launches() != tried {
		t.Fatal("a started launch was tried again")
	}
	// The request is the session's now: the intent keeps none of it.
	if string(in.Params) != "" {
		t.Fatalf("a started launch still stores its request: %s", in.Params)
	}
}

// A launch asked for without a key offers none, and its ID is no key: a
// request that names it launches on its own.
func TestAKeylessWaitingLaunchAnswersToNoKey(t *testing.T) {
	e := newWaitEnv(t)
	w, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "no key", Wait: true})
	if perr != nil || w.Waiting == nil || w.Waiting.IdempotencyKey != "" {
		t.Fatalf("a keyless waiting launch = %+v, %v; want it waiting and offering no key", w, perr)
	}
	other, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "another task", IdempotencyKey: w.Waiting.ID, Wait: true})
	if perr != nil || other.Waiting == nil || other.Waiting.ID == w.Waiting.ID {
		t.Fatalf("a request keyed with that launch's ID = %+v, %v; want a launch of its own", other, perr)
	}
	e.setRoom(true)
	e.srv.startWaitingLaunches(t.Context(), time.Now().Add(launchRetryEvery))
	for _, id := range []string{w.Waiting.ID, other.Waiting.ID} {
		if in := e.intent(id); in.State != domain.IntentStarted {
			t.Fatalf("launch %s once there is room = %+v, want it started", id, in)
		}
	}
}

// Every check a fresh launch makes is made again when a waiting launch is
// tried: one whose member may no longer launch ends refused with that
// error, and the one behind it is still tried.
func TestAWaitingLaunchIsCheckedAgainWhenItStarts(t *testing.T) {
	e := newWaitEnv(t)
	_, member := addMember(t, e.testEnv, "Grace", domain.RoleCollaborator, false)
	lost, perr := e.launch(member.ID, protocol.RunLaunchParams{Task: "by a member who loses the right", Wait: true})
	if perr != nil || lost.Waiting == nil {
		t.Fatalf("launch = %+v, %v", lost, perr)
	}
	kept, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "behind it", Wait: true})
	if perr != nil || kept.Waiting == nil {
		t.Fatalf("launch = %+v, %v", kept, perr)
	}
	if _, err := e.db.SetMemberRole(t.Context(), member.ID, domain.RoleViewer, ""); err != nil {
		t.Fatal(err)
	}
	e.setRoom(true)
	e.srv.startWaitingLaunches(t.Context(), time.Now().Add(launchRetryEvery))
	in := e.intent(lost.Waiting.ID)
	if in.State != domain.IntentRefused || in.Refusal == "" || in.Refusal == errTestNoRoom.Error() {
		t.Fatalf("a waiting launch of a member who may no longer launch = %+v, want it refused with that error", in)
	}
	if _, err := e.db.GetRun(t.Context(), in.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("its session = %v, want none", err)
	}
	if list := e.listed(member.ID); len(list) != 1 || list[0].State != "refused" || list[0].Refusal != in.Refusal {
		t.Fatalf("what its member sees = %+v, want the refused launch with the error", list)
	}
	if got := e.intent(kept.Waiting.ID); got.State != domain.IntentStarted {
		t.Fatalf("the launch behind it = %+v, want it started", got)
	}
}

// A cancelled launch never starts, its key never launches again, and only
// its member or a super admin may cancel it.
func TestAWaitingLaunchIsCancelled(t *testing.T) {
	e := newWaitEnv(t)
	_, member := addMember(t, e.testEnv, "Grace", domain.RoleCollaborator, false)
	w, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-c", Wait: true})
	if perr != nil || w.Waiting == nil {
		t.Fatalf("launch = %+v, %v", w, perr)
	}
	cancel := protocol.LaunchWaitingCancelParams{ID: w.Waiting.ID}
	if _, perr := callJSON(t, e.testEnv, member.ID, protocol.MethodLaunchWaitingCancel, cancel); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("another member's cancel = %v, want not found", perr)
	}
	if _, perr := callJSON(t, e.testEnv, e.member.ID, protocol.MethodLaunchWaitingCancel, cancel); perr != nil {
		t.Fatal(perr)
	}
	e.setRoom(true)
	tried := e.launches()
	e.srv.startWaitingLaunches(t.Context(), time.Now().Add(launchRetryEvery))
	if in := e.intent(w.Waiting.ID); in.State != domain.IntentCancelled || e.launches() != tried {
		t.Fatalf("a cancelled launch = %+v, tried %d more times; want it cancelled and never tried", in, e.launches()-tried)
	}
	if _, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-c", Wait: true}); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "cancelled") {
		t.Fatalf("the key of a cancelled launch = %v, want a conflict that says so", perr)
	}
	if list := e.listed(e.member.ID); len(list) != 0 {
		t.Fatalf("waiting launches after the cancel = %+v, want none", list)
	}
}

// A launch that found no room for a day ends with its last refusal, and
// its member still sees why.
func TestAWaitingLaunchExpiresAfterADay(t *testing.T) {
	e := newWaitEnv(t)
	w, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", Wait: true})
	if perr != nil || w.Waiting == nil {
		t.Fatalf("launch = %+v, %v", w, perr)
	}
	tried := e.launches()
	e.srv.startWaitingLaunches(t.Context(), e.intent(w.Waiting.ID).CreatedAt.Add(domain.DefaultStartWait))
	in := e.intent(w.Waiting.ID)
	if in.State != domain.IntentExpired || !strings.Contains(in.Refusal, errTestNoRoom.Error()) || e.launches() != tried {
		t.Fatalf("after a day = %+v, want it expired with the last refusal and not tried", in)
	}
	if list := e.listed(e.member.ID); len(list) != 1 || list[0].State != "expired" {
		t.Fatalf("what its member sees = %+v, want the expired launch", list)
	}
}

// A launch whose wait is over takes no place in the start order, the wait
// in its reason is the server's, and its member sees it for a day however
// short that wait is.
func TestAnExpiredLaunchTakesNoPlaceAndIsListedForADay(t *testing.T) {
	e := newWaitEnv(t)
	if err := e.db.SetAwakeSettings(t.Context(), "", domain.AwakeSettings{StartWait: time.Minute}); err != nil {
		t.Fatal(err)
	}
	w, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", Wait: true})
	if perr != nil || w.Waiting == nil {
		t.Fatalf("launch = %+v, %v", w, perr)
	}
	// It took its place when it was kept, before any pass.
	e.runs.mu.Lock()
	placed := slices.Clone(e.runs.startWaits)
	e.runs.mu.Unlock()
	if want := []string{"launches " + w.Waiting.ID}; !slices.Equal(placed, want) {
		t.Fatalf("places taken when the launch was kept = %v; want %v", placed, want)
	}
	var ordered []domain.RunID
	e.runs.startOrder = func(ids []domain.RunID) []domain.RunID {
		ordered = append(ordered, ids...)
		return ids
	}
	created := e.intent(w.Waiting.ID).CreatedAt
	e.srv.startWaitingLaunches(t.Context(), created.Add(2*time.Minute))
	in := e.intent(w.Waiting.ID)
	if want := "no room within 1 minute; the last refusal: "; in.State != domain.IntentExpired || !strings.HasPrefix(in.Refusal, want) || len(ordered) != 0 {
		t.Fatalf("after its wait = %+v, ordered %v; want it expired with %q and given no place", in, ordered, want)
	}
	// One that ended two minutes ago, twice the wait, is still within the day.
	old, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "ended before", Wait: true})
	if perr != nil || old.Waiting == nil {
		t.Fatalf("launch = %+v, %v", old, perr)
	}
	if err := e.db.EndLaunchIntent(t.Context(), domain.RunID(old.Waiting.ID), domain.IntentExpired, "no room", time.Now().Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if list := e.listed(e.member.ID); len(list) != 2 || list[1].ID != old.Waiting.ID || list[1].State != "expired" {
		t.Fatalf("what its member sees two minutes after a launch expired = %+v; want both expired launches", list)
	}
}

// One member cannot fill the queue: past the cap a launch gets the refusal
// it always got.
func TestWaitingLaunchesAreCappedPerMember(t *testing.T) {
	e := newWaitEnv(t)
	for i := range domain.DefaultMaxWaitingStarts {
		if w, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: fmt.Sprintf("wait %d", i), Wait: true}); perr != nil || w.Waiting == nil {
			t.Fatalf("launch %d = %+v, %v", i, w, perr)
		}
	}
	if _, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "one too many", Wait: true}); perr == nil || perr.Code != protocol.CodeUnavailable ||
		!strings.Contains(perr.Message, "insufficient host memory headroom") || !strings.Contains(perr.Message, "was not kept to wait") || !strings.Contains(perr.Message, "8 launches waiting") {
		t.Fatalf("a launch past the cap = %v, want the refusal", perr)
	}
	_, member := addMember(t, e.testEnv, "Grace", domain.RoleCollaborator, false)
	if w, perr := e.launch(member.ID, protocol.RunLaunchParams{Task: "another member", Wait: true}); perr != nil || w.Waiting == nil {
		t.Fatalf("another member's launch = %+v, %v; want it waiting", w, perr)
	}
	// Past the limit a launch cannot wait, but it is still a launch: with
	// room it starts, as it would have without asking to wait.
	e.setRoom(true)
	if started, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "past the limit, with room", Wait: true}); perr != nil || started.Waiting != nil || started.Run.ID == "" {
		t.Fatalf("a launch past the limit with room = %+v, %v; want a session", started, perr)
	}
	e.setRoom(false)
	// A request the gateway accepts, 1 MiB at most, can wait whatever it is
	// made of: markup is stored as sent, not at six times its size.
	markup := strings.Repeat("<&>", (1<<20)/3-100)
	kept, perr := e.launch(member.ID, protocol.RunLaunchParams{Task: markup, IdempotencyKey: "k-markup", Wait: true})
	if perr != nil || kept.Waiting == nil {
		t.Fatalf("a 1 MiB launch of markup = %+v, %v; want it waiting", kept.Waiting, perr)
	}
	if stored := e.intent(kept.Waiting.ID).Params; len(stored) > 1<<20 || !strings.Contains(string(stored), "<&><&>") {
		t.Fatalf("its stored request is %d bytes, want it as sent and within 1 MiB", len(stored))
	}
	if again, perr := e.launch(member.ID, protocol.RunLaunchParams{Task: markup, IdempotencyKey: "k-markup", Wait: true}); perr != nil || again.Waiting == nil || again.Waiting.ID != kept.Waiting.ID {
		t.Fatalf("the same request again = %+v, %v; want the same waiting launch", again.Waiting, perr)
	}
	// So can one of bytes that are not UTF-8, which the server keeps as
	// three bytes each.
	if w, perr := e.launch(member.ID, protocol.RunLaunchParams{Task: strings.Repeat("\uFFFD", (1<<20)-200), Wait: true}); perr != nil || w.Waiting == nil {
		t.Fatalf("a launch stored at three times 1 MiB = %+v, %v; want it waiting", w.Waiting, perr)
	}
	// A request too large to keep gets the refusal with its size and the limit.
	if _, perr := e.launch(member.ID, protocol.RunLaunchParams{Task: strings.Repeat("a", maxWaitingParams), Wait: true}); perr == nil || perr.Code != protocol.CodeUnavailable ||
		!strings.Contains(perr.Message, "insufficient host memory headroom") || !strings.Contains(perr.Message, "at most 3145728 bytes") || !strings.Contains(perr.Message, "its request is 3145") {
		t.Fatalf("a launch too large to keep = %v, want the refusal with its size and the limit", perr)
	}
}

// A launch asked for through a connector that was removed while it waited
// does not start.
func TestAWaitingLaunchOfARemovedConnectorDoesNotStart(t *testing.T) {
	e := newWaitEnv(t)
	in, _, err := e.db.CreateLaunchIntent(t.Context(), &domain.LaunchIntent{
		MemberID: e.member.ID, WorkspaceID: e.ws.ID, Method: protocol.MethodRunLaunch,
		Params: []byte(fmt.Sprintf(`{"workspace_id":%q,"harness":"claude","task":"from a connector"}`, e.ws.ID)),
		Via:    "ChatGPT", Connector: "con-removed", Refusal: errTestNoRoom.Error(),
	}, domain.DefaultMaxWaitingStarts, maxDailyWaiting)
	if err != nil {
		t.Fatal(err)
	}
	e.setRoom(true)
	tried := e.launches()
	e.srv.startWaitingLaunches(t.Context(), time.Now().Add(launchRetryEvery))
	got := e.intent(string(in.ID))
	if got.State != domain.IntentRefused || !strings.Contains(got.Refusal, "connector") || e.launches() != tried {
		t.Fatalf("a waiting launch whose connector was removed = %+v, tried %d times; want it refused untried", got, e.launches()-tried)
	}
}

// A launch asked for from an edge device that no longer admits a
// connection does not start.
func TestAWaitingLaunchOfARevokedDeviceDoesNotStart(t *testing.T) {
	e := newWaitEnv(t)
	in, _, err := e.db.CreateLaunchIntent(t.Context(), &domain.LaunchIntent{
		MemberID: e.member.ID, WorkspaceID: e.ws.ID, Method: protocol.MethodRunLaunch,
		Params: []byte(fmt.Sprintf(`{"workspace_id":%q,"harness":"claude","task":"from a device"}`, e.ws.ID)),
		Device: "dev-gone", Refusal: errTestNoRoom.Error(),
	}, domain.DefaultMaxWaitingStarts, maxDailyWaiting)
	if err != nil {
		t.Fatal(err)
	}
	e.setRoom(true)
	tried := e.launches()
	e.srv.startWaitingLaunches(t.Context(), time.Now().Add(launchRetryEvery))
	if got := e.intent(string(in.ID)); got.State != domain.IntentRefused || !strings.Contains(got.Refusal, "device") || e.launches() != tried {
		t.Fatalf("a waiting launch whose device is gone = %+v, tried %d times; want it refused untried", got, e.launches()-tried)
	}
}

// A try that fails on something other than a refusal, such as a database
// read, leaves the launch waiting; and a launch a try left claimed is
// waiting again at the next pass.
func TestAWaitingLaunchSurvivesAFailedTry(t *testing.T) {
	e := newWaitEnv(t)
	w, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", Wait: true})
	if perr != nil || w.Waiting == nil {
		t.Fatalf("launch = %+v, %v", w, perr)
	}
	e.runs.mu.Lock()
	e.runs.noRoom, e.runs.err = nil, errors.New("database is locked")
	e.runs.mu.Unlock()
	now := time.Now().Add(launchRetryEvery)
	e.srv.startWaitingLaunches(t.Context(), now)
	if in := e.intent(w.Waiting.ID); in.State != domain.IntentWaiting || in.Failures != 1 || !strings.Contains(in.Refusal, "database is locked") {
		t.Fatalf("after a try that failed on a database error = %+v, want it waiting with the error and one failure counted", in)
	}
	if err := e.db.ClaimLaunchIntent(t.Context(), domain.RunID(w.Waiting.ID), now); err != nil {
		t.Fatal(err)
	}
	e.runs.mu.Lock()
	e.runs.err = nil
	e.runs.mu.Unlock()
	e.srv.startWaitingLaunches(t.Context(), now.Add(launchRetryEvery))
	if in := e.intent(w.Waiting.ID); in.State != domain.IntentStarted {
		t.Fatalf("a launch left claimed, at the next pass = %+v, want it tried and started", in)
	}
}

// A launch a super admin cancels is still shown to its member, with who
// cancelled it.
func TestALaunchCancelledBySomeoneElseStaysVisible(t *testing.T) {
	scoped := newScopedTestEnv(t, nil)
	scoped.runs.admitInto = scoped.store
	scoped.setRoom(false)
	e := waitEnv{scoped, t}
	_, admin := addMember(t, e.testEnv, "Root", domain.RoleSuperAdmin, false)
	w, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", Wait: true})
	if perr != nil || w.Waiting == nil {
		t.Fatalf("launch = %+v, %v", w, perr)
	}
	if _, perr := callJSON(t, e.testEnv, admin.ID, protocol.MethodLaunchWaitingCancel, protocol.LaunchWaitingCancelParams{ID: w.Waiting.ID}); perr != nil {
		t.Fatal(perr)
	}
	if list := e.listed(e.member.ID); len(list) != 1 || list[0].State != "cancelled" || !strings.Contains(list[0].Refusal, string(admin.ID)) {
		t.Fatalf("what the member sees after a super admin's cancel = %+v, want the cancelled launch and who cancelled it", list)
	}
}

// A launch whose tries keep failing on something that is not room ends
// refused with that error after a few, not after a day as if for room.
func TestAWaitingLaunchThatKeepsFailingEndsRefused(t *testing.T) {
	e := newWaitEnv(t)
	w, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", Wait: true})
	if perr != nil || w.Waiting == nil {
		t.Fatalf("launch = %+v, %v", w, perr)
	}
	e.runs.mu.Lock()
	e.runs.noRoom, e.runs.err = nil, errors.New("repo extras: origin is gone")
	e.runs.mu.Unlock()
	now := time.Now()
	for i := range maxLaunchFailures {
		if in := e.intent(w.Waiting.ID); in.State != domain.IntentWaiting {
			t.Fatalf("before failing try %d = %+v, want it still waiting", i+1, in)
		}
		now = now.Add(launchRetryEvery)
		e.srv.startWaitingLaunches(t.Context(), now)
	}
	if in := e.intent(w.Waiting.ID); in.State != domain.IntentRefused || !strings.Contains(in.Refusal, "origin is gone") || string(in.Params) != "" || in.Task != "wait" {
		t.Fatalf("after %d failing tries = %+v, want it refused with the error, its request dropped and its task kept", maxLaunchFailures, in)
	}
}

// The assistant's launches do not wait: what asked for one is not there to
// check again when it would start.
func TestAnAssistantLaunchDoesNotWait(t *testing.T) {
	e := newWaitEnv(t)
	raw, err := json.Marshal(protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Harness: "claude", Task: "from the assistant", Wait: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodRunLaunch, raw); perr == nil || perr.Code != protocol.CodeUnavailable {
		t.Fatalf("an assistant launch with no room = %v, want the refusal", perr)
	}
	if list := e.listed(e.member.ID); len(list) != 0 {
		t.Fatalf("waiting launches after an assistant launch = %+v, want none", list)
	}
}

func (e waitEnv) sessions() int {
	e.t.Helper()
	runs, err := e.db.ListRunsByWorkspace(e.t.Context(), e.ws.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return len(runs)
}

// restart replaces the server with a new one on the same store, as a
// restart does, and returns it.
func (e waitEnv) restart() *Server {
	e.t.Helper()
	// The admission lock is the process's: one a killed server held is gone.
	cfg := e.srv.cfg
	cfg.AuthorizationMu = nil
	srv, err := New(cfg)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = srv.Close() })
	e.srv = srv
	return srv
}

// A server killed after a try claimed a waiting launch and before its
// session row was written leaves the launch claimed and no session. The
// next server returns it to waiting and starts it, once.
func TestAServerKilledBeforeTheSessionExistsStartsTheLaunchOnce(t *testing.T) {
	e := newWaitEnv(t)
	first, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-1", Wait: true})
	if perr != nil || first.Waiting == nil {
		t.Fatalf("a launch that asks to wait = %+v, %v", first, perr)
	}
	id, before := first.Waiting.ID, e.sessions()
	created := e.intent(id).CreatedAt
	e.setRoom(true)
	// The killed server's try never goes on: it is held where it was until
	// the test ends, which also lets that server close.
	stalled, stallEnd := make(chan struct{}), make(chan struct{})
	endStall := sync.OnceFunc(func() { close(stallEnd) })
	t.Cleanup(endStall)
	e.runs.mu.Lock()
	e.runs.stalled, e.runs.stallEnd = stalled, stallEnd
	e.runs.mu.Unlock()
	killed, pass := e.srv, make(chan struct{})
	go func() {
		defer close(pass)
		killed.startWaitingLaunches(context.WithoutCancel(t.Context()), created.Add(launchRetryEvery))
	}()
	<-stalled
	if _, err := e.db.GetRun(t.Context(), domain.RunID(id)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the session of a try held before its row = %v, want none", err)
	}
	if in := e.intent(id); in.State != domain.IntentStarting {
		t.Fatalf("a launch being tried = %+v, want it claimed", in)
	}

	e.runs.mu.Lock()
	e.runs.stalled = nil
	e.runs.mu.Unlock()
	tried := e.launches()
	srv := e.restart()
	// The key answers with the waiting launch, not a second one, before
	// the new server has tried anything.
	again, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-1", Wait: true})
	if perr != nil || again.Waiting == nil || again.Waiting.ID != id || e.launches() != tried {
		t.Fatalf("the key after the restart = %+v, %v, %d more launches; want the same waiting launch and none", again, perr, e.launches()-tried)
	}
	srv.startWaitingLaunches(t.Context(), created.Add(2*launchRetryEvery))
	in := e.intent(id)
	if run, err := e.db.GetRun(t.Context(), in.ID); err != nil || in.State != domain.IntentStarted || run.Task != "wait" {
		t.Fatalf("after the restart: intent %+v, session %+v, %v; want it started as its session", in, run, err)
	}
	if e.launches() != tried+1 {
		t.Fatalf("the new server launched %d times, want once", e.launches()-tried)
	}
	srv.startWaitingLaunches(t.Context(), created.Add(3*launchRetryEvery))
	replay, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-1", Wait: true})
	if perr != nil || replay.Run.ID != id || e.launches() != tried+1 {
		t.Fatalf("a later pass and the key = %+v, %v, %d launches; want the one session and no second launch", replay, perr, e.launches()-tried)
	}
	// Were the killed server's try to go on after all, it changes nothing.
	endStall()
	<-pass
	if in = e.intent(id); in.State != domain.IntentStarted {
		t.Fatalf("after the dead try ended = %+v, want the launch still started", in)
	}
	if got := e.sessions(); got != before+1 {
		t.Fatalf("the launch became %d sessions, want one", got-before)
	}
	if err := killed.Close(); err != nil {
		t.Fatal(err)
	}
}

// A server killed once the session row exists, while the session is still
// being provisioned, leaves a started launch: the next server starts
// nothing for it, and its key answers with that session.
func TestAServerKilledAfterTheSessionExistsStartsNothingMore(t *testing.T) {
	e := newWaitEnv(t)
	first, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-1", Wait: true})
	if perr != nil || first.Waiting == nil {
		t.Fatalf("a launch that asks to wait = %+v, %v", first, perr)
	}
	id, before := first.Waiting.ID, e.sessions()
	created := e.intent(id).CreatedAt
	e.setRoom(true)
	provisioning, release := e.runs.blockLaunch()
	killed := e.srv
	killed.startWaitingLaunches(t.Context(), created.Add(launchRetryEvery))
	<-provisioning
	t.Cleanup(func() {
		close(release)
		_ = killed.Close()
	})

	tried := e.launches()
	srv := e.restart()
	srv.startWaitingLaunches(t.Context(), created.Add(2*launchRetryEvery))
	if in := e.intent(id); in.State != domain.IntentStarted {
		t.Fatalf("after the restart = %+v, want the launch started", in)
	}
	replay, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-1", Wait: true})
	if perr != nil || replay.Run.ID != id || replay.Waiting != nil || e.launches() != tried {
		t.Fatalf("the key after the restart = %+v, %v, %d more launches; want its session and no launch", replay, perr, e.launches()-tried)
	}
	if got := e.sessions(); got != before+1 {
		t.Fatalf("the launch became %d sessions, want one", got-before)
	}
}

// The loop the server runs beside Serve starts a waiting launch by itself
// once there is room, and ends with its context.
func TestTheDispatcherStartsAWaitingLaunchAndEndsWithItsContext(t *testing.T) {
	e := newWaitEnv(t)
	first, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-1", Wait: true})
	if perr != nil || first.Waiting == nil {
		t.Fatalf("a launch that asks to wait = %+v, %v", first, perr)
	}
	e.setRoom(true)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.srv.DispatchWaitingLaunches(ctx)
	}()
	deadline := time.Now().Add(4 * launchRoomGap)
	for e.intent(first.Waiting.ID).State != domain.IntentStarted {
		if time.Now().After(deadline) {
			t.Fatalf("the dispatcher left the launch %+v with room for %s", e.intent(first.Waiting.ID), 4*launchRoomGap)
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the dispatcher did not end with its context")
	}
}

// scriptedConnectors answers GetConnector from a script, one entry a call
// and the last one from then on.
type scriptedConnectors struct {
	store.Store
	store.ConnectorStore
	answers []func() (*store.Connector, error)
	calls   int
}

func (s *scriptedConnectors) GetConnector(context.Context, string) (*store.Connector, error) {
	answer := s.answers[min(s.calls, len(s.answers)-1)]
	s.calls++
	return answer()
}

func (e waitEnv) connectorLaunch(connectors *scriptedConnectors) *domain.LaunchIntent {
	e.t.Helper()
	in, _, err := e.db.CreateLaunchIntent(e.t.Context(), &domain.LaunchIntent{
		MemberID: e.member.ID, WorkspaceID: e.ws.ID, Method: protocol.MethodRunLaunch,
		Params: []byte(fmt.Sprintf(`{"workspace_id":%q,"harness":"claude","task":"from a connector"}`, e.ws.ID)),
		Via:    "ChatGPT", Connector: "con-1", Refusal: errTestNoRoom.Error(),
	}, domain.DefaultMaxWaitingStarts, maxDailyWaiting)
	if err != nil {
		e.t.Fatal(err)
	}
	connectors.Store, connectors.ConnectorStore = e.srv.cfg.Store, e.db
	e.srv.cfg.Store = connectors
	e.setRoom(true)
	return in
}

// A connector removed after a try's first check and before the try holds
// the admission lock stops the launch: the check is made again there.
func TestAConnectorRevokedWhileATryWaitsForAdmissionStopsTheLaunch(t *testing.T) {
	e := newWaitEnv(t)
	admitted := func() (*store.Connector, error) {
		return &store.Connector{ID: "con-1", Member: e.member.ID, ClientName: "ChatGPT", Scopes: []string{ConnectorScopeRead, ConnectorScopeWrite},
			RefreshExpiresAt: time.Now().Add(48 * time.Hour)}, nil
	}
	removed := func() (*store.Connector, error) { return nil, fmt.Errorf("%w: connector con-1", store.ErrNotFound) }
	connectors := &scriptedConnectors{answers: []func() (*store.Connector, error){admitted, removed}}
	in := e.connectorLaunch(connectors)
	tried := e.launches()
	e.srv.startWaitingLaunches(t.Context(), time.Now().Add(launchRetryEvery))
	got := e.intent(string(in.ID))
	if connectors.calls != 2 || got.State != domain.IntentRefused || !strings.Contains(got.Refusal, "is no longer admitted") || e.launches() != tried {
		t.Fatalf("after %d connector reads: %+v, %d launches; want the launch refused at the second read and never launched", connectors.calls, got, e.launches()-tried)
	}
}

// A connector that cannot be read is neither admitted nor refused: the
// launch waits and is tried again, and the fifth such try in a row ends it.
func TestAConnectorThatCannotBeReadLeavesTheLaunchWaiting(t *testing.T) {
	e := newWaitEnv(t)
	unread := func() (*store.Connector, error) {
		return nil, fmt.Errorf("store: connector: %w", errors.New("disk I/O error"))
	}
	connectors := &scriptedConnectors{answers: []func() (*store.Connector, error){unread}}
	in := e.connectorLaunch(connectors)
	tried := e.launches()
	for try := 1; try < maxLaunchFailures; try++ {
		e.srv.startWaitingLaunches(t.Context(), time.Now().Add(time.Duration(try)*launchRetryEvery))
		if got := e.intent(string(in.ID)); got.State != domain.IntentWaiting || got.Failures != try || !strings.Contains(got.Refusal, "could not be checked") {
			t.Fatalf("after %d unreadable tries = %+v, want it waiting with %d failures", try, got, try)
		}
	}
	e.srv.startWaitingLaunches(t.Context(), time.Now().Add(maxLaunchFailures*launchRetryEvery))
	if got := e.intent(string(in.ID)); got.State != domain.IntentRefused || e.launches() != tried {
		t.Fatalf("after %d unreadable tries = %+v, %d launches; want it refused and never launched", maxLaunchFailures, got, e.launches()-tried)
	}
}

// A member merge brings a waiting launch's key to the surviving member
// without the receipt that held its request. Another request under that
// key is refused, not answered with the waiting launch as if it were it.
func TestAMergedInKeyIsNotAnsweredToAnotherRequest(t *testing.T) {
	e := newWaitEnv(t)
	_, survivor := addMember(t, e.testEnv, "Grace", domain.RoleCollaborator, false)
	// As a merge leaves it: the intent is the survivor's, and no receipt of
	// the survivor's holds its request.
	absorbed, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "task X", IdempotencyKey: "k-merged", Wait: true})
	if perr != nil || absorbed.Waiting == nil {
		t.Fatalf("a launch that asks to wait = %+v, %v", absorbed, perr)
	}
	first, _, err := e.db.CreateLaunchIntent(t.Context(), &domain.LaunchIntent{
		MemberID: survivor.ID, WorkspaceID: e.ws.ID, IdempotencyKey: "k-merged", Method: protocol.MethodRunLaunch, Params: e.intent(absorbed.Waiting.ID).Params,
		Harness: "claude", Task: "task X", Refusal: errTestNoRoom.Error(),
	}, domain.DefaultMaxWaitingStarts, maxDailyWaiting)
	if err != nil {
		t.Fatal(err)
	}
	if _, perr = e.launch(survivor.ID, protocol.RunLaunchParams{Task: "task Y", IdempotencyKey: "k-merged", Wait: true}); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("another request under the merged-in key = %v, want a conflict", perr)
	}
	same, perr := e.launch(survivor.ID, protocol.RunLaunchParams{Task: "task X", IdempotencyKey: "k-merged", Wait: true})
	if perr != nil || same.Waiting == nil || same.Waiting.ID != string(first.ID) {
		t.Fatalf("the same request under the merged-in key: waiting %+v, error %v; want the waiting launch", same.Waiting, perr)
	}
}

// A launch that waited and started keeps its key after its member is merged
// into another: the survivor's other request under that key is refused, and
// the same request is answered with the session it started.
func TestAMergedInKeyOfAStartedLaunchIsNotAnsweredToAnotherRequest(t *testing.T) {
	env, whois := mergeEnv(t, nil)
	env.runs.admitInto = env.store
	env.setRoom(false)
	e := waitEnv{env, t}
	tina := addTailnetMember(t, env, "tina@example.com", domain.RoleCollaborator)
	waited, perr := e.launch(tina.ID, protocol.RunLaunchParams{Task: "task X", IdempotencyKey: "k-merged", Wait: true})
	if perr != nil || waited.Waiting == nil {
		t.Fatalf("a launch that asks to wait = %+v, %v", waited, perr)
	}
	e.setRoom(true)
	e.srv.startWaitingLaunches(t.Context(), e.intent(waited.Waiting.ID).CreatedAt.Add(launchRetryEvery))
	started := domain.RunID(waited.Waiting.ID)
	if in := e.intent(waited.Waiting.ID); in.State != domain.IntentStarted {
		t.Fatalf("once there is room: %+v, want it started", in)
	}
	// A merge waits for its members' own sessions to stop.
	if _, err := e.store.UpdateRunStatus(t.Context(), started, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	admin := controlClient(t, env)
	proposal := mustPropose(t, tailnetDial(t, env, whois, tina.TailnetLogin), mergeStart(t, admin), string(e.member.ID))
	if _, err := mergeAccept(admin, proposal, true); err != nil {
		t.Fatalf("member.merge.accept: %v", err)
	}

	tried := e.launches()
	other, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "task Y", IdempotencyKey: "k-merged", Wait: true})
	if perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("another request under the merged-in key = session %q, error %v; want a conflict", other.Run.ID, perr)
	}
	same, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "task X", IdempotencyKey: "k-merged", Wait: true})
	if perr != nil || same.Run.ID != string(started) || !same.Replayed {
		t.Fatalf("the same request under the merged-in key = %+v, %v; want session %s, replayed", same, perr, started)
	}
	if e.launches() != tried {
		t.Fatalf("the merged-in key launched %d more times, want none", e.launches()-tried)
	}
}

// A key the survivor used for a launch of its own stays that launch's: the
// absorbed member's started launch under the same key does not answer it.
func TestAMergedInKeyTheSurvivorUsedStaysTheSurvivors(t *testing.T) {
	env, whois := mergeEnv(t, nil)
	env.runs.admitInto = env.store
	env.setRoom(false)
	e := waitEnv{env, t}
	tina := addTailnetMember(t, env, "tina@example.com", domain.RoleCollaborator)
	if _, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "task Y", IdempotencyKey: "k-both"}); perr == nil || perr.Code != protocol.CodeUnavailable {
		t.Fatalf("the survivor's launch with no room = %v, want it refused", perr)
	}
	waited, perr := e.launch(tina.ID, protocol.RunLaunchParams{Task: "task X", IdempotencyKey: "k-both", Wait: true})
	if perr != nil || waited.Waiting == nil {
		t.Fatalf("a launch that asks to wait = %+v, %v", waited, perr)
	}
	e.setRoom(true)
	e.srv.startWaitingLaunches(t.Context(), e.intent(waited.Waiting.ID).CreatedAt.Add(launchRetryEvery))
	if _, err := e.store.UpdateRunStatus(t.Context(), domain.RunID(waited.Waiting.ID), domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatalf("the waiting launch's session: %v", err)
	}
	admin := controlClient(t, env)
	proposal := mustPropose(t, tailnetDial(t, env, whois, tina.TailnetLogin), mergeStart(t, admin), string(e.member.ID))
	if _, err := mergeAccept(admin, proposal, true); err != nil {
		t.Fatalf("member.merge.accept: %v", err)
	}
	own, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "task Y", IdempotencyKey: "k-both"})
	if perr != nil || own.Run.ID == "" || own.Run.ID == waited.Waiting.ID || own.Run.Task != "task Y" {
		t.Fatalf("the survivor's retry of its own launch = session %q (%q), %v; want its own new session, not %s", own.Run.ID, own.Run.Task, perr, waited.Waiting.ID)
	}
}

// The same while the absorbed member's launch still waits at the merge: it
// starts as the survivor's without the key, which goes on answering the
// survivor's own launch.
func TestAMergedInWaitingLaunchLeavesTheSurvivorsKeyAlone(t *testing.T) {
	env, whois := mergeEnv(t, nil)
	env.runs.admitInto = env.store
	env.setRoom(false)
	e := waitEnv{env, t}
	tina := addTailnetMember(t, env, "tina@example.com", domain.RoleCollaborator)
	if _, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "task Y", IdempotencyKey: "k-both"}); perr == nil || perr.Code != protocol.CodeUnavailable {
		t.Fatalf("the survivor's launch with no room = %v, want it refused", perr)
	}
	waited, perr := e.launch(tina.ID, protocol.RunLaunchParams{Task: "task X", IdempotencyKey: "k-both", Wait: true})
	if perr != nil || waited.Waiting == nil {
		t.Fatalf("a launch that asks to wait = %+v, %v", waited, perr)
	}
	admin := controlClient(t, env)
	proposal := mustPropose(t, tailnetDial(t, env, whois, tina.TailnetLogin), mergeStart(t, admin), string(e.member.ID))
	if _, err := mergeAccept(admin, proposal, true); err != nil {
		t.Fatalf("member.merge.accept: %v", err)
	}
	e.setRoom(true)
	own, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "task Y", IdempotencyKey: "k-both"})
	if perr != nil || own.Run.Task != "task Y" {
		t.Fatalf("the survivor's retry of its own launch = %q, %v; want its session", own.Run.Task, perr)
	}
	e.srv.startWaitingLaunches(t.Context(), e.intent(waited.Waiting.ID).CreatedAt.Add(launchRetryEvery))
	in := e.intent(waited.Waiting.ID)
	run, err := e.db.GetRun(t.Context(), in.ID)
	if err != nil || in.State != domain.IntentStarted || in.IdempotencyKey != "" || run.MemberID != e.member.ID || run.Task != "task X" {
		t.Fatalf("the merged-in launch once tried: %+v, session %+v, %v; want it started as the survivor's, without the key", in, run, err)
	}
	again, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "task Y", IdempotencyKey: "k-both"})
	if perr != nil || again.Run.ID != own.Run.ID || !again.Replayed {
		t.Fatalf("the survivor's key after that = session %q, %v; want %s, replayed", again.Run.ID, perr, own.Run.ID)
	}
}

// A merge by a server that left the receipt behind brought a started
// launch's key with nothing to compare a request to: a request under it is
// refused, and takes no receipt that would answer the next one.
func TestAStartedLaunchsKeyWithNoReceiptIsRefused(t *testing.T) {
	e := newWaitEnv(t)
	in, _, err := e.db.CreateLaunchIntent(t.Context(), &domain.LaunchIntent{
		MemberID: e.member.ID, WorkspaceID: e.ws.ID, IdempotencyKey: "k-merged", Method: protocol.MethodRunLaunch, Params: json.RawMessage(`{}`),
		Harness: "claude", Task: "task X", Refusal: errTestNoRoom.Error(),
	}, domain.DefaultMaxWaitingStarts, maxDailyWaiting)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.db.ClaimLaunchIntent(t.Context(), in.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = e.db.CreateRunForIntent(t.Context(), &domain.Run{ID: in.ID, WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "task X", Harness: "claude", Mode: domain.LaunchACP, ACP: true, Status: domain.RunCompleted}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "task Y", IdempotencyKey: "k-merged", Wait: true})
		if perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, string(in.ID)) {
			t.Fatalf("a request under the key = session %q, error %v; want a conflict that names session %s", got.Run.ID, perr, in.ID)
		}
	}
}

// Rows an earlier server merged, a started launch's key with no receipt,
// on either side of a merge under a key the other side used: no request
// under the key is answered with the other side's session.
func TestAMergeOfKeysAnEarlierMergeLeftWithoutReceipts(t *testing.T) {
	env, whois := mergeEnv(t, nil)
	env.runs.admitInto = env.store
	env.setRoom(false)
	e := waitEnv{env, t}
	tina := addTailnetMember(t, env, "tina@example.com", domain.RoleCollaborator)
	startedWithoutReceipt := func(member domain.MemberID, key, task string) domain.RunID {
		in, _, err := e.db.CreateLaunchIntent(t.Context(), &domain.LaunchIntent{
			MemberID: member, WorkspaceID: e.ws.ID, IdempotencyKey: key, Method: protocol.MethodRunLaunch, Params: json.RawMessage(`{}`),
			Harness: "claude", Task: task, Refusal: errTestNoRoom.Error(),
		}, domain.DefaultMaxWaitingStarts, maxDailyWaiting)
		if err != nil {
			t.Fatal(err)
		}
		if err = e.db.ClaimLaunchIntent(t.Context(), in.ID, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err = e.db.CreateRunForIntent(t.Context(), &domain.Run{ID: in.ID, WorkspaceID: e.ws.ID, MemberID: member, Task: task, Harness: "claude", Mode: domain.LaunchACP, ACP: true, Status: domain.RunCompleted}); err != nil {
			t.Fatal(err)
		}
		return in.ID
	}
	if _, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "task Y", IdempotencyKey: "k-tina-old"}); perr == nil || perr.Code != protocol.CodeUnavailable {
		t.Fatalf("the survivor's launch with no room = %v, want it refused", perr)
	}
	tinas := startedWithoutReceipt(tina.ID, "k-tina-old", "task X")
	waited, perr := e.launch(tina.ID, protocol.RunLaunchParams{Task: "task X", IdempotencyKey: "k-admin-old", Wait: true})
	if perr != nil || waited.Waiting == nil {
		t.Fatalf("a launch that asks to wait = %+v, %v", waited, perr)
	}
	if err := e.db.EndLaunchIntent(t.Context(), domain.RunID(waited.Waiting.ID), domain.IntentCancelled, "cancelled", time.Now()); err != nil {
		t.Fatal(err)
	}
	admins := startedWithoutReceipt(e.member.ID, "k-admin-old", "task Z")
	admin := controlClient(t, env)
	proposal := mustPropose(t, tailnetDial(t, env, whois, tina.TailnetLogin), mergeStart(t, admin), string(e.member.ID))
	if _, err := mergeAccept(admin, proposal, true); err != nil {
		t.Fatalf("member.merge.accept: %v", err)
	}
	e.setRoom(true)

	own, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "task Y", IdempotencyKey: "k-tina-old"})
	if perr != nil || own.Run.ID == string(tinas) || own.Run.Task != "task Y" {
		t.Fatalf("the survivor's retry of its own launch = session %q (%q), %v; want its own new session, not %s", own.Run.ID, own.Run.Task, perr, tinas)
	}
	other, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "task X", IdempotencyKey: "k-admin-old"})
	if perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("the absorbed member's request under the survivor's key = session %q, error %v; want a conflict, not session %s", other.Run.ID, perr, admins)
	}
}

// A request stored by a server that escaped markup is still the same
// request, and another one is not.
func TestSameRequestComparesAcrossEncodings(t *testing.T) {
	p := protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Task: "if a < b && c > d"}
	escaped, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(escaped), `\u003c`) || !sameRequest(escaped, p) {
		t.Fatalf("a request stored escaped (%s) is not seen as the same request", escaped)
	}
	other := p
	other.Task = "another task"
	if sameRequest(escaped, other) {
		t.Fatal("another request is seen as the same")
	}
}

// A launch refused because the server is restarting for an update waits for
// the updated server when it may wait, and says so when it may not.
func TestALaunchRefusedForAServerUpdateWaitsOrSaysSo(t *testing.T) {
	e := newWaitEnv(t)
	e.runs.mu.Lock()
	e.runs.noRoom = scheduler.ErrServerUpdating
	e.runs.mu.Unlock()
	waiting, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "wait", IdempotencyKey: "k-update", Wait: true})
	if perr != nil || waiting.Waiting == nil || waiting.Run.ID != "" || waiting.Waiting.State != "waiting" || waiting.Waiting.Refusal != scheduler.ErrServerUpdating.Error() {
		t.Fatalf("a launch that asks to wait = %+v, %v; want it waiting with the update refusal and no session", waiting, perr)
	}
	if _, perr = e.launch(e.member.ID, protocol.RunLaunchParams{Task: "no wait"}); perr == nil || perr.Code != protocol.CodeUnavailable || !strings.Contains(perr.Message, "restarting for an update") {
		t.Fatalf("a launch that does not ask to wait = %v, want unavailable and the restart for an update", perr)
	}
}

// A waiting launch whose device was revoked, or whose member was removed,
// is refused at once, not counted as a check that could not be made.
func TestLaunchIdentityRefusesARevokedDeviceAtOnce(t *testing.T) {
	e := newWaitEnv(t)
	ctx := t.Context()
	ids := identities(t, e.testEnv)
	identity := &domain.Identity{Member: e.member.ID, Provider: "github", Subject: "sub-test", Login: "login-test"}
	if err := ids.BindIdentity(ctx, identity); err != nil {
		t.Fatal(err)
	}
	dev := &domain.Device{Member: e.member.ID, Provider: "github", Subject: identity.Subject, Login: identity.Login,
		Credential: edgeproto.DeviceKeyLine(newSigner(t).PublicKey()), Label: "test", Status: domain.DeviceApproved}
	if err := ids.RegisterDevice(ctx, dev); err != nil {
		t.Fatal(err)
	}
	if err := ids.RevokeDevice(ctx, dev.ID, domain.DeviceApproved); err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string]*domain.LaunchIntent{
		"a revoked device": {MemberID: e.member.ID, Device: dev.ID},
		"a removed member": {MemberID: "mem-gone-test", Device: dev.ID},
	} {
		if _, err := e.srv.launchIdentity(ctx, in, false, time.Now()); err == nil || errors.Is(err, errUnverified) {
			t.Errorf("a launch from %s = %v, want refused at once", name, err)
		}
	}
}

// TestAWaitingLaunchStartsInPersonOnlyAsItsRequestWas: a launch that
// waited starts as a launch made in person only when its member asked for
// it in person, as its stored request says, whatever context tries it;
// the launch rule is read when it starts.
func TestAWaitingLaunchStartsInPersonOnlyAsItsRequestWas(t *testing.T) {
	e := newWaitEnv(t)
	var carrying atomic.Bool
	carrying.Store(true)
	e.db.SetCarryLaunch(func(context.Context, *sql.Tx, *domain.Run) (string, int, bool, error) {
		return "grant-1", 1, carrying.Load(), nil
	})
	devices, err := e.db.ListDevices(t.Context(), e.member.ID)
	if err != nil || len(devices) == 0 {
		t.Fatalf("devices: %v", err)
	}
	person := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: e.member.ID, device: devices[0].ID})
	wait := func(ctx context.Context, task string) domain.RunID {
		params, merr := json.Marshal(protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Harness: "claude", Task: task, IdempotencyKey: task, Wait: true})
		if merr != nil {
			t.Fatal(merr)
		}
		raw, perr := e.srv.dispatch(ctx, e.member.ID, protocol.MethodRunLaunch, params)
		var got protocol.RunLaunchResult
		if perr != nil || json.Unmarshal(raw, &got) != nil || got.Waiting == nil {
			t.Fatalf("%s: launch = %s, %v; want it waiting", task, raw, perr)
		}
		return domain.RunID(got.Waiting.ID)
	}
	inPerson, notInPerson := wait(person, "asked in person"), wait(t.Context(), "asked by no person")
	stored, _, err := e.db.CreateLaunchIntent(t.Context(), &domain.LaunchIntent{
		MemberID: e.member.ID, WorkspaceID: e.ws.ID, Method: protocol.MethodRunLaunch, Device: devices[0].ID,
		Params: []byte(fmt.Sprintf(`{"workspace_id":%q,"harness":"claude","task":"stored not in person"}`, e.ws.ID)), Refusal: errTestNoRoom.Error(),
	}, domain.DefaultMaxWaitingStarts, maxDailyWaiting)
	if err != nil {
		t.Fatal(err)
	}
	if !e.intent(string(inPerson)).InPerson || e.intent(string(notInPerson)).InPerson {
		t.Fatalf("the stored requests' in-person marks = %v, %v; want true, false", e.intent(string(inPerson)).InPerson, e.intent(string(notInPerson)).InPerson)
	}
	e.setRoom(true)
	e.srv.startWaitingLaunches(t.Context(), time.Now().Add(launchRetryEvery))
	for id, want := range map[domain.RunID]bool{inPerson: true, notInPerson: false, stored.ID: false} {
		_, terr := e.db.CarriedTreeOf(t.Context(), e.member.ID, id)
		if got := terr == nil; got != want || terr != nil && !errors.Is(terr, store.ErrNotFound) {
			t.Errorf("waiting launch %s started carried = %v (%v), want %v", id, got, terr, want)
		}
	}

	e.setRoom(false)
	later := wait(person, "asked in person, rule off by its start")
	carrying.Store(false)
	e.setRoom(true)
	e.srv.startWaitingLaunches(t.Context(), time.Now().Add(launchRetryEvery))
	if _, err = e.db.GetRun(t.Context(), later); err != nil {
		t.Fatalf("the later launch did not start: %v", err)
	}
	if _, err = e.db.CarriedTreeOf(t.Context(), e.member.ID, later); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a launch asked in person that starts once the rule no longer carries: %v; want no mark", err)
	}
}

// TestAWaitingLaunchsTryReadsOnlyItsStoredRequestForInPerson: a waiting
// launch whose member did not ask in person starts, and starts not in
// person, when the context that tries it says it is in person or holds a
// person's connection; one asked in person starts in person from a
// context that says nothing.
func TestAWaitingLaunchsTryReadsOnlyItsStoredRequestForInPerson(t *testing.T) {
	devices := func(e waitEnv) []*domain.Device {
		ds, err := e.db.ListDevices(t.Context(), e.member.ID)
		if err != nil || len(ds) == 0 {
			t.Fatalf("devices: %v", err)
		}
		return ds
	}
	for name, try := range map[string]func(e waitEnv) context.Context{
		"marked in person": func(waitEnv) context.Context { return domain.WithInPerson(t.Context()) },
		"a person's connection": func(e waitEnv) context.Context {
			return context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: e.member.ID, device: devices(e)[0].ID})
		},
		"saying nothing": func(waitEnv) context.Context { return t.Context() },
	} {
		t.Run(name, func(t *testing.T) {
			e := newWaitEnv(t)
			e.db.SetCarryLaunch(func(context.Context, *sql.Tx, *domain.Run) (string, int, bool, error) { return "grant-1", 1, true, nil })
			store1 := func(task string, inPerson bool) domain.RunID {
				in, _, err := e.db.CreateLaunchIntent(t.Context(), &domain.LaunchIntent{
					MemberID: e.member.ID, WorkspaceID: e.ws.ID, Method: protocol.MethodRunLaunch, Device: devices(e)[0].ID, InPerson: inPerson,
					Params: []byte(fmt.Sprintf(`{"workspace_id":%q,"harness":"claude","task":%q}`, e.ws.ID, task)), Refusal: errTestNoRoom.Error(),
				}, domain.DefaultMaxWaitingStarts, maxDailyWaiting)
				if err != nil {
					t.Fatal(err)
				}
				return in.ID
			}
			asked, notAsked := store1("asked in person", true), store1("not asked in person", false)
			e.setRoom(true)
			e.srv.startWaitingLaunches(try(e), time.Now().Add(launchRetryEvery))
			for id, want := range map[domain.RunID]bool{asked: true, notAsked: false} {
				if _, err := e.db.GetRun(t.Context(), id); err != nil {
					t.Fatalf("waiting launch %s did not start: %v", id, err)
				}
				_, terr := e.db.CarriedTreeOf(t.Context(), e.member.ID, id)
				if got := terr == nil; got != want || terr != nil && !errors.Is(terr, store.ErrNotFound) {
					t.Errorf("waiting launch %s started in person = %v (%v), want %v", id, got, terr, want)
				}
			}
		})
	}
}
