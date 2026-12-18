package hostvm

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

const (
	teamA teamkey.Key = "taaaaaaaaaaaa"
	teamB teamkey.Key = "tbbbbbbbbbbbb"
)

type linkTeam struct{}

// onLink is a call's context as a link checked for team hands it over.
func onLink(t *testing.T, team teamkey.Key) context.Context {
	return context.WithValue(t.Context(), linkTeam{}, team)
}

// linkIdentity answers from the link alone; a context of no checked link
// has no team.
func linkIdentity(ctx context.Context) (teamkey.Key, error) {
	team, ok := ctx.Value(linkTeam{}).(teamkey.Key)
	if !ok {
		return "", errors.New("the link is closed")
	}
	return team, nil
}

type teamsFixture struct {
	t      *testing.T
	dir    string
	engine *fakeEngine
	egress *fakeEgress
	holds  *fakeHolds
	teams  *Teams
	// gate, when set, is why the gate is shut. inGate is the keys that
	// hold it, and gated every key it let through.
	gateMu sync.Mutex
	gate   error
	inGate []string
	gated  []string
}

func (f *teamsFixture) enter(key string) (func(), error) {
	f.gateMu.Lock()
	defer f.gateMu.Unlock()
	if f.gate != nil {
		return nil, f.gate
	}
	f.inGate, f.gated = append(f.inGate, key), append(f.gated, key)
	return func() {
		f.gateMu.Lock()
		defer f.gateMu.Unlock()
		f.inGate = slices.DeleteFunc(f.inGate, func(k string) bool { return k == key })
	}, nil
}

func (f *teamsFixture) shut(err error) {
	f.gateMu.Lock()
	defer f.gateMu.Unlock()
	f.gate = err
}

func (f *teamsFixture) holding() []string {
	f.gateMu.Lock()
	defer f.gateMu.Unlock()
	return slices.Clone(f.inGate)
}

func newTeamsFixture(t *testing.T) *teamsFixture {
	f := &teamsFixture{t: t, dir: t.TempDir(), engine: &fakeEngine{vms: map[string]*vm.VM{}},
		egress: &fakeEgress{lists: map[string]*hostpb.EgressRequest{}}, holds: newFakeHolds()}
	f.open()
	return f
}

func (f *teamsFixture) open() {
	f.teams = NewTeams(f.engine, f.egress, f.holds, func() scheduler.MachineStatus { return roomy }, f.dir, linkIdentity, f.enter)
	f.t.Cleanup(func() { _ = f.teams.Close() })
}

func (f *teamsFixture) call(team teamkey.Key, req *hostpb.CallRequest) *hostpb.CallReply {
	f.t.Helper()
	reply, err := f.teams.Call(onLink(f.t, team), req)
	if err != nil {
		f.t.Fatal(err)
	}
	return reply
}

// start admits, creates and boots run for team with the same call IDs,
// generation and sequence whichever team asks, and returns the create's
// answer.
func (f *teamsFixture) start(team teamkey.Key, run, image string) *hostpb.CallReply {
	f.t.Helper()
	admitted := f.call(team, &hostpb.CallRequest{OpId: "op-admit", RunId: run, Op: "admit", Generation: 1, Seq: 1})
	if admitted.GetStatus() != hostcall.StatusDone {
		f.t.Fatalf("admit = %v", admitted)
	}
	spec := hostSpec(run)
	spec.Image, spec.Env = image, append(spec.Env, "OWNER="+team.String())
	spec.EgressList.WorkspaceId = "ws-1"
	created := f.call(team, &hostpb.CallRequest{OpId: "op-create", RunId: run, Op: "create", Generation: 1, Seq: 2, Spec: spec, Reservation: admitted.GetReservation()})
	if created.GetStatus() != hostcall.StatusDone {
		f.t.Fatalf("create = %v", created)
	}
	if booted := f.call(team, &hostpb.CallRequest{OpId: "op-boot", RunId: run, Op: "boot", Generation: 1, Seq: 3}); booted.GetStatus() != hostcall.StatusDone {
		f.t.Fatalf("boot = %v", booted)
	}
	return created
}

