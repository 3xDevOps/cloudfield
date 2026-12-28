package sshd

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/wake"
)

type wakeStops struct{ causes []error }

func (w *wakeStops) Cancel(_ context.Context, _ domain.MemberID, cause error) error {
	w.causes = append(w.causes, cause)
	return nil
}

// A Pause and a revoke each stop the turn the Assistant started on its
// own, once written, saying why.
func TestPauseAndRevokeStopTheWake(t *testing.T) {
	t.Parallel()
	stops := &wakeStops{}
	e := newTestEnv(t, func(c *Config) { c.Services.Wake = stops })
	cli := controlClient(t, e)
	ws := string(e.run.WorkspaceID)
	if err := cli.Call(protocol.MethodDelegatePause, struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := cli.Call(protocol.MethodGrantSet, protocol.GrantSetParams{WorkspaceID: ws, Capabilities: []string{"observe"}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := cli.Call(protocol.MethodGrantRevoke, protocol.GrantWorkspaceParams{WorkspaceID: ws}, nil); err != nil {
		t.Fatal(err)
	}
	w, err := e.db.GetWorkspace(t.Context(), e.run.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stops.causes) != 2 || !errors.Is(stops.causes[0], wake.ErrPaused) || stops.causes[1].Error() != wake.Revoked(w.Name).Error() {
		t.Fatalf("stopped with %v, want the Pause and then the revoke in %s", stops.causes, w.Name)
	}
}
