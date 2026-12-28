package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestCloseSessionCompletedWithoutMerging(t *testing.T) {
	check := protocol.RunCloseCheckResult{Runs: []protocol.RunCloseCheck{{RunID: "run-1", Warnings: []protocol.CloseWarning{
		{Kind: protocol.CloseWarningPullRequest, Detail: "PR #12 is open"},
	}}}}
	review := &fakeReply{result: protocol.RunResult{Run: protocol.Run{ID: "run-1", Status: "completed"}}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunCloseCheck: {result: check}, protocol.MethodRunReview: review})
	var out, errOut bytes.Buffer
	if err := closeSession(c, "run-1", "completed", false, true, strings.NewReader(""), &out, &errOut); err != nil || !strings.Contains(string(review.params()), `"action":"complete"`) || !strings.Contains(out.String(), "completed") || strings.Contains(errOut.String(), "Close anyway?") {
		t.Fatalf("complete: %v, %q, %q", err, out.String(), errOut.String())
	}
}

func TestCloseSessionWarns(t *testing.T) {
	warned := protocol.RunCloseCheckResult{Runs: []protocol.RunCloseCheck{{RunID: "run-1", Warnings: []protocol.CloseWarning{
		{Kind: protocol.CloseWarningPullRequest, Detail: "Pull request acme/api#7 was open, not merged", URL: "https://github.com/acme/api/pull/7"}}}}}
	for _, tc := range []struct {
		name               string
		force, interactive bool
		answer             string
		closed             bool
		wantErr            string
	}{
		{name: "no terminal", closed: true},
		{name: "force", force: true, interactive: true, closed: true},
		{name: "declined", interactive: true, answer: "n\n", wantErr: named("cloudfield close: run-1 was not closed")},
		{name: "confirmed", interactive: true, answer: "y\n", closed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := &fakeReply{result: warned}
			closeReply := &fakeReply{result: protocol.RunResult{Run: protocol.Run{ID: "run-1", Status: "merged"}}}
			c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunCloseCheck: check, protocol.MethodRunClose: closeReply})
			var out, errOut bytes.Buffer
			err := closeSession(c, "run-1", "merged", tc.force, tc.interactive, strings.NewReader(tc.answer), &out, &errOut)
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || err.Error() != tc.wantErr) {
				t.Fatalf("closeSession = %v, want %q", err, tc.wantErr)
			}
			if !strings.Contains(errOut.String(), "pull_request: Pull request acme/api#7 was open, not merged\n    https://github.com/acme/api/pull/7\n") {
				t.Errorf("stderr = %q, want the warning and its link", errOut.String())
			}
			if !strings.Contains(string(check.params()), `"outcome":"merged"`) {
				t.Errorf("run.close_check params = %s, want the outcome", check.params())
			}
			if closed := closeReply.params() != nil; closed != tc.closed {
				t.Errorf("run.close called = %v, want %v", closed, tc.closed)
			}
			if tc.closed && out.String() != "session run-1 merged\n" {
				t.Errorf("stdout = %q, want only the result", out.String())
			}
		})
	}
}

// A check that fails asks on a terminal before closing, except on a
// server older than the CLI, which has no check.
func TestCloseSessionCheckFails(t *testing.T) {
	check := &fakeReply{err: &protocol.Error{Code: protocol.CodeInternal, Message: "store: database is locked"}}
	closeReply := &fakeReply{result: protocol.RunResult{Run: protocol.Run{ID: "run-1", Status: "abandoned"}}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunCloseCheck: check, protocol.MethodRunClose: closeReply})
	var out, errOut bytes.Buffer
	if err := closeSession(c, "run-1", "abandoned", false, true, strings.NewReader("n\n"), &out, &errOut); err == nil || err.Error() != named("cloudfield close: run-1 was not closed") {
		t.Fatalf("closeSession = %v, want it to ask and stop", err)
	}
	if !strings.Contains(errOut.String(), "store: database is locked") || closeReply.params() != nil {
		t.Fatalf("stderr %q, closed %v", errOut.String(), closeReply.params() != nil)
	}
}

