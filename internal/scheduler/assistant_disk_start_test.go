package scheduler

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func (e *testEnv) startAssistant(t *testing.T) error {
	t.Helper()
	_, err := e.sched.freshAssistantContainer(t.Context(), e.member.ID, "claude", func() {}, "")
	return err
}

const assistantSession = "home/.claude/projects/-assistant/s.jsonl"

func TestAssistantTurnRefusedAtTheDirectoryLimit(t *testing.T) {
	t.Parallel()
	e, dir := newAssistantDiskEnv(t, true)
	sparseFile(t, filepath.Join(dir, assistantSession), 1<<30)
	sparseFile(t, filepath.Join(dir, "items.jsonl"), 1<<30)
	err := e.startAssistant(t)
	d := e.sched.AssistantDisk(e.member.ID)
	if d == nil {
		t.Fatal("the refused start kept no measure")
	}
	want := fmt.Sprintf("scheduler: your Assistant's files take %s, over their %s limit (conversation files %s, history %s, measured %s UTC). New turns start again below it: New conversation deletes the conversation files; Delete history deletes the history",
		protocol.DiskSize(d.Bytes), protocol.DiskSize(assistantDiskLimit), protocol.DiskSize(d.Parts.Home), protocol.DiskSize(d.Parts.History), assistantDiskTime(d))
	var refusal *AssistantFilesError
	if !errors.As(err, &refusal) || err.Error() != want {
		t.Fatalf("a start at the limit = %v, want %q", err, want)
	}
	if err = e.sched.DiscardAssistantState(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.startAssistant(t); err != nil {
		t.Fatalf("the start after New conversation: %v", err)
	}

	if err = os.MkdirAll(filepath.Join(dir, "history", strings.Repeat("d/", disk.SessionDepth+2)), 0o755); err != nil {
		t.Fatal(err)
	}
	want = fmt.Sprintf("scheduler: your Assistant's files are too many to measure (more than %d files and folders, or nested more than %d deep); New conversation deletes the conversation files", disk.SessionEntries, disk.SessionDepth)
	if err = e.startAssistant(t); err == nil || err.Error() != want {
		t.Fatalf("a start past the walk's caps = %v, want %q", err, want)
	}

	sparseFile(t, filepath.Join(dir, "items.jsonl"), 3<<30)
	if _, err = e.sched.freshAssistantContainer(t.Context(), e.member.ID, "claude", func() {}, "claude"); err != nil {
		t.Fatalf("a sign-in over the limit: %v", err)
	}

	off, offDir := newAssistantDiskEnv(t, false)
	sparseFile(t, filepath.Join(offDir, "items.jsonl"), 3<<30)
	if err = off.startAssistant(t); err != nil || off.sched.AssistantDisk(off.member.ID) != nil {
		t.Fatalf("with the sandbox off, a start over the limit = %v, measure %+v; want it started unmeasured", err, off.sched.AssistantDisk(off.member.ID))
	}
}

// TestAssistantStartRemeasuresBeforeRefusing holds R-19-1: a start is
// refused only on a measure it took.
func TestAssistantStartRemeasuresBeforeRefusing(t *testing.T) {
	t.Parallel()
	e, dir := newAssistantDiskEnv(t, true)
	sparseFile(t, filepath.Join(dir, assistantSession), 2<<30)
	if err := e.sched.MeasureAssistantDisk(e.member.ID); err != nil {
		t.Fatal(err)
	}
	if d := e.sched.AssistantDisk(e.member.ID); d == nil || d.Bytes < d.LimitBytes {
		t.Fatalf("cached measure %+v, want one at the limit", d)
	}
	// The files go without a measure, as when a turn deletes them, so the
	// kept measure is still at the limit when the start comes.
	if err := os.Remove(filepath.Join(dir, assistantSession)); err != nil {
		t.Fatal(err)
	}
	if err := e.startAssistant(t); err != nil {
		t.Fatalf("the start after the files went: %v", err)
	}
	if d := e.sched.AssistantDisk(e.member.ID); d == nil || d.Parts.Home >= 1<<20 {
		t.Fatalf("measure after the start %+v, want the emptied home", d)
	}
}

// TestAssistantLeftoversDoNotCountAgainstTheLimit: a start deletes what the
// agent left in the home outside its sign-in and sessions before it
// measures, so those files alone never refuse it.
func TestAssistantLeftoversDoNotCountAgainstTheLimit(t *testing.T) {
	t.Parallel()
	e, dir := newAssistantDiskEnv(t, true)
	sparseFile(t, filepath.Join(dir, "home", "leftover.bin"), 3<<30)
	if err := e.startAssistant(t); err != nil {
		t.Fatalf("a start whose home holds 3 GiB of leftovers: %v", err)
	}
	if d := e.sched.AssistantDisk(e.member.ID); d == nil || d.Parts.Home >= 1<<20 {
		t.Fatalf("measure after the start %+v, want the leftovers left out", d)
	}
}

// TestAssistantDirectoryMeasuredAtStartAndTurnEnd: a turn ends by stopping
// its adapter and starting the next one, so the next start's measure is the
// turn end's; a one-off's end measures through MeasureAssistantDisk.
func TestAssistantDirectoryMeasuredAtStartAndTurnEnd(t *testing.T) {
	t.Parallel()
	e, dir := newAssistantDiskEnv(t, true)
	if d := e.sched.AssistantDisk(e.member.ID); d != nil {
		t.Fatalf("measure before any start %+v, want none", d)
	}
	if err := e.startAssistant(t); err != nil {
		t.Fatal(err)
	}
	first := e.sched.AssistantDisk(e.member.ID)
	if first == nil || first.LimitBytes != assistantDiskLimit || first.MeasuredAt == "" {
		t.Fatalf("measure at the start %+v", first)
	}
	sparseFile(t, filepath.Join(dir, "items.jsonl"), 5<<20)
	if err := e.startAssistant(t); err != nil {
		t.Fatal(err)
	}
	turnEnd := e.sched.AssistantDisk(e.member.ID)
	if turnEnd == nil || turnEnd.Parts.History != 5<<20 {
		t.Fatalf("measure at the turn's end %+v, want the history of 5 MiB", turnEnd)
	}
	// The start writes its own files after its measure, so the one-off's
	// log is compared with a measure taken just before it.
	if err := e.sched.MeasureAssistantDisk(e.member.ID); err != nil {
		t.Fatal(err)
	}
	base := e.sched.AssistantDisk(e.member.ID)
	sparseFile(t, filepath.Join(dir, "one-offs", "w1.log"), 7<<20)
	if err := e.sched.MeasureAssistantDisk(e.member.ID); err != nil {
		t.Fatal(err)
	}
	if d := e.sched.AssistantDisk(e.member.ID); d == nil || d.Parts.History != 5<<20 || d.Bytes != base.Bytes || d.TotalBytes-base.TotalBytes != 7<<20 {
		t.Fatalf("measure at the one-off's end %+v, want its log of 7 MiB in the total only", d)
	}
}
