package server

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TestCarryMarksAreTheStoresOnlyWhileCarryAnswersIsOn: with
// assistant-carry-answers on, a launch of a member with a level and a
// grant is carried, during a Pause too, where its owner reads it as
// paused; its sandbox is to be confined, and carry.set reaches the store. Restarted with the option off over the same data, the same
// session is not confined, a new launch is not carried, and carry.set
// answers that carrying is off.
func TestCarryMarksAreTheStoresOnlyWhileCarryAnswersIsOn(t *testing.T) {
	root, err := os.MkdirTemp("", "cf-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Role: domain.RoleSuperAdmin}
	ws := &domain.Workspace{Name: "w", BaseBranch: "main"}
	var carried *domain.Run
	for _, on := range []bool{true, false} {
		s, err := New(t.Context(), Config{DataDir: root, Runtime: carryRuntime{}, StandardImage: "busybox:1.36",
			AssistantCarryAnswers: on, AssistantMemory: true})
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		if on {
			if err = s.db.CreateMember(ctx, ada); err != nil {
				t.Fatal(err)
			}
			ws.OwnerID = ada.ID
			if err = s.db.CreateWorkspace(ctx, ws); err != nil {
				t.Fatal(err)
			}
			if _, err = s.db.SaveLevel(ctx, store.LevelChange{Member: ada.ID, Level: store.LevelKeepMoving, StepsOn: s.db.StepsOn(),
				SourceRef: "settings", Writer: store.GrantWriter{By: ada.ID, Via: "dashboard"}, FirstSave: true}); err != nil {
				t.Fatal(err)
			}
			if _, err = s.db.EnsureLevelGrant(ctx, ada.ID, ws.ID); err != nil {
				t.Fatal(err)
			}
			if _, err = s.db.PauseDelegates(ctx, ada.ID, store.GrantWriter{By: ada.ID, Via: "dashboard"}); err != nil {
				t.Fatal(err)
			}
		}
		launch := &domain.Run{WorkspaceID: ws.ID, MemberID: ada.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
		if err = s.db.CreateRun(ctx, launch); err != nil {
			t.Fatal(err)
		}
		if on {
			carried = launch
		}
		_, err = s.db.CarriedTreeOf(ctx, ada.ID, launch.ID)
		if on != (err == nil) || !on && !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("option on %v: the launch's mark: %v", on, err)
		}
		if on {
			raw, perr := s.ssh.Local(ada.ID).Call(ctx, protocol.MethodRunGet, mustJSON(t, protocol.RunIDParams{RunID: string(launch.ID)}))
			var got protocol.RunResult
			if perr != nil || json.Unmarshal(raw, &got) != nil || got.Run.Carry == nil || !got.Run.Carry.Paused || got.Run.Carry.Mark != store.CarriedCarried {
				t.Fatalf("the owner reads a launch carried during a Pause = %s, %v; want carried and paused", raw, perr)
			}
		}
		wanted, err := carry.NewConfiner(s.carry, s.db, nil, nil, nil).Wanted(ctx, carried)
		if err != nil || wanted != on {
			t.Fatalf("option on %v: the carried session is to be confined = %v, %v", on, wanted, err)
		}
		params, err := json.Marshal(protocol.CarrySetParams{RunID: string(carried.ID), State: store.CarriedAskFirst, ExpectedVersion: 1})
		if err != nil {
			t.Fatal(err)
		}
		_, perr := s.ssh.Local(ada.ID).Call(ctx, protocol.MethodAssistantCarrySet, params)
		if perr == nil || (perr.Code == protocol.CodeUnavailable) == on {
			t.Fatalf("option on %v: carry.set = %v", on, perr)
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
