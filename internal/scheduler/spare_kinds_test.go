package scheduler

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/linear"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

const movedBaseCommit = "fedcba9876543210fedcba9876543210fedcba98"

// The workspace's base moves on while a spare waits: the claim switches the
// spare's checkout to the launch's base before the task reaches the agent,
// and the session records that base.
func TestAClaimSwitchesTheSparesCheckoutToTheLaunchsBase(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	e.base.mu.Lock()
	e.base.result.Commit = movedBaseCommit
	e.base.mu.Unlock()
	run := e.launchClaude(t, "say pong again", domain.LaunchOptions{})
	if run.ID != spare || run.BaseCommit != movedBaseCommit {
		t.Fatalf("the launch made %s at %s, want the spare %s at the moved base", run.ID, run.BaseCommit, spare)
	}
	e.git.mu.Lock()
	switched := slices.Clone(e.git.switched)
	e.git.mu.Unlock()
	if !slices.Equal(switched, []string{string(spare) + " to " + movedBaseCommit + " on " + run.BaseBranch}) {
		t.Fatalf("switched %v, want the spare moved to the launch's base", switched)
	}
}

// A workspace's setup script runs in the checkout when a session starts. A
// spare's ran at the spare's base, so a launch from another commit starts
// cold, where it runs at the launch's.
func TestALaunchFromAnotherCommitLeavesASpareWhoseSetupRan(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	if err := e.db.SetWorkspaceEnvironment(t.Context(), e.ws.ID, domain.WorkspaceEnvironment{SetupPolicy: domain.SetupPolicy{Script: "true"}}); err != nil {
		t.Fatal(err)
	}
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	e.base.mu.Lock()
	e.base.result.Commit = movedBaseCommit
	e.base.mu.Unlock()
	run := e.launchClaude(t, "say pong again", domain.LaunchOptions{})
	e.git.mu.Lock()
	switched := slices.Clone(e.git.switched)
	e.git.mu.Unlock()
	if run.ID == spare || len(switched) != 0 {
		t.Fatalf("the launch made %s (the spare was %s) and switched %v, want a cold start and no switch", run.ID, spare, switched)
	}
}

// A cold launch's agent opens its conversation in the checkout at the
// launch's base, and what it reads of the repository then, such as
// AGENTS.md, is that commit's. A spare's agent has opened none while it
// waits, and the claim that switched the checkout opens the one it has
// there, after the switch.
func TestAClaimThatSwitchedTheCheckoutOpensTheAgentsConversationThere(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	agent := e.agentOf(t, rt.all(), spare)
	before, atSwitch := agent.conversations(), -1
	e.base.mu.Lock()
	e.base.result.Commit = movedBaseCommit
	e.base.mu.Unlock()
	e.git.mu.Lock()
	e.git.onSwitch = func() { atSwitch = agent.conversations() }
	e.git.mu.Unlock()
	if run := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); run.ID != spare {
		t.Fatalf("the launch made %s, want the spare %s", run.ID, spare)
	}
	waitItems(t, e.sched, spare, "the claimed task's turn", turnEnded("end_turn", 1))
	if after := agent.conversations(); before != 0 || atSwitch != 0 || after != 1 {
		t.Fatalf("the spare's agent had opened %d conversation(s) while it waited, %d when the claim switched its checkout and %d in all; want none, none and one", before, atSwitch, after)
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
	e.opened(t, spare)
	want := withInstructions("say pong again", e.sched.runInstructions(coordhooks.Guide{RunID: string(spare), Role: coordhooks.RoleInteractive, Wake: true, Questions: true, CLI: coordhooks.NewCLI, Dir: coordtransport.CloudfieldMountDir}))
	if prompts := agent.prompts(t); len(prompts) != 1 || !slices.Equal(textOf(prompts[0]), []string{want}) {
		t.Fatalf("prompts %+v, want the task with the instructions", prompts)
	}
}

// child is the reservation of a subsession of parent under the session ID
// id, from the lead's commit base.
func (e *testEnv) child(parent *domain.Run, key string, id domain.RunID, base string) *domain.ChildReservation {
	return &domain.ChildReservation{
		RunID: id, ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
		OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude", Mode: domain.LaunchACP,
		Purpose: "review", Task: "review", BaseCommit: base, BaseBranch: parent.Branch, IdempotencyKey: key, RequestHash: key,
	}
}

