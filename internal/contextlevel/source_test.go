package contextlevel

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

type fakeTrees struct {
	runs   map[domain.RunID][]TreeRun
	marked map[domain.RunID]bool
	err    error
}

func (f *fakeTrees) TreeRuns(_ context.Context, root domain.RunID) ([]TreeRun, error) {
	return f.runs[root], f.err
}

func (f *fakeTrees) TreeMarked(_ context.Context, root domain.RunID) (bool, error) {
	return f.marked[root], f.err
}

type fakeLogins map[int64][]domain.MemberID

func (f fakeLogins) ForgeMembers(_ context.Context, forge string, userID int64) ([]domain.MemberID, error) {
	if forge != ForgeGitHub {
		return nil, errors.New("unknown forge")
	}
	return f[userID], nil
}

const alice, bob, carol domain.MemberID = "mem-alice", "mem-bob", "mem-carol"

func run(id, root domain.RunID, owner domain.MemberID) *domain.Run {
	return &domain.Run{ID: id, RootRunID: root, MemberID: owner, WorkspaceID: "ws-1"}
}

func aliceTrees() *fakeTrees {
	return &fakeTrees{
		runs: map[domain.RunID][]TreeRun{
			"run-a":  {{ID: "run-a", Member: alice}, {ID: "run-a1", Member: alice}},
			"run-b":  {{ID: "run-b", Member: alice}},
			"run-bo": {{ID: "run-bo", Member: bob}},
			"run-mx": {{ID: "run-mx", Member: alice}, {ID: "run-mx1", Member: bob}},
		},
		marked: map[domain.RunID]bool{},
	}
}

func TestTreeOfOnlyTheMembersSessionsCountsAsOwn(t *testing.T) {
	t.Parallel()
	r := &Resolver{Trees: aliceTrees()}
	got, err := r.Runs(context.Background(), alice, []*domain.Run{run("run-a1", "run-a", alice)})
	if err != nil || got.Level != Own || !slices.Equal(got.Trees, []domain.RunID{"run-a"}) {
		t.Fatalf("Runs(child of alice's tree) = %+v, %v; want own of run-a", got, err)
	}
	got, err = r.Runs(context.Background(), alice, []*domain.Run{run("run-a", "", alice), run("run-b", "", alice)})
	if err != nil || got.Level != Own || !got.Several {
		t.Fatalf("Runs(two own trees) = %+v, %v; want own, several", got, err)
	}
	got, err = r.Runs(context.Background(), alice, nil)
	if err != nil || got.Level != Server {
		t.Fatalf("Runs(none) = %+v, %v; want server", got, err)
	}
}

func TestTreeWithATeammatesSessionCountsAsTeam(t *testing.T) {
	t.Parallel()
	r := &Resolver{Trees: aliceTrees()}
	for _, rn := range []*domain.Run{run("run-bo", "", bob), run("run-mx", "", alice), run("run-unknown", "", alice)} {
		got, err := r.Runs(context.Background(), alice, []*domain.Run{rn})
		if err != nil || got.Level != Team || got.Trees != nil {
			t.Fatalf("Runs(%s) = %+v, %v; want team", rn.ID, got, err)
		}
	}
	got, err := r.Runs(context.Background(), alice, []*domain.Run{run("run-a", "", alice), run("run-bo", "", bob)})
	if err != nil || got.Level != Team {
		t.Fatalf("Runs(own and a teammate's) = %+v, %v; want team, the lowest", got, err)
	}
}

func TestTreeWithATeammatesMessageCountsAsTeam(t *testing.T) {
	t.Parallel()
	trees := aliceTrees()
	trees.marked["run-a"] = true
	r := &Resolver{Trees: trees}
	got, err := r.Runs(context.Background(), alice, []*domain.Run{run("run-a1", "run-a", alice)})
	if err != nil || got.Level != Team {
		t.Fatalf("Runs(a tree with a mark) = %+v, %v; want team", got, err)
	}
	if got, _ := r.Runs(context.Background(), alice, []*domain.Run{run("run-b", "", alice)}); got.Level != Own {
		t.Fatalf("an unmarked tree = %s; want own", got.Level)
	}
}

func TestTreeAnotherMemberControlledCountsAsTeam(t *testing.T) {
	t.Parallel()
	holders := map[domain.RunID]domain.MemberID{"run-a1": bob, "run-b": alice}
	r := &Resolver{Trees: aliceTrees(), Holder: func(id domain.RunID) domain.MemberID { return holders[id] }}
	if got, err := r.Runs(context.Background(), alice, []*domain.Run{run("run-a", "", alice)}); err != nil || got.Level != Team {
		t.Fatalf("a tree whose child bob controls = %+v, %v; want team", got, err)
	}
	if got, err := r.Runs(context.Background(), alice, []*domain.Run{run("run-b", "", alice)}); err != nil || got.Level != Own {
		t.Fatalf("a tree alice controls = %+v, %v; want own", got, err)
	}
}

func TestTreeReadErrorFailsTheResolve(t *testing.T) {
	t.Parallel()
	r := &Resolver{Trees: &fakeTrees{err: errors.New("disk gone")}}
	if _, err := r.Runs(context.Background(), alice, []*domain.Run{run("run-a", "", alice)}); err == nil {
		t.Fatal("a failed tree read resolved")
	}
}

