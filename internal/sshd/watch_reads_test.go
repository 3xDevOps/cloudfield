package sshd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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

	person := readWatch(t, c, carry.Person(bob.ID), got())
	for _, word := range []string{"quokkanew", "quokkaold", "quokkasummary", "quokkaneed", "quokkabody", "quokkaask"} {
		if !strings.Contains(person, word) {
			t.Errorf("a person does not read %q in the watch: %s", word, person)
		}
	}

	agent := readWatch(t, c, carry.Viewer{Member: bob.ID}, got())
	if strings.Contains(agent, "quokka") {
		t.Errorf("an outside Assistant reads the carried session's text in the watch: %s", agent)
	}
	if !strings.Contains(agent, fmt.Sprintf(carry.HiddenLine, "Ada")) || !strings.Contains(agent, "Ada's carried session") {
		t.Errorf("an outside Assistant reads %s, want the line and the carried title", agent)
	}
}

// TestAWatchOfACarriedSessionsPullRequestReadsByKind: a watch of a pull
// request a carried session recorded reads, to an outside member's
// Assistant, in its receipt, its title and every notice's title the
// carried title, and the line in place of what the last check read and
// each notice's body, as pr.* reads that pull request. A person and the
// owner's Assistant read it whole.
func TestAWatchOfACarriedSessionsPullRequestReadsByKind(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: c.ws.ID, MemberID: c.member.ID, Task: "ship it", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := c.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := c.db.RecordRunPullRequest(ctx, &store.RunPullRequest{RunID: run.ID, Repository: "acme/app", Number: 7, URL: "https://github.com/acme/app/pull/7",
		State: "open", Title: "quokkapr", HeadBranch: "cloudfield/run", BaseBranch: "main", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	watched := protocol.Watch{
		ID: "wat-test", Target: protocol.WatchTarget{Kind: protocol.WatchTargetPR, Repo: "ACME/app", Number: 7},
		TargetTitle: "quokkapr", Observed: protocol.WatchObserved{Summary: "quokkasummary", PRState: "open"},
		LastNotification: &protocol.WatchNotification{ID: "n1", Title: "quokkapr", Body: "quokkabody"},
	}
	results := func() []any {
		return []any{
			protocol.WatchResult{Watch: watched, Receipt: `Watching pull request acme/app#7 "quokkapr" for ci.`},
			protocol.WatchListResult{Watches: []protocol.Watch{watched}},
			protocol.WatchGetResult{Watch: watched, Notifications: []protocol.WatchNotification{{ID: "n1", Title: "quokkapr", Body: "quokkabody"}}},
		}
	}
	for _, r := range []struct {
		who    string
		reader carry.Viewer
		hidden bool
	}{
		{"another member", carry.Person(bob.ID), false},
		{"the owner's Assistant", carry.Viewer{Member: c.member.ID}, false},
		{"another member's Assistant", carry.Viewer{Member: bob.ID}, true},
	} {
		for _, out := range results() {
			got := readWatch(t, c, r.reader, out)
			for _, word := range []string{"quokkapr", "quokkasummary", "quokkabody"} {
				if strings.Contains(got, word) == r.hidden {
					t.Errorf("%s reads %q in %T = %v, want %v: %s", r.who, word, out, r.hidden, !r.hidden, got)
				}
			}
			if r.hidden && (!strings.Contains(got, fmt.Sprintf(carry.HiddenLine, "Ada")) || !strings.Contains(got, "Ada's carried session")) {
				t.Errorf("%s reads %T as %s, want the line and the carried title", r.who, out, got)
			}
		}
	}
}

// readWatch is out as reader reads it, in JSON.
func readWatch(t *testing.T, c *liftEnv, reader carry.Viewer, out any) string {
	t.Helper()
	read, err := carriedWatches(t.Context(), c.svc.Reads(reader), c.store, out)
	if err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(read)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}