func (f *teamsFixture) list(team teamkey.Key) []*hostpb.VMState {
	f.t.Helper()
	reply, err := f.teams.List(onLink(f.t, team), &hostpb.ListRequest{})
	if err != nil {
		f.t.Fatal(err)
	}
	return reply.GetVms()
}

func TestTwoTeamsUseOneSessionCallAndGenerationApart(t *testing.T) {
	f := newTeamsFixture(t)
	a := f.start(teamA, "run-1", "image/a:1")
	b := f.start(teamB, "run-1", "image/b:1")
	if a.GetState().GetImage() != "image/a:1" || b.GetState().GetImage() != "image/b:1" || a.GetRepeat() || b.GetRepeat() {
		t.Fatalf("each team's create answers with its own VM: %v, %v", a, b)
	}
	for _, key := range []string{"taaaaaaaaaaaa-run-1", "tbbbbbbbbbbbb-run-1"} {
		if _, err := f.engine.State(t.Context(), key); err != nil {
			t.Fatalf("the engine has no VM %s: %v", key, err)
		}
	}
	for team, image := range map[teamkey.Key]string{teamA: "image/a:1", teamB: "image/b:1"} {
		vms := f.list(team)
		if len(vms) != 1 || vms[0].GetRunId() != "run-1" || vms[0].GetImage() != image || vms[0].GetGeneration() != 1 {
			t.Fatalf("team %s lists %v", team, vms)
		}
		// The secret variable is listed by its name alone.
		if want := []string{"AETHER_RUN_ID=run-1", "OWNER=" + team.String(), "TOKEN"}; !slices.Equal(vms[0].GetEnv(), want) {
			t.Fatalf("team %s lists the environment %q, want %q", team, vms[0].GetEnv(), want)
		}
	}

	// One workspace ID is two workspaces: neither list is the other's.
	for _, key := range []string{"taaaaaaaaaaaa-run-1", "tbbbbbbbbbbbb-run-1"} {
		team, _, _ := strings.Cut(key, "-")
		if l := f.egress.lists[key]; l == nil || l.GetWorkspaceId() != team+"-ws-1" {
			t.Fatalf("egress list %s = %v", key, l)
		}
	}

	// A hold, a newer list and an end of team A's session leave team B's
	// as it was.
	if held := f.call(teamA, &hostpb.CallRequest{OpId: "op-hold", RunId: "run-1", Op: "hold", Generation: 1, Seq: 4, HoldReason: "admin"}); held.GetStatus() != hostcall.StatusDone || !held.GetState().GetFrozen() {
		t.Fatalf("hold = %v", held)
	}
	if vms := f.list(teamB); vms[0].GetFrozen() || len(vms[0].GetHolds()) != 0 {
		t.Fatalf("team B's VM after team A's hold: %v", vms[0])
	}
	if _, err := f.teams.Egress(onLink(t, teamA), &hostpb.EgressRequest{RunId: "run-1", WorkspaceId: "ws-1", Generation: 1, Version: 9, Hosts: []string{"a.example"}}); err != nil {
		t.Fatal(err)
	}
	if l := f.egress.lists["tbbbbbbbbbbbb-run-1"]; l.GetVersion() != 3 {
		t.Fatalf("team B's list after team A's push: %v", l)
	}
	if ended := f.call(teamA, &hostpb.CallRequest{OpId: "op-end", RunId: "run-1", Op: "end", Generation: 1, Seq: 5}); ended.GetStatus() != hostcall.StatusDone || !ended.GetState().GetExited() {
		t.Fatalf("end = %v", ended)
	}
	if f.egress.has("taaaaaaaaaaaa-run-1") || !f.egress.has("tbbbbbbbbbbbb-run-1") {
		t.Fatalf("an end drops its own team's list only: %v", f.egress.lists)
	}
	if vms := f.list(teamB); vms[0].GetExited() || !vms[0].GetBooted() {
		t.Fatalf("team B's VM after team A's end: %v", vms[0])
	}
	for _, c := range f.engine.called() {
		if op, key, _ := strings.Cut(c, " "); (op == "end" || op == "freeze") && key != "taaaaaaaaaaaa-run-1" {
			t.Fatalf("engine call %q reached another team's VM", c)
		}
	}
}

