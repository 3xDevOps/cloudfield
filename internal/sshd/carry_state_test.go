package sshd

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestRunCarryIsReadByItsOwnerOnly(t *testing.T) {
	var on atomic.Bool
	on.Store(true)
	e := newCarrySetEnv(t, func(context.Context) bool { return on.Load() })
	e.srv.cfg.Carry = carry.NewService(e.db, e.db, nil)
	ada := e.member.ID
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	getAs := func(ctx context.Context, member domain.MemberID, run domain.RunID) *protocol.RunCarryState {
		t.Helper()
		raw, perr := carryCall(t, e, ctx, member, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run)})
		if perr != nil {
			t.Fatalf("run.get %s as %s: %v", run, member, perr)
		}
		var out protocol.RunResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out.Run.Carry
	}
	get := func(member domain.MemberID, run domain.RunID) *protocol.RunCarryState {
		t.Helper()
		return getAs(fromDevice(t, member), member, run)
	}
	assistant := context.WithValue(t.Context(), assistantCallKey{}, true)

	run := newCarryRun(t, e, ada)
	if got := get(ada, run.ID); got != nil {
		t.Fatalf("an own live session of a member who never set up their Assistant = %+v, want no carry", got)
	}
	setUp(t, e, bob.ID, time.Now().Add(-time.Hour))
	bobs := newCarryRun(t, e, bob.ID)
	if got := get(bob.ID, bobs.ID); got != nil {
		t.Fatalf("an own live session started after setup = %+v, want no carry", got)
	}
	if _, err := e.db.SaveAssistantSetup(t.Context(), nil, store.SetupSave{Member: bob.ID, BaseVersion: 1, FormVersion: 1, Path: "new",
		Outcome: protocol.SetupAnswered, Wording: []byte("{}"), Digest: "test", Writer: store.GrantWriter{By: bob.ID, Via: "test"},
		At: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if got := get(bob.ID, bobs.ID); got != nil {
		t.Fatalf("a session started after setup, after its answers were saved later = %+v, want no carry", got)
	}
	setUp(t, e, ada, time.Now().Add(time.Minute))
	if got, want := get(ada, run.ID), (protocol.RunCarryState{Mode: string(carry.ModeOff), PreSetup: true}); got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("an own live session no mark carries = %+v, want %+v", got, want)
	}
	if _, err := e.db.SetCarriedTree(t.Context(), store.CarryWrite{Member: ada, Run: run.ID, To: store.CarriedCarried,
		Source: store.CarrySourcePerson, Device: "dev-laptop", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	want := protocol.RunCarryState{Mode: string(carry.ModeFallback), Reason: reason.Running.Words(), Mark: store.CarriedCarried, Version: 1}
	if got := get(ada, run.ID); got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("the owner's carried session = %+v, want %+v", got, want)
	}
	if got := get(bob.ID, run.ID); got != nil {
		t.Fatalf("another member reads %+v, want no carry", got)
	}
	child := newCarryChild(t, e, run, ada, "sub")
	want.Subsessions = 1
	for _, on := range []domain.RunID{run.ID, child.ID} {
		if got := get(ada, on); got == nil || !reflect.DeepEqual(*got, want) {
			t.Fatalf("a session of a carried tree with one subsession = %+v, want %+v", got, want)
		}
	}
	if _, err := e.db.PauseDelegates(t.Context(), ada, store.GrantWriter{By: ada, Via: "dashboard", Device: "dev-laptop"}); err != nil {
		t.Fatal(err)
	}
	want.Paused, want.PausedBy = true, []string{"own"}
	if got := get(ada, run.ID); got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("the owner's carried session while their Assistant is paused = %+v, want %+v", got, want)
	}
	byAssistant := want
	byAssistant.Locked, byAssistant.NoDevice = "Change this from the Cloudfield app or the cloudfield CLI on a signed-in device", true
	if got := getAs(assistant, ada, run.ID); got == nil || !reflect.DeepEqual(*got, byAssistant) {
		t.Fatalf("the owner's Assistant reads %+v, want %+v", got, byAssistant)
	}
	if got := getAs(assistant, bob.ID, run.ID); got != nil {
		t.Fatalf("another member's Assistant reads %+v, want no carry", got)
	}

	on.Store(false)
	if got := get(ada, run.ID); got != nil {
		t.Fatalf("with assistant-carry-answers off the owner reads %+v, want no carry", got)
	}
	on.Store(true)

	received := newCarryRun(t, e, ada)
	if err := e.db.TransferRun(t.Context(), received.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	for _, member := range []domain.MemberID{ada, bob.ID} {
		if got := get(member, received.ID); got != nil {
			t.Fatalf("a received session read by %s = %+v, want no carry", member, got)
		}
	}
}

// The carried state says why its owner cannot change the mark on this
// call: not from a signed-in device, or another member controls the
// session; from their device, with nobody else in control, it says nothing.
func TestRunCarrySaysWhyItsOwnerCannotChangeIt(t *testing.T) {
	e := newCarrySetEnv(t, carryOn)
	e.srv.cfg.Carry = carry.NewService(e.db, e.db, nil)
	ada := e.member.ID
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	setUp(t, e, ada, time.Now().Add(time.Minute))
	run := newCarryRun(t, e, ada)
	locked := func(ctx context.Context) (string, bool) {
		t.Helper()
		raw, perr := carryCall(t, e, ctx, ada, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run.ID)})
		if perr != nil {
			t.Fatal(perr)
		}
		var out protocol.RunResult
		if err := json.Unmarshal(raw, &out); err != nil || out.Run.Carry == nil {
			t.Fatalf("carry %+v err %v", out.Run.Carry, err)
		}
		return out.Run.Carry.Locked, out.Run.Carry.NoDevice
	}
	if got, noDevice := locked(fromDevice(t, ada)); got != "" || noDevice {
		t.Fatalf("from the owner's device = %q (no device %v), want nothing", got, noDevice)
	}
	if got, noDevice := locked(t.Context()); got != "Change this from the Cloudfield app or the cloudfield CLI on a signed-in device" || !noDevice {
		t.Fatalf("with no device = %q (no device %v), want the device line and no device", got, noDevice)
	}
	if _, _, err := e.srv.cfg.Control.Acquire(string(run.ID), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	if got, noDevice := locked(fromDevice(t, ada)); got != "Bob controls this session now" || noDevice {
		t.Fatalf("while Bob controls it = %q (no device %v), want Bob's line, with a device", got, noDevice)
	}
}