// reserveFor asks for a spare for c, a subsession of parent, with the launch
// its dispatch starts it with on the login c names.
func (e *testEnv) reserveFor(t *testing.T, parent *domain.Run, c *domain.ChildReservation) domain.RunID {
	t.Helper()
	opts := domain.LaunchOptions{
		Model: c.Model, Permission: parent.Permission, RequestedAccount: c.AccountID, AccountLogin: loginOf(c.AccountLogin),
		FromCommit: c.BaseCommit, FromBranch: c.BaseBranch, LinearIssueURL: cmp.Or(linear.FindIssueURL(c.Task), parent.LinearIssueURL),
	}
	for _, extra := range parent.Extras {
		opts.ExtraWorkspaces = append(opts.ExtraWorkspaces, extra.WorkspaceID)
	}
	return e.sched.ReserveSpare(t.Context(), c.WorkspaceID, c.OwnerID, c.Task, c.Harness, c.Mode, func() (domain.MemberID, domain.LaunchOptions, error) {
		return c.AccountID, opts, nil
	})
}

// subsession reserves a subsession of parent under the session ID id, a
// new one when that is empty, and launches it from the lead's commit base.
func (e *testEnv) subsession(t *testing.T, parent *domain.Run, key string, id domain.RunID, base string) (*domain.Run, error) {
	t.Helper()
	reserved, _, err := e.db.ReserveChild(t.Context(), e.child(parent, key, id, base))
	if err != nil {
		t.Fatal(err)
	}
	return e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "review", "claude", domain.LaunchACP,
		domain.LaunchOptions{ReservedRunID: reserved.RunID, FromCommit: base, FromBranch: parent.Branch})
}

// waitSpares waits until the member has their ready spares for every kind
// of launch they made. One that still starts holds their cache lock, and a
// launch that finds the lock held leaves the spare it was reserved under.
func (e *testEnv) waitSpares(t *testing.T) {
	t.Helper()
	e.waitSpare(t)
}

// leadWithSpare launches a lead and its first subsession, and returns the
// lead with the spare its next one is reserved under, not yet reserved.
func leadWithSpare(t *testing.T, e *testEnv) (parent *domain.Run, spare domain.RunID) {
	t.Helper()
	parent = e.launchClaude(t, "lead", domain.LaunchOptions{})
	e.opened(t, parent.ID)
	first, err := e.subsession(t, parent, "first", "", testBaseCommit)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, first.ID)
	e.waitSpares(t)
	return parent, e.subsessionSpares(t)[0]
}

// subsessionSpares waits for the member's spares and returns those of their
// next subsessions, the one taken first in front.
func (e *testEnv) subsessionSpares(t *testing.T) []domain.RunID {
	t.Helper()
	e.waitSpare(t)
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	var runs []domain.RunID
	for target, slot := range e.sched.members[e.member.ID].slots {
		if target.subsession {
			for _, sp := range slot.spares {
				runs = append(runs, sp.run)
			}
		}
	}
	if len(runs) == 0 {
		t.Fatal("the member has no spare for a subsession")
	}
	return runs
}

// reserve reserves the lead's spare for its next subsession.
func (e *testEnv) reserve(t *testing.T, parent *domain.Run, spare domain.RunID) {
	t.Helper()
	if got := e.reserveFor(t, parent, e.child(parent, "", "", testBaseCommit)); got != spare {
		t.Fatalf("reserved %q for the lead's next subsession, want its spare %s", got, spare)
	}
}