func TestARestartAnswersEachTeamFromItsOwnJournal(t *testing.T) {
	f := newTeamsFixture(t)
	f.start(teamA, "run-1", "image/a:1")
	f.start(teamB, "run-1", "image/b:1")
	// The journal keeps an answer without its VM's state, so the teams'
	// answers are told apart by the reservations their admits were given.
	admit := &hostpb.CallRequest{OpId: "op-admit", RunId: "run-1", Op: "admit", Generation: 1, Seq: 1}
	tokens := map[teamkey.Key][]byte{teamA: f.call(teamA, admit).GetReservation(), teamB: f.call(teamB, admit).GetReservation()}
	if len(tokens[teamA]) == 0 || bytes.Equal(tokens[teamA], tokens[teamB]) {
		t.Fatalf("the two admits' reservations: %x, %x", tokens[teamA], tokens[teamB])
	}
	if err := f.teams.Close(); err != nil {
		t.Fatal(err)
	}
	before := len(f.engine.called())
	f.open()

	for _, team := range []teamkey.Key{teamA, teamB} {
		// The call again, then the question alone: both are answered
		// from what this team's admit wrote.
		for _, req := range []*hostpb.CallRequest{admit, {OpId: "op-admit", RunId: "run-1", Generation: 1, Seq: 1}} {
			if reply := f.call(team, req); !reply.GetRepeat() || reply.GetStatus() != hostcall.StatusDone || !bytes.Equal(reply.GetReservation(), tokens[team]) {
				t.Fatalf("team %s: repeat of op-admit = %v", team, reply)
			}
		}
		if vms := f.list(team); len(vms) != 1 || vms[0].GetGeneration() != 1 || vms[0].GetSeq() != 3 {
			t.Fatalf("team %s lists %v after the restart", team, vms)
		}
	}
	if after := f.engine.called(); len(after) != before {
		t.Fatalf("a repeat reached the engine: %v", after[before:])
	}

	// A call only team A made is unknown on team B's link.
	f.call(teamA, &hostpb.CallRequest{OpId: "op-only-a", RunId: "run-1", Op: "pause", Generation: 1, Seq: 4})
	if reply := f.call(teamB, &hostpb.CallRequest{OpId: "op-only-a", RunId: "run-1", Generation: 1, Seq: 4}); reply.GetRepeat() || reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("team B asking for team A's call = %v", reply)
	}
	if vms := f.list(teamB); vms[0].GetPaused() {
		t.Fatal("team A's pause paused team B's VM")
	}
}

func TestACallWithNoCheckedTeamReachesNothing(t *testing.T) {
	f := newTeamsFixture(t)
	f.start(teamA, "run-1", "image/a:1")
	before := f.engine.called()
	for name, ctx := range map[string]context.Context{
		"no link":      t.Context(),
		"the zero key": onLink(t, ""),
		"not a key":    onLink(t, "taaaaaaaaaaaa-run"),
		"a path":       onLink(t, "../taaaaaaaaaaa"),
	} {
		// The request naming a team changes nothing: identity is the link's.
		req := &hostpb.CallRequest{OpId: "op-end", RunId: "run-1", Op: "end", Generation: 1, Seq: 9}
		if _, err := f.teams.Call(ctx, req); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("%s: Call = %v", name, err)
		}
		if _, err := f.teams.List(ctx, &hostpb.ListRequest{}); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("%s: List = %v", name, err)
		}
		if _, err := f.teams.Egress(ctx, &hostpb.EgressRequest{RunId: "run-1"}); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("%s: Egress = %v", name, err)
		}
		if _, err := f.teams.Group(ctx, &hostpb.GroupRequest{Action: "thaw"}); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("%s: Group = %v", name, err)
		}
	}
	if after := f.engine.called(); !slices.Equal(before, after) {
		t.Fatalf("a refused call reached the engine: %v", after[len(before):])
	}
	entries, err := os.ReadDir(filepath.Join(f.dir, "teams"))
	if err != nil || len(entries) != 1 || entries[0].Name() != teamA.String() {
		t.Fatalf("a refused call left something under teams/: %v, %v", entries, err)
	}
}

