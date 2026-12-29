package server

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestCarryMarksAreTheStoresOnlyWhileCarryAnswersIsOn: with
// assistant-carry-answers on, a launch of a member with a level and a
// grant is carried, during a Pause too, where its owner reads it as
// paused; its next sandbox is to be confined, and carry.set reaches the
// store, where a call from no signed-in device is denied. Restarted with
// the option off over the same data, a new launch
// is not carried, the owner alone reads the session that started confined
// as one that still runs carried and reads nothing for the new one,
// carry.set answers
// that carrying is off and a lift is refused with the words for each; the
// session, whose sandbox
// started confined, and a new subsession of it still start confined.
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
		launch := &domain.Run{WorkspaceID: ws.ID, MemberID: ada.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, InPerson: true}
		if err = s.db.CreateRun(ctx, launch); err != nil {
			t.Fatal(err)
		}
		if on {
			carried = launch
			if err = s.db.RecordCarrySandbox(ctx, store.CarrySandbox{RunID: carried.ID, Sandbox: "sb-1", Confined: true, StartedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		_, err = s.db.CarriedTreeOf(ctx, ada.ID, launch.ID)
		if on != (err == nil) || !on && !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("option on %v: the launch's mark: %v", on, err)
		}
		raw, perr := s.ssh.Local(ada.ID).Call(ctx, protocol.MethodRunGet, mustJSON(t, protocol.RunIDParams{RunID: string(carried.ID)}))
		var got protocol.RunResult
		if perr != nil || json.Unmarshal(raw, &got) != nil {
			t.Fatalf("run.get = %s, %v", raw, perr)
		}
		if on && (got.Run.Carry == nil || !got.Run.Carry.Paused || got.Run.Carry.Mark != store.CarriedCarried || got.Run.Carry.StillCarried) ||
			!on && (got.Run.Carry == nil || !got.Run.Carry.StillCarried || got.Run.Carry.Mark != "" || got.Run.Carry.Mode != string(carry.ModeConfined)) {
			t.Fatalf("option on %v: the owner reads the carried session's state as %s", on, raw)
		}
		if !on {
			bob := &domain.Member{DisplayName: "Bob", TailnetLogin: "bob@example.test", Role: domain.RoleCollaborator}
			if err = s.db.CreateMember(ctx, bob); err != nil {
				t.Fatal(err)
			}
			if c := s.carry.Reads(carry.Viewer{Member: bob.ID}).WireStillCarried(ctx, carried); c != nil {
				t.Fatalf("option off: another member reads the carried session's state as %+v", c)
			}
			if c := s.carry.Reads(carry.Viewer{Member: ada.ID, Run: carried.ID}).WireStillCarried(ctx, carried); c != nil {
				t.Fatalf("option off: a session reads the carried session's state as %+v", c)
			}
			raw, perr = s.ssh.Local(ada.ID).Call(ctx, protocol.MethodRunGet, mustJSON(t, protocol.RunIDParams{RunID: string(launch.ID)}))
			var plain protocol.RunResult
			if perr != nil || json.Unmarshal(raw, &plain) != nil || plain.Run.Carry != nil {
				t.Fatalf("option off: the owner reads a session that never ran carried as %s, %v", raw, perr)
			}
			err = s.carry.Lift(ctx, launch.ID, carry.Caller{Member: ada.ID, Device: "d", Person: true}, nil)
			if !errors.Is(err, carry.ErrNotConfined) || !strings.Contains(err.Error(), "is not a carried session") {
				t.Fatalf("option off: a lift of a session that never ran carried = %v", err)
			}
		}
		confiner := carry.NewConfiner(s.carry, s.db, nil, nil, nil)
		for _, r := range []*domain.Run{carried, {WorkspaceID: ws.ID, MemberID: ada.ID, ParentRunID: carried.ID}} {
			wanted, werr := confiner.Wanted(ctx, r)
			if werr != nil || !wanted {
				t.Fatalf("option on %v: session %q of parent %q is to be confined = %v, %v", on, r.ID, r.ParentRunID, wanted, werr)
			}
		}
		if !on {
			err = s.carry.Lift(ctx, carried.ID, carry.Caller{Member: ada.ID, Device: "d", Person: true}, nil)
			if !errors.Is(err, carry.ErrNotConfined) || !strings.Contains(err.Error(), "started as a carried session and still runs as one") ||
				!strings.Contains(err.Error(), "allow each of its merge requests on Needs you") {
				t.Fatalf("option off: a lift = %v, want refused as still running carried", err)
			}
		}
		params, err := json.Marshal(protocol.CarrySetParams{RunID: string(carried.ID), State: store.CarriedAskFirst, ExpectedVersion: 1})
		if err != nil {
			t.Fatal(err)
		}
		_, perr = s.ssh.Local(ada.ID).Call(ctx, protocol.MethodAssistantCarrySet, params)
		want := protocol.CodeUnavailable
		if on {
			want = protocol.CodeDenied
		}
		if perr == nil || perr.Code != want {
			t.Fatalf("option on %v: carry.set = %v", on, perr)
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
