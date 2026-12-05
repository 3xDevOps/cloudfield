package connector

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
)

func (f *fakeRuns) CloseRun(_ context.Context, run domain.RunID, _ domain.MemberID, outcome domain.RunStatus) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, fmt.Sprintf("close %s %s", run, outcome))
	return f.closeErr
}

func (f *fakeRuns) CloseRunAnyway(_ context.Context, run domain.RunID, _ domain.MemberID, outcome domain.RunStatus, bootError string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, fmt.Sprintf("close %s %s over %s", run, outcome, bootError))
	return f.closeErr
}

func (f *fakeRuns) closes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.closed)
}

// A connector close goes through tools.Prepare and the server's own close
// check: a close of a session holding a boot error to its stored outcome
// is refused, acknowledged or not, with how a person closes it; any other
// close answers with what run.close said, such as a sleeping session still
// waking, unless that is a failed boot of the VM to commit its work, which a
// close to the stored outcome answers with how a person closes over it, and
// a relabel, which gives nothing up, as it is.
func TestConnectorCloseOverABootError(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.ws.OwnerID, Task: "fix the login test", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunAbandoned}
	if err := e.db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	c := e.connect(t, allScopes...)
	stop := func(outcome string, acknowledge bool) string {
		t.Helper()
		res, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: "aether_stop_session",
			Arguments: map[string]any{"run_id": string(r.ID), "outcome": outcome, "acknowledge": acknowledge}})
		if err != nil {
			t.Fatal(err)
		}
		text := res.Content[0].(*mcp.TextContent).Text
		if !res.IsError {
			return "ok: " + text
		}
		return text
	}

	bootError := domain.WorkNotCapturedPrefix + "scheduler: boot the stopped VM to commit its work: vm runtime: helper of VM vm-1 did not answer: context deadline exceeded"
	e.runs.mu.Lock()
	e.runs.retention = scheduler.RetentionInfo{CleanupPending: true, CleanupError: bootError, BootError: bootError}
	e.runs.mu.Unlock()
	want := fmt.Sprintf("closing session %s over its boot error gives up what that error says is lost, which only a person can choose, so nothing was closed, and acknowledge true is refused the same way. "+
		"Show the user the boot error in full, the boot_error of its cleanup_pending warning under untrusted.warnings; a person who may close it, such as its owner or an admin, closes it over that error with Close session… on the session in the Cloudfield dashboard, or with cloudfield close %s --outcome abandoned --force\n"+
		`{"untrusted":{"warnings":[{"kind":"cleanup_pending","detail":"Cleanup failed: %s","boot_error":"%s"}]}}`, r.ID, r.ID, bootError, bootError)
	for _, acknowledge := range []bool{false, true} {
		if got := stop("abandoned", acknowledge); got != want {
			t.Fatalf("a close with acknowledge %v of a session holding a boot error = %q, want %q", acknowledge, got, want)
		}
	}
	if got := e.runs.closes(); len(got) != 0 {
		t.Fatalf("a refused close reached the scheduler: %v", got)
	}
	if got := stop("merged", true); !strings.HasPrefix(got, "ok: Closed (merged)") {
		t.Fatalf("an acknowledged close relabelling the session = %q, want it closed", got)
	}

	e.runs.mu.Lock()
	e.runs.retention = scheduler.RetentionInfo{}
	e.runs.closeErr = errors.New("scheduler: session " + string(r.ID) + " is asleep: Cloudfield has been waking the VM since 2026-12-05T10:00:00Z to end it, and gives up by 2026-12-05T10:01:30Z")
	e.runs.mu.Unlock()
	if got := stop("abandoned", true); got != e.runs.closeErr.Error() {
		t.Fatalf("an acknowledged close of a waking session = %q, want run.close's own error", got)
	}
	boot := "scheduler: session " + string(r.ID) + ": guest: the VM is not running; the boot failed: scheduler: boot the stopped VM to commit its work: vm runtime: helper of VM vm-1 did not answer: context deadline exceeded; Cloudfield is stopping the VM"
	e.runs.mu.Lock()
	e.runs.closeErr = errors.New(boot)
	e.runs.mu.Unlock()
	if got := stop("merged", true); got != boot {
		t.Fatalf("an acknowledged relabel held by a failed capture boot = %q, want run.close's own error", got)
	}
	if got := stop("abandoned", true); !strings.HasPrefix(got, "closing session "+string(r.ID)+" could not boot its stopped VM to commit its work;") || !strings.HasSuffix(got, "--outcome abandoned --force. The error: "+boot) {
		t.Fatalf("an acknowledged close whose capture boot failed = %q, want how a person closes over it", got)
	}
	e.runs.mu.Lock()
	e.runs.closeErr = nil
	e.runs.mu.Unlock()
	if got := stop("abandoned", true); !strings.HasPrefix(got, "ok: Closed (abandoned)") {
		t.Fatalf("an acknowledged close = %q, want it closed", got)
	}
	if got, want := e.runs.closes(), []string{"close " + string(r.ID) + " merged", "close " + string(r.ID) + " abandoned", "close " + string(r.ID) + " merged", "close " + string(r.ID) + " abandoned", "close " + string(r.ID) + " abandoned"}; !slices.Equal(got, want) {
		t.Fatalf("closes = %v, want five plain closes", got)
	}
}