func TestAuthorsResolvePerItem(t *testing.T) {
	t.Parallel()
	trees := aliceTrees()
	trees.runs["run-mk"] = []TreeRun{{ID: "run-mk", Member: alice}}
	trees.marked["run-mk"] = true
	r := &Resolver{Trees: trees}
	cases := []struct {
		name    string
		authors []Author
		want    Level
		several bool
	}{
		{"alice's note", []Author{{Member: alice}}, Own, true},
		{"alice's words in her tree", []Author{{Member: alice, Run: run("run-a", "", alice)}}, Own, false},
		{"alice's session's words", []Author{{Run: run("run-a1", "run-a", alice)}}, Own, false},
		{"bob's note", []Author{{Member: alice}, {Member: bob}}, Team, false},
		{"bob's session's words", []Author{{Run: run("run-bo", "", bob)}}, Team, false},
		{"a connector", []Author{{Member: alice}, {Connector: true}}, Outside, false},
		{"the Assistant in alice's tree", []Author{{Assistant: true, Run: run("run-a", "", alice)}}, Own, false},
		{"the Assistant in bob's tree", []Author{{Assistant: true, Run: run("run-bo", "", bob)}}, Team, false},
		{"the Assistant posting as alice in bob's tree", []Author{{Member: alice, Assistant: true, Run: run("run-bo", "", bob)}}, Team, false},
		{"the Assistant posting as alice in her marked tree", []Author{{Member: alice, Assistant: true, Run: run("run-mk", "", alice)}}, Team, false},
		{"the Assistant posting as alice in her own tree", []Author{{Member: alice, Assistant: true, Run: run("run-a", "", alice)}}, Own, false},
		{"the Assistant with no session", []Author{{Member: alice, Assistant: true}}, Team, false},
		{"nobody", []Author{{}}, Outside, false},
		{"no items", nil, Server, false},
	}
	for _, c := range cases {
		got, err := r.Authors(context.Background(), alice, c.authors)
		if err != nil || got.Level != c.want || got.Several != c.several {
			t.Errorf("%s: %+v, %v; want %s several %v", c.name, got, err, c.want, c.several)
		}
	}
}

func reachesWS1(_ context.Context, m domain.MemberID, ws domain.WorkspaceID) (bool, error) {
	return ws == "ws-1" && (m == alice || m == bob), nil
}

func TestForgeAuthorsResolveByUserID(t *testing.T) {
	t.Parallel()
	r := &Resolver{Logins: fakeLogins{1: {alice}, 2: {bob}, 3: {carol}, 4: {alice, carol}}, Reaches: reachesWS1}
	cases := []struct {
		name string
		ids  []int64
		want Level
	}{
		{"the member's own id", []int64{1}, Own},
		{"a teammate who reaches the workspace", []int64{2}, Team},
		{"a member who does not reach the workspace", []int64{3}, Outside},
		{"an id mapped to the member and an outsider", []int64{4}, Outside},
		{"an unmapped id", []int64{999}, Outside},
		{"no id", []int64{0}, Outside},
		{"own and a teammate", []int64{1, 2}, Team},
		{"no authors", nil, Server},
	}
	for _, c := range cases {
		got, err := r.Forge(context.Background(), alice, "ws-1", c.ids)
		if err != nil || got.Level != c.want {
			t.Errorf("%s: %+v, %v; want %s", c.name, got, err, c.want)
		}
	}
	if got, _ := r.Forge(context.Background(), alice, "ws-1", []int64{1}); !got.Several {
		t.Errorf("the member's own forge words carry no tree; got %+v, want several", got)
	}
}

func TestEventLevelMatchesTheBatchItemsSource(t *testing.T) {
	t.Parallel()
	trees := aliceTrees()
	trees.marked["run-b"] = true
	r := &Resolver{Trees: trees}
	cases := []struct {
		kind string
		run  *domain.Run
		want Level
	}{
		{"question", run("run-a1", "run-a", alice), Own},
		{"input", run("run-a", "", alice), Own},
		{"report", run("run-b", "", alice), Team},
		{"stall", run("run-bo", "", bob), Team},
		{"question", nil, Outside},
		{"card", run("run-a", "", alice), Outside},
		{"ci-log", run("run-a", "", alice), Outside},
	}
	for _, c := range cases {
		got, err := r.EventLevel(context.Background(), alice, c.kind, c.run)
		if err != nil || got.Level != c.want {
			t.Errorf("EventLevel(%s on %v) = %+v, %v; want %s", c.kind, c.run, got, err, c.want)
		}
		want, _ := r.Runs(context.Background(), alice, []*domain.Run{c.run})
		if c.want != Outside && got.Level != want.Level {
			t.Errorf("EventLevel(%s) = %s; Runs over its session = %s", c.kind, got.Level, want.Level)
		}
	}
}

func TestUnresolvedSessionCountsAsTeam(t *testing.T) {
	t.Parallel()
	trees := aliceTrees()
	trees.runs["run-gone"] = []TreeRun{{ID: "run-g1", Member: alice}}
	r := &Resolver{Trees: trees}
	cases := []struct {
		name string
		runs []*domain.Run
	}{
		{"no session", []*domain.Run{nil}},
		{"an own session and no session", []*domain.Run{run("run-a", "", alice), nil}},
		{"a child whose root is gone", []*domain.Run{run("run-g1", "run-gone", alice)}},
	}
	for _, c := range cases {
		got, err := r.Runs(context.Background(), alice, c.runs)
		if err != nil || got.Level != Team {
			t.Errorf("Runs(%s) = %+v, %v; want team", c.name, got, err)
		}
	}
	got, err := r.EventLevel(context.Background(), alice, "question", run("run-g1", "run-gone", alice))
	if err != nil || got.Level != Team {
		t.Errorf("EventLevel(a child whose root is gone) = %+v, %v; want team", got, err)
	}
}
