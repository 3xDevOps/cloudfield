package scheduler

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// withSparePool keeps as many spares of a kind as a server does.
func withSparePool(cfg *Config) { cfg.spareDepth = 0 }

// A member's spares for subsessions are one pool: the spare made after one
// lead's subsession serves the subsession of another lead, from that lead's
// commit and branch. The session it becomes is the one a cold launch makes:
// its row, its checkout's base, its sandbox's environment and every request
// its agent heard equal a cold subsession's, each with its own lead's ID
// and none with the other lead's.
func TestASubsessionOfAnotherLeadClaimsThePoolsSpareAsAColdOneStarts(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	one := e.launchClaude(t, "lead one", domain.LaunchOptions{})
	e.opened(t, one.ID)
	cold, err := e.subsession(t, one, "cold", "", testBaseCommit)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, cold.ID)
	two := e.launchClaude(t, "lead two", domain.LaunchOptions{})
	e.opened(t, two.ID)
	spare := e.spares(t, true)[0]
	if row, err := e.sched.cfg.Store.GetRun(t.Context(), spare); err != nil || row.BaseBranch != e.ws.BaseBranch || row.ParentRunID != "" {
		t.Fatalf("the waiting spare is on %q under lead %q, %v; want the workspace's base branch %q and no lead", row.BaseBranch, row.ParentRunID, err, e.ws.BaseBranch)
	}
	agent := e.agentOf(t, rt.all(), spare)
	atSwitch := -1
	e.git.mu.Lock()
	e.git.onSwitch = func() { atSwitch = agent.count(acp.AgentMethodSessionNew) }
	e.git.mu.Unlock()
	if got := e.sched.ReserveSpare(two, e.child(two, "", "", movedBaseCommit)); got != spare {
		t.Fatalf("reserved %q for the second lead's subsession, want the pool's spare %s", got, spare)
	}
	claimed, err := e.subsession(t, two, "claimed", spare, movedBaseCommit)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != spare || claimed.ParentRunID != two.ID || claimed.BaseCommit != movedBaseCommit || claimed.BaseBranch != two.Branch {
		t.Fatalf("the subsession is %s of %s from %s on %q; want the spare %s of %s from %s on the lead's branch %q",
			claimed.ID, claimed.ParentRunID, claimed.BaseCommit, claimed.BaseBranch, spare, two.ID, movedBaseCommit, two.Branch)
	}
	for _, run := range []domain.RunID{cold.ID, spare} {
		waitItems(t, e.sched, run, "the subsession's turn", turnEnded("end_turn", 1))
	}
	e.git.mu.Lock()
	switched := slices.Clone(e.git.switched)
	e.git.mu.Unlock()
	if want := []string{string(spare) + " to " + movedBaseCommit + " on " + two.Branch}; !slices.Equal(switched, want) || atSwitch != 0 || agent.count(acp.AgentMethodSessionNew) != 1 {
		t.Fatalf("switched %v, with %d conversations open then and %d in all; want %v before the one conversation", switched, atSwitch, agent.count(acp.AgentMethodSessionNew), want)
	}
	coldIs := strings.NewReplacer(string(cold.ID), "RUN", string(one.ID), "LEAD")
	claimedIs := strings.NewReplacer(string(spare), "RUN", string(two.ID), "LEAD")
	want, got := e.agentOf(t, rt.all(), cold.ID).heard(t, coldIs), agent.heard(t, claimedIs)
	if !slices.Equal(got, want) || !strings.Contains(strings.Join(got, "\n"), "LEAD") {
		t.Fatalf("the claimed spare's agent heard\n%s\nand the cold subsession's\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	wantEnv, gotEnv := e.sandboxEnv(t, cold.ID, coldIs), e.sandboxEnv(t, spare, claimedIs)
	if !maps.Equal(gotEnv, wantEnv) || gotEnv[coordtransport.SubsessionEnv] != "1" {
		t.Fatalf("the claimed spare's sandbox has the environment\n%v\nand the cold subsession's\n%v", gotEnv, wantEnv)
	}
	none := strings.NewReplacer()
	if all := strings.Join(agent.heard(t, none), "\n"); strings.Contains(all, string(one.ID)) || strings.Contains(strings.Join(slices.Collect(maps.Values(e.sandboxEnv(t, spare, none))), "\n"), string(one.ID)) {
		t.Fatalf("the second lead's subsession carries the first lead's ID %s:\n%s", one.ID, all)
	}
}

// Subsessions that start at once take the pool's two spares, and the third
// starts cold. A burst that used both has the pool kept at three.
func TestABurstOfSubsessionsTakesThePoolsSparesThenStartsCold(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t, withSparePool)
	parent := e.launchClaude(t, "lead", domain.LaunchOptions{})
	e.opened(t, parent.ID)
	first, err := e.subsession(t, parent, "first", "", testBaseCommit)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, first.ID)
	pool := e.spares(t, true)
	if len(pool) != spareDepth {
		t.Fatalf("the member keeps %d spares for subsessions, want %d", len(pool), spareDepth)
	}
	vms := []runtime.ID{e.cid(t, pool[0]), e.cid(t, pool[1])}
	// The starts come first, as a lead's calls do, each reserving a spare.
	var reserved []domain.RunID
	for range 3 {
		reserved = append(reserved, e.sched.ReserveSpare(parent, e.child(parent, "", "", movedBaseCommit)))
	}
	if !slices.Equal(reserved, []domain.RunID{pool[0], pool[1], ""}) {
		t.Fatalf("three starts at once reserved %q, want the pool's %q and none", reserved, pool)
	}
	var burst []*domain.Run
	for i, id := range reserved {
		run, err := e.subsession(t, parent, "burst-"+strconv.Itoa(i), id, movedBaseCommit)
		if err != nil {
			t.Fatal(err)
		}
		burst = append(burst, run)
	}
	for _, run := range burst {
		e.opened(t, run.ID)
	}
	if burst[0].ID != pool[0] || burst[1].ID != pool[1] || e.cid(t, pool[0]) != vms[0] || e.cid(t, pool[1]) != vms[1] {
		t.Fatalf("the first two of the burst are %s and %s, want the pool's spares %q in their VMs", burst[0].ID, burst[1].ID, pool)
	}
	if cold := burst[2]; slices.Contains(pool, cold.ID) || cold.ParentRunID != parent.ID || cold.BaseCommit != movedBaseCommit {
		t.Fatalf("the third of the burst is %s of %s from %s, want a session of its own of the lead's", cold.ID, cold.ParentRunID, cold.BaseCommit)
	}
	if after := e.spares(t, true); len(after) != spareBurstDepth {
		t.Fatalf("the member keeps %d spares for subsessions after a burst, want %d", len(after), spareBurstDepth)
	}
}