// A lead's subsessions have a spare of their own, started as a subsession
// of that lead from its branch. The next one is reserved under the spare's
// session ID, and its launch claims the spare at the lead's newer commit.
func TestASubsessionClaimsTheSpareItWasReservedUnder(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	parent, spare := leadWithSpare(t, e)
	if own := e.launchClaude(t, "not a subsession", domain.LaunchOptions{}); own.ID == spare {
		t.Fatal("a launch that is no subsession claimed the spare made for one")
	}
	e.waitSpares(t)
	e.reserve(t, parent, spare)
	vm := e.rt.byName(string(spare))
	if vm.spec.Env[coordtransport.SubsessionEnv] != "1" {
		t.Fatalf("%s is %q in the spare, want 1", coordtransport.SubsessionEnv, vm.spec.Env[coordtransport.SubsessionEnv])
	}
	agent := e.agentOf(t, rt.all(), spare)
	if opened := agent.conversations(); opened != 0 {
		t.Fatalf("the waiting spare's agent was told of %d conversations, want none before a launch claims it", opened)
	}
	second, err := e.subsession(t, parent, "second", spare, movedBaseCommit)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != spare || second.ParentRunID != parent.ID || second.BaseCommit != movedBaseCommit {
		t.Fatalf("the subsession is %s of %s at %s, want the spare %s of %s at the lead's newer commit", second.ID, second.ParentRunID, second.BaseCommit, spare, parent.ID)
	}
	e.opened(t, spare)
	// The conversation the claim opens is the subsession's: its
	// instructions name the lead.
	instructions := e.sched.runInstructions(coordhooks.Guide{RunID: string(spare), Parent: string(parent.ID), Role: coordhooks.RoleInteractive, Wake: true, Questions: true, CLI: coordhooks.NewCLI, Dir: coordtransport.CloudfieldMountDir})
	meta, _ := agent.sessionNew(t)
	if system, _ := meta["systemPrompt"].(map[string]any); system["append"] != instructions || agent.conversations() != 1 {
		t.Fatalf("the claimed spare's agent opened its conversation with %v, want once with instructions that name the lead %s", meta, parent.ID)
	}
	if prompts := agent.prompts(t); len(prompts) != 1 || !slices.Equal(textOf(prompts[0]), []string{"review"}) {
		t.Fatalf("prompts %+v, want the subsession's task", prompts)
	}
}

// agentOf returns what the server wrote to the agent in run's sandbox.
func (e *testEnv) agentOf(t *testing.T, agents []*acpExec, run domain.RunID) *acpWire {
	t.Helper()
	cid := e.cid(t, run)
	for _, exec := range agents {
		if exec.identity.ContainerID == cid {
			return &exec.wire
		}
	}
	t.Fatalf("no agent started in the sandbox of %s", run)
	return nil
}

// conversations returns how many conversations the server had the agent
// open.
func (w *acpWire) conversations() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return bytes.Count(w.data.Bytes(), []byte(`"method":"`+acp.AgentMethodSessionNew+`"`))
}

