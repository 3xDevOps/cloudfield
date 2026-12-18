package sshd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/domain"
	githubservice "github.com/3xDevOps/cloudfield/internal/github"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TestCarriedPRReadsTheLineToOutsideAgents: pr.details, pr.check_log and
// pr.queue answer the Assistant of a member the tree's owner shares their
// account with, who reads the carried session's pull request, with the
// line in place of its title, files and CI output, whether it names the
// pull request by session or by number, and in place of its title among
// the merge queue's entries; the member in person and the owner's own
// Assistant read them.
func TestCarriedPRReadsTheLineToOutsideAgents(t *testing.T) {
	w := newPRWorld(t)
	ctx := t.Context()
	svc := carry.NewService(w.db, &carrytest.Marks{}, &carrytest.Sink{})
	svc.SetSessions(&carrytest.Sessions{Read: w.db.GetRun, Names: map[domain.MemberID]string{w.a.ID: "A"}})
	w.srv.cfg.Carry = svc
	if err := w.db.RecordRunPullRequest(ctx, &store.RunPullRequest{RunID: w.run.ID, Repository: "Acme/App", Number: 7,
		URL: "https://github.com/Acme/App/pull/7", State: "open", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.AdoptCarriedTrees(ctx, w.a.ID, []domain.RunID{w.run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	if _, err := w.db.ShareAccount(ctx, w.a.ID, w.u.ID); err != nil {
		t.Fatal(err)
	}
	w.gh.details.Title, w.gh.details.Files = "quokka title", []githubservice.PullFile{{Path: "quokka.go", Status: "added"}}
	w.gh.checkLog = githubservice.CheckLog{ID: 11, Name: "test", Status: "completed", Title: "quokka check", Summary: "quokka summary",
		Annotations: []githubservice.Annotation{{Path: "quokka.go", StartLine: 1, Message: "quokka annotation"}}, Log: "quokka log", OnActions: true}
	w.gh.queue = githubservice.PullQueue{Entries: []githubservice.QueueEntry{{Position: 1, Number: 7, Title: "quokka queued"},
		{Position: 2, Number: 8, Title: "a person's pull request"}}, EntriesTotal: 2}
	ofRun := protocol.PRTarget{RunID: string(w.run.ID)}
	byNumber := protocol.PRTarget{Repository: "acme/app", Number: 7}
	calls := map[string]any{
		"pr.details of the session":   protocol.PRDetailsParams{PRTarget: ofRun, Files: true},
		"pr.details by number":        protocol.PRDetailsParams{PRTarget: byNumber, Files: true},
		"pr.check_log of the session": protocol.PRCheckLogParams{PRTarget: ofRun, CheckRunID: 11},
		"pr.check_log by number":      protocol.PRCheckLogParams{PRTarget: byNumber, CheckRunID: 11},
		"pr.queue by number":          byNumber,
	}
	call := func(client *Local, what string, params any) string {
		t.Helper()
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		method, _, _ := strings.Cut(what, " ")
		out, perr := client.Call(t.Context(), method, raw)
		if perr != nil {
			t.Fatalf("%s = %v", what, perr)
		}
		return string(out)
	}
	line, _ := json.Marshal(fmt.Sprintf(carry.HiddenLine, "A"))
	for what, params := range calls {
		out := call(w.srv.AssistantLocal(w.u.ID), what, params)
		if strings.Contains(out, "quokka") || !strings.Contains(out, string(line)) {
			t.Errorf("the outside Assistant's %s = %s, want the line in place of what the session's pull request holds", what, out)
		}
		if what == "pr.queue by number" && !strings.Contains(out, "a person's pull request") {
			t.Errorf("the outside Assistant's %s = %s, want the title of a pull request no carried session recorded", what, out)
		}
		for who, client := range map[string]*Local{"the member in person": w.srv.Local(w.u.ID), "the owner's Assistant": w.srv.AssistantLocal(w.a.ID)} {
			if out := call(client, what, params); !strings.Contains(out, "quokka") || strings.Contains(out, string(line)) {
				t.Errorf("%s's %s = %s, want what the session's pull request holds", who, what, out)
			}
		}
	}
}
