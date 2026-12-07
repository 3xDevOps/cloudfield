package scheduler

import (
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A session's guide is the one its agent started with: turning questions
// off while it runs neither reopens its session nor sends it another
// guide, and its next turn carries only the message.
func TestEnhancedRunKeepsItsGuideWhenQuestionsTurnOff(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")))
	withCoordination(t, e)
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	wire := &rt.all()[0].wire
	meta, _ := wire.sessionNew(t)
	system, _ := meta["systemPrompt"].(map[string]any)
	card, _ := system["append"].(string)
	if !strings.Contains(card, coordhooks.Named(coordhooks.AskOwnerRule, coordhooks.NewCLI)) {
		t.Fatalf("guide at launch %q, want the ask-the-owner rule of a workspace with questions on", card)
	}
	if err = e.db.SetWorkspaceQuestions(ctx, e.ws.ID, false, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if fresh := e.sched.runInstructions(coordhooks.Guide{RunID: string(run.ID), Role: coordhooks.RoleInteractive, Wake: true, CLI: coordhooks.NewCLI}); fresh == card {
		t.Fatal("a guide built with questions off equals the launch guide; the test shows nothing")
	}
	if _, err = e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "second"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the second turn", turnEnded("end_turn", 2))
	prompts := wire.prompts(t)
	if len(prompts) != 2 || !slices.Equal(textOf(prompts[1]), []string{"second"}) {
		t.Fatalf("prompts %+v, want the second message alone", prompts)
	}
	if n := len(rt.all()); n != 1 {
		t.Fatalf("%d agent processes, want the one launched", n)
	}
}

// coord refuses ask --owner from a protected run, so its guide, even one
// built for a launch mail would wake, has no ask-the-owner rule.
func TestProtectedRunGuideHasNoAskOwnerRule(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	if err := e.db.SetWorkspaceQuestions(ctx, e.ws.ID, true, e.member.ID); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, HomeMemberID: e.member.ID, Task: "t", Harness: "fake",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if card := coordhooks.RoleCard(e.sched.runGuide(ctx, run.ID, false, true, "", "")); !strings.Contains(card, coordhooks.AskOwnerRule) {
		t.Fatalf("unprotected guide %q, want the ask-the-owner rule; the test shows nothing", card)
	}
	if err := e.db.SetRunProtected(ctx, run.ID, true); err != nil {
		t.Fatal(err)
	}
	if card := coordhooks.RoleCard(e.sched.runGuide(ctx, run.ID, false, true, "", "")); strings.Contains(card, coordhooks.AskOwnerRule) || strings.Contains(card, "ask --owner") {
		t.Fatalf("protected guide %q names ask --owner, which coord refuses", card)
	}
}