// A subsession whose spare differs by its launch is told so at once, while
// the spare is still being removed: its caller holds the server's launch
// lock. Launched again once the spare is gone, it starts cold under the
// session ID it was reserved under.
func TestASubsessionThatMissesItsSpareStartsUnderTheSameID(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	parent, spare := leadWithSpare(t, e)
	e.reserve(t, parent, spare)
	vm := e.cid(t, spare)
	removal := make(chan struct{})
	rt.cacheMu.Lock()
	rt.heldVM, rt.destroyGate = vm, removal
	rt.cacheMu.Unlock()
	release := sync.OnceFunc(func() { close(removal) })
	defer release()
	if err := e.db.SetWorkspaceEnvironment(t.Context(), e.ws.ID, domain.WorkspaceEnvironment{Variables: map[string]string{"WS": "2"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.subsession(t, parent, "second", spare, testBaseCommit); !e.sched.SpareMissed(err) {
		t.Fatalf("the launch that missed its spare, whose removal has not ended: %v, want it told of the miss", err)
	}
	release()
	e.sched.AwaitSpare(t.Context(), spare)
	second, err := e.subsession(t, parent, "second", spare, testBaseCommit)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != spare || second.Spare || e.cid(t, spare) == vm {
		t.Fatalf("the subsession is %s in VM %s, want a new session under the spare's ID %s", second.ID, e.cid(t, spare), spare)
	}
	waitItems(t, e.sched, second.ID, "the cold subsession's turn", turnEnded("end_turn", 1))
}

// A reserved spare whose subsession never starts is removed, and the lead's
// later subsessions have a spare again.
func TestAReservedSpareIsDroppedAndTheLeadGetsAnother(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	parent, spare := leadWithSpare(t, e)
	e.reserve(t, parent, spare)
	e.sched.DropReservedSpare(e.member.ID, spare)
	waitFor(t, "the dropped spare to go", func() bool {
		_, err := e.sched.cfg.Store.GetRun(t.Context(), spare)
		return errors.Is(err, store.ErrNotFound)
	})
	third, err := e.subsession(t, parent, "third", "", testBaseCommit)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, third.ID)
	waitFor(t, "another spare for the lead's subsessions", func() bool {
		return e.reserveFor(t, parent, e.child(parent, "", "", testBaseCommit)) != ""
	})
}

// A launch no spare can stand in for leaves the member's spare of that
// kind, which their next launch claims.
func TestALaunchNoSpareStandsInForLeavesTheSpare(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	issue := e.launchClaude(t, "fix the issue", domain.LaunchOptions{LinearIssueURL: "https://linear.app/acme/issue/ENG-1"})
	if issue.ID == spare {
		t.Fatal("a launch for a Linear issue claimed the spare")
	}
	e.opened(t, issue.ID)
	if again := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); again.ID != spare {
		t.Fatalf("the next launch made %s, want the spare %s the launch for an issue left", again.ID, spare)
	}
}

// The server's own upkeep holds a member's cache lock for a moment: a cache
// sweep, which every start of the server runs, and each session of theirs
// that ends. A member's own launch that finds the lock held waits that long
// for it, and claims the spare.
func TestALaunchThatFindsTheCachesBusyForAMomentClaimsTheSpare(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	time.AfterFunc(claimLockWait/10, e.cfg.Homes.LockCaches(e.member.ID))
	if claimed := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); claimed.ID != spare {
		t.Fatalf("the launch made %s, want the spare %s once the caches were free", claimed.ID, spare)
	}
}

// The wait is for a spare the launch could claim: its caller holds the
// server's launch lock meanwhile. A launch of a kind the member has no spare
// for looks for none, and does not wait for their cache lock.
func TestALaunchWithNoSpareOfItsKindDoesNotWaitForTheCaches(t *testing.T) {
	logs := captureLog(t)
	e, _ := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	other := &domain.Workspace{Name: "other", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	unlock := sync.OnceFunc(e.cfg.Homes.LockCaches(e.member.ID))
	defer unlock()
	admitted, launched := make(chan struct{}), make(chan error, 1)
	var cold *domain.Run
	go func() {
		var err error
		cold, err = e.sched.LaunchWithOptions(context.Background(), other.ID, e.member.ID, e.member.ID, "say pong there", "claude", domain.LaunchACP,
			domain.LaunchOptions{Admitted: func() { close(admitted) }})
		launched <- err
	}()
	select {
	case <-admitted:
	case err := <-launched:
		t.Fatalf("the launch with the caches busy: %v", err)
	}
	logs.mu.Lock()
	logged := logs.buf.String()
	logs.mu.Unlock()
	if strings.Contains(logged, "scheduler: launch left the spare sessions") {
		t.Fatalf("the launch waited for the caches and left a spare, and the member has none of its kind:\n%s", logged)
	}
	unlock()
	if err := <-launched; err != nil {
		t.Fatal(err)
	}
	e.opened(t, cold.ID)
	if again := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); again.ID != spare {
		t.Fatalf("the next launch in the first workspace made %s, want its spare %s", again.ID, spare)
	}
}

