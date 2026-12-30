package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A server whose sessions share thousands of changed files and carry long
// tasks, as a busy one does, must still print a table a terminal can show:
// no column grows with the files or the task text. The answers are the
// ones a server from before bounded lists gives, which this CLI may meet.
func TestSessionsTableStaysReadableWhenOverlapsAndTasksAreLarge(t *testing.T) {
	const sessions, peers = 40, 20
	task := strings.Repeat("Port the billing export to the new ledger tables and keep the nightly job green.\n", 60)
	files := make([]string, 500)
	for i := range files {
		files[i] = fmt.Sprintf("internal/billing/ledger/export_%05d.go", i)
	}
	var runs []protocol.Run
	var overlaps []protocol.Overlap
	for i := range sessions {
		id := fmt.Sprintf("run-%02d", i)
		runs = append(runs, protocol.Run{ID: id, Status: "running", Activity: "working", Harness: "claude", Mode: "tui", MemberID: "m1", AccountMemberID: "m1", Task: task})
		o := protocol.Overlap{RunID: id}
		for p := range peers {
			o.With = append(o.With, protocol.OverlapPeer{RunID: fmt.Sprintf("run-%02d", (i+p+1)%sessions), MemberID: "m1", Files: files})
		}
		overlaps = append(overlaps, o)
	}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunList:       {result: protocol.RunListResult{Runs: runs}},
		protocol.MethodAttentionList: {result: protocol.AttentionListResult{}},
		protocol.MethodMemberList:    {result: protocol.MemberListResult{Members: []protocol.Member{{ID: "m1", DisplayName: "Ada"}}}},
		protocol.MethodRunOverlaps:   {result: protocol.RunOverlapsResult{Overlaps: overlaps}},
	})
	var stdout bytes.Buffer
	if err := listRuns(c, &stdout, io.Discard, false, false, false, false); err != nil {
		t.Fatal(err)
	}
	const widest = 400
	lines := strings.Split(strings.TrimRight(stdout.String(), "\n"), "\n")
	if len(lines) != sessions+1 {
		t.Fatalf("sessions printed %d lines, want a header and %d sessions", len(lines), sessions)
	}
	for _, line := range lines {
		if len(line) > widest {
			t.Fatalf("sessions printed a %d-character line, want at most %d: %.200s...", len(line), widest, line)
		}
	}
	if row := lines[1]; !strings.Contains(row, "export_00000.go") || !strings.Contains(row, "Port the billing export") {
		t.Errorf("sessions row = %q, want the first shared file and the start of the task", row)
	}
}

// The list is one page of finished sessions: the table says on stderr how
// many it left out, and --all walks every later page of each workspace.
func TestSessionsListsOnePageOfFinishedSessionsUnlessAll(t *testing.T) {
	row := func(id, status string) protocol.Run {
		return protocol.Run{ID: id, WorkspaceID: "ws1", Status: status, Harness: "claude", Mode: "tui", MemberID: "m1", AccountMemberID: "m1", Title: id}
	}
	history := func(next string) []protocol.RunHistory {
		return []protocol.RunHistory{{WorkspaceID: "ws1", Finished: 3, NextBefore: next}}
	}
	var asked []protocol.RunListParams
	list := &fakeReply{byParams: func(raw json.RawMessage) any {
		var p protocol.RunListParams
		_ = json.Unmarshal(raw, &p)
		asked = append(asked, p)
		switch p.Before {
		case "":
			return protocol.RunListResult{Runs: []protocol.Run{row("open", "running"), row("new", "merged")}, History: history("9.new")}
		case "9.new":
			return protocol.RunListResult{Runs: []protocol.Run{row("older", "merged")}, History: history("5.older")}
		}
		return protocol.RunListResult{Runs: []protocol.Run{row("oldest", "abandoned")}, History: history("")}
	}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunList:       list,
		protocol.MethodAttentionList: {result: protocol.AttentionListResult{}},
		protocol.MethodMemberList:    {result: protocol.MemberListResult{}},
		protocol.MethodRunOverlaps:   {result: protocol.RunOverlapsResult{}},
	})
	ids := func(table string) []string {
		var got []string
		for _, line := range strings.Split(strings.TrimSpace(table), "\n")[1:] {
			got = append(got, strings.Fields(line)[0])
		}
		return got
	}

	var stdout, stderr bytes.Buffer
	if err := listRuns(c, &stdout, &stderr, false, false, false, false); err != nil {
		t.Fatal(err)
	}
	if got := ids(stdout.String()); strings.Join(got, " ") != "open new" || len(asked) != 1 {
		t.Errorf("sessions listed %v in %d reads, want the first page alone", got, len(asked))
	}
	if want := "\n2 older finished sessions are not listed: add --all\n"; stderr.String() != want {
		t.Errorf("sessions stderr = %q, want %q", stderr.String(), want)
	}

	stdout.Reset()
	stderr.Reset()
	asked = nil
	if err := listRuns(c, &stdout, &stderr, false, false, true, false); err != nil {
		t.Fatal(err)
	}
	if got := ids(stdout.String()); strings.Join(got, " ") != "open new older oldest" || stderr.Len() != 0 {
		t.Errorf("sessions --all listed %v and said %q, want every page and no note", got, stderr.String())
	}
	if len(asked) != 3 || asked[1].WorkspaceID != "ws1" || asked[1].Before != "9.new" || asked[2].Before != "5.older" {
		t.Errorf("sessions --all asked %+v, want each next page of the workspace", asked)
	}
}

func TestSessionsJSONUsesListedReports(t *testing.T) {
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunList: {byParams: func(raw json.RawMessage) any {
			var p protocol.RunListParams
			if err := json.Unmarshal(raw, &p); err != nil || !p.IncludeReports {
				t.Errorf("list: %s", raw)
			}
			return protocol.RunListResult{Runs: []protocol.Run{{ID: "a", LatestReport: &protocol.RunReportSummary{Outcome: "success", Summary: "done"}}, {ID: "b", LatestReport: &protocol.RunReportSummary{}}}}
		}},
		protocol.MethodAttentionList: {result: protocol.AttentionListResult{}},
		protocol.MethodWorkspaceList: {result: protocol.WorkspaceListResult{}},
	})
	var out bytes.Buffer
	if err := listRuns(c, &out, io.Discard, false, false, false, true); err != nil {
		t.Fatal(err)
	}
	var rows []runView
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 2 || rows[0].Report == nil || rows[0].Report.Summary != "done" || rows[1].Report != nil {
		t.Fatal(out.String())
	}
}
