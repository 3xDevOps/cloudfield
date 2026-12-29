//go:build integration

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// TestCarriedSessionWritesReadByKind walks what a carried session writes,
// a subsession's task, its report and the root's status reason, through
// every read: every person, the owner's Assistant and the tree's sessions
// read the text, and the Assistant of another member or of a workspace
// admin who is not the owner, and a session outside the tree, read the
// line in its place, marked. The task a person typed for the root and a
// reason the server wrote stay readable, and the report writes no team
// memory.
func TestCarriedSessionWritesReadByKind(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	t.Setenv("CLOUDFIELD_FAKE_AGENT", "fake-agent {task}")
	e := &coordEnv{rt: newE2ERuntime(), image: "e2e/fake", tune: func(c *Config) { c.AssistantCarryAnswers, c.AssistantMemory = true, true }}
	srv := e.seed(ctx, t, false)
	release := make(chan struct{})
	defer close(release)

	const (
		rootTask      = "carried root task typed by a person"
		otherTask     = "an ordinary session outside the tree"
		childTask     = "subsession task zebracrossing the carried root wrote"
		childPurpose  = "carried review"
		childSummary  = "subsession summary of a carried session"
		rootReasonTxt = "root status the carried session wrote"
		agentTitle    = "quokka title the agent set"
		personTitle   = "person typed title words"
	)
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	titleLine := fmt.Sprintf(carry.HiddenTitle, "Ada")
	for _, task := range []string{rootTask, otherTask, childTask, ""} {
		e.e2e(t).script(task, func(*e2eContainer) { <-release })
	}

	_, cyKey := writeClientKey(t)
	cy := &domain.Member{DisplayName: "Cy", Color: "#4363d8", Role: domain.RoleCollaborator}
	if err := storetest.GitHubMember(ctx, srv.srv.db, cy, cyKey.PublicKey()); err != nil {
		t.Fatalf("seed member Cy: %v", err)
	}
	if err := srv.srv.db.GrantWorkspace(ctx, e.ws.ID, cy.ID, e.ada.id); err != nil {
		t.Fatalf("grant Cy the workspace: %v", err)
	}
	ada, _ := srv.control(t, e.ada.key)
	bo, _ := srv.control(t, e.bo.key)
	cyCtrl, _ := srv.control(t, cyKey)
	enabled := true
	if err := ada.Call(protocol.MethodChildSettings, protocol.ChildSettingsParams{Enabled: &enabled}, &protocol.ChildSettings{}); err != nil {
		t.Fatalf("child.settings: %v", err)
	}

	root := e.launch(t, ada, rootTask, "fake")
	other := e.launch(t, ada, otherTask, "fake")
	rootSocket := waitCoordSocket(t, e.coordDir(root.ID))
	otherSocket := waitCoordSocket(t, e.coordDir(other.ID))
	untitled := e.launch(t, ada, "", "fake")
	typed := e.launch(t, ada, "", "fake")
	if _, err := srv.srv.db.AdoptCarriedTrees(ctx, e.ada.id, []domain.RunID{domain.RunID(root.ID), domain.RunID(untitled.ID), domain.RunID(typed.ID)},
		"dev-test", time.Now()); err != nil {
		t.Fatalf("carry the roots' trees: %v", err)
	}
	// The titles are written as the scheduler writes them: an agent's, and
	// a taskless session's first line of a member's message.
	if err := srv.srv.db.CreateRoomMessage(ctx, &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: domain.RunID(typed.ID), ActorID: e.ada.id,
		Kind: store.RoomMessageComment, Body: "\n" + personTitle + "\nand more", IdempotencyKey: "typed-title"}); err != nil {
		t.Fatalf("a member's message: %v", err)
	}
	for id, title := range map[string]string{untitled.ID: agentTitle, typed.ID: personTitle} {
		if err := srv.srv.db.SetRunTitle(ctx, domain.RunID(id), title); err != nil {
			t.Fatalf("title %s: %v", id, err)
		}
	}
	call := func(socket, method string, params, out any) {
		t.Helper()
		if err := coordtransport.Call(ctx, socket, method, params, out); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}

	var receipt protocol.ChildReceipt
	call(rootSocket, protocol.MethodChildStart, protocol.ChildStartParams{
		Harness: "fake", Purpose: childPurpose, Task: childTask, IdempotencyKey: "carried-child",
	}, &receipt)
	waitRun(t, ada, receipt.RunID, func(r protocol.Run) bool { return r.Status == string(domain.RunRunning) })
	childSocket := waitCoordSocket(t, e.coordDir(receipt.RunID))
	var reported protocol.CoordReportResult
	call(childSocket, protocol.MethodCoordReport, protocol.CoordReportParams{
		Outcome: "success", Summary: childSummary, IdempotencyKey: "carried-success",
	}, &reported)
	call(rootSocket, protocol.MethodRunReport, protocol.RunReportParams{State: string(agentstatus.Idle), Reason: rootReasonTxt}, nil)
	rootReason := agentstatus.ReasonReporterPrefix + rootReasonTxt
	waitRun(t, ada, root.ID, func(r protocol.Run) bool { return r.Reason == rootReason })

	check := func(who, what, got string, redacted bool, want string, sees bool) {
		t.Helper()
		switch {
		case sees && (got != want || redacted):
			t.Errorf("%s reads %s = %q (redacted %v), want %q", who, what, got, redacted, want)
		case !sees && (got != line || !redacted):
			t.Errorf("%s reads %s = %q (redacted %v), want the marked line %q", who, what, got, redacted, line)
		}
	}
	assistant := func(member domain.MemberID) func(string, any, any) error {
		return func(method string, params, out any) error {
			raw, err := json.Marshal(params)
			if err != nil {
				return err
			}
			res, perr := srv.srv.ssh.AssistantLocal(member).Call(ctx, method, raw)
			if perr != nil {
				return perr
			}
			return json.Unmarshal(res, out)
		}
	}
	members := []struct {
		name     string
		call     func(string, any, any) error
		sees     bool
		protects bool
	}{
		{"the owner", ada.Call, true, true},
		{"a workspace admin who is not the owner", bo.Call, true, true},
		{"another member", cyCtrl.Call, true, false},
		{"the owner's Assistant", assistant(e.ada.id), true, false},
		{"a workspace admin's Assistant", assistant(e.bo.id), false, false},
		{"another member's Assistant", assistant(cy.ID), false, false},
	}
	for _, m := range members {
		// Each read decodes into a fresh value: a flag the reply leaves out
		// reads false.
		get := func(what, id string) protocol.RunResult {
			t.Helper()
			var got protocol.RunResult
			if err := m.call(protocol.MethodRunGet, protocol.RunIDParams{RunID: id}, &got); err != nil {
				t.Fatalf("%s: run.get %s: %v", m.name, what, err)
			}
			return got
		}
		got := get("root", root.ID)
		check(m.name, "run.get reason", got.Run.Reason, got.Run.ReasonRedacted, rootReason, m.sees)
		if got.Run.Task != rootTask || got.Run.TaskRedacted {
			t.Errorf("%s reads the root's typed task = %q (redacted %v), want %q", m.name, got.Run.Task, got.Run.TaskRedacted, rootTask)
		}
		got = get("child", receipt.RunID)
		check(m.name, "run.get task", got.Run.Task, got.Run.TaskRedacted, childTask, m.sees)
		check(m.name, "run.get purpose", got.Run.ChildPurpose, got.Run.TaskRedacted, childPurpose, m.sees)
		checkTitle := func(what, got string, redacted bool) {
			t.Helper()
			switch {
			case m.sees && (got != agentTitle || redacted):
				t.Errorf("%s reads %s = %q (redacted %v), want %q", m.name, what, got, redacted, agentTitle)
			case !m.sees && (got != titleLine || !redacted):
				t.Errorf("%s reads %s = %q (redacted %v), want the marked %q", m.name, what, got, redacted, titleLine)
			}
		}
		got = get("untitled", untitled.ID)
		checkTitle("run.get title the agent set", got.Run.Title, got.Run.TitleRedacted)
		got = get("typed", typed.ID)
		if got.Run.Title != personTitle || got.Run.TitleRedacted {
			t.Errorf("%s reads the title a person typed = %q (redacted %v), want %q", m.name, got.Run.Title, got.Run.TitleRedacted, personTitle)
		}

		for _, q := range []struct {
			params protocol.RunListParams
			run    string
		}{
			{protocol.RunListParams{WorkspaceID: string(e.ws.ID), Query: "zebracrossing", Any: true}, receipt.RunID},
			{protocol.RunListParams{WorkspaceID: string(e.ws.ID), Query: "quokka"}, untitled.ID},
		} {
			var listed protocol.RunListResult
			if err := m.call(protocol.MethodRunList, q.params, &listed); err != nil {
				t.Fatalf("%s: run.list %+v: %v", m.name, q.params, err)
			}
			found := slices.ContainsFunc(listed.Runs, func(r protocol.Run) bool { return r.ID == q.run })
			if found != m.sees {
				t.Errorf("%s: run.list %+v finds %s = %v, want %v", m.name, q.params, q.run, found, m.sees)
			}
		}

		if m.protects {
			var protected protocol.RunResult
			if err := m.call(protocol.MethodRunProtect, protocol.RunProtectParams{RunID: untitled.ID, Protected: true}, &protected); err != nil {
				t.Fatalf("%s: run.protect: %v", m.name, err)
			}
			checkTitle("run.protect's run title", protected.Run.Title, protected.Run.TitleRedacted)
		}

		var tree protocol.RunChildrenResult
		if err := m.call(protocol.MethodRunChildren, protocol.RunChildrenParams{RunID: root.ID}, &tree); err != nil {
			t.Fatalf("%s: run.children: %v", m.name, err)
		}
		if len(tree.Children) != 1 || tree.Children[0].Report == nil {
			t.Fatalf("%s: run.children = %+v, want the one reported subsession", m.name, tree)
		}
		c := tree.Children[0]
		check(m.name, "run.children purpose", c.Purpose, c.PurposeRedacted, childPurpose, m.sees)
		check(m.name, "run.children report", c.Report.Summary, c.Report.SummaryRedacted, childSummary, m.sees)

		var report protocol.RunReportGetResult
		if err := m.call(protocol.MethodRunReportGet, protocol.RunReportGetParams{RunID: receipt.RunID, ReportID: reported.ReportID}, &report); err != nil {
			t.Fatalf("%s: run.report.get: %v", m.name, err)
		}
		check(m.name, "run.report.get", report.Report.Summary, report.Report.SummaryRedacted, childSummary, m.sees)

		var changes protocol.ChangesListResult
		if err := m.call(protocol.MethodChangesList, protocol.ChangesListParams{WorkspaceID: string(e.ws.ID),
			Kinds: []string{protocol.ChangeKindReports, protocol.ChangeKindStatus}, Limit: 200}, &changes); err != nil {
			t.Fatalf("%s: changes.list: %v", m.name, err)
		}
		var summary, reason *protocol.ChangeUntrusted
		for _, ch := range changes.Changes {
			switch {
			case ch.Kind == protocol.ChangeKindReports && ch.RunID == receipt.RunID && ch.Untrusted != nil:
				summary = ch.Untrusted
			case ch.Kind == protocol.ChangeKindStatus && ch.RunID == root.ID && ch.Untrusted != nil &&
				(ch.Untrusted.Reason == rootReason || ch.Untrusted.ReasonRedacted):
				reason = ch.Untrusted
			}
		}
		if summary == nil || reason == nil {
			t.Fatalf("%s: changes.list = %+v, want the subsession's report and the root's reported status", m.name, changes.Changes)
		}
		check(m.name, "changes.list report", summary.Summary, summary.SummaryRedacted, childSummary, m.sees)
		check(m.name, "changes.list reason", reason.Reason, reason.ReasonRedacted, rootReason, m.sees)

		var history protocol.WorkspaceTimelineResult
		if err := m.call(protocol.MethodWorkspaceTimeline, protocol.WorkspaceTimelineParams{WorkspaceID: string(e.ws.ID),
			RunID: receipt.RunID, Types: []string{string(events.TypeTimeline)}, Newest: true, Limit: 50}, &history); err != nil {
			t.Fatalf("%s: workspace.timeline: %v", m.name, err)
		}
		var entry *events.TimelinePayload
		for _, ev := range history.Events {
			var p events.TimelinePayload
			if json.Unmarshal(ev.Payload, &p) == nil && p.Kind == events.TimelineReport {
				entry = &p
			}
		}
		if entry == nil {
			t.Fatalf("%s: workspace.timeline holds no report of the subsession", m.name)
		}
		check(m.name, "workspace.timeline report", entry.Summary, entry.SummaryRedacted, childSummary, m.sees)
	}

	sessions := []struct {
		name   string
		socket string
		sees   bool
		peers  int
	}{{"the carried root", rootSocket, true, 1}, {"the carried subsession", childSocket, true, 1}, {"a session outside the tree", otherSocket, false, 2}}
	for _, s := range sessions {
		var status protocol.CoordStatusResult
		call(s.socket, protocol.MethodCoordStatus, nil, &status)
		listed := 0
		for _, p := range status.Peers {
			switch p.RunID {
			case root.ID:
				listed++
				check(s.name, "coord.status reason", p.Reason, p.ReasonRedacted, rootReason, s.sees)
			case receipt.RunID:
				listed++
				check(s.name, "coord.status task", p.Task, p.TaskRedacted, childTask, s.sees)
			}
		}
		if want := s.peers; listed != want {
			t.Errorf("%s: coord.status lists %d of the tree's sessions, want %d: %+v", s.name, listed, want, status.Peers)
		}
		if s.socket != otherSocket {
			continue
		}
		for _, p := range status.Peers {
			switch {
			case p.RunID == untitled.ID && (p.Task != titleLine || !p.TaskRedacted):
				t.Errorf("%s reads coord.status of a title the agent set = %q (redacted %v), want the marked %q", s.name, p.Task, p.TaskRedacted, titleLine)
			case p.RunID == typed.ID && (p.Task != personTitle || p.TaskRedacted):
				t.Errorf("%s reads coord.status of a title a person typed = %q (redacted %v), want %q", s.name, p.Task, p.TaskRedacted, personTitle)
			}
		}
	}

	var notes protocol.MemorySearchResult
	if err := ada.Call(protocol.MethodMemorySearch, protocol.MemorySearchParams{WorkspaceID: string(e.ws.ID), Words: "subsession summary", All: true}, &notes); err != nil {
		t.Fatalf("memory.search: %v", err)
	}
	if len(notes.Items) != 0 {
		t.Errorf("the carried session's success report wrote team memory: %+v", notes.Items)
	}

	if err := ada.Call(protocol.MethodRunKill, protocol.RunIDParams{RunID: receipt.RunID}, nil); err != nil {
		t.Fatalf("run.kill: %v", err)
	}
	killed := waitRun(t, ada, receipt.RunID, func(r protocol.Run) bool { return domain.RunStatus(r.Status).Terminal() })
	var got protocol.RunResult
	if err := bo.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: receipt.RunID}, &got); err != nil {
		t.Fatalf("run.get the killed subsession: %v", err)
	}
	if got.Run.Reason == "" || got.Run.Reason != killed.Reason || got.Run.ReasonRedacted {
		t.Errorf("a workspace admin reads the server's reason = %q (redacted %v), want %q", got.Run.Reason, got.Run.ReasonRedacted, killed.Reason)
	}

	briefLine := func(text string) string {
		for _, l := range strings.Split(text, "\n") {
			if strings.Contains(l, "Ada fake") && (strings.Contains(l, childTask) || strings.Contains(l, line)) {
				return l
			}
		}
		return ""
	}
	checkBrief := func(who, text string, sees bool) {
		t.Helper()
		l := briefLine(text)
		switch {
		case l == "":
			t.Errorf("%s: memory.brief names no finished subsession: %q", who, text)
		case sees && !strings.HasSuffix(l, `: "`+childTask+`"`):
			t.Errorf("%s reads memory.brief line %q, want the task %q", who, l, childTask)
		case !sees && !strings.HasSuffix(l, `: "`+line+`"`):
			t.Errorf("%s reads memory.brief line %q, want the line %q", who, l, line)
		}
	}
	for _, m := range members {
		var brief protocol.MemoryBriefResult
		if err := m.call(protocol.MethodMemoryBrief, protocol.MemoryBriefParams{WorkspaceID: string(e.ws.ID)}, &brief); err != nil {
			t.Fatalf("%s: memory.brief: %v", m.name, err)
		}
		if strings.Contains(brief.Text, childTask) || briefLine(brief.Text) != "" {
			t.Errorf("%s: launch preview included a finished task: %q", m.name, brief.Text)
		}
	}
	for _, i := range []int{0, 2} {
		s := sessions[i]
		var brief protocol.MemoryBriefResult
		call(s.socket, protocol.MethodMemoryBrief, nil, &brief)
		checkBrief(s.name, brief.Text, s.sees)
	}
}
