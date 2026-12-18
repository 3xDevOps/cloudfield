package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestCeilingLevelWritesThePresetAndKeepsMerge(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, ws := levelMember(t, db, 2)
	admin := GrantWriter{By: m.ID, Via: "cli", Device: "dev-laptop"}

	c, err := db.SetCeilingLevel(ctx, ws[0], LevelAnswerRoutine, 0, admin)
	if err != nil || c.Version != 1 || c.Level != LevelAnswerRoutine || !slices.Equal(c.Capabilities, Preset(LevelAnswerRoutine, []int{1})) {
		t.Fatalf("cap at answer_routine = %+v, %v", c, err)
	}
	if _, err = db.SetCeilingLevel(ctx, ws[0], LevelCarry, 0, admin); !errors.Is(err, ErrConflict) {
		t.Fatalf("cap from a stale base = %v; want ErrConflict", err)
	}
	if _, err = db.SetCeilingLevel(ctx, ws[0], Level("most"), 1, admin); err == nil {
		t.Fatal("capped at an unknown level")
	}

	all := append(DefaultCeiling(), CapMergeWhen, CapDirectiveBroadcast)
	if _, err = db.SetCeiling(ctx, ws[1], all, 0, admin); err != nil {
		t.Fatal(err)
	}
	on := db.WithStepsOn([]int{1, 2})
	c, err = on.SetCeilingLevel(ctx, ws[1], LevelKeepMoving, 1, admin)
	want := append(Preset(LevelKeepMoving, []int{1, 2}), CapDirectiveBroadcast, CapMergeWhen)
	slices.Sort(want)
	if err != nil || c.Version != 2 || c.Level != LevelKeepMoving || !slices.Equal(c.Capabilities, want) {
		t.Fatalf("cap at keep_moving over a ceiling with merging = %+v, %v; want %v", c, err, want)
	}
	if c, err = db.SetCeiling(ctx, ws[1], []GrantCapability{CapObserve}, 2, admin); err != nil || c.Level != "" {
		t.Fatalf("a ceiling set by capabilities = %+v, %v; want no level", c, err)
	}

	entries, err := db.ListAudit(ctx, AuditQuery{Member: m.ID, Limit: 10})
	if err != nil || len(entries) != 4 {
		t.Fatalf("audit = %+v, %v; want four entries", entries, err)
	}
	for _, e := range entries {
		if e.Method != AuditCeilingSet || !e.Security {
			t.Fatalf("audit entry %+v; want a security grant.ceiling.set", e)
		}
	}

	caps, err := on.LevelCaps(ctx, m.ID)
	if err != nil || len(caps) != 2 || caps[0].Workspace != ws[0] || caps[0].Max != LevelAnswerRoutine || caps[0].Name == "" ||
		caps[1].Max != LevelAskEverything || caps[1].Ceiling.Version != 3 {
		t.Fatalf("LevelCaps = %+v, %v", caps, err)
	}
	other := mustCreateMember(t, db)
	if caps, err = db.LevelCaps(ctx, other.ID); err != nil || len(caps) != 0 {
		t.Fatalf("LevelCaps of a member who reaches no workspace = %+v, %v", caps, err)
	}
}

func TestScopedPausesAreReadWithTheAuthority(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m, ws := levelMember(t, db, 2)
	if _, err := applyLevel(t, db, levelChange(m.ID, LevelCarry)); err != nil {
		t.Fatal(err)
	}
	ada := GrantWriter{By: m.ID, Via: "dashboard", Device: "dev-phone"}
	first, err := db.PauseScope(ctx, WorkspaceScope(ws[0]), ada)
	if err != nil || first.Workspace != ws[0] || first.PausedBy != m.ID || first.Via != "dashboard" || first.Device != "dev-phone" {
		t.Fatalf("workspace pause = %+v, %v", first, err)
	}
	again, err := db.PauseScope(ctx, WorkspaceScope(ws[0]), GrantWriter{By: m.ID, Via: "cli"})
	if err != nil || again.Via != "dashboard" || !again.PausedAt.Equal(first.PausedAt) {
		t.Fatalf("second workspace pause = %+v, %v; want the first kept", again, err)
	}

	a, err := db.DelegateAuthority(ctx, m.ID, ws[0])
	if err != nil || a.WorkspacePause == nil || a.WorkspacePause.Scope != WorkspaceScope(ws[0]) || a.ServerPause != nil {
		t.Fatalf("authority in the paused workspace = %+v, %v", a, err)
	}
	if a, err = db.DelegateAuthority(ctx, m.ID, ws[1]); err != nil || a.WorkspacePause != nil || a.ServerPause != nil {
		t.Fatalf("authority in the other workspace = %+v, %v; want no Pause", a, err)
	}

	server, err := db.PauseScope(ctx, ServerScope, GrantWriter{By: m.ID, Via: "cli", Device: "dev-laptop"})
	if err != nil || server.Workspace != "" || server.Scope != ServerScope {
		t.Fatalf("server pause = %+v, %v", server, err)
	}
	for _, w := range ws {
		if a, err = db.DelegateAuthority(ctx, m.ID, w); err != nil || a.ServerPause == nil || a.ServerPause.Device != "dev-laptop" {
			t.Fatalf("authority in %s under the server Pause = %+v, %v", w, a, err)
		}
	}

	if resumed, rerr := db.ResumeScope(ctx, WorkspaceScope(ws[0]), ada); rerr != nil || !resumed {
		t.Fatalf("resume the workspace = %v, %v", resumed, rerr)
	}
	if resumed, rerr := db.ResumeScope(ctx, WorkspaceScope(ws[0]), ada); rerr != nil || resumed {
		t.Fatalf("resume a workspace not paused = %v, %v; want false", resumed, rerr)
	}
	if p, perr := db.GetScopePause(ctx, WorkspaceScope(ws[0])); perr != nil || p != nil {
		t.Fatalf("workspace pause after resume = %+v, %v", p, perr)
	}
	if p, perr := db.GetScopePause(ctx, ServerScope); perr != nil || p == nil {
		t.Fatalf("server pause after the workspace resumed = %+v, %v", p, perr)
	}

	for _, scope := range []string{"", "workspace:", "member:" + string(m.ID), "servers"} {
		if _, err = db.PauseScope(ctx, scope, ada); err == nil {
			t.Errorf("paused scope %q", scope)
		}
	}
	if _, err = db.PauseScope(ctx, WorkspaceScope("ws-none"), ada); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pause a workspace that does not exist = %v; want ErrNotFound", err)
	}

	entries, err := db.ListAudit(ctx, AuditQuery{Member: m.ID, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	var methods []string
	for _, e := range entries {
		if e.Method == AuditGrantPauseScope || e.Method == AuditGrantResumeScope {
			methods = append(methods, e.Method+" "+e.Target)
		}
	}
	want := []string{AuditGrantResumeScope + " " + WorkspaceScope(ws[0]), AuditGrantPauseScope + " server",
		AuditGrantPauseScope + " " + WorkspaceScope(ws[0])}
	if !slices.Equal(methods, want) {
		t.Fatalf("audit = %v, want %v", methods, want)
	}
}