func TestEveryTeamStartsInTheMachinesOneRoom(t *testing.T) {
	f := newTeamsFixture(t)
	admit := func(team teamkey.Key, run string) *hostpb.CallReply {
		return f.call(team, &hostpb.CallRequest{OpId: "op-admit-" + run, RunId: run, Op: "admit", Generation: 1, Seq: 1})
	}
	// roomy has room for four starts.
	release, err := f.teams.Reserve(512 << 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []struct {
		team teamkey.Key
		run  string
	}{{teamA, "run-1"}, {teamB, "run-1"}, {teamA, "run-2"}} {
		if reply := admit(a.team, a.run); reply.GetStatus() != hostcall.StatusDone {
			t.Fatalf("admit %s %s = %v", a.team, a.run, reply)
		}
	}
	if reply := admit(teamB, "run-2"); reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("a fifth VM was admitted: %v", reply)
	}
	// Team B's destroy of its run-1 frees one place and leaves team A's
	// reservation for the same session ID held.
	f.call(teamB, &hostpb.CallRequest{OpId: "op-destroy", RunId: "run-1", Op: "destroy", Generation: 1, Seq: 2})
	if reply := admit(teamB, "run-3"); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("admit after a destroy = %v", reply)
	}
	if reply := admit(teamA, "run-4"); reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("team B's destroy freed team A's reservation: %v", reply)
	}
	release()
	if reply := admit(teamA, "run-5"); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("admit after the other VM left = %v", reply)
	}
}

func TestATeamListsOnlyItsOwnSessionVMs(t *testing.T) {
	f := newTeamsFixture(t)
	f.start(teamA, "run-1", "image/a:1")
	for _, key := range []string{"run-1", "bare-taaaaaaaaaaaa-run-1", "taaaaaaaaaaaab-run-1", "tlocal-run-1", "taaaaaaaaaaaa-terminal-1"} {
		f.engine.vms[key] = &vm.VM{Key: key}
	}
	if vms := f.list(teamA); len(vms) != 1 || vms[0].GetRunId() != "run-1" || vms[0].GetImage() != "image/a:1" {
		t.Fatalf("team A lists %v", vms)
	}
	if vms := f.list(teamkey.Local); len(vms) != 1 || vms[0].GetRunId() != "run-1" || vms[0].GetImage() != "" {
		t.Fatalf("the local team lists %v", vms)
	}
}

func TestASessionIDTheEngineCannotNameForTheTeamIsRefused(t *testing.T) {
	f := newTeamsFixture(t)
	long := "run-" + strings.Repeat("a", 46)
	if !runPattern.MatchString(long) || len("taaaaaaaaaaaa-"+long) != maxKey+1 {
		t.Fatal("the test's ID is not one past the bound")
	}
	for _, run := range []string{long, "taaaaaaaaaaaa-run-1", "run-1/../x", ""} {
		reply := f.call(teamA, &hostpb.CallRequest{OpId: "op-admit", RunId: run, Op: "admit", Generation: 1, Seq: 1})
		if reply.GetStatus() != hostcall.StatusRefused {
			t.Fatalf("admit of %q = %v", run, reply)
		}
	}
	if reply := f.call(teamA, &hostpb.CallRequest{OpId: "op-admit", RunId: long[:len(long)-1], Op: "admit", Generation: 1, Seq: 1}); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("admit at the bound = %v", reply)
	}
}

func TestOnlyTheLocalTeamFreezesAndThawsTheMachinesGroup(t *testing.T) {
	f := newTeamsFixture(t)
	for _, action := range []string{"freeze", "thaw"} {
		if _, err := f.teams.Group(onLink(t, teamA), &hostpb.GroupRequest{Action: action}); status.Code(err) != codes.Unimplemented {
			t.Fatalf("team A's %s = %v", action, err)
		}
	}
	if reply, err := f.teams.Group(onLink(t, teamkey.Local), &hostpb.GroupRequest{Action: "freeze"}); err != nil || !reply.GetFrozen() {
		t.Fatalf("the local team's freeze = %v, %v", reply, err)
	}
	if reply, err := f.teams.Group(onLink(t, teamA), &hostpb.GroupRequest{Action: "state"}); err != nil || !reply.GetFrozen() {
		t.Fatalf("team A's state = %v, %v", reply, err)
	}
}

