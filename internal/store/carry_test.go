package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestCarryTablesConstraints(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	owner := mustCreateMember(t, db)
	other := mustCreateTeammate(t, db)
	run := mustCreateRun(t, db, ws.ID, owner.ID, domain.RunRunning)
	otherRun := mustCreateRun(t, db, ws.ID, other.ID, domain.RunRunning)
	at := time.Unix(1_800_000_000, 0)

	t.Run("checked kinds and states", func(t *testing.T) {
		for _, q := range []string{
			`INSERT INTO carry_refusals (id, run_id, tree_root, workspace_id, kind, message, at) VALUES ('crf-x', 'r', 'r', 'w', 'merge', 'm', 1)`,
			`INSERT INTO carry_requests (id, run_id, workspace_id, kind, state, created_at) VALUES ('carry-x', 'r', 'w', 'tag', 'waiting', 1)`,
			`INSERT INTO carry_requests (id, run_id, workspace_id, kind, state, created_at) VALUES ('carry-y', 'r', 'w', 'merge', 'held', 1)`,
			`INSERT INTO carry_sandboxes (run_id, sandbox, confined, started_at) VALUES ('r', 's', 2, 1)`,
		} {
			if _, err := db.db.ExecContext(ctx, q); err == nil {
				t.Errorf("accepted %s", q)
			}
		}
		for _, kind := range []string{"ref", "tag", "delete", "push_option", "rewrite", "stale", "workflow", "default_branch",
			"foreign_branch", "forge_refused", "forge_unreachable", "no_login", "mail", "method"} {
			r := CarryRefusal{RunID: run.ID, TreeRoot: run.ID, WorkspaceID: ws.ID, Kind: kind, Message: "refused", At: at}
			if err := db.InsertCarryRefusal(ctx, &r); err != nil {
				t.Fatalf("refusal %s: %v", kind, err)
			}
			if len(r.ID) < 5 || r.ID[:4] != "crf-" {
				t.Fatalf("refusal id %q", r.ID)
			}
		}
	})

	t.Run("newest sandbox", func(t *testing.T) {
		if _, err := db.NewestCarrySandbox(ctx, run.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("no sandbox: %v", err)
		}
		for i, s := range []CarrySandbox{
			{RunID: run.ID, Sandbox: "c1", Confined: false, Reason: "running", StartedAt: at},
			{RunID: run.ID, Sandbox: "c2", Confined: true, StartedAt: at.Add(time.Minute)},
		} {
			if err := db.RecordCarrySandbox(ctx, s); err != nil {
				t.Fatalf("sandbox %d: %v", i, err)
			}
		}
		s, err := db.NewestCarrySandbox(ctx, run.ID)
		if err != nil || s.Sandbox != "c2" || !s.Confined {
			t.Fatalf("newest: %+v err %v", s, err)
		}
		// A second start of the run in the same sandbox is a start of its own.
		if err = db.RecordCarrySandbox(ctx, CarrySandbox{RunID: run.ID, Sandbox: "c2", Reason: "machine", StartedAt: at.Add(2 * time.Minute)}); err != nil {
			t.Fatalf("same sandbox again: %v", err)
		}
		s, err = db.NewestCarrySandbox(ctx, run.ID)
		if err != nil || s.Sandbox != "c2" || s.Confined || s.Reason != "machine" {
			t.Fatalf("newest after a second start in c2: %+v err %v", s, err)
		}
		var starts int
		if err = db.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM carry_sandboxes WHERE run_id = ?`, run.ID).Scan(&starts); err != nil || starts != 3 {
			t.Fatalf("starts kept: %d %v", starts, err)
		}
	})

	t.Run("lift and undo", func(t *testing.T) {
		if err := db.UndoCarryLift(ctx, owner.ID, run.ID, owner.ID, "dev-1", at, nil); !errors.Is(err, ErrNotFound) {
			t.Fatalf("undo before a lift: %v", err)
		}
		lift := CarryLift{MemberID: owner.ID, RootRunID: run.ID, LiftedAt: at, LiftedBy: owner.ID, LiftedDevice: "dev-1"}
		if err := db.LiftCarry(ctx, lift); err != nil {
			t.Fatal(err)
		}
		if err := db.LiftCarry(ctx, lift); !errors.Is(err, ErrConflict) {
			t.Fatalf("lift twice: %v", err)
		}
		if _, lifted, err := db.CarryLifted(ctx, owner.ID, run.ID); err != nil || !lifted {
			t.Fatalf("lifted %v err %v", lifted, err)
		}
		if err := db.UndoCarryLift(ctx, owner.ID, run.ID, owner.ID, "dev-2", at.Add(time.Second), nil); err != nil {
			t.Fatal(err)
		}
		if err := db.UndoCarryLift(ctx, owner.ID, run.ID, owner.ID, "dev-2", at.Add(time.Second), nil); !errors.Is(err, ErrNotFound) {
			t.Fatalf("undo twice: %v", err)
		}
		l, lifted, err := db.CarryLifted(ctx, owner.ID, run.ID)
		if err != nil || lifted || l.UndoneDevice != "dev-2" || l.UndoneBy != owner.ID {
			t.Fatalf("after undo: %+v lifted %v err %v", l, lifted, err)
		}
		if err := db.LiftCarry(ctx, lift); err != nil {
			t.Fatalf("lift again at the same instant: %v", err)
		}
		if _, lifted, _ := db.CarryLifted(ctx, owner.ID, run.ID); !lifted {
			t.Fatal("second lift does not hold")
		}

		// The tree has no mark: its version is 0, and an owner who saw 1 changes nothing.
		zero, one := 0, 1
		if err := db.UndoCarryLift(ctx, owner.ID, run.ID, owner.ID, "dev-1", at.Add(2*time.Second), &one); !errors.Is(err, ErrCarryChanged) {
			t.Fatalf("undo by an owner who saw version 1: %v", err)
		}
		if _, lifted, _ := db.CarryLifted(ctx, owner.ID, run.ID); !lifted {
			t.Fatal("a refused undo ended the lift")
		}
		if err := db.UndoCarryLift(ctx, owner.ID, run.ID, owner.ID, "dev-1", at.Add(2*time.Second), &zero); err != nil {
			t.Fatalf("undo by an owner who saw version 0: %v", err)
		}
		stale := lift
		stale.LiftedAt, stale.Seen = at.Add(3*time.Second), &one
		if err := db.LiftCarry(ctx, stale); !errors.Is(err, ErrCarryChanged) {
			t.Fatalf("lift by an owner who saw version 1: %v", err)
		}
		if _, lifted, _ := db.CarryLifted(ctx, owner.ID, run.ID); lifted {
			t.Fatal("a refused lift holds")
		}
	})

	t.Run("forward upsert", func(t *testing.T) {
		f := CarryForward{RunID: run.ID, WorkspaceID: ws.ID, Branch: "b", Repository: "acme/app", Head: "aaa", ForwardedAt: at}
		if err := db.PutCarryForward(ctx, f); err != nil {
			t.Fatal(err)
		}
		f.Head = "bbb"
		if err := db.PutCarryForward(ctx, f); err != nil {
			t.Fatal(err)
		}
		got, err := db.GetCarryForward(ctx, run.ID, ws.ID, "b")
		if err != nil || got.Head != "bbb" {
			t.Fatalf("forward: %+v err %v", got, err)
		}
		if _, err := db.GetCarryForward(ctx, run.ID, ws.ID, "other"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing forward: %v", err)
		}
	})

	t.Run("merge facts and publish", func(t *testing.T) {
		merge := CarryRequest{RunID: otherRun.ID, WorkspaceID: ws.ID, Kind: "merge", PRNumber: 12, Repository: "acme/app",
			Head: "abc123", Base: "main", Login: "ada-gh", MergeMethod: "squash", CreatedAt: at}
		publish := CarryRequest{RunID: otherRun.ID, WorkspaceID: ws.ID, Kind: "publish", Ref: "refs/heads/b", CreatedAt: at}
		for _, r := range []*CarryRequest{&merge, &publish} {
			if err := db.CreateCarryRequest(ctx, r); err != nil {
				t.Fatal(err)
			}
		}
		got, err := db.GetCarryRequest(ctx, merge.ID)
		if err != nil || got.Repository != "acme/app" || got.Head != "abc123" || got.Base != "main" ||
			got.Login != "ada-gh" || got.MergeMethod != "squash" || got.PRNumber != 12 {
			t.Fatalf("merge facts: %+v %v", got, err)
		}
		waiting, err := db.WaitingCarryRequestsOf(ctx, otherRun.ID)
		if err != nil || len(waiting) != 2 {
			t.Fatalf("waiting: %+v %v", waiting, err)
		}
		if _, err := db.WithdrawCarryRequests(ctx, otherRun.ID, at); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("requests", func(t *testing.T) {
		push := CarryRequest{RunID: run.ID, WorkspaceID: ws.ID, Kind: "force_push", Repository: "acme/app", Ref: "refs/heads/b", Old: "o1", New: "n1", CreatedAt: at}
		if err := db.CreateCarryRequest(ctx, &push); err != nil {
			t.Fatal(err)
		}
		if push.ID[:6] != "carry-" || push.State != "waiting" {
			t.Fatalf("created %+v", push)
		}
		if got, err := db.WaitingCarryRequest(ctx, CarryRequest{RunID: run.ID, WorkspaceID: ws.ID, Kind: "force_push", Repository: "acme/app", Ref: "refs/heads/b"}); err != nil || got.ID != push.ID {
			t.Fatalf("waiting: %+v %v", got, err)
		}
		if id, err := db.ConsumeCarryRewrite(ctx, run.ID, ws.ID, "acme/app", "refs/heads/b", "o1", "n1", at); err != nil || id != "" {
			t.Fatalf("consumed a waiting request: %q %v", id, err)
		}
		if err := db.DecideCarryRequest(ctx, push.ID, "allowed", owner.ID, "dev-1", at.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if err := db.DecideCarryRequest(ctx, push.ID, "denied", owner.ID, "dev-1", at); !errors.Is(err, ErrConflict) {
			t.Fatalf("decide twice: %v", err)
		}
		if err := db.DecideCarryRequest(ctx, "carry-missing", "denied", owner.ID, "dev-1", at); !errors.Is(err, ErrNotFound) {
			t.Fatalf("decide unknown: %v", err)
		}
		if id, _ := db.ConsumeCarryRewrite(ctx, run.ID, ws.ID, "acme/app", "refs/heads/b", "o1", "n2", at); id != "" {
			t.Fatal("consumed a rewrite naming another new")
		}
		if id, _ := db.ConsumeCarryRewrite(ctx, run.ID, ws.ID, "acme/app", "refs/heads/b", "o1", "n1", at.Add(2*time.Minute)); id != "" {
			t.Fatal("consumed a rewrite allowed before notBefore")
		}
		if id, _ := db.AllowedCarryRewrite(ctx, run.ID, ws.ID, "fork/app", "refs/heads/b", "o1", "n1", at); id != "" {
			t.Fatal("a rewrite allowed for one repository reads as allowed for another")
		}
		for range 2 {
			if id, err := db.AllowedCarryRewrite(ctx, run.ID, ws.ID, "acme/app", "refs/heads/b", "o1", "n1", at); err != nil || id != push.ID {
				t.Fatalf("allowed: %q %v", id, err)
			}
		}
		if id, err := db.ConsumeCarryRewrite(ctx, run.ID, ws.ID, "acme/app", "refs/heads/b", "o1", "n1", at); err != nil || id != push.ID {
			t.Fatalf("consume: %q %v", id, err)
		}
		if id, _ := db.AllowedCarryRewrite(ctx, run.ID, ws.ID, "acme/app", "refs/heads/b", "o1", "n1", at); id != "" {
			t.Fatal("a consumed rewrite reads as allowed")
		}
		if id, _ := db.ConsumeCarryRewrite(ctx, run.ID, ws.ID, "acme/app", "refs/heads/b", "o1", "n1", at); id != "" {
			t.Fatal("consumed one allowance twice")
		}

		stale := CarryRequest{RunID: run.ID, WorkspaceID: ws.ID, Kind: "force_push", Ref: "refs/heads/b", Old: "o2", New: "n2", CreatedAt: at}
		if err := db.CreateCarryRequest(ctx, &stale); err != nil {
			t.Fatal(err)
		}
		gone, err := db.StaleCarryForcePushes(ctx, run.ID, ws.ID, "refs/heads/b", at)
		if err != nil || len(gone) != 1 || gone[0].ID != stale.ID || gone[0].State != "withdrawn" || gone[0].Result != "stale" {
			t.Fatalf("stale: %+v %v", gone, err)
		}

		merge := CarryRequest{RunID: run.ID, WorkspaceID: ws.ID, Kind: "merge", PRNumber: 7, CreatedAt: at}
		if err = db.CreateCarryRequest(ctx, &merge); err != nil {
			t.Fatal(err)
		}
		if err = db.FinishCarryRequest(ctx, merge.ID, "allowed", "done", "merged"); !errors.Is(err, ErrConflict) {
			t.Fatalf("finish a waiting request as allowed: %v", err)
		}
		if err = db.DecideCarryRequest(ctx, merge.ID, "allowed", owner.ID, "dev-1", at); err != nil {
			t.Fatal(err)
		}
		if err = db.FinishCarryRequest(ctx, merge.ID, "allowed", "done", "merged #7"); err != nil {
			t.Fatal(err)
		}
		if got, _ := db.GetCarryRequest(ctx, merge.ID); got.State != "done" || got.Result != "merged #7" || got.PRNumber != 7 {
			t.Fatalf("merge: %+v", got)
		}

		login := CarryRequest{RunID: run.ID, WorkspaceID: ws.ID, Kind: "github_login", CreatedAt: at}
		otherLogin := CarryRequest{RunID: otherRun.ID, WorkspaceID: ws.ID, Kind: "github_login", CreatedAt: at}
		for _, r := range []*CarryRequest{&login, &otherLogin} {
			if err = db.CreateCarryRequest(ctx, r); err != nil {
				t.Fatal(err)
			}
		}
		closed, err := db.CloseCarryLoginRequests(ctx, owner.ID, at)
		if err != nil || len(closed) != 1 || closed[0].ID != login.ID || closed[0].State != "done" {
			t.Fatalf("login closed for the owner only: %+v %v", closed, err)
		}

		late := CarryRequest{RunID: run.ID, WorkspaceID: ws.ID, Kind: "merge", PRNumber: 8, CreatedAt: at}
		if err = db.CreateCarryRequest(ctx, &late); err != nil {
			t.Fatal(err)
		}
		withdrawn, err := db.WithdrawCarryRequests(ctx, run.ID, at)
		if err != nil || len(withdrawn) != 1 || withdrawn[0].ID != late.ID || withdrawn[0].Result != "closed" {
			t.Fatalf("withdraw on close: %+v %v", withdrawn, err)
		}
		if got, _ := db.GetCarryRequest(ctx, otherLogin.ID); got.State != "waiting" {
			t.Fatalf("another run's request changed: %+v", got)
		}
	})
}
