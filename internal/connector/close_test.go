package connector

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

func (f *fakeRuns) CloseRun(_ context.Context, run domain.RunID, _ domain.MemberID, outcome domain.RunStatus) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, fmt.Sprintf("close %s %s", run, outcome))
	return f.closeErr
}

func (f *fakeRuns) closes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.closed)
}

// A connector close goes through tools.Prepare and the server's own close
// check to the scheduler's close, and answers with what run.close said,
// such as a session whose end is already under way.
func TestConnectorCloseAnswersWhatRunCloseSaid(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.ws.OwnerID, Task: "fix the login test", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	c := e.connect(t, allScopes...)
	stop := func(outcome string) string {
		t.Helper()
		res, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: "cloudfield_stop_session",
			Arguments: map[string]any{"run_id": string(r.ID), "outcome": outcome, "acknowledge": true}})
		if err != nil {
			t.Fatal(err)
		}
		text := res.Content[0].(*mcp.TextContent).Text
		if !res.IsError {
			return "ok: " + text
		}
		return text
	}

	e.runs.mu.Lock()
	e.runs.closeErr = fmt.Errorf("%w: the session is ending: Cloudfield is saving its work and removing its sandbox", scheduler.ErrInvalidTransition)
	e.runs.mu.Unlock()
	if got := stop("abandoned"); got != e.runs.closeErr.Error() {
		t.Fatalf("a close of an ending session = %q, want run.close's own error", got)
	}
	e.runs.mu.Lock()
	e.runs.closeErr = nil
	e.runs.mu.Unlock()
	if got := stop("merged"); !strings.HasPrefix(got, "ok: Closed (merged)") {
		t.Fatalf("a close = %q, want it closed", got)
	}
	if got, want := e.runs.closes(), []string{"close " + string(r.ID) + " abandoned", "close " + string(r.ID) + " merged"}; !slices.Equal(got, want) {
		t.Fatalf("closes = %v, want %v", got, want)
	}
}