func TestOneTeamsUnreadableJournalRefusesThatTeamAlone(t *testing.T) {
	f := newTeamsFixture(t)
	bad := filepath.Join(f.dir, "teams", teamB.String(), "host")
	if err := os.MkdirAll(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "generations.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.teams.List(onLink(t, teamB), &hostpb.ListRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("team B's list = %v", err)
	}
	f.start(teamA, "run-1", "image/a:1")
	if err := os.Remove(filepath.Join(bad, "generations.json")); err != nil {
		t.Fatal(err)
	}
	if vms := f.list(teamB); len(vms) != 0 {
		t.Fatalf("team B lists %v", vms)
	}
}

// The machine's gate is one for every team: shut, no team starts a VM, and
// a create holds it under the engine's key, which two teams' equal runs
// do not share.
func TestOneGateIsShutForEveryTeam(t *testing.T) {
	f := newTeamsFixture(t)
	admit := func(team teamkey.Key) *hostpb.CallReply {
		return f.call(team, &hostpb.CallRequest{OpId: "op-admit", RunId: "run-1", Op: "admit", Generation: 1, Seq: 1})
	}
	create := func(team teamkey.Key, admitted *hostpb.CallReply) *hostpb.CallReply {
		return f.call(team, &hostpb.CallRequest{OpId: "op-create", RunId: "run-1", Op: "create", Generation: 1, Seq: 2, Spec: hostSpec("run-1"), Reservation: admitted.GetReservation()})
	}
	a := admit(teamA)
	if a.GetStatus() != hostcall.StatusDone || len(f.holding()) != 0 {
		t.Fatalf("admit = %v, gate held by %v", a, f.holding())
	}
	f.shut(errors.New("this machine is draining"))
	if r := admit(teamB); r.GetStatus() != hostcall.StatusRefused || r.GetError() != "this machine is draining" || r.GetReservation() != nil {
		t.Fatalf("admit behind a shut gate = %v", r)
	}
	if r := create(teamA, a); r.GetStatus() != hostcall.StatusRefused || r.GetError() != "this machine is draining" || len(f.engine.vms) != 0 {
		t.Fatalf("create of a start admitted before the gate shut = %v, %d VMs", r, len(f.engine.vms))
	}
	f.shut(nil)

	b := f.call(teamB, &hostpb.CallRequest{OpId: "op-admit-2", RunId: "run-1", Op: "admit", Generation: 1, Seq: 3})
	if b.GetStatus() != hostcall.StatusDone {
		t.Fatalf("admit once the gate opened = %v", b)
	}
	f.engine.creating = make(chan struct{})
	done := make(chan *hostpb.CallReply, 1)
	go func() {
		done <- f.call(teamB, &hostpb.CallRequest{OpId: "op-create-2", RunId: "run-1", Op: "create", Generation: 1, Seq: 4, Spec: hostSpec("run-1"), Reservation: b.GetReservation()})
	}()
	<-f.engine.creating
	if got := f.holding(); !slices.Equal(got, []string{teamB.String() + "-run-1"}) {
		t.Fatalf("gate held by %v while the VM is being made", got)
	}
	f.engine.creating <- struct{}{}
	if r := <-done; r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", r)
	}
	if got := f.holding(); len(got) != 0 {
		t.Fatalf("gate held by %v after the create ended", got)
	}
	if !slices.Contains(f.gated, teamA.String()+"-run-1") {
		t.Errorf("gate saw %v", f.gated)
	}
}

