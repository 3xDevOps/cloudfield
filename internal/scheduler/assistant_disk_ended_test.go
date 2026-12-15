package scheduler

import (
	"path/filepath"
	"testing"
)

func TestEndedItemLogsCountAsHistory(t *testing.T) {
	t.Parallel()
	e, dir := newAssistantDiskEnv(t, true)
	sparseFile(t, filepath.Join(dir, "items.jsonl"), 1<<20)
	sparseFile(t, filepath.Join(dir, "items.jsonl.ended-3"), 4<<20)
	if err := e.sched.MeasureAssistantDisk(e.member.ID); err != nil {
		t.Fatal(err)
	}
	if d := e.sched.AssistantDisk(e.member.ID); d == nil || d.Parts.History != 5<<20 {
		t.Fatalf("measure %+v; want the ended conversation's log in the history of 5 MiB", d)
	}
}