// Another launch of the member's holds their cache lock through its VM's
// boot and its workspace's setup, far longer than the wait. A launch made
// meanwhile tries the lock once and starts cold: its caller holds the
// server's launch lock while it waits. It leaves the spare, which the
// member's next launch claims.
func TestALaunchDuringAnotherOfTheMembersDoesNotWaitForTheCaches(t *testing.T) {
	logs := captureLog(t)
	e, rt := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	other := &domain.Workspace{Name: "other", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	booting, boot := rt.holdColdStart()
	defer boot()
	type made struct {
		run *domain.Run
		err error
	}
	launch := func(ws domain.WorkspaceID, task string, admitted chan struct{}) chan made {
		done := make(chan made, 1)
		go func() {
			run, err := e.sched.LaunchWithOptions(context.Background(), ws, e.member.ID, e.member.ID, task, "claude", domain.LaunchACP,
				domain.LaunchOptions{Admitted: func() { close(admitted) }})
			done <- made{run, err}
		}()
		return done
	}
	first := launch(other.ID, "say pong there", make(chan struct{}))
	select {
	case <-booting:
	case m := <-first:
		t.Fatalf("the launch in the other workspace ended before its VM started: %v", m.err)
	}
	admitted := make(chan struct{})
	second := launch(e.ws.ID, "say pong meanwhile", admitted)
	select {
	case <-admitted:
	case m := <-second:
		t.Fatalf("the launch during another of the member's: %v", m.err)
	}
	logs.mu.Lock()
	logged := logs.buf.String()
	logs.mu.Unlock()
	if !strings.Contains(logged, `msg="scheduler: launch left the spare sessions"`) || !strings.Contains(logged, " waited=0s") {
		t.Fatalf("the launch during another of the member's did not leave the spare without a wait for their caches:\n%s", logged)
	}
	boot()
	for _, done := range []chan made{first, second} {
		m := <-done
		if m.err != nil || m.run.ID == spare {
			t.Fatalf("a launch made %v, %v; want a session of its own", m.run, m.err)
		}
		e.opened(t, m.run.ID)
	}
	if again := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); again.ID != spare {
		t.Fatalf("the next launch made %s, want the spare %s the launches left", again.ID, spare)
	}
}

// A claim waits no longer than that for its member's cache lock. A launch
// that finds it held, as by another start of the member's, runs cold and
// leaves the spare, which their next launch claims.
func TestALaunchThatFindsTheCachesBusyLeavesTheSpare(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	unlock := sync.OnceFunc(e.cfg.Homes.LockCaches(e.member.ID))
	defer unlock()
	created, launched := make(chan domain.RunID, 1), make(chan error, 1)
	go func() {
		_, err := e.sched.LaunchWithOptions(context.Background(), e.ws.ID, e.member.ID, e.member.ID, "say pong while busy", "claude", domain.LaunchACP,
			domain.LaunchOptions{Created: func(id domain.RunID) { created <- id }})
		launched <- err
	}()
	var cold domain.RunID
	select {
	case cold = <-created:
	case err := <-launched:
		t.Fatalf("the launch with the caches busy: %v", err)
	}
	unlock()
	if err := <-launched; err != nil || cold == spare {
		t.Fatalf("the launch with the caches busy made %s, %v; want a session of its own", cold, err)
	}
	e.opened(t, cold)
	if again := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); again.ID != spare {
		t.Fatalf("the next launch made %s, want the spare %s the busy launch left", again.ID, spare)
	}
}

// A subsession that finds the caches busy leaves its spare too, and is told
// so at once: its caller holds the server's launch lock, and waits for the
// caches with that released. Its launch is tried again once they are free,
// and claims the spare.
func TestASubsessionThatFindsTheCachesBusyClaimsItsSpareOnceTheyAreFree(t *testing.T) {
	e, _ := newSpareEnv(t)
	parent, spare := leadWithSpare(t, e)
	e.reserve(t, parent, spare)
	vm := e.cid(t, spare)
	unlock := sync.OnceFunc(e.cfg.Homes.LockCaches(e.member.ID))
	defer unlock()
	began := time.Now()
	if _, err := e.subsession(t, parent, "second", spare, testBaseCommit); !e.sched.SpareMissed(err) {
		t.Fatalf("the launch with the caches busy: %v, want it told to come back for its spare", err)
	}
	if waited := time.Since(began); waited >= claimLockWait {
		t.Fatalf("the launch with the caches busy returned after %s, want it not to wait %s for them", waited, claimLockWait)
	}
	free := make(chan struct{})
	go func() {
		e.sched.AwaitSpare(context.Background(), spare)
		close(free)
	}()
	select {
	case <-free:
		t.Fatal("the subsession was to be launched again while the caches were busy")
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	<-free
	second, err := e.subsession(t, parent, "second", spare, testBaseCommit)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != spare || e.cid(t, spare) != vm {
		t.Fatalf("the subsession is %s in VM %s, want its spare %s in VM %s", second.ID, e.cid(t, spare), spare, vm)
	}
}

// onGetRun is a store that calls hook before it reads a session.
type onGetRun struct {
	storetest.Unscoped
	hook *atomic.Pointer[func(domain.RunID)]
}

func (o onGetRun) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if hook := o.hook.Load(); hook != nil {
		(*hook)(id)
	}
	return o.Unscoped.GetRun(ctx, id)
}