func TestACallActsOnlyOnTheGenerationItNames(t *testing.T) {
	f := newTeamsFixture(t)
	f.start(teamA, "run-1", "image/a:1")
	f.start(teamB, "run-1", "image/b:1")
	const key = "taaaaaaaaaaaa-run-1"
	before := f.engine.called()

	// A generation this machine never made: nothing is there to end, and
	// the VM of generation 1 keeps its unit, its list and its holds.
	for i, op := range []string{"end", "destroy"} {
		reply := f.call(teamA, &hostpb.CallRequest{OpId: "op-2-" + op, RunId: "run-1", Op: op, Generation: 2, Seq: int64(i + 1)})
		if reply.GetStatus() != hostcall.StatusDone || reply.GetState() != nil {
			t.Fatalf("%s of generation 2 = %v", op, reply)
		}
	}
	if _, err := f.teams.Egress(onLink(t, teamA), &hostpb.EgressRequest{RunId: "run-1", Generation: 2, Version: 9}); err == nil {
		t.Fatal("an egress list for generation 2 was taken for the VM of generation 1")
	}
	if held := f.call(teamA, &hostpb.CallRequest{OpId: "op-2-hold", RunId: "run-1", Op: "hold", Generation: 2, Seq: 3, HoldReason: "admin"}); held.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("hold of generation 2 = %v", held)
	}
	if after := f.engine.called(); !slices.Equal(before, after) {
		t.Fatalf("a call of another generation reached the engine: %v", after[len(before):])
	}
	if vms := f.list(teamA); len(vms) != 1 || vms[0].GetGeneration() != 1 || vms[0].GetExited() || len(vms[0].GetHolds()) != 0 || f.egress.lists[key].GetVersion() != 3 {
		t.Fatalf("the VM of generation 1 after calls of generation 2: %v, list %v", vms, f.egress.lists[key])
	}

	// The VM is replaced at generation 3. An end and a destroy of
	// generation 1 that arrive late find nothing of theirs, and give up
	// no room the new generation was admitted.
	if reply := f.call(teamA, &hostpb.CallRequest{OpId: "op-1-destroy", RunId: "run-1", Op: "destroy", Generation: 1, Seq: 4}); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("destroy of generation 1 = %v", reply)
	}
	admitted := f.call(teamA, &hostpb.CallRequest{OpId: "op-3-admit", RunId: "run-1", Op: "admit", Generation: 3, Seq: 1})
	for i, op := range []string{"end", "destroy"} {
		reply := f.call(teamA, &hostpb.CallRequest{OpId: "op-1-late-" + op, RunId: "run-1", Op: op, Generation: 1, Seq: int64(5 + i)})
		if reply.GetStatus() != hostcall.StatusDone || reply.GetState() != nil {
			t.Fatalf("late %s of generation 1 = %v", op, reply)
		}
	}
	spec := hostSpec("run-1")
	spec.EgressList.Generation = 3
	if created := f.call(teamA, &hostpb.CallRequest{OpId: "op-3-create", RunId: "run-1", Op: "create", Generation: 3, Seq: 2, Spec: spec, Reservation: admitted.GetReservation()}); created.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create of generation 3 after a late end of generation 1 = %v", created)
	}
	if booted := f.call(teamA, &hostpb.CallRequest{OpId: "op-3-boot", RunId: "run-1", Op: "boot", Generation: 3, Seq: 3}); booted.GetStatus() != hostcall.StatusDone {
		t.Fatalf("boot of generation 3 = %v", booted)
	}
	before = f.engine.called()
	for i, op := range []string{"end", "destroy"} {
		f.call(teamA, &hostpb.CallRequest{OpId: "op-1-later-" + op, RunId: "run-1", Op: op, Generation: 1, Seq: int64(7 + i)})
	}
	if after := f.engine.called(); !slices.Equal(before, after) {
		t.Fatalf("a late call of generation 1 reached the VM of generation 3: %v", after[len(before):])
	}
	if vms := f.list(teamA); len(vms) != 1 || vms[0].GetGeneration() != 3 || vms[0].GetSeq() != 3 || vms[0].GetExited() || !f.egress.has(key) {
		t.Fatalf("the VM of generation 3 after late calls of generation 1: %v", vms)
	}
	// Team B's VM of the same session ID and generation 1 saw none of it.
	if vms := f.list(teamB); len(vms) != 1 || vms[0].GetGeneration() != 1 || vms[0].GetExited() || !vms[0].GetBooted() {
		t.Fatalf("team B's VM: %v", vms)
	}
}
