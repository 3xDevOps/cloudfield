package scheduler

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

const heldLine = "Cloudfield: you still wait on pr:acme/app#7:merged (open)."

// A person's prompt ends no wait. The agent gets the line that names them,
// and the transcript shows the person's words alone.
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
	if len(waits.ended()) != 0 || len(waits.prompted()) != 2 {
		t.Fatalf("ended %v, prompted %v; want two prompts and nothing ended", waits.ended(), waits.prompted())
	}
}

func TestAPromptTypedInATerminalCarriesTheWaitsLine(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	waits := &recordedWaits{line: heldLine}
	e.sched.UseRunWaits(waits)
	run, _ := e.launchFake(t, "task")
	for _, text := range []string{"carry on", "!ls"} {
		if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: text}, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	typed := e.pty.injected()
	if len(typed) != 2 || typed[0].message != "carry on\n\n"+heldLine || typed[1].message != "!ls" || len(waits.ended()) != 0 {
		t.Fatalf("typed %+v, ended %v", typed, waits.ended())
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