// A start of the member's that takes their cache lock once a launch has
// found it free, as a cache sweep or a spare's removal does for a moment,
// waits for the claim: the launch claims the spare and does not remove it.
func TestALaunchClaimsTheSpareWhenTheCachesTurnBusyDuringItsClaim(t *testing.T) {
	t.Parallel()
	hook := &atomic.Pointer[func(domain.RunID)]{}
	e, _ := newSpareEnv(t, func(cfg *Config) { cfg.Store = onGetRun{Unscoped: cfg.Store.(storetest.Unscoped), hook: hook} })
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	var tried, took atomic.Bool
	release := make(chan struct{})
	defer close(release)
	busy := func(id domain.RunID) {
		if id != spare || tried.Swap(true) {
			return
		}
		unlock, ok := e.cfg.Homes.TryLockCaches(e.member.ID)
		if !ok {
			return
		}
		took.Store(true)
		go func() {
			select {
			case <-release:
			case <-time.After(200 * time.Millisecond):
			}
			unlock()
		}()
	}
	hook.Store(&busy)
	claimed := e.launchClaude(t, "say pong again", domain.LaunchOptions{})
	hook.Store(nil)
	if !tried.Load() {
		t.Fatal("the launch never read its spare")
	}
	if took.Load() {
		t.Fatal("another holder took the cache lock while the launch compared its spare")
	}
	if claimed.ID != spare {
		t.Fatalf("the launch made %s, want the spare %s (the cache lock was taken during its claim: %v)", claimed.ID, spare, took.Load())
	}
}

// The permission tier decides whether a checkout holds its own object files
// (createCheckouts), and is part of a spare's kind: a spare is made with its
// tier's checkout, and only a launch of that tier claims it.
func TestASpareHasItsTiersCheckoutAndOnlyThatTierClaimsIt(t *testing.T) {
	saved := serverUnprivileged
	serverUnprivileged = false
	t.Cleanup(func() { serverUnprivileged = saved })
	// An Isolated session is behind the egress proxy.
	e, _ := newSpareEnv(t, func(cfg *Config) { cfg.Egress = fakeEgress{} })
	copied := func(run domain.RunID) bool {
		e.git.mu.Lock()
		defer e.git.mu.Unlock()
		return e.git.copied[run]
	}
	isolated := domain.LaunchOptions{Permission: domain.PermissionIsolated}
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	own := e.waitSpare(t)
	if !copied(own) {
		t.Fatalf("the default tier's spare %s shares its object files with the workspace's repository", own)
	}
	first := e.launchClaude(t, "say pong isolated", isolated)
	if first.ID == own || copied(first.ID) {
		t.Fatalf("the Isolated launch is %s with its own object files %v, want a session other than the default tier's spare %s that shares them", first.ID, copied(first.ID), own)
	}
	e.opened(t, first.ID)
	var shared domain.RunID
	waitFor(t, "a spare of each tier", func() bool {
		if e.spare() == "" {
			return false
		}
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		for target, slot := range e.sched.members[e.member.ID].slots {
			if target.permission == domain.PermissionIsolated && len(slot.spares) > 0 {
				shared = slot.spares[0].run
			}
		}
		return shared != ""
	})
	if copied(shared) {
		t.Fatalf("the Isolated tier's spare %s holds its own object files", shared)
	}
	if run := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); run.ID != own {
		t.Fatalf("the default tier's launch is %s, want its spare %s", run.ID, own)
	}
	if run := e.launchClaude(t, "say pong isolated again", isolated); run.ID != shared {
		t.Fatalf("the Isolated launch is %s, want its spare %s", run.ID, shared)
	}
}
