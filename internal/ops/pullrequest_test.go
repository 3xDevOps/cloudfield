package ops

import (
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestQueueEntryTitlesAreUntrusted: the queue action returns each entry's
// title only under untrusted, clipped, and the rest outside it.
func TestQueueEntryTitlesAreUntrusted(t *testing.T) {
	f := newFake(t)
	long := "Fix login " + strings.Repeat("t", maxText+50)
	f.answers[protocol.MethodPRQueue] = returns(protocol.PRQueueResult{Repository: "acme/app", Number: 7, Queued: true, EntriesTotal: 1,
		Entries: []protocol.PRQueueEntry{{Position: 1, Number: 7, State: "QUEUED", Title: long}}, ReadAs: "octocat", Account: "you"})
	cs := accessSession(t, f.call)
	_, out := run(t, cs, "aether_pull_request", map[string]any{"action": "queue", "repository": "acme/app", "number": 7})
	if got := called(f, protocol.MethodPRQueue); len(got) != 1 || got[0].params != `{"repository":"acme/app","number":7}` {
		t.Fatalf("queue called %+v", got)
	}
	untrusted, entries := jsonOf(t, out["untrusted"]), jsonOf(t, out["entries"])
	if !strings.Contains(untrusted, "Fix login") || strings.Contains(untrusted, long) || strings.Contains(entries, "Fix login") || !strings.Contains(entries, `"position":1`) {
		t.Fatalf("queue = %v; want titles only under untrusted, clipped", out)
	}
}

// TestQueueSummarySaysWhenMergeabilityIsPending: while GitHub computes
// whether the pull request can merge, the summary says so.
func TestQueueSummarySaysWhenMergeabilityIsPending(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodPRQueue] = returns(protocol.PRQueueResult{Repository: "acme/app", Number: 7, Computing: true, ReadAs: "octocat", Account: "you"})
	text, _ := run(t, accessSession(t, f.call), "aether_pull_request", map[string]any{"action": "queue", "repository": "acme/app", "number": 7})
	if summary := strings.SplitN(text, "\n", 2)[0]; !strings.Contains(summary, "GitHub is still working out whether it can merge") {
		t.Fatalf("summary = %q; want GitHub is still working out whether it can merge", summary)
	}
}

// TestCheckLogPutsOutsideTextUnderUntrusted: the check_log action calls
// pr.check_log with the check run id and tail, and returns the output,
// annotations, log tail and the check's name and app under untrusted,
// clipped.
func TestCheckLogPutsOutsideTextUnderUntrusted(t *testing.T) {
	f := newFake(t)
	name := "lint job " + strings.Repeat("n", maxReport+50)
	f.answers[protocol.MethodPRCheckLog] = returns(protocol.PRCheckLogResult{Repository: "acme/app", Number: 7, CheckRunID: 11, Name: name, App: "ci app",
		Summary: "2 failed", Annotations: []protocol.PRAnnotation{{Path: "src/a.go", StartLine: 3, Message: "boom"}}, LogTail: "FAIL TestLogin",
		ReadAs: "octocat", Account: "you"})
	cs := accessSession(t, f.call)
	text, out := run(t, cs, "aether_pull_request", map[string]any{"action": "check_log", "repository": "acme/app", "number": 7, "check_run_id": 11, "tail_bytes": 2048})
	if got := called(f, protocol.MethodPRCheckLog); len(got) != 1 || got[0].params != `{"repository":"acme/app","number":7,"check_run_id":11,"tail_bytes":2048}` {
		t.Fatalf("check_log called %+v", got)
	}
	untrusted := jsonOf(t, out["untrusted"])
	if !strings.Contains(untrusted, "FAIL TestLogin") || !strings.Contains(untrusted, "boom") || !strings.Contains(untrusted, "2 failed") ||
		!strings.Contains(untrusted, "lint job") || strings.Contains(untrusted, name) || !strings.Contains(untrusted, "ci app") ||
		strings.Contains(strings.SplitN(text, "\n", 2)[0], "lint job") || out["name"] != nil || out["app"] != nil || out["check_run_id"] == nil || out["log_tail"] != nil {
		t.Fatalf("check_log = %v; want outside text only under untrusted", out)
	}
}
