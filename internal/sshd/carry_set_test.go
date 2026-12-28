package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func newCarrySetEnv(t *testing.T, on func(context.Context) bool) *testEnv {
	t.Helper()
	return newTestEnv(t, func(cfg *Config) {
		cfg.Control = control.New(control.Config{})
		cfg.CarryAnswersOn = on
	})
}

func carryOn(context.Context) bool { return true }

// fromDevice is a call by member from their signed-in device.
func fromDevice(t *testing.T, member domain.MemberID) context.Context {
	return context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: member, device: "dev-laptop"})
}

func carryCall(t *testing.T, e *testEnv, ctx context.Context, member domain.MemberID, method string, params any) (json.RawMessage, *protocol.Error) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return e.srv.dispatch(ctx, member, method, raw)
}

func wantCarryError(t *testing.T, what string, perr *protocol.Error, code int, message string) {
	t.Helper()
	if perr == nil || perr.Code != code || (message != "" && perr.Message != message) {
		t.Fatalf("%s = %v, want code %d %q", what, perr, code, message)
	}
}

func wantNoMark(t *testing.T, e *testEnv, member domain.MemberID, run domain.RunID) {
	t.Helper()
	if row, err := e.db.CarriedTreeOf(t.Context(), member, run); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("mark of %s for %s = %+v, %v; want none", run, member, row, err)
	}
}

func newCarryRun(t *testing.T, e *testEnv, member domain.MemberID) *domain.Run {
	t.Helper()
	r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: member, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.db.CreateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	return r
}

// setUp saves member's Assistant setup with its defaults at at.
func setUp(t *testing.T, e *testEnv, member domain.MemberID, at time.Time) {
	t.Helper()
	if _, err := e.db.SaveAssistantSetup(t.Context(), nil, store.SetupSave{Member: member, FormVersion: 1, Path: "new",
		Outcome: protocol.SetupDefaults, Wording: []byte("{}"), Digest: "test", Writer: store.GrantWriter{By: member, Via: "test"}, At: at}); err != nil {
		t.Fatal(err)
	}
}

