package scheduler

import (
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A launch that claims a spare returns as a cold launch does, before its
// agent has the task: an agent that sends nothing for a prompt counts as
// having it after 1.5 s, which the launch does not wait for. The task still
// reaches the agent once, ahead of a message sent right after the launch.
func TestAClaimReturnsBeforeItsAgentTakesTheTask(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	agent := rt.all()[len(rt.all())-1]
	began := time.Now()
	claimed := e.launchClaude(t, acpmock.PromptWait, domain.LaunchOptions{Model: "opus"})
	if took := time.Since(began); claimed.ID != spare || took >= 1500*time.Millisecond {
		t.Fatalf("the launch made %s after %s, want the spare %s before its agent's 1.5 s to take the task ran out", claimed.ID, took, spare)
	}
	if _, err := e.sched.Inject(t.Context(), spare, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatalf("a message right after the launch: %v", err)
	}
	e.opened(t, spare)
	row, err := e.db.GetRun(t.Context(), spare)
	if err != nil || row.HarnessSessionID == "" {
		t.Fatalf("claimed row = %+v, %v; want its agent session recorded once the task was sent", row, err)
	}
	if sess := e.sched.acp.session(spare); sess == nil || sess.Model() != "opus" {
		t.Fatalf("the claimed session's model = %v, want opus", sess)
	}
	if got := sentPrompts(t, agent); !slices.Equal(got, []string{acpmock.PromptWait}) {
		t.Fatalf("the spare's agent was prompted %q, want the task alone while its turn runs", got)
	}
	if _, err = e.sched.Interrupt(t.Context(), row, e.member.ID); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	waitFor(t, "the message after the task", func() bool {
		return slices.Equal(sentPrompts(t, agent), []string{acpmock.PromptWait, "say pong"})
	})
}

// A task the agent refuses once the launch has returned leaves the claimed
// session as it leaves a cold launch's.
func TestAClaimWhoseTaskIsRefusedReadsAsAColdLaunchWhoseTaskIs(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	standing := func(id domain.RunID) string {
		row, err := e.db.GetRun(t.Context(), id)
		if err != nil {
			return err.Error()
		}
		return string(row.Status) + " " + row.Reason + " " + string(row.Activity)
	}
	cold := e.launchClaude(t, acpmock.PromptRefuse, domain.LaunchOptions{})
	waitFor(t, "the cold launch's refused task to show", func() bool {
		row, err := e.db.GetRun(t.Context(), cold.ID)
		return err == nil && row.Status == domain.RunNeedsAttention
	})
	spare := e.waitSpare(t)
	claimed, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, acpmock.PromptRefuse, "claude", domain.LaunchACP, domain.LaunchOptions{})
	if err != nil || claimed.ID != spare {
		t.Fatalf("the launch made %v, %v; want the spare %s whatever its agent does with the task", claimed, err, spare)
	}
	waitFor(t, "the claimed session to read as the cold one", func() bool { return standing(spare) == standing(cold.ID) })
}