// A server that cannot run the check, such as one older than the CLI,
// still closes, saying why nothing was checked.
func TestCloseSessionWithoutCheck(t *testing.T) {
	closeReply := &fakeReply{result: protocol.RunResult{Run: protocol.Run{ID: "run-1", Status: "abandoned"}}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunClose: closeReply})
	var out, errOut bytes.Buffer
	if err := closeSession(c, "run-1", "abandoned", false, true, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut.String(), "Could not check what closing run-1 affects: ") || !strings.Contains(errOut.String(), "the server is older than this CLI") || closeReply.params() == nil {
		t.Fatalf("stderr %q, closed %v", errOut.String(), closeReply.params() != nil)
	}
}

// A close or a kill answered while the end still saves the session's work
// says so, not the open status the session has until the end is done.
func TestCloseAndKillSayAnEndGoesOnOnTheServer(t *testing.T) {
	ending := protocol.Run{ID: "run-1", Status: "running", Sandbox: &protocol.RunSandbox{State: protocol.SandboxEnding, Step: protocol.SandboxStepSave}}
	want := named("session run-1 ending: Saving work; the server finishes it, and cloudfield sessions run-1 shows the outcome\n")
	noWarnings := protocol.RunCloseCheckResult{Runs: []protocol.RunCloseCheck{{RunID: "run-1"}}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunCloseCheck: {result: noWarnings},
		protocol.MethodRunClose:      {result: protocol.RunResult{Run: ending}},
		protocol.MethodRunKill:       {result: struct{}{}},
		protocol.MethodRunGet:        {result: protocol.RunResult{Run: ending}},
	})
	var out, errOut bytes.Buffer
	if err := closeSession(c, "run-1", "abandoned", false, false, strings.NewReader(""), &out, &errOut); err != nil || out.String() != want {
		t.Fatalf("close printed %q, %v; want %q", out.String(), err, want)
	}
	out.Reset()
	if err := killSession(c, &out, "run-1"); err != nil || out.String() != want {
		t.Fatalf("kill printed %q, %v; want %q", out.String(), err, want)
	}

	ended := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunKill: {result: struct{}{}},
		protocol.MethodRunGet:  {result: protocol.RunResult{Run: protocol.Run{ID: "run-1", Status: "abandoned", Sandbox: &protocol.RunSandbox{State: protocol.SandboxNone}}}},
	})
	out.Reset()
	if err := killSession(ended, &out, "run-1"); err != nil || out.String() != "session run-1 abandoned\n" {
		t.Fatalf("kill of a session whose end is done printed %q, %v", out.String(), err)
	}
}

// A close or a kill whose end could not publish the session's work says so
// at once: the branch, git's error or why the checkout is kept, and the
// two ways on from it.
func TestCloseAndKillSayWhatWasNotPublished(t *testing.T) {
	kept := protocol.PublishRefusal{Branch: "cloudfield/run-1", Outcome: "checkout-kept", Error: `it holds work a commit cannot carry: a stash ("WIP on main")`, Kept: true}
	ended := protocol.Run{ID: "run-1", Status: "merged", Sandbox: &protocol.RunSandbox{State: protocol.SandboxNone}, PublishRefusals: []protocol.PublishRefusal{kept}}
	c := fakeControlMethods(t, map[string]*fakeReply{
		protocol.MethodRunCloseCheck: {result: protocol.RunCloseCheckResult{Runs: []protocol.RunCloseCheck{{RunID: "run-1"}}}},
		protocol.MethodRunClose:      {result: protocol.RunResult{Run: ended}},
		protocol.MethodRunKill:       {result: struct{}{}},
		protocol.MethodRunGet:        {result: protocol.RunResult{Run: ended}},
	})
	want := "session run-1 merged\n" +
		"session run-1: cloudfield/run-1 is not published: the server keeps its checkout\n" +
		"why the server keeps the checkout of cloudfield/run-1:\n  it holds work a commit cannot carry: a stash (\"WIP on main\")\n" +
		named("work in the kept checkout: cloudfield resume run-1\ndelete it and the work only it holds: cloudfield discard run-1\n")
	var out, errOut bytes.Buffer
	if err := closeSession(c, "run-1", "merged", false, false, strings.NewReader(""), &out, &errOut); err != nil || out.String() != want {
		t.Fatalf("close printed %q, %v; want %q", out.String(), err, want)
	}
	out.Reset()
	if err := killSession(c, &out, "run-1"); err != nil || out.String() != want {
		t.Fatalf("kill printed %q, %v; want %q", out.String(), err, want)
	}
}

