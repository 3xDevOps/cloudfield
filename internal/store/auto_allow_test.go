package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func attachChild(t *testing.T, db *DB, parent, child *domain.Run) {
	t.Helper()
	if _, err := db.db.Exec(
		`INSERT INTO run_children (run_id, parent_run_id, root_run_id, tree_key, workspace_id, owner_member_id,
			account_member_id, harness, mode, purpose, task, base_commit, idempotency_key, request_hash, state, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 'claude', 'acp', 'p', 't', 'c', ?, 'h', 'started', 1)`,
		child.ID, parent.ID, parent.ID, parent.ID, child.WorkspaceID, child.MemberID, child.MemberID, child.ID); err != nil {
		t.Fatal(err)
	}
}

func liveACP(t *testing.T, db *DB, w domain.WorkspaceID, m domain.MemberID) *domain.Run {
	t.Helper()
	r := &domain.Run{WorkspaceID: w, MemberID: m, HomeMemberID: m, Task: "t", Harness: "claude", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := db.CreateRun(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRunAutoAllowFollowsTheNearestChoiceThenTheLaunchersSetting(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	parent, child, other := liveACP(t, db, w.ID, ada.ID), liveACP(t, db, w.ID, ada.ID), liveACP(t, db, w.ID, ada.ID)
	attachChild(t, db, parent, child)
	resolve := func(r *domain.Run) AutoAllow {
		t.Helper()
		a, err := db.RunAutoAllow(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	set := func(r *domain.Run, on bool, by domain.MemberID) {
		t.Helper()
		if err := db.SetRunAutoAllow(ctx, AutoAllowRow{RunID: r.ID, On: on, SetBy: by, SetAt: time.Now(),
			Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []*domain.Run{parent, child, other} {
		if a := resolve(r); a.On || a.From != "" {
			t.Fatalf("with nothing chosen, %s = %+v", r.ID, a)
		}
	}
	set(other, false, bob.ID)
	if err := db.SetRunAutoAllow(ctx, AutoAllowRow{RunID: other.ID, On: true, SetBy: ada.ID, SetAt: time.Now(),
		Source: domain.AutoAllowSourceLaunch, Client: domain.AutoAllowClientCLI}); err != nil {
		t.Fatal(err)
	}
	if a := resolve(other); a.On || a.SetBy != bob.ID {
		t.Fatalf("a launch's choice replaced one made for the session since: %+v", a)
	}
	if err := db.ClearRunAutoAllow(ctx, other.ID); err != nil {
		t.Fatal(err)
	}

	set(parent, true, bob.ID)
	if a := resolve(child); !a.On || a.From != domain.AutoAllowParent || a.RunID != parent.ID || a.SetBy != bob.ID {
		t.Fatalf("a child of a session that is on = %+v", a)
	}
	if a := resolve(other); a.On {
		t.Fatalf("a session outside the tree = %+v", a)
	}
	set(child, false, ada.ID)
	if a := resolve(child); a.On || a.From != domain.AutoAllowSession {
		t.Fatalf("a child set to ask under a parent that is on = %+v", a)
	}
	set(child, true, ada.ID)
	set(parent, false, ada.ID)
	if a := resolve(child); a.On || a.From != domain.AutoAllowParent {
		t.Fatalf("turning the parent off left its child on: %+v", a)
	}

	if err := db.SetMemberAutoAllow(ctx, AutoAllowRow{SetBy: ada.ID, On: true, SetAt: time.Now(), Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*domain.Run{parent, child, other} {
		if a := resolve(r); !a.On || a.From != domain.AutoAllowMember || a.SetBy != ada.ID || a.Source != domain.AutoAllowSourceCard {
			t.Fatalf("with the launcher's setting on, %s = %+v", r.ID, a)
		}
	}
	if n, err := db.MemberAutoAllowReach(ctx, ada.ID); err != nil || n != 3 {
		t.Fatalf("reach = %d, %v, want 3", n, err)
	}
	set(other, false, ada.ID)
	if a := resolve(other); a.On {
		t.Fatalf("one session set back to ask = %+v", a)
	}
	if err := db.ClearRunAutoAllow(ctx, other.ID); err != nil {
		t.Fatal(err)
	}

	set(other, true, ada.ID)
	kept, keptOn := liveACP(t, db, w.ID, ada.ID), liveACP(t, db, w.ID, ada.ID)
	attachChild(t, db, other, kept)
	attachChild(t, db, other, keptOn)
	set(keptOn, true, ada.ID)
	if err := db.TransferRunWithHandoff(ctx, &HandoffOutbox{ID: "handoff-1", WorkspaceID: w.ID, RunID: other.ID,
		ActorID: ada.ID, FromMemberID: ada.ID, ToMemberID: bob.ID}); err != nil {
		t.Fatal(err)
	}
	if a := resolve(other); a.On || a.Source != domain.AutoAllowSourceHandoff {
		t.Fatalf("a session handed to Bob keeps Ada's choice: %+v", a)
	}
	for _, r := range []*domain.Run{kept, keptOn} {
		if a := resolve(r); a.On || a.Source != domain.AutoAllowSourceHandoff {
			t.Fatalf("a subsession the handoff left with Ada, whose setting is on, does not ask: %+v", a)
		}
	}
	if err := db.SetMemberAutoAllow(ctx, AutoAllowRow{SetBy: bob.ID, On: true, SetAt: time.Now(), Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	if a := resolve(other); a.On {
		t.Fatalf("Bob's setting covers a session he did not launch: %+v", a)
	}
	if err := db.ClearRunAutoAllow(ctx, other.ID); err != nil {
		t.Fatal(err)
	}
	if a := resolve(other); a.On {
		t.Fatalf("without the handoff row, Bob's setting covers a session Ada launched: %+v", a)
	}
	if n, err := db.MemberAutoAllowReach(ctx, bob.ID); err != nil || n != 0 {
		t.Fatalf("Bob's reach = %d, %v, want 0", n, err)
	}

	if err := db.SetMemberAutoAllow(ctx, AutoAllowRow{SetBy: ada.ID, SetAt: time.Now(), Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	if a := resolve(parent); a.On {
		t.Fatalf("after the setting was turned off = %+v", a)
	}

	set(parent, true, ada.ID)
	if _, err := db.UpdateRunStatus(ctx, parent.ID, domain.RunInterrupted, "server restarted", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if a := resolve(parent); !a.On {
		t.Fatalf("an interrupted session lost its choice: %+v", a)
	}
	if _, err := db.UpdateRunStatus(ctx, parent.ID, domain.RunCompleted, "closed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if a := resolve(parent); a.On || a.From != "" {
		t.Fatalf("a closed session kept its choice for a reopen: %+v", a)
	}
	// A relaunch that fails puts the closed row back with UpdateRun: an on
	// set while it was briefly running goes with it.
	reopened, err := db.GetRun(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	reopened.Status = domain.RunRunning
	if err := db.UpdateRun(ctx, reopened); err != nil {
		t.Fatal(err)
	}
	set(parent, true, ada.ID)
	reopened.Status = domain.RunCompleted
	if err := db.UpdateRun(ctx, reopened); err != nil {
		t.Fatal(err)
	}
	if a := resolve(parent); a.On || a.From != "" {
		t.Fatalf("a failed relaunch kept the on set during it: %+v", a)
	}

	// A person's off on a session that is not running outlives their
	// turning the member setting on; on a running one it goes, with a note.
	stopped, running := liveACP(t, db, w.ID, ada.ID), liveACP(t, db, w.ID, ada.ID)
	set(stopped, false, ada.ID)
	set(running, false, ada.ID)
	if _, err := db.UpdateRunStatus(ctx, stopped.ID, domain.RunFailed, "killed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.SetMemberAutoAllow(ctx, AutoAllowRow{SetBy: ada.ID, On: true, SetAt: time.Now(), Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	if a := resolve(stopped); a.On || a.From != domain.AutoAllowSession {
		t.Fatalf("the member setting silently removed the off on a session that is not running: %+v", a)
	}
	if a := resolve(running); !a.On || a.From != domain.AutoAllowMember {
		t.Fatalf("the member setting does not cover a running session set to ask before it: %+v", a)
	}
	if err := db.SetMemberAutoAllow(ctx, AutoAllowRow{SetBy: ada.ID, SetAt: time.Now(), Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}

	if err := db.SetRunAutoAllow(ctx, AutoAllowRow{RunID: parent.ID, On: true, SetBy: ada.ID, SetAt: time.Now(),
		Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientCLI}); !errors.Is(err, ErrConflict) {
		t.Fatalf("turning a closed session on = %v, want ErrConflict", err)
	}
	set(child, false, ada.ID)
	if _, err := db.UpdateRunStatus(ctx, child.ID, domain.RunCompleted, "closed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if a := resolve(child); a.From != domain.AutoAllowSession || a.On {
		t.Fatalf("closing a session erased the choice to keep asking: %+v", a)
	}
}

// Ending a choice whose chooser lost the right to steer writes the
// session's own off naming that chooser, only while that very choice still
// covers it, and nothing but a person's new choice there removes it: not
// the member setting.
func TestEndRunAutoAllowEndsOnlyTheChoiceItRead(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	parent, child, own, follows := liveACP(t, db, w.ID, ada.ID), liveACP(t, db, w.ID, ada.ID), liveACP(t, db, w.ID, ada.ID), liveACP(t, db, w.ID, ada.ID)
	attachChild(t, db, parent, child)
	attachChild(t, db, child, own)
	attachChild(t, db, child, follows)
	resolve := func(r *domain.Run) AutoAllow {
		t.Helper()
		a, err := db.RunAutoAllow(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	set := func(r *domain.Run, by domain.MemberID) {
		t.Helper()
		if err := db.SetRunAutoAllow(ctx, AutoAllowRow{RunID: r.ID, On: true, SetBy: by, SetAt: time.Now(),
			Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
			t.Fatal(err)
		}
	}
	lost := func(r *domain.Run, by domain.MemberID) bool {
		a := resolve(r)
		return !a.On && a.From == domain.AutoAllowSession && a.SetBy == by && a.Source == domain.AutoAllowSourceSteerLost && a.Client == ""
	}
	set(parent, bob.ID)
	set(own, ada.ID)
	if err := db.EndRunAutoAllow(ctx, child.ID, resolve(child), time.Now()); err != nil {
		t.Fatal(err)
	}
	if !lost(child, bob.ID) {
		t.Fatalf("the child Bob's choice reached from its parent = %+v", resolve(child))
	}
	if a := resolve(parent); !a.On || a.SetBy != bob.ID {
		t.Fatalf("ending it on the child ended it on the parent: %+v", a)
	}
	if a := resolve(follows); a.On || a.From != domain.AutoAllowParent || a.RunID != child.ID {
		t.Fatalf("a session under the child that followed it = %+v", a)
	}
	if a := resolve(own); !a.On || a.SetBy != ada.ID {
		t.Fatalf("a session under the child with its own choice = %+v", a)
	}

	read := resolve(parent)
	set(parent, ada.ID)
	if err := db.EndRunAutoAllow(ctx, parent.ID, read, time.Now()); !errors.Is(err, ErrConflict) {
		t.Fatalf("ending a choice a person replaced since = %v, want ErrConflict", err)
	}
	if a := resolve(parent); !a.On || a.SetBy != ada.ID {
		t.Fatalf("a late end overwrote Ada's new choice: %+v", a)
	}

	solo := liveACP(t, db, w.ID, ada.ID)
	setting := AutoAllowRow{SetBy: ada.ID, On: true, SetAt: time.Now(), Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}
	if err := db.SetMemberAutoAllow(ctx, setting); err != nil {
		t.Fatal(err)
	}
	if err := db.EndRunAutoAllow(ctx, solo.ID, resolve(solo), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.SetMemberAutoAllow(ctx, AutoAllowRow{SetBy: ada.ID, SetAt: time.Now(), Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetMemberAutoAllow(ctx, setting); err != nil {
		t.Fatal(err)
	}
	if !lost(solo, ada.ID) {
		t.Fatalf("turning Ada's setting on again removed the off her lost right wrote: %+v", resolve(solo))
	}
	if n, err := db.MemberAutoAllowReach(ctx, ada.ID); err != nil || n != 1 {
		t.Fatalf("Ada's reach = %d, %v; want 1, the parent: the child keeps its end, the sessions under it follow that, and so does the session her lost right ended", n, err)
	}
	if err := db.EndRunAutoAllow(ctx, solo.ID, resolve(solo), time.Now()); !errors.Is(err, ErrConflict) {
		t.Fatalf("ending a session that asks = %v, want ErrConflict", err)
	}
}

// The off that ended a lost choice is replaced by nothing but a turn-on of
// its session: not a handoff away and back, not the handoff that detaches a
// subsession, not an off or a clear that read the session before it was
// written.
func TestOnlyATurnOnReplacesASteerLostOff(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	parent, child := liveACP(t, db, w.ID, ada.ID), liveACP(t, db, w.ID, ada.ID)
	attachChild(t, db, parent, child)
	lose := func(r *domain.Run) {
		t.Helper()
		if err := db.SetRunAutoAllow(ctx, AutoAllowRow{RunID: r.ID, On: true, SetBy: bob.ID, SetAt: time.Now(),
			Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
			t.Fatal(err)
		}
		a, err := db.RunAutoAllow(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.EndRunAutoAllow(ctx, r.ID, a, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	lost := func(r *domain.Run, when string) {
		t.Helper()
		a, err := db.RunAutoAllow(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if a.On || a.From != domain.AutoAllowSession || a.Source != domain.AutoAllowSourceSteerLost || a.SetBy != bob.ID {
			t.Fatalf("%s: %+v, want the off that ended Bob's choice", when, a)
		}
	}
	lose(parent)
	lose(child)
	for _, to := range []domain.MemberID{bob.ID, ada.ID} {
		if err := db.TransferRun(ctx, parent.ID, to); err != nil {
			t.Fatal(err)
		}
	}
	lost(parent, "handed to Bob and back")
	lost(child, "a subsession the handoff detached")

	off := AutoAllowRow{RunID: parent.ID, SetBy: ada.ID, SetAt: time.Now(), Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientCLI}
	if err := db.SetRunAutoAllow(ctx, off); !errors.Is(err, ErrConflict) {
		t.Fatalf("an off over it = %v, want ErrConflict", err)
	}
	lost(parent, "after an off")
	if err := db.ClearRunAutoAllow(ctx, parent.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("clearing it = %v, want ErrConflict", err)
	}
	lost(parent, "after a clear")
	on := off
	on.On = true
	if err := db.SetRunAutoAllow(ctx, on); err != nil {
		t.Fatal(err)
	}
	if a, err := db.RunAutoAllow(ctx, parent.ID); err != nil || !a.On || a.SetBy != ada.ID {
		t.Fatalf("Ada's turn-on = %+v, %v", a, err)
	}
}

func TestRunAutoAllowDefaultSurvivesLoginSwitch(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	w := mustCreateWorkspace(t, db)
	owner := mustCreateMember(t, db).ID
	launch := func(policy domain.PermissionPrompts) *domain.Run {
		t.Helper()
		r := &domain.Run{WorkspaceID: w.ID, MemberID: owner, Harness: "claude",
			Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning, PromptPolicy: policy}
		if err := db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	check := func(r *domain.Run, want AutoAllow) {
		t.Helper()
		if got, err := db.RunAutoAllow(ctx, r.ID); err != nil || got != want {
			t.Fatalf("RunAutoAllow(%s) = %+v, %v, want %+v", r.ID, got, err, want)
		}
	}
	own := launch(domain.PermissionPromptsAllow)
	second := launch(domain.PermissionPromptsAllow)
	ask := launch(domain.PermissionPromptsAsk)
	legacy := launch("")
	implicit := AutoAllow{From: domain.AutoAllowMember, AutoAllowRow: AutoAllowRow{
		On: true, SetBy: owner, Source: domain.AutoAllowSourceDefault, SetAt: own.CreatedAt}}
	check(own, implicit)
	secondDefault := implicit
	secondDefault.SetAt = second.CreatedAt
	check(second, secondDefault)
	check(ask, AutoAllow{})
	check(legacy, AutoAllow{})
	if got, err := db.MemberAutoAllow(ctx, owner); err != nil || got != (AutoAllowRow{}) {
		t.Fatalf("unset member choice = %+v, %v", got, err)
	}
	if ids, err := db.AutoAllowCandidates(ctx); err != nil || len(ids) != 2 || !slices.Contains(ids, own.ID) || !slices.Contains(ids, second.ID) {
		t.Fatalf("default candidates = %v, %v, want %s and %s", ids, err, own.ID, second.ID)
	}
	move := func(login domain.LoginID) {
		t.Helper()
		if _, err := db.SetRunAccount(ctx, own.ID, domain.Account{Member: owner, Login: login}, false, RunAccountManualReason, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	move(addLogin(t, db, owner, "work").ID)
	check(own, implicit)
	move("")
	check(own, implicit)
	own.PromptPolicy = domain.PermissionPromptsAsk
	if err := db.UpdateRun(ctx, own); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetRun(ctx, own.ID); err != nil || got.PromptPolicy != domain.PermissionPromptsAllow {
		t.Fatalf("launch policy after update = %+v, %v", got, err)
	}

	parent := liveACP(t, db, w.ID, owner)
	attachChild(t, db, parent, second)
	row := AutoAllowRow{RunID: parent.ID, SetBy: owner, On: true, SetAt: time.Now().UTC(), Source: domain.AutoAllowSourceLaunch, Client: domain.AutoAllowClientCLI}
	if err := db.SetRunAutoAllow(ctx, row); err != nil {
		t.Fatal(err)
	}
	check(second, AutoAllow{From: domain.AutoAllowParent, AutoAllowRow: row})
	if err := db.ClearRunAutoAllow(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	off := AutoAllowRow{SetBy: owner, SetAt: time.Now().UTC(), Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}
	if err := db.SetMemberAutoAllow(ctx, off); err != nil {
		t.Fatal(err)
	}
	if got, err := db.MemberAutoAllow(ctx, owner); err != nil || got != off {
		t.Fatalf("explicit ask = %+v, %v, want %+v", got, err, off)
	}
	check(own, AutoAllow{})
	check(second, AutoAllow{})
	if ids, err := db.AutoAllowCandidates(ctx); err != nil || len(ids) != 0 {
		t.Fatalf("candidates after ask = %v, %v", ids, err)
	}
	on := AutoAllowRow{SetBy: owner, On: true, SetAt: time.Now().UTC(), Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}
	if err := db.SetMemberAutoAllow(ctx, on); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*domain.Run{own, second, ask, legacy} {
		check(r, AutoAllow{From: domain.AutoAllowMember, AutoAllowRow: on})
	}
}

func TestRunAutoAllowDefaultNeedsAnIntactTreeAndEndsOnSteerLoss(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	parent := liveACP(t, db, w.ID, m.ID)
	child := &domain.Run{ID: "child", WorkspaceID: w.ID, MemberID: m.ID, Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunCompleted, PromptPolicy: domain.PermissionPromptsAllow}
	if err := db.CreateRunWithID(ctx, child); err != nil {
		t.Fatal(err)
	}
	attachChild(t, db, parent, child)
	if ids, err := db.AutoAllowCandidates(ctx); err != nil || len(ids) != 1 || ids[0] != child.ID {
		t.Fatalf("candidates for a closed Standard session = %v, %v", ids, err)
	}
	choice, err := db.RunAutoAllow(ctx, child.ID)
	if err != nil || !choice.On || choice.Source != domain.AutoAllowSourceDefault {
		t.Fatalf("child default = %+v, %v", choice, err)
	}
	if err := db.EndRunAutoAllow(ctx, child.ID, choice, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, err := db.RunAutoAllow(ctx, child.ID); err != nil || got.On || got.Source != domain.AutoAllowSourceSteerLost || got.SetBy != m.ID {
		t.Fatalf("after losing steer = %+v, %v", got, err)
	}
	other := mustCreateTeammate(t, db)
	orphan := *child
	orphan.ID = "orphan"
	if err := db.CreateRunWithID(ctx, &orphan); err != nil {
		t.Fatal(err)
	}
	foreign := liveACP(t, db, w.ID, other.ID)
	attachChild(t, db, foreign, &orphan)
	if got, err := db.RunAutoAllow(ctx, orphan.ID); err != nil || got.On {
		t.Fatalf("default through another owner = %+v, %v", got, err)
	}
	if err := db.DeleteRun(ctx, foreign.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := db.RunAutoAllow(ctx, orphan.ID); err != nil || got.On {
		t.Fatalf("default through a missing parent = %+v, %v", got, err)
	}
}

func TestMergeAutoAllowDefaultAndExplicitAsk(t *testing.T) {
	t.Parallel()
	for _, ask := range []bool{false, true} {
		db := openTestDB(t)
		ctx := t.Context()
		survivor, absorbed := mustCreateMember(t, db), mustCreateTeammate(t, db)
		queued := time.Now()
		r := &domain.Run{WorkspaceID: mustCreateWorkspace(t, db).ID, MemberID: absorbed.ID, Harness: "claude",
			Mode: domain.LaunchACP, Status: domain.RunInterrupted, PromptPolicy: domain.PermissionPromptsAllow}
		if err := db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		want := domain.AutoAllowSourceSteerLost
		if ask {
			want = domain.AutoAllowSourceHandoff
			if err := db.SetMemberAutoAllow(ctx, AutoAllowRow{SetBy: absorbed.ID, SetAt: time.Now(),
				Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}); err != nil {
				t.Fatal(err)
			}
		}
		tx, err := db.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := mergeRows(ctx, tx, *survivor, *absorbed, survivor.Role, false, time.Now()); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if got, err := db.RunAutoAllow(ctx, r.ID); err != nil || got.On || got.Source != want {
			t.Fatalf("ask=%v after merge = %+v, %v, want %s", ask, got, err, want)
		}
		if err := db.SetLaunchPrompts(ctx, survivor.ID, domain.PermissionPromptsAllow, queued); err != nil {
			t.Fatal(err)
		}
		if got, err := db.LaunchPrompts(ctx, survivor.ID); err != nil || got != "" {
			t.Fatalf("launch queued before merge changed the survivor's choice to %q, %v", got, err)
		}
	}
}

func TestAutoAllowChoicesSurviveReopen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	w := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	parent := liveACP(t, db, w.ID, m.ID)
	child := liveACP(t, db, w.ID, m.ID)
	attachChild(t, db, parent, child)
	other := liveACP(t, db, w.ID, mustCreateMember(t, db).ID)
	settingsAt := time.Now()
	if err = db.SetMemberAutoAllow(ctx, AutoAllowRow{SetBy: m.ID, SetAt: settingsAt,
		Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	if err = db.SetRunAutoAllow(ctx, AutoAllowRow{RunID: parent.ID, On: true, SetBy: m.ID, SetAt: time.Now(),
		Source: domain.AutoAllowSourceLaunch, Client: domain.AutoAllowClientCLI}); err != nil {
		t.Fatal(err)
	}
	if err = db.SetLaunchPrompts(ctx, m.ID, domain.PermissionPromptsAllow, settingsAt); err != nil {
		t.Fatal(err)
	}
	if got, readErr := db.LaunchPrompts(ctx, m.ID); readErr != nil || got != "" {
		t.Fatalf("launch choice tied with settings = %q, %v, want empty", got, readErr)
	}
	if err = db.SetLaunchPrompts(ctx, m.ID, domain.PermissionPromptsAllow, settingsAt.Add(time.Nanosecond)); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	member, err := db.MemberAutoAllow(ctx, m.ID)
	if err != nil || member.On || member.SetBy != m.ID {
		t.Fatalf("member choice = %+v, %v", member, err)
	}
	if got, err := db.LaunchPrompts(ctx, m.ID); err != nil || got != domain.PermissionPromptsAllow {
		t.Fatalf("launch choice after reopen = %q, %v", got, err)
	}
	if got, err := db.LaunchPrompts(ctx, other.MemberID); err != nil || got != "" {
		t.Fatalf("second member launch choice after reopen = %q, %v", got, err)
	}
	for run, from := range map[domain.RunID]string{parent.ID: domain.AutoAllowSession, child.ID: domain.AutoAllowParent, other.ID: ""} {
		got, err := db.RunAutoAllow(ctx, run)
		if err != nil || got.From != from || got.On != (from != "") {
			t.Errorf("run %s after reopen = %+v, %v, want source %q", run, got, err, from)
		}
	}
}
