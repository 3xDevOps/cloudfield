package store

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// The brief reads the member's role and their sessions in one snapshot.
// A writer moves, in one transaction each, between a super admin whose
// session in a workspace they reach only by role is working, and a
// collaborator whose session there is at its usage limit. No snapshot
// holds that session at its limit while the member reaches it.
func TestBriefRunsReadRoleAndSessionsTogether(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	w := mustCreateWorkspace(t, db)
	r := &domain.Run{WorkspaceID: w.ID, MemberID: m.ID, Task: "solo", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning, Title: "solo"}
	if err := db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	set := func(role domain.Role, status domain.RunStatus, reason string) error {
		tx, err := db.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback() //nolint:errcheck // no-op after Commit
		if _, err = tx.ExecContext(ctx, `UPDATE members SET role = ? WHERE id = ?`, role, m.ID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE runs SET status = ?, reason = ? WHERE id = ?`, status, reason, r.ID); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err := set(domain.RoleSuperAdmin, domain.RunRunning, ""); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 300; i++ {
			if err := set(domain.RoleCollaborator, domain.RunNeedsAttention, domain.UsageLimitReasonPrefix+"claude"); err != nil {
				done <- err
				return
			}
			if err := set(domain.RoleSuperAdmin, domain.RunRunning, ""); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	since := time.Now().Add(-time.Hour)
	var reads int
	var writeErr error
	for running := true; running; {
		select {
		case writeErr = <-done:
			running = false
		default:
		}
		_, limited, err := db.AssistantBriefRuns(ctx, m.ID, since)
		if err != nil {
			t.Fatal(err)
		}
		if len(limited) != 0 {
			t.Fatalf("read %d: listed %v at its limit; no snapshot has it limited while reached", reads, limited)
		}
		reads++
	}
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	t.Logf("%d reads", reads)
}