// close --all-finished asks once for the clean sessions, lists the warned
// ones it leaves out, and reports each session the server did not close.
func TestCloseAllFinished(t *testing.T) {
	check := protocol.RunReviewFinishedResult{Others: 3, Runs: []protocol.RunReviewFinished{
		{RunID: "run-1", Title: "Fix login", StatusSeq: 4, Warnings: []protocol.CloseWarning{}},
		{RunID: "run-2", StatusSeq: 5, Warnings: []protocol.CloseWarning{}},
		{RunID: "run-3", Title: "Docs", StatusSeq: 6, Warnings: []protocol.CloseWarning{{Kind: protocol.CloseWarningMessages, Count: 1, Detail: "1 message from run-9 is unread"}},
			Acknowledge: []string{"messages#1"}},
	}}
	for _, tc := range []struct {
		name               string
		force, interactive bool
		answer             string
		wantClose          string
		wantErr            string
	}{
		{name: "declined", interactive: true, answer: "n\n", wantErr: named("cloudfield close: nothing was closed")},
		{name: "confirmed", interactive: true, answer: "y\n", wantClose: `{"close":[{"run_id":"run-1","status_seq":4},{"run_id":"run-2","status_seq":5}]}`,
			wantErr: named("cloudfield close: 1 session was not closed")},
		{name: "unattended", wantClose: `{"close":[{"run_id":"run-1","status_seq":4},{"run_id":"run-2","status_seq":5}]}`,
			wantErr: named("cloudfield close: 1 session with a close warning was left out; --force includes them")},
		{name: "force", force: true, interactive: true,
			wantClose: `{"close":[{"run_id":"run-1","status_seq":4},{"run_id":"run-2","status_seq":5},{"run_id":"run-3","status_seq":6,"acknowledge":["messages#1"]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var closed json.RawMessage
			reply := &fakeReply{byParams: func(raw json.RawMessage) any {
				var p protocol.RunReviewFinishedParams
				_ = json.Unmarshal(raw, &p)
				if len(p.Close) == 0 {
					return check
				}
				closed = raw
				res := protocol.RunReviewFinishedResult{}
				for _, id := range p.Close {
					row := protocol.RunReviewFinished{RunID: id.RunID, Closed: true}
					if id.RunID == "run-1" {
						row.Ending = true
					}
					if id.RunID == "run-2" && tc.name == "confirmed" {
						row = protocol.RunReviewFinished{RunID: id.RunID, Error: &protocol.Error{Code: protocol.CodeInvalidState, Message: "session run-2 is no longer in Finished: review; it is running"}}
					}
					res.Runs = append(res.Runs, row)
				}
				return res
			}}
			c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunReviewFinished: reply})
			var out, errOut bytes.Buffer
			err := closeAllFinished(c, tc.force, tc.interactive, strings.NewReader(tc.answer), &out, &errOut)
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || err.Error() != tc.wantErr) {
				t.Fatalf("closeAllFinished = %v, want %q", err, tc.wantErr)
			}
			if string(closed) != tc.wantClose {
				t.Fatalf("close params = %s, want %s", closed, tc.wantClose)
			}
			wantAsked := "3 sessions of other members are not included.\nMark 2 sessions complete? 1 with a close warning is left out:\n  run-3 (Docs)  messages: 1 message from run-9 is unread\nClose 2? [y/N]: "
			if tc.name == "unattended" {
				wantAsked = strings.TrimSuffix(wantAsked, "Close 2? [y/N]: ")
			}
			if tc.force {
				wantAsked = "3 sessions of other members are not included.\nMark 3 sessions complete? 1 with a close warning is included:\n  run-3 (Docs)  messages: 1 message from run-9 is unread\n"
			}
			if errOut.String() != wantAsked {
				t.Errorf("stderr = %q, want %q", errOut.String(), wantAsked)
			}
			wantOut := map[string]string{
				"declined":   "",
				"confirmed":  "Marked 1 complete. 1 is still closing. 1 was not closed:\n  run-2  session run-2 is no longer in Finished: review; it is running\n",
				"unattended": "Marked 2 complete. 1 is still closing.\n",
				"force":      "Marked 3 complete. 1 is still closing.\n",
			}[tc.name]
			if out.String() != wantOut {
				t.Errorf("stdout = %q, want %q", out.String(), wantOut)
			}
		})
	}
}

// close --all-finished takes no session id: it gets past parsing to the
// server, which here is not linked.
func TestCloseAllFinishedParses(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLOUDFIELD_CONFIG_DIR", dir)
	t.Setenv("CLOUDFIELD_CONFIG_DIR", dir)
	for _, args := range [][]string{{"--all-finished"}, {"--all-finished", "--force"}, {"--force", "--all-finished"}} {
		if err := runClose(args); !errors.Is(err, cli.ErrNotLinked) {
			t.Errorf("close %v = %v, want it to reach the server", args, err)
		}
	}
	for _, args := range [][]string{{"--all-finished", "run-1"}, {"--all-finished", ""}, {"", "--all-finished"}, {"--all-finished", "", ""}} {
		if err := runClose(args); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Errorf("close %q = %v, want the usage", args, err)
		}
	}
}

// When a later call of close --all-finished fails, what earlier calls
// closed is reported, then the sessions whose close is not known and those
// not tried, with the error.
func TestCloseAllFinishedReportsAFailedCall(t *testing.T) {
	check := protocol.RunReviewFinishedResult{}
	for i := range 450 {
		check.Runs = append(check.Runs, protocol.RunReviewFinished{RunID: fmt.Sprintf("run-%d", i), Warnings: []protocol.CloseWarning{}})
	}
	reply := &fakeReply{byParams: func(raw json.RawMessage) any {
		var p protocol.RunReviewFinishedParams
		_ = json.Unmarshal(raw, &p)
		if len(p.Close) == 0 {
			return check
		}
		if p.Close[0].RunID != "run-0" {
			return &protocol.Error{Code: protocol.CodeInternal, Message: "gateway timeout"}
		}
		res := protocol.RunReviewFinishedResult{}
		for _, c := range p.Close {
			res.Runs = append(res.Runs, protocol.RunReviewFinished{RunID: c.RunID, Closed: true})
		}
		return res
	}}
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodRunReviewFinished: reply})
	var out, errOut bytes.Buffer
	err := closeAllFinished(c, false, false, strings.NewReader(""), &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "closing stopped") || !strings.Contains(err.Error(), "gateway timeout") {
		t.Fatalf("closeAllFinished = %v, want the failed call's error", err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 252 || lines[0] != "Marked 200 complete before closing stopped. Whether these closed is not known:" ||
		lines[1] != "  run-200" || lines[201] != "Not tried:" || lines[202] != "  run-400" {
		t.Fatalf("stdout = %d lines, starting %q", len(lines), lines[:3])
	}
}