// TestRunCarryIsPausedUnderEveryPause: the carried state says paused while
// the Pause of a workspace the session reaches or the server's holds, as
// for the member's own.
func TestRunCarryIsPausedUnderEveryPause(t *testing.T) {
	e := newCarrySetEnv(t, func(context.Context) bool { return true })
	e.srv.cfg.Carry = carry.NewService(e.db, e.db, nil)
	ada := e.member.ID
	lib := &domain.Workspace{Name: "lib", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(t.Context(), lib); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: ada, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning,
		Extras: []domain.RunRepo{{WorkspaceID: lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main"}}}
	if err := e.db.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	setUp(t, e, ada, time.Now().Add(time.Minute))
	paused := func() bool {
		t.Helper()
		raw, perr := carryCall(t, e, fromDevice(t, ada), ada, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run.ID)})
		if perr != nil {
			t.Fatalf("run.get: %v", perr)
		}
		var out protocol.RunResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if out.Run.Carry == nil {
			t.Fatal("no carried state for the owner's live session")
		}
		return out.Run.Carry.Paused
	}
	if paused() {
		t.Fatal("paused with no Pause")
	}
	w := store.GrantWriter{By: ada, Via: "cli", Device: "dev-laptop"}
	for _, scope := range []string{store.WorkspaceScope(run.WorkspaceID), store.WorkspaceScope(lib.ID), store.ServerScope} {
		if _, err := e.db.PauseScope(t.Context(), scope, w); err != nil {
			t.Fatal(err)
		}
		if !paused() {
			t.Fatalf("not paused while the %s Pause holds", scope)
		}
		if _, err := e.db.ResumeScope(t.Context(), scope, w); err != nil {
			t.Fatal(err)
		}
		if paused() {
			t.Fatalf("paused after the %s Pause was lifted", scope)
		}
	}
}

// TestAnOrdinarySessionStartedAfterSetupIsOfferedWhereTheLaunchRuleHolds:
// a live root of the owner's that started after they set up their
// Assistant is offered to be carried, as an ordinary session, only while
// the launch rule carries their launches in its workspace; a subsession,
// another member and a session where the rule holds not read nothing.
func TestAnOrdinarySessionStartedAfterSetupIsOfferedWhereTheLaunchRuleHolds(t *testing.T) {
	e := newCarrySetEnv(t, func(context.Context) bool { return true })
	e.srv.cfg.Carry = carry.NewService(e.db, e.db, nil)
	ada := e.member.ID
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	get := func(member domain.MemberID, run domain.RunID) *protocol.RunCarryState {
		t.Helper()
		raw, perr := carryCall(t, e, fromDevice(t, member), member, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run)})
		if perr != nil {
			t.Fatalf("run.get %s as %s: %v", run, member, perr)
		}
		var out protocol.RunResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out.Run.Carry
	}
	setUp(t, e, ada, time.Now().Add(-time.Hour))
	run := newCarryRun(t, e, ada)
	child := newCarryChild(t, e, run, ada, "sub")
	var holds atomic.Bool
	var saw atomic.Value
	e.db.SetCarryLaunch(func(_ context.Context, _ *sql.Tx, r *domain.Run) (string, int, bool, error) {
		saw.Store(*r)
		return "grant-1", 1, holds.Load() && r.MemberID == ada && r.WorkspaceID == run.WorkspaceID, nil
	})
	if got := get(ada, run.ID); got != nil {
		t.Fatalf("an own session started after setup where the launch rule holds not = %+v, want no carry", got)
	}
	holds.Store(true)
	want := protocol.RunCarryState{Mode: string(carry.ModeOff), Ordinary: true, Subsessions: 1}
	if got := get(ada, run.ID); got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("an own session started after setup where the launch rule holds = %+v, want %+v", got, want)
	}
	if r, _ := saw.Load().(domain.Run); r.MemberID != ada || r.WorkspaceID != run.WorkspaceID {
		t.Fatalf("the launch rule read %+v, want the owner and the session's workspace", r)
	}
	if got := get(ada, child.ID); got != nil {
		t.Fatalf("a subsession = %+v, want no carry", got)
	}
	if got := get(bob.ID, run.ID); got != nil {
		t.Fatalf("another member reads %+v, want no carry", got)
	}
	e.db.SetCarryLaunch(nil)
	if got := get(ada, run.ID); got != nil {
		t.Fatalf("with no launch rule set = %+v, want no carry", got)
	}
}

