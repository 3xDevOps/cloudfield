package scheduler

import (
	"slices"
	"sync/atomic"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

const movedBaseCommit = "fedcba9876543210fedcba9876543210fedcba98"

// The workspace's base moves on while a spare waits: the claim brings the
// spare's checkout to the launch's base before the task reaches the agent,
// and the session records that base.
func TestAClaimBringsTheSparesCheckoutToTheLaunchsBase(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	e.base.mu.Lock()
	e.base.result.Commit = movedBaseCommit
	e.base.mu.Unlock()
	var merged atomic.Bool
	rt.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, "merge") && slices.Contains(argv, "--ff-only") && argv[len(argv)-1] == movedBaseCommit {
			merged.Store(true)
		}
		return 0, "", nil
	}
	rt.mu.Unlock()
	run := e.launchClaude(t, "say pong again", domain.LaunchOptions{})
	if run.ID != spare || run.BaseCommit != movedBaseCommit {
		t.Fatalf("the launch made %s at %s, want the spare %s at the moved base", run.ID, run.BaseCommit, spare)
	}
	e.git.mu.Lock()
	advanced := slices.Clone(e.git.advanced)
	e.git.mu.Unlock()
	if !slices.Equal(advanced, []string{string(spare) + " to " + movedBaseCommit}) || !merged.Load() {
		t.Fatalf("advanced %v, checkout fast-forwarded = %v; want the spare brought to the moved base", advanced, merged.Load())
	}
}

// Each kind of launch has a spare of its own: a launch in another workspace
// neither claims nor removes the one made for the first.
func TestALaunchOfAnotherKindLeavesTheSpare(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	other := &domain.Workspace{Name: "other", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	run, err := e.sched.LaunchWithOptions(t.Context(), other.ID, e.member.ID, e.member.ID, "say pong there", "claude", domain.LaunchACP, domain.LaunchOptions{})
	if err != nil {
		t.Fatalf("the launch in another workspace: %v", err)
	}
	if run.ID == spare {
		t.Fatal("the launch claimed the spare of another workspace")
	}
	e.opened(t, run.ID)
	if again := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); again.ID != spare {
		t.Fatalf("the next launch in the first workspace made %s, want its spare %s", again.ID, spare)
	}
}

// An agent that takes no system prompt is owed its instructions with its
// first prompt: the claim sends them with the task, as a cold launch does.
func TestAClaimSendsTheInstructionsAnAgentWithoutASystemPromptIsOwed(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	e.launchACP(t, "say pong")
	spare := e.waitSpare(t)
	agent := &rt.all()[len(rt.all())-1].wire
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong again", "fake", domain.LaunchACP)
	if err != nil || run.ID != spare {
		t.Fatalf("the launch made %v, %v; want the spare %s", run, err, spare)
	}
	want := withInstructions("say pong again", e.sched.runInstructions(coordhooks.Guide{RunID: string(spare), Role: coordhooks.RoleInteractive, Wake: true, CLI: coordhooks.NewCLI}))
	if prompts := agent.prompts(t); len(prompts) != 1 || !slices.Equal(textOf(prompts[0]), []string{want}) {
		t.Fatalf("prompts %+v, want the task with the instructions", prompts)
	}
}