// A subsession no spare can stand in for is reserved under none: its launch
// would only remove the spare. Nor is one of another kind than the pool's.
func TestASubsessionNoSpareStandsInForIsReservedUnderNone(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	parent, spare := leadWithSpare(t, e)
	for name, change := range map[string]func(lead *domain.Run, c *domain.ChildReservation){
		"a Linear issue in its task": func(_ *domain.Run, c *domain.ChildReservation) {
			c.Task = "fix https://linear.app/acme/issue/ENG-1"
		},
		"a Linear issue of its lead": func(lead *domain.Run, _ *domain.ChildReservation) {
			lead.LinearIssueURL = "https://linear.app/acme/issue/ENG-1"
		},
		"a lead with extra repositories": func(lead *domain.Run, _ *domain.ChildReservation) { lead.Extras = []domain.RunRepo{{}} },
		"an added login":                 func(_ *domain.Run, c *domain.ChildReservation) { c.AccountLogin = "work" },
		"a Standard session":             func(_ *domain.Run, c *domain.ChildReservation) { c.Mode = domain.LaunchTUI },
		"another agent":                  func(_ *domain.Run, c *domain.ChildReservation) { c.Harness = "fake" },
		"another account":                func(_ *domain.Run, c *domain.ChildReservation) { c.AccountID = "mem-other" },
		"another workspace":              func(_ *domain.Run, c *domain.ChildReservation) { c.WorkspaceID = "ws-other" },
		"another member":                 func(_ *domain.Run, c *domain.ChildReservation) { c.OwnerID = "mem-other" },
		"another permission tier": func(lead *domain.Run, _ *domain.ChildReservation) {
			lead.Permission = domain.PermissionIsolated
		},
	} {
		lead, c := *parent, e.child(parent, "", "", testBaseCommit)
		change(&lead, c)
		if got := e.sched.ReserveSpare(&lead, c); got != "" {
			t.Errorf("%s: reserved the spare %s", name, got)
		}
	}
	e.reserve(t, parent, spare)
}

// No spare starts while a launch's agent still opens its conversation, also
// when something else asks for the member's spares meanwhile: the spare's
// start would take CPU from the session that just began.
func TestNoSpareStartsWhileALaunchsAgentStillOpens(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	rt.fixture.SessionNewDelay = 500 * time.Millisecond
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	if claimed := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); claimed.ID != spare {
		t.Fatalf("the second launch made %s, want the spare %s", claimed.ID, spare)
	}
	e.sched.SpareAhead(e.member.ID, e.ws.ID)
	time.Sleep(100 * time.Millisecond)
	if !e.sched.acp.starting(spare) || e.spareStarted() {
		t.Fatalf("while the claimed session's agent opened its conversation (%t), a spare was started (%t)", e.sched.acp.starting(spare), e.spareStarted())
	}
	e.opened(t, spare)
	e.waitSpare(t)
}