// carried marks run's tree carried, as assistant.carry.adopt does.
func carried(t *testing.T, e *testEnv, member domain.MemberID, run domain.RunID) {
	t.Helper()
	if _, err := e.db.SetCarriedTree(t.Context(), store.CarryWrite{Member: member, Run: run, To: store.CarriedCarried,
		Source: store.CarrySourcePerson, Device: "dev-laptop", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

func newCarryChild(t *testing.T, e *testEnv, parent *domain.Run, owner domain.MemberID, key string) *domain.Run {
	t.Helper()
	c, _, err := e.db.ReserveChild(t.Context(), &domain.ChildReservation{ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID),
		WorkspaceID: parent.WorkspaceID, OwnerID: owner, AccountID: owner, Harness: "claude", Mode: domain.LaunchTUI, Purpose: key, Task: key,
		IdempotencyKey: key, RequestHash: key})
	if err != nil {
		t.Fatal(err)
	}
	child := &domain.Run{ID: c.RunID, WorkspaceID: parent.WorkspaceID, MemberID: owner, Harness: "claude", Mode: domain.LaunchTUI,
		Status: domain.RunRunning, Task: key}
	if err = e.db.CreateRunWithID(t.Context(), child); err != nil {
		t.Fatal(err)
	}
	return child
}

func TestCarrySetOnlyByTheOwnerFromASignedInDevice(t *testing.T) {
	e := newCarrySetEnv(t, carryOn)
	ada := e.member.ID
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	set := func(ctx context.Context, member domain.MemberID, run domain.RunID, state string, version int) (protocol.RunCarry, *protocol.Error) {
		t.Helper()
		raw, perr := carryCall(t, e, ctx, member, protocol.MethodAssistantCarrySet,
			protocol.CarrySetParams{RunID: string(run), State: state, ExpectedVersion: version})
		var out protocol.RunCarry
		if perr == nil {
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
		}
		return out, perr
	}
	inPerson := "assistant.carry.set: only you can change what your Assistant carries, from the Cloudfield app or the cloudfield CLI on a signed-in device"
	notOwner := "only the session's owner carries it"
	run := e.run.ID

	_, perr := set(t.Context(), ada, run, store.CarriedCarried, 0)
	wantCarryError(t, "no signed-in device", perr, protocol.CodeDenied, inPerson)
	_, perr = set(domain.WithVia(fromDevice(t, ada), "ChatGPT"), ada, run, store.CarriedCarried, 0)
	wantCarryError(t, "an app relaying for the owner", perr, protocol.CodeDenied, inPerson)
	_, perr = set(fromDevice(t, bob.ID), bob.ID, run, store.CarriedCarried, 0)
	wantCarryError(t, "another member", perr, protocol.CodeDenied, notOwner)
	bobsChild := newCarryChild(t, e, e.run, bob.ID, "bobs")
	_, perr = set(fromDevice(t, bob.ID), bob.ID, bobsChild.ID, store.CarriedCarried, 0)
	wantCarryError(t, "the owner of a subsession of another member's tree", perr, protocol.CodeDenied, notOwner)
	_, perr = set(fromDevice(t, ada), ada, "run-missing", store.CarriedCarried, 0)
	wantCarryError(t, "a missing session", perr, protocol.CodeNotFound, "")

	received := newCarryRun(t, e, ada)
	if err := e.db.TransferRun(t.Context(), received.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	_, perr = set(fromDevice(t, bob.ID), bob.ID, received.ID, store.CarriedCarried, 0)
	wantCarryError(t, "a received session", perr, protocol.CodeDenied, "you received this session; adopt it first")
	if err := e.db.AdoptRun(t.Context(), received.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	_, perr = set(fromDevice(t, bob.ID), bob.ID, received.ID, store.CarriedCarried, 0)
	wantCarryError(t, "an adopted session of another member's home", perr, protocol.CodeDenied, notOwner)

	controlled := newCarryRun(t, e, ada)
	if _, _, err := e.srv.cfg.Control.Acquire(string(controlled.ID), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	_, perr = set(fromDevice(t, ada), ada, controlled.ID, store.CarriedCarried, 0)
	wantCarryError(t, "a session another member controls", perr, protocol.CodeDenied, "Bob controls this session now")
	for _, id := range []domain.RunID{run, received.ID, controlled.ID} {
		wantNoMark(t, e, ada, id)
		wantNoMark(t, e, bob.ID, id)
	}

	// Only assistant.carry.adopt creates a mark: carry.set on a tree with none is refused, before setup and after it.
	unmarked := "assistant.carry.set: your Assistant does not carry this session; Carry this one carries a session you started before setup"
	finished := newCarryRun(t, e, ada)
	if _, err := e.db.UpdateRunStatus(t.Context(), finished.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	unmarkedChild := newCarryChild(t, e, e.run, ada, "unmarked")
	for _, id := range []domain.RunID{run, unmarkedChild.ID, finished.ID} {
		_, perr = set(fromDevice(t, ada), ada, id, store.CarriedCarried, 0)
		wantCarryError(t, "carry.set on an unmarked tree before setup", perr, protocol.CodeInvalidState, "assistant.carry.set: set up your Assistant first")
	}
	setUp(t, e, ada, time.Now().Add(time.Minute))
	for _, id := range []domain.RunID{run, unmarkedChild.ID, finished.ID} {
		_, perr = set(fromDevice(t, ada), ada, id, store.CarriedCarried, 0)
		wantCarryError(t, "carry.set on an unmarked tree", perr, protocol.CodeInvalidState, unmarked)
		wantNoMark(t, e, ada, id)
	}
	if _, perr = carryCall(t, e, fromDevice(t, ada), ada, protocol.MethodAssistantCarryAdopt, protocol.CarryAdoptParams{RunIDs: []string{string(run)}}); perr != nil {
		t.Fatalf("the owner carries the session: %v", perr)
	}
	if row, err := e.db.CarriedTreeOf(t.Context(), ada, run); err != nil || row.SetDevice != "dev-laptop" || row.Source != store.CarrySourceAdopt {
		t.Fatalf("row = %+v, %v", row, err)
	}

	_, perr = set(fromDevice(t, ada), ada, run, store.CarriedAskFirst, 0)
	wantCarryError(t, "a stale version", perr, protocol.CodeConflict, "changed on another device: it is now carried")
	var current protocol.RunCarry
	if err := json.Unmarshal(perr.Data, &current); err != nil || current.Mark != store.CarriedCarried || current.Version != 1 {
		t.Fatalf("conflict data = %s, %v; want the current mark", perr.Data, err)
	}
	_, perr = set(fromDevice(t, ada), ada, run, store.CarriedCarried, 1)
	wantCarryError(t, "a change the state does not allow", perr, protocol.CodeInvalidParams, "carried cannot change to carried")

	child := newCarryChild(t, e, e.run, ada, "own")
	got, perr := set(fromDevice(t, ada), ada, child.ID, store.CarriedAskFirst, 1)
	if perr != nil {
		t.Fatalf("the owner changes the tree from a subsession: %v", perr)
	}
	if want := (protocol.RunCarry{RunID: string(child.ID), RootRunID: string(run), Mark: store.CarriedAskFirst, Version: 2}); got != want {
		t.Fatalf("result = %+v, want %+v", got, want)
	}
}

// Another member in control of a tree's root refuses carry.set on the tree
// by any of its sessions.
func TestCarrySetRefusedWhileAnotherMemberControlsTheRoot(t *testing.T) {
	e := newCarrySetEnv(t, carryOn)
	ada := e.member.ID
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	child := newCarryChild(t, e, e.run, ada, "own")
	if _, _, err := e.srv.cfg.Control.Acquire(string(e.run.ID), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	_, perr := carryCall(t, e, fromDevice(t, ada), ada, protocol.MethodAssistantCarrySet,
		protocol.CarrySetParams{RunID: string(child.ID), State: store.CarriedCarried})
	wantCarryError(t, "a subsession whose root another member controls", perr, protocol.CodeDenied, "Bob controls this session now")
	wantNoMark(t, e, ada, e.run.ID)
}

// Taking a carried tree over releases the caller's pushes held in it at
// once, and their Needs you item says so.
func TestCarrySetTakeOverReleasesTheTreesHeldPushes(t *testing.T) {
	var holder *carry.Holder
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Control = control.New(control.Config{})
		cfg.CarryAnswersOn = carryOn
		cfg.ReleaseHeldTree = func(ctx context.Context, member domain.MemberID, root domain.RunID) error {
			return holder.ReleaseHeldTree(ctx, member, root, carry.ReleaseCarryChanged)
		}
	})
	var rechecked []domain.RunID
	holder = &carry.Holder{Store: e.db, Recheck: func(run domain.RunID) { rechecked = append(rechecked, run) }}
	ada, run := e.member.ID, e.run.ID
	set := func(state string, version int) {
		t.Helper()
		if _, perr := carryCall(t, e, fromDevice(t, ada), ada, protocol.MethodAssistantCarrySet,
			protocol.CarrySetParams{RunID: string(run), State: state, ExpectedVersion: version}); perr != nil {
			t.Fatalf("set %s: %v", state, perr)
		}
	}
	carried(t, e, ada, run)

	e.runs.mu.Lock()
	if e.runs.sudo == nil {
		e.runs.sudo = map[domain.RunID][]domain.RunInputRequest{}
	}
	e.runs.sudo[run] = []domain.RunInputRequest{{ID: "p1", SessionID: "s1", Kind: "permission"}}
	e.runs.mu.Unlock()
	key := domain.InputNeed(run, "p1")
	arose := time.Now().Truncate(time.Second)
	if err := e.db.InsertCarryHold(t.Context(), &store.CarryHold{MemberID: ada, NeedKey: key, RunID: run, AroseAt: arose,
		ClaimBy: arose.Add(5 * time.Minute), CapAt: arose.Add(15 * time.Minute), UntilAt: arose.Add(5 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	item := attentionItems(t, e, ada, protocol.AttentionListParams{})[run]
	if want := (protocol.AttentionHold{State: store.CarryHolding, Until: arose.Add(5 * time.Minute).UTC().Format(time.RFC3339)}); item.Hold == nil || *item.Hold != want {
		t.Fatalf("hold of the held item = %+v, want %+v", item.Hold, want)
	}

	set(store.CarriedTakenOver, 1)
	if h, err := e.db.GetCarryHold(t.Context(), ada, key); err != nil || h.State != store.CarryHoldReleased || h.ReleasedWhy != string(carry.ReleaseCarryChanged) {
		t.Fatalf("hold = %+v, %v; want released for %s", h, err, carry.ReleaseCarryChanged)
	}
	if len(rechecked) != 1 || rechecked[0] != run {
		t.Fatalf("read again %v, want %s", rechecked, run)
	}
	item = attentionItems(t, e, ada, protocol.AttentionListParams{})[run]
	if item.Hold == nil || item.Hold.State != store.CarryHoldReleased || item.Hold.Why != string(carry.ReleaseCarryChanged) {
		t.Fatalf("hold of the released item = %+v, want released for %s", item.Hold, carry.ReleaseCarryChanged)
	}
}

// A carry.set whose mark is written succeeds when the pushes held in the
// tree could not be released.
func TestCarrySetSucceedsWhenHeldPushesAreNotReleased(t *testing.T) {
	released := 0
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Control = control.New(control.Config{})
		cfg.CarryAnswersOn = carryOn
		cfg.ReleaseHeldTree = func(context.Context, domain.MemberID, domain.RunID) error {
			released++
			return errors.New("database is locked")
		}
	})
	ada, run := e.member.ID, e.run.ID
	carried(t, e, ada, run)
	if _, perr := carryCall(t, e, fromDevice(t, ada), ada, protocol.MethodAssistantCarrySet,
		protocol.CarrySetParams{RunID: string(run), State: store.CarriedTakenOver, ExpectedVersion: 1}); perr != nil {
		t.Fatalf("take over: %v", perr)
	}
	if released != 1 {
		t.Fatalf("release tried %d times, want once", released)
	}
	if row, err := e.db.CarriedTreeOf(t.Context(), ada, run); err != nil || row.State != store.CarriedTakenOver {
		t.Fatalf("mark = %+v, %v; want %s", row, err, store.CarriedTakenOver)
	}
}

func TestCarryMethodsRefusedFromAssistantAndConnector(t *testing.T) {
	e := newCarrySetEnv(t, carryOn)
	ada := e.member.ID
	set := protocol.CarrySetParams{RunID: string(e.run.ID), State: store.CarriedCarried}
	adopt := protocol.CarryAdoptParams{RunIDs: []string{string(e.run.ID)}}
	connector := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: ada, connector: "conn-1", device: "dev-1"})
	for method, params := range map[string]any{protocol.MethodAssistantCarrySet: set, protocol.MethodAssistantCarryAdopt: adopt} {
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		_, perr := e.srv.AssistantLocal(ada).Call(t.Context(), method, raw)
		wantCarryError(t, "the Assistant calls "+method, perr, protocol.CodeDenied, "")
		_, perr = e.srv.dispatch(connector, ada, method, raw)
		wantCarryError(t, "a connector calls "+method, perr, protocol.CodeDenied, "")
	}
	wantNoMark(t, e, ada, e.run.ID)
}

func TestCarryAdoptCarriesOnlyTheListedTrees(t *testing.T) {
	e := newCarrySetEnv(t, carryOn)
	ada := e.member.ID
	second, unlisted := newCarryRun(t, e, ada), newCarryRun(t, e, ada)
	adopt := func(ids ...domain.RunID) ([]protocol.RunCarry, *protocol.Error) {
		t.Helper()
		p := protocol.CarryAdoptParams{RunIDs: []string{}}
		for _, id := range ids {
			p.RunIDs = append(p.RunIDs, string(id))
		}
		raw, perr := carryCall(t, e, fromDevice(t, ada), ada, protocol.MethodAssistantCarryAdopt, p)
		var out []protocol.RunCarry
		if perr == nil {
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
		}
		return out, perr
	}

	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	bobs := newCarryRun(t, e, bob.ID)
	_, perr := carryCall(t, e, fromDevice(t, bob.ID), bob.ID, protocol.MethodAssistantCarryAdopt, protocol.CarryAdoptParams{RunIDs: []string{string(bobs.ID)}})
	wantCarryError(t, "a member who never set up their Assistant adopts", perr, protocol.CodeInvalidState, "assistant.carry.adopt: set up your Assistant first")
	wantNoMark(t, e, bob.ID, bobs.ID)
	_, perr = adopt(e.run.ID)
	wantCarryError(t, "adopting before setup", perr, protocol.CodeInvalidState, "assistant.carry.adopt: set up your Assistant first")
	setUp(t, e, ada, time.Now())
	// The form offered once more is saved as shown; Ada, on defaults, is still set up.
	if _, err := e.db.SaveAssistantSetup(t.Context(), nil, store.SetupSave{Member: ada, BaseVersion: 1, FormVersion: 1, Path: "new",
		Outcome: protocol.SetupShown, Wording: []byte("{}"), Digest: "test", Writer: store.GrantWriter{By: ada, Via: "test"}, At: time.Now()}); err != nil {
		t.Fatal(err)
	}

	many := make([]domain.RunID, protocol.CarryAdoptMax+1)
	for i := range many {
		many[i] = domain.RunID(fmt.Sprintf("run-%d", i))
	}
	_, perr = adopt(many...)
	wantCarryError(t, "more sessions than one call carries", perr, protocol.CodeInvalidParams,
		fmt.Sprintf("assistant.carry.adopt: at most %d sessions at once", protocol.CarryAdoptMax))

	got, perr := adopt(e.run.ID, second.ID)
	if perr != nil {
		t.Fatalf("adopt: %v", perr)
	}
	want := []protocol.RunCarry{
		{RunID: string(e.run.ID), RootRunID: string(e.run.ID), Mark: store.CarriedCarried, Version: 1},
		{RunID: string(second.ID), RootRunID: string(second.ID), Mark: store.CarriedCarried, Version: 1},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("adopted %+v, want %+v", got, want)
	}
	wantNoMark(t, e, ada, unlisted.ID)

	_, perr = adopt(unlisted.ID, e.run.ID)
	wantCarryError(t, "adopt with a carried session", perr, protocol.CodeInvalidParams,
		"assistant.carry.adopt: session "+string(e.run.ID)+" is not a live session of yours that nobody carries")
	wantNoMark(t, e, ada, unlisted.ID)

	controlled := newCarryRun(t, e, ada)
	if _, _, err := e.srv.cfg.Control.Acquire(string(controlled.ID), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	_, perr = adopt(unlisted.ID, controlled.ID)
	wantCarryError(t, "adopt with a session another member controls", perr, protocol.CodeInvalidParams,
		"assistant.carry.adopt: session "+string(controlled.ID)+" is not a live session of yours that nobody carries")
	wantNoMark(t, e, ada, unlisted.ID)
	wantNoMark(t, e, ada, controlled.ID)

	continued := &domain.Run{WorkspaceID: e.ws.ID, MemberID: ada, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning,
		Branch: "backup/release", WorkingBranch: "release/2.4"}
	if err := e.db.CreateRun(t.Context(), continued); err != nil {
		t.Fatal(err)
	}
	_, perr = adopt(unlisted.ID, continued.ID)
	wantCarryError(t, "adopt with a session that continues a branch", perr, protocol.CodeInvalidState,
		"assistant.carry.adopt: a carried session can push only its own new branch; this session continues release/2.4: finish it here, or start a new session on a new branch to carry")
	wantNoMark(t, e, ada, unlisted.ID)
	wantNoMark(t, e, ada, continued.ID)
}

func TestCarryMethodsUnavailableWhileSwitchedOff(t *testing.T) {
	off := "carrying is not switched on on this server (assistant-carry-answers)"
	for name, on := range map[string]func(context.Context) bool{"unset": nil, "off": func(context.Context) bool { return false }} {
		e := newCarrySetEnv(t, on)
		ada := e.member.ID
		_, perr := carryCall(t, e, fromDevice(t, ada), ada, protocol.MethodAssistantCarrySet,
			protocol.CarrySetParams{RunID: string(e.run.ID), State: store.CarriedCarried})
		wantCarryError(t, name+": set", perr, protocol.CodeUnavailable, off)
		continued := &domain.Run{WorkspaceID: e.ws.ID, MemberID: ada, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning,
			Branch: "backup/release", WorkingBranch: "release/2.4"}
		if err := e.db.CreateRun(t.Context(), continued); err != nil {
			t.Fatal(err)
		}
		_, perr = carryCall(t, e, fromDevice(t, ada), ada, protocol.MethodAssistantCarryAdopt,
			protocol.CarryAdoptParams{RunIDs: []string{string(e.run.ID), string(continued.ID)}})
		wantCarryError(t, name+": adopt", perr, protocol.CodeUnavailable, off)
		wantNoMark(t, e, ada, e.run.ID)
	}
}