// A lead's subsessions have a spare of their own, started as a subsession
// of that lead from its branch. The next one is reserved under the spare's
// session ID, and its launch claims the spare at the lead's newer commit.
func TestASubsessionClaimsTheSpareItWasReservedUnder(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	parent := e.launchClaude(t, "lead", domain.LaunchOptions{})
	e.opened(t, parent.ID)
	child := func(key string, id domain.RunID, base string) *domain.Run {
		t.Helper()
		reserved, _, err := e.db.ReserveChild(t.Context(), &domain.ChildReservation{
			RunID: id, ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
			OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude", Mode: domain.LaunchACP,
			Purpose: "review", Task: "review", BaseCommit: base, BaseBranch: parent.Branch, IdempotencyKey: key, RequestHash: key,
		})
		if err != nil {
			t.Fatal(err)
		}
		run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "review", "claude", domain.LaunchACP,
			domain.LaunchOptions{ReservedRunID: reserved.RunID, FromCommit: base, FromBranch: parent.Branch})
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	e.opened(t, child("first", "", testBaseCommit).ID)
	var spare domain.RunID
	waitFor(t, "the spare for the lead's next subsession", func() bool {
		spare = e.sched.ReserveSpare(e.member.ID, parent.ID, "claude", e.member.ID)
		return spare != ""
	})
	if own := e.launchClaude(t, "not a subsession", domain.LaunchOptions{}); own.ID == spare {
		t.Fatal("a launch that is no subsession claimed the spare reserved for one")
	}
	vm := e.rt.byName(string(spare))
	if vm.spec.Env[coordtransport.SubsessionEnv] != "1" {
		t.Fatalf("%s is %q in the spare, want 1", coordtransport.SubsessionEnv, vm.spec.Env[coordtransport.SubsessionEnv])
	}
	// The spare's agent is the one whose instructions name the lead.
	instructions := e.sched.runInstructions(coordhooks.Guide{RunID: string(spare), Parent: string(parent.ID), Role: coordhooks.RoleInteractive, Wake: true, CLI: coordhooks.NewCLI})
	var agent *acpWire
	for _, exec := range rt.all() {
		meta, _ := exec.wire.sessionNew(t)
		if system, _ := meta["systemPrompt"].(map[string]any); system["append"] == instructions {
			agent = &exec.wire
		}
	}
	if agent == nil {
		t.Fatalf("no agent started with instructions that name the lead %s", parent.ID)
	}
	second := child("second", spare, movedBaseCommit)
	if second.ID != spare || second.ParentRunID != parent.ID || second.BaseCommit != movedBaseCommit {
		t.Fatalf("the subsession is %s of %s at %s, want the spare %s of %s at the lead's newer commit", second.ID, second.ParentRunID, second.BaseCommit, spare, parent.ID)
	}
	if prompts := agent.prompts(t); len(prompts) != 1 || !slices.Equal(textOf(prompts[0]), []string{"review"}) {
		t.Fatalf("prompts %+v, want the subsession's task", prompts)
	}
}

// A subsession whose spare differs by its launch starts cold under the
// session ID it was reserved under, once the spare is gone.
func TestASubsessionThatMissesItsSpareStartsUnderTheSameID(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	parent := e.launchClaude(t, "lead", domain.LaunchOptions{})
	e.opened(t, parent.ID)
	child := func(key string, id domain.RunID) *domain.Run {
		t.Helper()
		reserved, _, err := e.db.ReserveChild(t.Context(), &domain.ChildReservation{
			RunID: id, ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
			OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude", Mode: domain.LaunchACP,
			Purpose: "review", Task: "review", BaseCommit: testBaseCommit, BaseBranch: parent.Branch, IdempotencyKey: key, RequestHash: key,
		})
		if err != nil {
			t.Fatal(err)
		}
		run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "review", "claude", domain.LaunchACP,
			domain.LaunchOptions{ReservedRunID: reserved.RunID, FromCommit: testBaseCommit, FromBranch: parent.Branch})
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	e.opened(t, child("first", "").ID)
	var spare domain.RunID
	waitFor(t, "the spare for the lead's next subsession", func() bool {
		spare = e.sched.ReserveSpare(e.member.ID, parent.ID, "claude", e.member.ID)
		return spare != ""
	})
	vm := e.cid(t, spare)
	if err := e.db.SetWorkspaceEnvironment(t.Context(), e.ws.ID, domain.WorkspaceEnvironment{Variables: map[string]string{"WS": "2"}}); err != nil {
		t.Fatal(err)
	}
	second := child("second", spare)
	if second.ID != spare || second.Spare || e.cid(t, spare) == vm {
		t.Fatalf("the subsession is %s in VM %s, want a new session under the spare's ID %s", second.ID, e.cid(t, spare), spare)
	}
	waitItems(t, e.sched, second.ID, "the cold subsession's turn", turnEnded("end_turn", 1))
}
