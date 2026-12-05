package scheduler

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
)

// A claim compares the sandbox its launch would start with the spare's, so
// whatever of a launch reaches that sandbox and is not in the spare's kind
// has to make the launch one no spare stands in for: such a launch would
// only remove the spare it took. For every agent with an Enhanced command,
// a launch a spare stands in for, carrying all a claim takes from it,
// starts in the sandbox a spare of its kind has.
func TestALaunchASpareStandsInForStartsInASparesSandbox(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	digest := func(run domain.Run, profile harness.Profile) string {
		t.Helper()
		plan, err := e.sched.BuildEnvironmentPlan(t.Context(), &run, e.ws, e.member, profile, EnvironmentPurposeRun)
		if err != nil {
			t.Fatal(err)
		}
		spec, err := e.sched.specDigest(t.Context(), &run, e.member, plan)
		if err != nil {
			t.Fatal(err)
		}
		return spec
	}
	stoodInFor, left := 0, 0
	for _, registered := range harness.Profiles() {
		profile, argv, err := e.sched.launchProfile(t.Context(), e.member.ID, e.member.ID, registered.Name)
		if err != nil || len(argv[domain.LaunchACP]) == 0 {
			continue
		}
		spare := domain.Run{
			ID: "run-spare", WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.member.ID,
			Harness: registered.Name, Mode: domain.LaunchACP, ACP: true,
		}
		// What spareFor carries from a launch to the spare's row.
		launch := spare
		launch.Task, launch.Model, launch.Effort, launch.Via = "review", "provider/model", "high", "chatgpt"
		launch.Fallback = domain.AccountFallback{Order: []domain.MemberID{"mem-other"}}
		for _, subsession := range []bool{false, true} {
			opts := domain.LaunchOptions{}
			if subsession {
				opts.FromCommit = testBaseCommit
			}
			if _, ok := spareTargetOf(&launch, e.ws, opts, profile, subsession); !ok {
				left++
				continue
			}
			stoodInFor++
			if digest(launch, profile) != digest(spare, profile) {
				t.Errorf("%s, subsession %v: a spare stands in for a launch with a model, an effort and a task, whose sandbox is not a spare's", registered.Name, subsession)
			}
		}
	}
	if stoodInFor == 0 || left == 0 {
		t.Fatalf("a spare stands in for %d of the launches and for %d not, want some of each", stoodInFor, left)
	}
}

// A subsession whose model its agent takes in its environment, as OpenCode
// does, starts in another sandbox than the pool's spare, which was started
// with no model: it is reserved under none, and the same subsession with
// no model is.
func TestASubsessionWhoseModelIsInItsSandboxIsReservedUnderNoSpare(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	parent := e.launchClaude(t, "lead", domain.LaunchOptions{})
	e.opened(t, parent.ID)
	reserved, _, err := e.db.ReserveChild(t.Context(), e.openCodeChild(parent, "first", ""))
	if err != nil {
		t.Fatal(err)
	}
	first, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "review", "opencode", domain.LaunchACP,
		domain.LaunchOptions{ReservedRunID: reserved.RunID, FromCommit: testBaseCommit, FromBranch: parent.Branch})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, first.ID)
	spare := e.subsessionSpares(t)[0]
	if got := e.sched.ReserveSpare(t.Context(), parent, e.openCodeChild(parent, "", "provider/model")); got != "" {
		t.Fatalf("a subsession with a model in its sandbox was reserved under the spare %s, which started with none", got)
	}
	if got := e.sched.ReserveSpare(t.Context(), parent, e.openCodeChild(parent, "", "")); got != spare {
		t.Fatalf("reserved %q for a subsession with no model, want the pool's spare %s", got, spare)
	}
}

func (e *testEnv) openCodeChild(parent *domain.Run, key, model string) *domain.ChildReservation {
	c := e.child(parent, key, "", testBaseCommit)
	c.Harness, c.Model = "opencode", model
	return c
}