// The owner's carried state names each Pause that holds, their own, the
// workspace's and the server's, in that order, with the workspace's name,
// and says when the session's newest sandbox started unconfined.
func TestRunCarryNamesThePausesThatHoldAndAnUnconfinedSandbox(t *testing.T) {
	e := newCarrySetEnv(t, carryOn)
	e.srv.cfg.Carry = carry.NewService(e.db, e.db, nil)
	ada := e.member.ID
	setUp(t, e, ada, time.Now().Add(time.Minute))
	run := newCarryRun(t, e, ada)
	if _, err := e.db.SetCarriedTree(t.Context(), store.CarryWrite{Member: ada, Run: run.ID, To: store.CarriedCarried,
		Source: store.CarrySourcePerson, Device: "dev-laptop", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	get := func() protocol.RunCarryState {
		t.Helper()
		raw, perr := carryCall(t, e, fromDevice(t, ada), ada, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run.ID)})
		if perr != nil {
			t.Fatal(perr)
		}
		var out protocol.RunResult
		if err := json.Unmarshal(raw, &out); err != nil || out.Run.Carry == nil {
			t.Fatalf("carry %+v err %v", out.Run.Carry, err)
		}
		return *out.Run.Carry
	}
	for _, sb := range []struct {
		confined   bool
		unconfined bool
	}{{false, true}, {true, false}} {
		if err := e.db.RecordCarrySandbox(t.Context(), store.CarrySandbox{RunID: run.ID, Sandbox: "sb", Confined: sb.confined,
			Reason: map[bool]string{false: string(reason.LFS)}[sb.confined], StartedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if got := get(); got.Unconfined != sb.unconfined {
			t.Fatalf("a newest sandbox started confined %v reads unconfined %v, want %v: %+v", sb.confined, got.Unconfined, sb.unconfined, got)
		}
	}
	admin := store.GrantWriter{By: ada, Via: "dashboard"}
	for _, c := range []struct {
		pause func() error
		want  []string
		named string
	}{
		{func() error { _, err := e.db.PauseScope(t.Context(), store.ServerScope, admin); return err }, []string{"server"}, ""},
		{func() error { _, err := e.db.PauseScope(t.Context(), store.WorkspaceScope(e.ws.ID), admin); return err }, []string{"workspace", "server"}, e.ws.Name},
		{func() error { _, err := e.db.PauseDelegates(t.Context(), ada, admin); return err }, []string{"own", "workspace", "server"}, e.ws.Name},
	} {
		if err := c.pause(); err != nil {
			t.Fatal(err)
		}
		if got := get(); !got.Paused || !reflect.DeepEqual(got.PausedBy, c.want) || got.PausedWorkspace != c.named || got.PausedElsewhere {
			t.Fatalf("carried state = %+v; want paused by %v in workspace %q, its own", got, c.want, c.named)
		}
	}
	for _, scope := range []string{store.ServerScope, store.WorkspaceScope(e.ws.ID)} {
		if _, err := e.db.ResumeScope(t.Context(), scope, admin); err != nil {
			t.Fatal(err)
		}
	}
	lib := &domain.Workspace{Name: "lib", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(t.Context(), lib); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.PauseScope(t.Context(), store.WorkspaceScope(lib.ID), admin); err != nil {
		t.Fatal(err)
	}
	if got := get(); !reflect.DeepEqual(got.PausedBy, []string{"own"}) {
		t.Fatalf("carried state = %+v; want only its owner's Pause while a workspace it does not reach is paused", got)
	}
	reaches := &domain.Run{WorkspaceID: e.ws.ID, MemberID: ada, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning,
		Extras: []domain.RunRepo{{WorkspaceID: lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main"}}}
	if err := e.db.CreateRun(t.Context(), reaches); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.SetCarriedTree(t.Context(), store.CarryWrite{Member: ada, Run: reaches.ID, To: store.CarriedCarried,
		Source: store.CarrySourcePerson, Device: "dev-laptop", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	run = reaches
	if got := get(); !reflect.DeepEqual(got.PausedBy, []string{"own", "workspace"}) || got.PausedWorkspace != "lib" || !got.PausedElsewhere {
		t.Fatalf("carried state = %+v; want paused by [own workspace] in workspace lib, which it reaches and is not its own", got)
	}
}
