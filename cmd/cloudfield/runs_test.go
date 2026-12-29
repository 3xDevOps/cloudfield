package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"reflect"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestSessionKeepsInterruptionAfterRecovery(t *testing.T) {
	last := &protocol.Interruption{At: "2026-12-08T09:00:00Z", Reason: "VM stopped", Evidence: "panic: \x1b[31mnot syncing", ConsoleUntil: "2026-12-15T09:00:00Z"}
	r := protocol.Run{ID: "run-1", Status: "running", Reason: "agent resumed", LastInterruption: last}
	var out bytes.Buffer
	v := viewOf(r, "demo", nil, nil)
	if err := printRunView(&out, v, ""); err != nil {
		t.Fatal(err)
	}
	command := named("cloudfield logs run-1 --console")
	for _, want := range []string{r.Reason, last.At, last.Reason, "panic:  [31mnot syncing", command, last.ConsoleUntil} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("sessions run-1 = %q, missing %q", out.String(), want)
		}
	}
	out.Reset()
	if err := writeJSON(&out, v); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Last    protocol.Interruption `json:"last_interruption"`
		Command string                `json:"console_command"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Last != *last || got.Command != command {
		t.Fatalf("sessions run-1 --json = %s, %v", out.String(), err)
	}
	out.Reset()
	r.Reason, last.ConsoleUntil = "Sandbox stopped: "+last.Reason, ""
	if err := printRunView(&out, viewOf(r, "demo", nil, nil), ""); err != nil || strings.Count(out.String(), last.Reason) != 1 || strings.Contains(out.String(), "--console") {
		t.Fatalf("sessions run-1 after console expiry = %q, %v", out.String(), err)
	}
}

func TestRenderRuns(t *testing.T) {
	archivedAt := "2026-09-10T00:00:00Z"
	runs := []protocol.Run{
		{ID: "r1", Status: "running", Activity: "working", Harness: "claude", Mode: "tui", MemberID: "m1", AccountMemberID: "m1", Title: "Title one", Task: "task one"},
		{ID: "r2", Status: "needs-attention", Activity: "needs-you", Harness: "claude", Mode: "acp", MemberID: "m2", AccountMemberID: "m1",
			Title: "Title two", Task: "task two"},
		{ID: "r4", Status: "needs-attention", Activity: "waiting-agents", Harness: "claude", Mode: "headless", UnackedMessages: 2, MemberID: "m1", AccountMemberID: "m1",
			Title: "Integrate", Task: "task four"},
		{ID: "r6", Status: "needs-attention", Activity: "failed", OutcomeUnseen: true, Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Parked", Task: "task six"},
		{ID: "r7", Status: "failed", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Ended", Task: "task seven"},
		{ID: "r8", Status: "needs-attention", Activity: "finished", Review: "ready", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Done", Task: "task eight"},
		{ID: "r9", Status: "completed", Review: "later", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Later", Task: "task nine"},
		{ID: "r10", Status: "needs-attention", Activity: "waiting-ci", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "CI", Task: "task ten",
			Wait: &domain.RunWait{Kind: domain.WaitSourceUnknown}},
		{ID: "r11", Status: "needs-attention", Activity: "idle", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Legacy", Task: "task eleven"},
		{ID: "r12", Status: "needs-attention", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Parked", Task: "task twelve"},
		{ID: "r13", Status: "needs-attention", Activity: "needs-you", Reason: "blocked: no token", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Blocked", Task: "task thirteen"},
		{ID: "r14", Status: "needs-attention", Activity: "needs-you", Reason: "blocked: no key", Paused: true, Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Paused", Task: "task fourteen"},
		{ID: "r15", Status: "needs-attention", Activity: "answered", Reason: "explained the retry policy", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Q&A", Task: "task fifteen"},
		{ID: "r16", Status: "needs-attention", Activity: "waiting-tools", ACP: true, Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Build", Task: "task sixteen"},
		{ID: "r17", Status: "needs-attention", Activity: "waiting-ci", ACP: true, ParentRunID: "r4", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Sub", Task: "task seventeen"},
		{ID: "r18", Status: "needs-attention", Activity: "failed", OutcomeUnseen: true, ParentRunID: "r4", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Held", Task: "task eighteen"},
		{ID: "r19", Status: "needs-attention", Activity: "failed", OutcomeUnseen: true, ParentRunID: "r4", Detached: true, Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Detached", Task: "task nineteen"},
		{ID: "r3", Status: "abandoned", Harness: "claude", MemberID: "m3", AccountMemberID: "m3", Title: "Title three", Task: "task three",
			ArchivedAt: &archivedAt},
	}
	memberName := func(id string) string { return id }
	overlapOf := map[string]string{"r2": "a.go with bob"}

	cases := []struct {
		name     string
		needsYou bool
		archived bool
		want     string
		wantIDs  []string
	}{
		{
			name: "default hides archived sessions",
			want: "ID   STATUS                           SANDBOX  AGENT   MODE        MEMBER  ACCOUNT  PARENT         MAIL  OVERLAP        TITLE      TASK\n" +
				"r1   Working                                   claude  standard    m1      m1                                           Title one  task one\n" +
				"r2   Needs you                                 claude  enhanced    m2      m1                            a.go with bob  Title two  task two\n" +
				"r4   Waiting for agents                        claude  background  m1      m1                      2                    Integrate  task four\n" +
				"r6   Failed                                    claude              m1      m1                                           Parked     task six\n" +
				"r7   Failed                                    claude              m1      m1                                           Ended      task seven\n" +
				"r8   Finished: review                          claude              m1      m1                                           Done       task eight\n" +
				"r9   Finished: review                          claude              m1      m1                                           Later      task nine\n" +
				"r10  Waiting for CI (status unknown)           claude              m1      m1                                           CI         task ten\n" +
				"r11  Waiting                                   claude              m1      m1                                           Legacy     task eleven\n" +
				"r12  Waiting                                   claude              m1      m1                                           Parked     task twelve\n" +
				"r13  Needs you                                 claude              m1      m1                                           Blocked    task thirteen\n" +
				"r14  Needs you                                 claude              m1      m1                                           Paused     task fourteen\n" +
				"r15  Answered                                  claude              m1      m1                                           Q&A        task fifteen\n" +
				"r16  Waiting for process                       claude              m1      m1                                           Build      task sixteen\n" +
				"r17  Waiting for CI                            claude              m1      m1       r4                                  Sub        task seventeen\n" +
				"r18  Failed                                    claude              m1      m1       r4                                  Held       task eighteen\n" +
				"r19  Failed                                    claude              m1      m1       r4 (detached)                       Detached   task nineteen\n",
		},
		{
			name:     "--needs-you hides archived, waiting, worker, ended, finished and held subsession runs",
			needsYou: true,
			want: "ID   STATUS     SANDBOX  AGENT   MODE      MEMBER  ACCOUNT  PARENT         MAIL  OVERLAP        TITLE      TASK\n" +
				"r2   Needs you           claude  enhanced  m2      m1                            a.go with bob  Title two  task two\n" +
				"r6   Failed              claude            m1      m1                                           Parked     task six\n" +
				"r13  Needs you           claude            m1      m1                                           Blocked    task thirteen\n" +
				"r19  Failed              claude            m1      m1       r4 (detached)                       Detached   task nineteen\n",
		},
		{
			name:     "--archived shows only archived sessions",
			archived: true,
			wantIDs:  []string{"r3"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := renderRuns(&buf, io.Discard, runs, memberName, overlapOf, nil, tc.needsYou, tc.archived); err != nil {
				t.Fatalf("renderRuns: %v", err)
			}
			if got := buf.String(); tc.want != "" && got != tc.want {
				t.Errorf("renderRuns() = %q, want %q", got, tc.want)
			}
			if tc.wantIDs != nil {
				rows := strings.Split(strings.TrimSpace(buf.String()), "\n")
				if len(rows) != len(tc.wantIDs)+1 {
					t.Fatalf("renderRuns() rows = %q, want a header and %d sessions", rows, len(tc.wantIDs))
				}
				for i, id := range tc.wantIDs {
					if fields := strings.Fields(rows[i+1]); len(fields) == 0 || fields[0] != id {
						t.Errorf("renderRuns() row = %q, want session %s", rows[i+1], id)
					}
				}
			}
		})
	}
}

func TestRunsRejectsNeedsYouAndArchivedTogether(t *testing.T) {
	err := runRuns([]string{"--needs-you", "--archived"})
	if err == nil {
		t.Fatal("--needs-you with --archived succeeded, want a usage error")
	}
	if !strings.Contains(err.Error(), "--needs-you and --archived cannot be used together") {
		t.Errorf("error = %v, want the exact combination message", err)
	}
}

func permissionItem() protocol.AttentionItem {
	return protocol.AttentionItem{Kind: protocol.AttentionKindPermission, RunID: "r1", WorkspaceID: "ws1", Reason: "Permission requested",
		Request: &protocol.AttentionRequest{ID: "req-1", Kind: "permission", Title: "Run rm -rf build", Options: []protocol.AttentionOption{
			{ID: "allow-1", Label: "Allow once", Kind: "allow_once"},
			{ID: "always-1", Label: "Always allow", Kind: "allow_always"},
			{ID: "reject-1", Label: "Reject", Kind: "reject_once"},
		}}}
}

func reportEvent(t *testing.T, runID, outcome, summary string) protocol.Event {
	t.Helper()
	raw, err := json.Marshal(events.TimelinePayload{Kind: events.TimelineReport, Outcome: outcome, Summary: summary})
	if err != nil {
		t.Fatal(err)
	}
	return protocol.Event{RunID: runID, Type: string(events.TypeTimeline), Payload: raw}
}

// A run's view carries the latest report and only the options cloudfield
// answer accepts, and its text form ends with the commands that answer it.
func TestRunViewShowsReportAndAnswerableOptions(t *testing.T) {
	oldest := "2026-11-26T10:00:00Z"
	r := protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "needs-attention", Activity: "needs-you", Reason: "needs input: which build dir?",
		Branch: "cloudfield/run-x", WorkingBranch: "release", PendingInputs: []domain.RunInputRequest{{ID: "req-1", Kind: "permission"}},
		Harness: "claude", Mode: "acp", Model: "opus", ParentRunID: "r0", RootRunID: "r0", ChildPurpose: "fix the build", Detached: true, Children: "off",
		UnackedMessages: 2, OldestUnackedAt: &oldest, ControllerMemberID: "m1", Stalled: "owed-wake", NeedsYouSince: &oldest,
		WaitConditions: []protocol.WaitCondition{{ID: "wat-1", Spec: "pr:acme/app#7:checks", Kind: protocol.WaitKindPRChecks, State: "resolved", Outcome: "failed"}}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet:        {result: protocol.RunResult{Run: r}},
		protocol.MethodAttentionList: {result: protocol.AttentionListResult{Items: []protocol.AttentionItem{permissionItem()}}},
		protocol.MethodWorkspaceList: {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{{ID: "ws1", Name: "demo"}}}},
		protocol.MethodWorkspaceTimeline: {result: protocol.WorkspaceTimelineResult{Events: []protocol.Event{
			reportEvent(t, "r1", "failure", "older"), reportEvent(t, "r1", "blocked", "no build dir"),
		}}},
		protocol.MethodMemberList: {result: protocol.MemberListResult{Members: []protocol.Member{{ID: "m1", DisplayName: "Ada"}}}},
	})
	var buf bytes.Buffer
	if err := runShow(c, &buf, "r1", true); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"id": "r1", "workspace_id": "ws1", "workspace": "demo", "status": "Needs you", "state": "needs-attention",
		"reason": "needs input: which build dir?", "stalled": "owed-wake", "needs_you_since": oldest, "branch": "cloudfield/run-x", "working_branch": "release",
		"pending_inputs": []any{map[string]any{"kind": "permission", "request_id": "req-1", "options": []any{
			map[string]any{"id": "allow-1", "label": "Allow once", "kind": "allow_once"},
			map[string]any{"id": "reject-1", "label": "Reject", "kind": "reject_once"},
		}}},
		"report": map[string]any{"outcome": "blocked", "summary": "no build dir"},
		"agent":  "claude", "mode": "enhanced", "model": "opus", "parent_run_id": "r0", "root_run_id": "r0", "child_purpose": "fix the build",
		"detached": true, "children": "off", "unacked_messages": float64(2), "oldest_unacked_at": oldest, "controller_member_id": "m1",
		"wait_conditions": []any{map[string]any{"id": "wat-1", "revision": float64(0), "spec": "pr:acme/app#7:checks", "kind": "pr_checks",
			"state": "resolved", "outcome": "failed", "observed": map[string]any{}, "summary": "", "created_at": "",
			"consecutive_failures": float64(0), "delivery_attempts": float64(0), "expires_at": ""}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("runs <id> --json = %s\nwant %v", buf.String(), want)
	}

	buf.Reset()
	if err := runShow(c, &buf, "r1", false); err != nil {
		t.Fatal(err)
	}
	text := buf.String()
	if !strings.HasPrefix(text, "run         r1\nstatus      Needs you\nreason      needs input: which build dir?\n") {
		t.Errorf("runs <id> = %q, want it to lead with the state and reason", text)
	}
	for _, line := range []string{"agent       claude\n", "mode        enhanced\n", "parent      r0 (detached)\n",
		"branch      release\n", "backup      cloudfield/run-x\n",
		"mail        2 not acknowledged, oldest sent 2026-11-26T10:00:00Z\n", "controller  Ada\n", "until       wat-1 pr:acme/app#7:checks failed\n",
		"report      blocked: no build dir\n", "pending     permission req-1\n",
		"r1 permission req-1: Run rm -rf build\n", named("  cloudfield answer r1 req-1 allow-1    # Allow once\n"), named("  cloudfield answer r1 req-1 reject-1    # Reject\n")} {
		if !strings.Contains(text, line) {
			t.Errorf("runs <id> = %q, want the line %q", text, line)
		}
	}
	if strings.Contains(text, "always-1") {
		t.Errorf("runs <id> offers an always option: %q", text)
	}
}

// attention.list returns nothing for a session only another member can
// answer, so the one-session view says so in place of the answer commands.
func TestRunShowSaysWhenTheSessionWaitsOnAnotherMember(t *testing.T) {
	run := &fakeReply{result: protocol.RunResult{Run: protocol.Run{ID: "r5", WorkspaceID: "ws1", Status: "needs-attention", Activity: "needs-you",
		Reason: "blocked: no token", Harness: "codex", Mode: "tui"}}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet:            run,
		protocol.MethodAttentionList:     {result: protocol.AttentionListResult{}},
		protocol.MethodWorkspaceList:     {result: protocol.WorkspaceListResult{}},
		protocol.MethodWorkspaceTimeline: {result: protocol.WorkspaceTimelineResult{}},
		protocol.MethodMemberList:        {result: protocol.MemberListResult{}},
	})
	var buf bytes.Buffer
	if err := runShow(c, &buf, "r5", false); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(buf.String(), "\nr5 waits on another member\n") {
		t.Errorf("sessions r5 = %q, want it to end saying it waits on another member", buf.String())
	}

	run.answer(protocol.RunResult{Run: protocol.Run{ID: "r5", WorkspaceID: "ws1", Status: "running", Activity: "working", Harness: "codex", Mode: "tui"}})
	buf.Reset()
	if err := runShow(c, &buf, "r5", false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "another member") {
		t.Errorf("sessions r5 = %q, want no such line for a working session", buf.String())
	}
}

func TestOptionalQuestionInSessionButNotNeedsYou(t *testing.T) {
	r := protocol.Run{ID: "r1", WorkspaceID: "ws1", Status: "running", Activity: "needs-you"}
	ask := askItem()
	ask.Question.Answers = true
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet:            {result: protocol.RunResult{Run: r}},
		protocol.MethodRunList:           {result: protocol.RunListResult{Runs: []protocol.Run{r}}},
		protocol.MethodAttentionList:     {result: protocol.AttentionListResult{Optional: []protocol.AttentionItem{ask}}},
		protocol.MethodWorkspaceList:     {result: protocol.WorkspaceListResult{}},
		protocol.MethodWorkspaceTimeline: {result: protocol.WorkspaceTimelineResult{}},
	})
	var out bytes.Buffer
	if err := runShow(c, &out, r.ID, false); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); !strings.Contains(text, "Optional: r1 ask q-1") || !strings.Contains(text, named("cloudfield answer r1 q-1 --version 2 --option merge")) || strings.Contains(text, "another member") {
		t.Fatalf("optional question: %s", text)
	}
	out.Reset()
	if err := runShow(c, &out, r.ID, true); err != nil {
		t.Fatal(err)
	}
	var view runView
	if err := json.Unmarshal(out.Bytes(), &view); err != nil || len(view.Optional) != 1 || view.Optional[0].ID != "q-1" || len(view.Questions) != 0 {
		t.Fatalf("session details: %s (%v)", out.String(), err)
	}
	out.Reset()
	if err := listRuns(c, &out, io.Discard, true, false, false, true); err != nil || strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("--needs-you: %s (%v)", out.String(), err)
	}
}

func TestOlderServerSeparatesHistoryAndOptionalQuestions(t *testing.T) {
	optional, required := askItem(), askItem()
	optional.Question.Answers = true
	required.RunID, required.Question.ID, required.Question.Answers, required.Question.Urgency = "r2", "q-2", true, protocol.QuestionUrgencyBlocking
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunGet: {result: protocol.RunResult{Run: askRun}},
		protocol.MethodRunList: {result: protocol.RunListResult{Runs: []protocol.Run{
			askRun, {ID: "r2", Status: "running"}, {ID: "r3", Status: "needs-attention", Activity: "finished", Review: "ready"},
			{ID: "r4", Status: "failed"}, {ID: "r5", Status: "completed"},
		}}},
		protocol.MethodAttentionList: {result: protocol.AttentionListResult{Items: []protocol.AttentionItem{
			optional, required, {RunID: "r3", Kind: "ready"}, {RunID: "r4", Kind: "ended"}, {RunID: "r5", Kind: "checkout-kept"},
		}}},
		protocol.MethodWorkspaceList:     {result: protocol.WorkspaceListResult{}},
		protocol.MethodWorkspaceTimeline: {result: protocol.WorkspaceTimelineResult{}},
		protocol.MethodMemberList:        {result: protocol.MemberListResult{}},
		protocol.MethodRunOverlaps:       {result: protocol.RunOverlapsResult{}},
	})
	var out, needs bytes.Buffer
	if err := listRuns(c, &out, &needs, true, false, false, false); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "\n") != 2 || !strings.Contains(needs.String(), "r2 ask q-2") {
		t.Fatalf("--needs-you should list only the blocking question: %s\n%s", out.String(), needs.String())
	}
	out.Reset()
	if err := runShow(c, &out, "r1", false); err != nil || !strings.Contains(out.String(), "Optional: r1 ask q-1") {
		t.Fatalf("session detail: %s (%v)", out.String(), err)
	}
	if item, err := pending(c, askRun, "q-1"); err != nil || item.Question.ID != "q-1" {
		t.Fatalf("answer lookup: %+v (%v)", item, err)
	}
}

func TestNeedsYouOnLostAndUnreachableMachines(t *testing.T) {
	lost := &protocol.RunMachine{Name: "rack", State: protocol.RunMachineLost}
	outage := protocol.Run{ID: "r3", Status: "running", Activity: "disconnected", Machine: &protocol.RunMachine{Name: "box", State: protocol.RunMachineUnreachable}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunList: {result: protocol.RunListResult{Runs: []protocol.Run{
			{ID: "r1", Status: "running", Activity: "idle", Machine: lost},
			{ID: "r2", Status: "running", Activity: "idle", Machine: lost, Paused: true},
			outage,
			{ID: "r4", Status: "completed", Machine: lost},
			{ID: "r5", Status: "needs-attention", Activity: "disconnected"},
		}}},
		protocol.MethodAttentionList: {result: protocol.AttentionListResult{Items: []protocol.AttentionItem{
			{RunID: "r2", Kind: protocol.AttentionKindMachineGone, Reason: "rack is gone"},
		}}},
		protocol.MethodRunGet:            {result: protocol.RunResult{Run: outage}},
		protocol.MethodWorkspaceList:     {result: protocol.WorkspaceListResult{}},
		protocol.MethodWorkspaceTimeline: {result: protocol.WorkspaceTimelineResult{}},
		protocol.MethodMemberList:        {result: protocol.MemberListResult{}},
		protocol.MethodRunOverlaps:       {result: protocol.RunOverlapsResult{}},
	})
	var out, needs bytes.Buffer
	if err := listRuns(c, &out, &needs, true, false, false, false); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "\n") != 4 || !strings.Contains(needs.String(), "r1 waits on another member") ||
		!strings.Contains(needs.String(), "r2 machine-gone: rack is gone") || !strings.Contains(needs.String(), "r5 waits on another member") {
		t.Errorf("--needs-you: %s\n%s", out.String(), needs.String())
	}
	out.Reset()
	if err := listRuns(c, &out, io.Discard, true, false, false, true); err != nil {
		t.Fatal(err)
	}
	var rows []runView
	if json.Unmarshal(out.Bytes(), &rows) != nil || len(rows) != 3 || rows[0].ID != "r1" || rows[1].ID != "r2" || rows[2].ID != "r5" {
		t.Errorf("--needs-you --json: %s", out.String())
	}
	out.Reset()
	if err := runShow(c, &out, outage.ID, false); err != nil || strings.Contains(out.String(), "waits on another member") {
		t.Errorf("sessions %s: %s (%v)", outage.ID, out.String(), err)
	}
}

func TestNeedsYouIncludesDecisionsApartFromActivity(t *testing.T) {
	ask := askItem()
	ask.Question.Default, ask.Question.Deadline, ask.Question.Answers = "", "", true
	blocked := protocol.AttentionItem{RunID: "r2", Kind: protocol.AttentionKindBlocked, Reason: domain.CarriedParentReasonPrefix + " and it cannot right now: Git LFS"}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunList: {byParams: func(raw json.RawMessage) any {
			var p protocol.RunListParams
			if json.Unmarshal(raw, &p) == nil && len(p.IDs) == 1 && p.IDs[0] == "r2" {
				return protocol.RunListResult{Runs: []protocol.Run{{ID: "r2", Status: "failed"}}}
			}
			return protocol.RunListResult{Runs: []protocol.Run{{ID: "r1", Status: "running", Activity: "working"}}}
		}},
		protocol.MethodAttentionList: {result: protocol.AttentionListResult{Items: []protocol.AttentionItem{ask, blocked}}},
		protocol.MethodMemberList:    {result: protocol.MemberListResult{}},
		protocol.MethodRunOverlaps:   {result: protocol.RunOverlapsResult{}},
	})
	var table, needs bytes.Buffer
	if err := listRuns(c, &table, &needs, true, false, false, false); err != nil {
		t.Fatal(err)
	}
	if text := needs.String(); !strings.Contains(text, "r1 ask q-1") || !strings.Contains(text, "r2 blocked:") || strings.Contains(text, named("cloudfield message r2")) {
		t.Fatalf("--needs-you: %s\n%s", table.String(), text)
	}
}

// A pipeline reading the --needs-you table sees the table alone: what the
// listed sessions need goes to stderr, and a session only another member can
// answer, for which attention.list returns nothing, says so.
func TestNeedsYouSaysOnStderrWhatEachListedSessionNeeds(t *testing.T) {
	asked := permissionItem()
	asked.RunID = "r2"
	paused := askItem()
	paused.RunID, paused.Question.Answers, paused.Question.Urgency = "r3", true, protocol.QuestionUrgencyBlocking
	attention := &fakeReply{result: protocol.AttentionListResult{Items: []protocol.AttentionItem{asked, paused}, Optional: []protocol.AttentionItem{askItem()}}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunList: {result: protocol.RunListResult{Runs: []protocol.Run{
			{ID: "r1", Status: "running", Activity: "working", Harness: "claude", Mode: "tui", MemberID: "m1", AccountMemberID: "m1", Title: "Build", Task: "build"},
			{ID: "r2", Status: "needs-attention", Activity: "needs-you", Harness: "claude", Mode: "acp", MemberID: "m1", AccountMemberID: "m1", Title: "Clean", Task: "clean"},
			{ID: "r3", Status: "running", Activity: "working", Paused: true},
			{ID: "r5", Status: "needs-attention", Activity: "needs-you", Reason: "blocked: no token", Harness: "codex", Mode: "tui", MemberID: "m2", AccountMemberID: "m2",
				Title: "Deploy", Task: "deploy"},
		}}},
		protocol.MethodMemberList:    {result: protocol.MemberListResult{Members: []protocol.Member{{ID: "m1", DisplayName: "Ada"}, {ID: "m2", DisplayName: "Bob"}}}},
		protocol.MethodRunOverlaps:   {result: protocol.RunOverlapsResult{}},
		protocol.MethodAttentionList: attention,
	})
	var stdout, stderr bytes.Buffer
	if err := listRuns(c, &stdout, &stderr, false, false, false, false); err != nil {
		t.Fatal(err)
	}
	if got, want := stderr.String(), named("\n2 sessions are waiting for a member: cloudfield sessions --needs-you\n"); got != want {
		t.Errorf("sessions stderr = %q, want %q", got, want)
	}

	stdout.Reset()
	stderr.Reset()
	if err := listRuns(c, &stdout, &stderr, true, false, false, false); err != nil {
		t.Fatal(err)
	}
	wantTable := "ID  STATUS     SANDBOX  AGENT   MODE      MEMBER  ACCOUNT  PARENT  MAIL  OVERLAP  TITLE   TASK\n" +
		"r2  Needs you           claude  enhanced  Ada     Ada                             Clean   clean\n" +
		"r5  Needs you           codex   standard  Bob     Bob                             Deploy  deploy\n"
	if got := stdout.String(); got != wantTable {
		t.Errorf("sessions --needs-you stdout = %q, want %q", got, wantTable)
	}
	wantNeeds := "\n" +
		"r2 permission req-1: Run rm -rf build\n" +
		named("  cloudfield answer r2 req-1 allow-1    # Allow once\n") +
		named("  cloudfield answer r2 req-1 reject-1    # Reject\n") +
		named("r5 waits on another member; cloudfield sessions r5 shows its state\n")
	if got := stderr.String(); got != wantNeeds {
		t.Errorf("sessions --needs-you stderr = %q, want %q", got, wantNeeds)
	}
}

func TestLatestReportCostsOneCallForARunThatNeverReported(t *testing.T) {
	server, client := net.Pipe()
	var calls []string
	go func() {
		defer server.Close() //nolint:errcheck
		br := bufio.NewReader(server)
		for {
			line, err := protocol.ReadLine(br)
			if err != nil {
				return
			}
			var req protocol.Request
			var params protocol.WorkspaceTimelineParams
			if json.Unmarshal(line, &req) != nil || json.Unmarshal(req.Params, &params) != nil {
				return
			}
			calls = append(calls, params.RunID)
			res := protocol.WorkspaceTimelineResult{More: true, OlderSeq: 10}
			if params.RunID == "r1" {
				res.Events = []protocol.Event{reportEvent(t, "r1", "failure", "old")}
			}
			resp := protocol.Response{JSONRPC: "2.0", ID: req.ID}
			resp.Result, _ = json.Marshal(res)
			out, _ := json.Marshal(resp)
			if _, err := server.Write(append(out, '\n')); err != nil {
				return
			}
		}
	}()
	c := protocol.NewClient(client)
	t.Cleanup(func() { _ = c.Close() })
	got, err := reportsOf(c, []protocol.Run{{ID: "r1", WorkspaceID: "ws1"}, {ID: "r2", WorkspaceID: "ws1"}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]runReport{"r1": {Outcome: "failure", Summary: "old"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reportsOf = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(calls, []string{"r1", "r2"}) {
		t.Fatalf("timeline calls = %v, want one per session", calls)
	}
}

func TestASubsessionOutcomeReadsAsItsParents(t *testing.T) {
	done := protocol.Run{ID: "lead", ParentRunID: "root", Status: "needs-attention", Activity: "finished", Review: "ready"}
	if got := displayStatus(done); got != "Finished: reported to its parent" {
		t.Errorf("a subsession's success = %q", got)
	}
	top := protocol.Run{ID: "top", Status: "needs-attention", Activity: "finished", Review: "ready"}
	if got := displayStatus(top); got != "Finished: review" {
		t.Errorf("a top-level success = %q", got)
	}
	if needsYou(protocol.Run{ID: "leaf", ParentRunID: "lead", Status: "needs-attention", Activity: "failed", OutcomeUnseen: true}) {
		t.Error("a subsession's failure needs someone")
	}
	for open, want := range map[int]string{1: "Waiting for 1 subsession", 2: "Waiting for 2 subsessions"} {
		top.OpenSubsessions = open
		if got := displayStatus(top); got != want {
			t.Errorf("a top-level success with %d open subsessions = %q, want %q", open, got, want)
		}
	}
}

func TestRenderRunsNamesTheLoginASessionIsOn(t *testing.T) {
	runs := []protocol.Run{
		{ID: "r1", Status: "running", Activity: "working", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", AccountLogin: "lgn-test1", AccountLoginName: "work", Title: "On work", Task: "one"},
		{ID: "r2", Status: "running", Activity: "working", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", AccountLogin: "lgn-test2", Title: "Removed", Task: "two"},
		{ID: "r3", Status: "running", Activity: "working", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Default", Task: "three"},
	}
	var buf bytes.Buffer
	if err := renderRuns(&buf, io.Discard, runs, func(id string) string { return id }, map[string]string{}, nil, false, false); err != nil {
		t.Fatal(err)
	}
	want := "ID  STATUS   SANDBOX  AGENT   MODE  MEMBER  ACCOUNT              PARENT  MAIL  OVERLAP  TITLE    TASK\n" +
		"r1  Working           claude        m1      m1, login work                              On work  one\n" +
		"r2  Working           claude        m1      m1, login lgn-test2                         Removed  two\n" +
		"r3  Working           claude        m1      m1                                          Default  three\n"
	if buf.String() != want {
		t.Errorf("renderRuns =\n%s\nwant\n%s", buf.String(), want)
	}
}

func TestRunViewCarriesTheLoginASessionIsOn(t *testing.T) {
	for _, tc := range []struct {
		run  protocol.Run
		json map[string]any
		line string
	}{
		{protocol.Run{ID: "r1", Status: "running", AccountMemberID: "m1", AccountLogin: "lgn-test1", AccountLoginName: "console", AccountLoginPerUse: true},
			map[string]any{"account_login": "lgn-test1", "account_login_name": "console", "account_login_per_use": true},
			"login      console (lgn-test1), billed per use\n"},
		{protocol.Run{ID: "r2", Status: "running", AccountMemberID: "m1", AccountLogin: "lgn-test2"},
			map[string]any{"account_login": "lgn-test2"},
			"login      lgn-test2\n"},
		{protocol.Run{ID: "r3", Status: "needs-attention", Reason: "turn interrupted", Warning: "Codex dismissed questions that could not be recorded for you to see: no space left on device"},
			map[string]any{"reason": "turn interrupted", "warning": "Codex dismissed questions that could not be recorded for you to see: no space left on device"},
			"warning    Codex dismissed questions that could not be recorded for you to see: no space left on device\n"},
	} {
		v := viewOf(tc.run, "demo", nil, nil)
		var buf bytes.Buffer
		if err := writeJSON(&buf, v); err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		for k, want := range tc.json {
			if got[k] != want {
				t.Errorf("sessions %s --json %s = %v, want %v", tc.run.ID, k, got[k], want)
			}
		}
		buf.Reset()
		if err := printRunView(&buf, v, ""); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), tc.line) {
			t.Errorf("sessions %s =\n%s\nwant the line %q", tc.run.ID, buf.String(), tc.line)
		}
	}
}

// An ended session's unpublished branches are in its view: each outcome in
// words with its branch and commit, then git's error of a failed one, why
// the server keeps a checkout, the command that publishes them again, and
// the two ways on from a kept checkout; --json carries them as run.get
// does.
func TestRunViewShowsUnpublishedBranches(t *testing.T) {
	failed := protocol.PublishRefusal{Branch: "cloudfield/run-fix-1", Outcome: "commit-failed", Error: "error: pre-commit hook failed\nlint: 2 problems", Note: "server words", Retry: true, Kept: true}
	refused := protocol.PublishRefusal{Branch: "cloudfield/run-fix-1-docs", Outcome: "refused", Head: "5f3e2a1c9b", Size: 20000, Whole: true, Bound: 10240,
		Command: "sudo git -C /r config receive.maxInputSize 20000", Note: "server words", Retry: true, Kept: true}
	kept := protocol.PublishRefusal{Branch: "cloudfield/run-fix-1-api", Outcome: "checkout-kept", Error: `it holds work a commit cannot carry: a stash ("WIP on main")`,
		Note: "server words", RetryReason: "publishing again does not change that", Kept: true}
	v := viewOf(protocol.Run{ID: "r1", Status: "abandoned", PublishRefusals: []protocol.PublishRefusal{failed, refused, kept}}, "demo", nil, nil)
	var buf bytes.Buffer
	if err := writeJSON(&buf, v); err != nil {
		t.Fatal(err)
	}
	var got struct {
		PublishRefusals []protocol.PublishRefusal `json:"publish_refusals"`
	}
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil || !reflect.DeepEqual(got.PublishRefusals, []protocol.PublishRefusal{failed, refused, kept}) {
		t.Fatalf("sessions r1 --json publish_refusals = %+v, %v", got.PublishRefusals, err)
	}
	buf.Reset()
	if err := printRunView(&buf, v, ""); err != nil {
		t.Fatal(err)
	}
	twoWays := named("work in the kept checkout: cloudfield resume r1\ndelete it and the work only it holds: cloudfield discard r1\n")
	for _, want := range []string{
		"unpublished  cloudfield/run-fix-1: the final commit failed\n",
		"unpublished  cloudfield/run-fix-1-docs: refused: over the workspace's size bound, commit 5f3e2a1c9b\n",
		"unpublished  cloudfield/run-fix-1-api: the server keeps its checkout\n",
		"git's error for cloudfield/run-fix-1:\n  error: pre-commit hook failed\n  lint: 2 problems\n" +
			"why the server keeps the checkout of cloudfield/run-fix-1-api:\n  it holds work a commit cannot carry: a stash (\"WIP on main\")\n" +
			"cloudfield/run-fix-1-api is not tried again: publishing again does not change that\n" +
			named("publish again now: cloudfield republish r1\n") + twoWays,
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("sessions r1 =\n%s\nwant %q", buf.String(), want)
		}
	}

	buf.Reset()
	v.PublishRefusals = []protocol.PublishRefusal{kept}
	if err := printRunView(&buf, v, ""); err != nil || strings.Contains(buf.String(), "republish") || !strings.HasSuffix(buf.String(), twoWays) {
		t.Fatalf("sessions r1 with only a kept checkout =\n%s\n%v; want no command that would not try it, and the two ways on", buf.String(), err)
	}

	buf.Reset()
	kept.Kept = false
	v.PublishRefusals = []protocol.PublishRefusal{kept}
	if err := printRunView(&buf, v, ""); err != nil || strings.Contains(buf.String(), "discard") {
		t.Fatalf("sessions r1 whose checkout is not kept =\n%s\n%v; want no discard", buf.String(), err)
	}
}

// A session whose end still saves its work says so in its view and in the
// list, in place of the sleep its sandbox was in.
func TestASessionThatIsEndingSaysSo(t *testing.T) {
	asleep := "2026-12-08T09:00:00Z"
	r := protocol.Run{ID: "r1", Status: "abandoned", AsleepSince: &asleep, AsleepSaved: true, Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Old", Task: "task",
		Sandbox: &protocol.RunSandbox{State: protocol.SandboxEnding, Step: protocol.SandboxStepWaitToSave}}
	var buf bytes.Buffer
	if err := printRunView(&buf, viewOf(r, "demo", nil, nil), ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "sandbox    ending: Waiting to save earlier work\n") || strings.Contains(buf.String(), "asleep") {
		t.Errorf("sessions r1 =\n%s\nwant the end's step and no sleep", buf.String())
	}
	buf.Reset()
	if err := renderRuns(&buf, io.Discard, []protocol.Run{r}, func(id string) string { return id }, nil, nil, false, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "r1  Closed  ending   claude") {
		t.Errorf("sessions =\n%s\nwant r1 Closed with its sandbox ending", buf.String())
	}

	buf.Reset()
	r.Sandbox = &protocol.RunSandbox{State: protocol.SandboxEnding, Step: protocol.SandboxStepRemove, Error: "device or resource busy", RetryAt: "2026-12-08T10:00:00Z"}
	if err := printRunView(&buf, viewOf(r, "demo", nil, nil), ""); err != nil {
		t.Fatal(err)
	}
	if want := "sandbox      ending: Removing the sandbox\nend failed   device or resource busy\ntries again  from 2026-12-08T10:00:00Z\n"; !strings.Contains(buf.String(), want) {
		t.Errorf("sessions r1 while its end waits =\n%s\nwant %q", buf.String(), want)
	}
}

// A sleeping session's view names what wakes it: opening its terminal does,
// before anything is typed.
func TestASleepingSessionNamesWhatWakesIt(t *testing.T) {
	asleep := "2026-12-08T09:00:00Z"
	r := protocol.Run{ID: "r1", Status: "needs-attention", AsleepSince: &asleep, Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Old", Task: "task"}
	var buf bytes.Buffer
	if err := printRunView(&buf, viewOf(r, "demo", nil, nil), ""); err != nil {
		t.Fatal(err)
	}
	if want := named("its container is stopped until a message, opening its terminal (the dashboard's Terminal view, or cloudfield attach without --read-only), cloudfield ssh or cloudfield resume wakes it\n"); !strings.Contains(buf.String(), want) {
		t.Errorf("sessions r1 asleep =\n%s\nwant %q", buf.String(), want)
	}
}

// An open session whose sandbox is being released says so in its view and
// in the list, in place of the sleep its sandbox was in, and a failed try
// is a release's.
func TestASessionBeingReleasedSaysSo(t *testing.T) {
	asleep := "2026-12-08T09:00:00Z"
	r := protocol.Run{ID: "r1", Status: "needs-attention", AsleepSince: &asleep, AsleepSaved: true, Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "Old", Task: "task",
		Sandbox: &protocol.RunSandbox{State: protocol.SandboxReleasing, Step: protocol.SandboxStepSave}}
	var buf bytes.Buffer
	if err := printRunView(&buf, viewOf(r, "demo", nil, nil), ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "sandbox    releasing: Saving work\n") || strings.Contains(buf.String(), "asleep") {
		t.Errorf("sessions r1 =\n%s\nwant the release's step and no sleep", buf.String())
	}
	buf.Reset()
	if err := renderRuns(&buf, io.Discard, []protocol.Run{r}, func(id string) string { return id }, nil, nil, false, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "r1  Waiting  releasing  claude") {
		t.Errorf("sessions =\n%s\nwant r1 with its sandbox releasing", buf.String())
	}

	buf.Reset()
	r.Sandbox.Error, r.Sandbox.RetryAt = "device or resource busy", "2026-12-08T10:00:00Z"
	if err := printRunView(&buf, viewOf(r, "demo", nil, nil), ""); err != nil {
		t.Fatal(err)
	}
	if want := "sandbox         releasing: Saving work\nrelease failed  device or resource busy\ntries again     from 2026-12-08T10:00:00Z\n"; !strings.Contains(buf.String(), want) || strings.Contains(buf.String(), "start failed") {
		t.Errorf("sessions r1 while its release waits =\n%s\nwant %q and no start failure", buf.String(), want)
	}
}

// SANDBOX holds each session's sandbox state from the server's sandbox
// block, in place of a mark on its status; an older server sends no block,
// so the cell is empty, or asleep for a session it says sleeps.
func TestRenderRunsShowsEachSessionsSandbox(t *testing.T) {
	asleep := "2026-12-08T09:00:00Z"
	row := func(id, status, state string) protocol.Run {
		r := protocol.Run{ID: id, Status: status, Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "T", Task: "t"}
		if state != "" {
			r.Sandbox = &protocol.RunSandbox{State: state}
		}
		return r
	}
	slept := row("r2", "needs-attention", protocol.SandboxAsleep)
	slept.AsleepSince = &asleep
	starting := row("r3", "running", protocol.SandboxStarting)
	starting.Sandbox.Step = protocol.SandboxStepSetup
	ending := row("r4", "abandoned", protocol.SandboxEnding)
	ending.Sandbox.Step = protocol.SandboxStepSave
	older := row("r7", "needs-attention", "")
	older.AsleepSince = &asleep
	runs := []protocol.Run{row("r1", "running", protocol.SandboxAwake), slept, starting, ending, row("r5", "merged", protocol.SandboxNone), row("r6", "running", ""), older}
	var buf bytes.Buffer
	if err := renderRuns(&buf, io.Discard, runs, func(id string) string { return id }, nil, nil, false, false); err != nil {
		t.Fatal(err)
	}
	want := "ID  STATUS   SANDBOX   AGENT   MODE  MEMBER  ACCOUNT  PARENT  MAIL  OVERLAP  TITLE  TASK\n" +
		"r1  Running  awake     claude        m1      m1                              T      t\n" +
		"r2  Waiting  asleep    claude        m1      m1                              T      t\n" +
		"r3  Running  starting  claude        m1      m1                              T      t\n" +
		"r4  Closed   ending    claude        m1      m1                              T      t\n" +
		"r5  Merged   none      claude        m1      m1                              T      t\n" +
		"r6  Running            claude        m1      m1                              T      t\n" +
		"r7  Waiting  asleep    claude        m1      m1                              T      t\n"
	if buf.String() != want {
		t.Errorf("sessions =\n%s\nwant\n%s", buf.String(), want)
	}
}

// A session's view names its sandbox: the step a start is at, since when
// it has none with the command that starts a new one, and why the last
// start failed.
func TestRunViewShowsTheSandbox(t *testing.T) {
	released := "2026-12-08T09:00:00Z"
	for _, tc := range []struct {
		sandbox protocol.RunSandbox
		want    string
	}{
		{protocol.RunSandbox{State: protocol.SandboxAwake}, "\nsandbox    awake\n"},
		{protocol.RunSandbox{State: protocol.SandboxStarting, Step: protocol.SandboxStepCheckout}, "\nsandbox    starting: Checking out the branch\n"},
		{protocol.RunSandbox{State: protocol.SandboxNone, ReleasedAt: &released}, named("\nsandbox    none since 2026-12-08T09:00:00Z; cloudfield resume r1 starts a new one\n")},
		{protocol.RunSandbox{State: protocol.SandboxNone, ReleasedAt: &released, Error: "no space left on device"},
			named("\nsandbox       none since 2026-12-08T09:00:00Z; cloudfield resume r1 starts a new one\nstart failed  no space left on device\n")},
	} {
		var buf bytes.Buffer
		sandbox := tc.sandbox
		if err := printRunView(&buf, viewOf(protocol.Run{ID: "r1", Status: "running", Sandbox: &sandbox}, "demo", nil, nil), ""); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), tc.want) {
			t.Errorf("sessions r1 with sandbox %+v =\n%s\nwant %q", tc.sandbox, buf.String(), tc.want)
		}
	}
}

// A measured sandbox shows its size in SANDBOX, and its view gives the
// size against the limit, the parts and that writes fail at its bound.
func TestASessionShowsItsSandboxSize(t *testing.T) {
	at := "2026-12-08T09:30:00Z"
	measured := func(bytes, limit, allowance, bound int64) *protocol.RunSandbox {
		return &protocol.RunSandbox{State: protocol.SandboxAwake, Disk: &protocol.RunDisk{Bytes: bytes, LimitBytes: limit, AllowanceBytes: allowance, BoundBytes: bound,
			Parts: protocol.RunDiskParts{Data: bytes - 1<<30, Checkouts: 1 << 30}, MeasuredAt: at}}
	}
	r := protocol.Run{ID: "r1", Status: "running", Harness: "claude", MemberID: "m1", AccountMemberID: "m1", Title: "T", Task: "t", Sandbox: measured(25<<29, 32<<30, 0, 32<<30)}
	var buf bytes.Buffer
	if err := renderRuns(&buf, io.Discard, []protocol.Run{r}, func(id string) string { return id }, nil, nil, false, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "r1  Running  awake 12.5 GB  claude") {
		t.Errorf("sessions =\n%s\nwant r1's sandbox with its size", buf.String())
	}
	for _, tc := range []struct {
		sandbox *protocol.RunSandbox
		want    string
	}{
		{measured(25<<29, 32<<30, 0, 32<<30), "\ndisk       12.5 GB of a 32.0 GB limit (data disk with /tmp 11.5 GB, checkouts 1.0 GB) at " + at + "\n"},
		{measured(25<<29, 0, 0, 0), "\ndisk       12.5 GB, no limit (data disk with /tmp 11.5 GB, checkouts 1.0 GB) at " + at + "\n"},
		{measured(40<<30, 32<<30, 40<<30, 40<<30+64<<20), "\ndisk       40.0 GB of a 32.0 GB limit; it started over it, at 40.0 GB, which it may keep, and writes fail once it grows ("},
		{measured(32<<30, 32<<30, 0, 32<<30), "\ndisk       32.0 GB of a 32.0 GB limit; at its limit, so writes in it fail until files are deleted ("},
		// A container's writes do not fail at its limit, so it has no bound.
		{measured(33<<30, 32<<30, 0, 0), "\ndisk       33.0 GB of a 32.0 GB limit ("},
		{&protocol.RunSandbox{State: protocol.SandboxAwake, Disk: &protocol.RunDisk{Bytes: 1 << 30, MeasuredAt: at}}, "\ndisk       1.0 GB, no limit at " + at + "\n"},
	} {
		buf.Reset()
		r.Sandbox = tc.sandbox
		if err := printRunView(&buf, viewOf(r, "demo", nil, nil), ""); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), tc.want) || strings.Contains(buf.String(), "start failed") {
			t.Errorf("sessions r1 with sandbox %+v =\n%s\nwant %q and no start failure", tc.sandbox, buf.String(), tc.want)
		}
	}
}
