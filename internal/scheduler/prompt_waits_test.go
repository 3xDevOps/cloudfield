package scheduler

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
)

const heldLine = "Cloudfield: you still wait on pr:acme/app#7:merged (open)."

// A person's prompt ends no wait. An Enhanced agent gets the line that names
// them, and the transcript shows the person's words alone.
func TestAPromptTellsAnEnhancedAgentWhatItStillWaitsOn(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	waits := &recordedWaits{line: heldLine}
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sched.UseRunWaits(waits)
	for i, text := range []string{"carry on", "/compact"} {
		if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: text}, false, nil); err != nil {
			t.Fatal(err)
		}
		waitItems(t, e.sched, run.ID, "the prompt's turn", turnEnded("end_turn", i+2))
	}
	prompts := rt.all()[0].wire.prompts(t)
	if got := textOf(prompts[1]); got[0] != "carry on" || !slices.Contains(got, "\n\n"+heldLine) {
		t.Fatalf("the agent got %q, want the prompt and the line", got)
	}
	if got := strings.Join(textOf(prompts[2]), ""); strings.Contains(got, heldLine) {
		t.Fatalf("the agent got %q, want its command alone", got)
	}
	items := waitItems(t, e.sched, run.ID, "the transcript", func([]acphost.Item) bool { return true })
	for _, item := range items {
		if item.Kind == acphost.KindMessage && item.Message.Role == "user" && strings.Contains(item.Message.Text, "you still wait on") {
			t.Fatalf("the transcript shows %q as the person's", item.Message.Text)
		}
	}
	waitFor(t, "both prompts accepted", func() bool { return len(waits.prompted()) == 2 })
	if len(waits.ended()) != 0 {
		t.Fatalf("ended %v, want nothing ended", waits.ended())
	}
}

// A prompt that waits behind a turn names what is held when it is sent, not
// when it was written.
func TestAQueuedPromptNamesTheWaitsHeldWhenItIsSent(t *testing.T) {
	t.Parallel()
	const earlier = "Cloudfield: you still wait on time:20m (due)."
	for name, tc := range map[string]struct{ queued, sent string }{
		"set while it waited":     {"", heldLine},
		"dropped while it waited": {earlier, ""},
		"changed while it waited": {earlier, heldLine},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt := newACPEnv(t)
			run := e.launchACP(t, acpmock.PromptWait)
			e.waitAgentWorking(t, run.ID)
			waits := &recordedWaits{line: tc.queued}
			e.sched.UseRunWaits(waits)
			outcome, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil)
			if err != nil || outcome != acphost.OutcomeQueued || len(waits.prompted()) != 0 {
				t.Fatalf("outcome = %q, %v, accepted %v; want it queued", outcome, err, waits.prompted())
			}
			waits.hold(tc.sent)
			if err = e.sched.ACPCancel(t.Context(), run.ID); err != nil {
				t.Fatal(err)
			}
			waitItems(t, e.sched, run.ID, "the queued prompt's turn", turnEnded("end_turn", 1))
			got := textOf(rt.all()[0].wire.prompts(t)[1])
			if got[0] != "carry on" || slices.Contains(got, "\n\n"+heldLine) != (tc.sent != "") || slices.Contains(got, "\n\n"+earlier) {
				t.Fatalf("the agent got %q, want the line %q alone beside the prompt", got, tc.sent)
			}
			waitFor(t, "the prompt accepted once its turn took it", func() bool { return slices.Equal(waits.prompted(), []domain.RunID{run.ID}) })
		})
	}
}

// A prompt the agent never got starts no count over.
func TestARefusedPromptIsNotAccepted(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	rt.fixture.Initialize = bytes.Replace(rt.fixture.Initialize, []byte(`"image": true`), []byte(`"image": false`), 1)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	waits := &recordedWaits{line: heldLine}
	e.sched.UseRunWaits(waits)
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "look", Attachments: []string{"/not-even-an-image"}}, false, nil); !errors.Is(err, acphost.ErrUnsupportedImage) {
		t.Fatalf("an image the agent cannot take = %v", err)
	}
	if len(waits.prompted()) != 0 {
		t.Fatalf("accepted %v, want nothing", waits.prompted())
	}
}

// Whoever watches a Standard session's terminal reads what is typed into it,
// so the line that names the waits is not: the recording holds the person's
// words alone.
func TestAPromptTypedInATerminalNamesNoWait(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	host, err := ptyhost.New(ptyhost.Config{TranscriptDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	e := newTestEnv(t, func(cfg *Config) { cfg.PTY = host })
	waits := &recordedWaits{line: heldLine}
	e.sched.UseRunWaits(waits)
	run, _ := e.launchFake(t, "task")
	if _, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil {
		t.Fatal(err)
	}
	if err = host.StopSession(t.Context(), ptyhost.RunSession(run.ID)); err != nil {
		t.Fatal(err)
	}
	cast, err := os.ReadFile(filepath.Join(dir, string(run.ID)+".cast"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cast), "inject by Ada: carry on") || strings.Contains(string(cast), "still wait") {
		t.Fatalf("recording =\n%s\nwant the person's words alone", cast)
	}
	if len(waits.ended()) != 0 || !slices.Equal(waits.prompted(), []domain.RunID{run.ID}) {
		t.Fatalf("ended %v, accepted %v; want nothing ended and one prompt", waits.ended(), waits.prompted())
	}
}

// A session that only re-set a timer needs a person at its turn end, until
// its next turn; the same turn may still say something better.
func TestATimerLoopNeedsAPerson(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	idle := agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}
	if err := e.sched.ReportTimerLoop(ctx, run.ID, "loop-1", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(ctx, run.ID, idle); err != nil {
		t.Fatal(err)
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil || row.Activity != domain.ActivityNeedsYou || row.Reason != "This session has only re-set a timer 3 times" ||
		!row.NeedsAttention(false) || e.sched.Cause(run.ID, row.Activity) != events.CauseHuman {
		t.Fatalf("session = %s %q, %v; want needs-you with the reason", row.Activity, row.Reason, err)
	}
	if err = e.sched.ReportAnswered(ctx, run.ID, "answer-1", "the build is stuck", time.Now()); err != nil {
		t.Fatalf("answered after the stop: %v", err)
	}
	if row, err = e.db.GetRun(ctx, run.ID); err != nil || row.Activity != domain.ActivityAnswered {
		t.Fatalf("session = %s %q, %v; want answered", row.Activity, row.Reason, err)
	}
}

// A turn cut off after the session only re-set a timer still needs a
// person, as nothing else wakes it.
func TestATimerLoopNeedsAPersonAfterAnInterruption(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	run := e.launchClaudeACP(t, acpmock.PromptWait)
	e.waitAgentWorking(t, run.ID)
	if err := e.sched.ReportTimerLoop(t.Context(), run.ID, "loop-1", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: acpInterruptedReason}); err != nil {
		t.Fatal(err)
	}
	if r, err := e.db.GetRun(t.Context(), run.ID); err != nil || r.Activity != domain.ActivityNeedsYou || r.Reason != domain.TimerLoopReason {
		t.Fatalf("session = %+v, %v; want needs-you with the reason", r, err)
	}
}
