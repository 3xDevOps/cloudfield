package sshd

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestAWatchOfACarriedSessionReadsByKind: an outside member's Assistant
// reads a watch of a carried session with the carried title in place of
// the session's title and of every notice's title, whichever title the
// session had when the notice was sent, and the line in place of what the
// last check read and each notice's body. A person reads it whole.
func TestAWatchOfACarriedSessionReadsByKind(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: c.ws.ID, MemberID: c.member.ID, Task: "ship it", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := c.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	got := func() protocol.WatchGetResult {
		return protocol.WatchGetResult{
			Watch: protocol.Watch{
				ID: "wat-test", Target: protocol.WatchTarget{Kind: protocol.WatchTargetRun, RunID: string(run.ID)},
				TargetTitle: "quokkanew", Observed: protocol.WatchObserved{Summary: "quokkasummary", Need: "quokkaneed"},
				LastNotification: &protocol.WatchNotification{ID: "n2", Title: "quokkanew finished", Body: "quokkabody"},
			},
			Notifications: []protocol.WatchNotification{
				{ID: "n2", Title: "quokkanew finished", Body: "quokkabody"},
				{ID: "n1", Title: "quokkaold needs you", Body: "quokkaask"},
			},
		}
	}

	person := fmt.Sprintf("%+v", carriedWatches(ctx, c.svc.Reads(carry.Person(bob.ID)), got()))
	for _, word := range []string{"quokkanew", "quokkaold", "quokkasummary", "quokkaneed", "quokkabody", "quokkaask"} {
		if !strings.Contains(person, word) {
			t.Errorf("a person does not read %q in the watch: %s", word, person)
		}
	}

	agent := fmt.Sprintf("%+v", carriedWatches(ctx, c.svc.Reads(carry.Viewer{Member: bob.ID}), got()))
	if strings.Contains(agent, "quokka") {
		t.Errorf("an outside Assistant reads the carried session's text in the watch: %s", agent)
	}
	if !strings.Contains(agent, fmt.Sprintf(carry.HiddenLine, "Ada")) || !strings.Contains(agent, "Ada's carried session") {
		t.Errorf("an outside Assistant reads %s, want the line and the carried title", agent)
	}
}
