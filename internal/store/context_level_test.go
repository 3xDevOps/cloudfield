package store

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func conversationRef(m domain.MemberID, gen int64) contextlevel.Ref {
	return contextlevel.Ref{Member: m, Kind: contextlevel.KindConversation, Generation: gen}
}

func TestContextOpensLowersAndKeepsItsDrops(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	ref := conversationRef(m.ID, 1)

	if got, err := db.Current(ctx, ref); err != nil || got.Level != contextlevel.Outside || got.ReadLevel != contextlevel.Outside {
		t.Fatalf("Current before Open = %+v, %v; want outside", got, err)
	}
	if _, err := db.Lower(ctx, ref, contextlevel.Seen{Level: contextlevel.Team}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Lower before Open = %v; want ErrNotFound, so the result is not returned", err)
	}
	if err := db.Open(ctx, ref, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	got, err := db.Lower(ctx, ref, contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{"run-a"}, Method: "run.get", Ref: "run-a"})
	if err != nil || got.Level != contextlevel.Own || !slices.Equal(got.Trees, []domain.RunID{"run-a"}) {
		t.Fatalf("Lower(own run-a) = %+v, %v", got, err)
	}
	if got, err = db.Lower(ctx, ref, contextlevel.Seen{Level: contextlevel.Outside, Method: "prompt:connector", Prompt: true}); err != nil ||
		got.Level != contextlevel.Outside || got.ReadLevel != contextlevel.Own || got.Trees != nil {
		t.Fatalf("Lower(connector prompt) = %+v, %v; want level outside, read level own, no trees", got, err)
	}
	if got, err = db.Lower(ctx, ref, contextlevel.Seen{Level: contextlevel.Team, Method: "coord.messages.list", Ref: "run-b"}); err != nil ||
		got.Level != contextlevel.Outside || got.ReadLevel != contextlevel.Team {
		t.Fatalf("Lower(team read) = %+v, %v; want level outside, read level team", got, err)
	}
	if _, err = db.Lower(ctx, ref, contextlevel.Seen{Level: contextlevel.Team, Method: "run.room.list", Ref: "run-c"}); err != nil {
		t.Fatal(err)
	}
	drops, err := db.Drops(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	type key struct {
		kind   string
		level  contextlevel.Level
		method string
	}
	var keys []key
	for _, d := range drops {
		keys = append(keys, key{d.Kind, d.Level, d.Method})
	}
	want := []key{
		{contextlevel.DropLevel, contextlevel.Server, "start"},
		{contextlevel.DropRead, contextlevel.Server, "start"},
		{contextlevel.DropLevel, contextlevel.Own, "run.get"},
		{contextlevel.DropRead, contextlevel.Own, "run.get"},
		{contextlevel.DropLevel, contextlevel.Outside, "prompt:connector"},
		{contextlevel.DropRead, contextlevel.Team, "coord.messages.list"},
	}
	if !slices.Equal(keys, want) {
		t.Fatalf("drops = %+v; want %+v (the first input to each level only)", keys, want)
	}
}

// A context keeps the cause of the input that first brought it to its
// level, across a restart; a later input at the same level changes none.
func TestContextKeepsTheCauseOfItsLevelAcrossARestart(t *testing.T) {
	t.Parallel()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	m := mustCreateMember(t, db)
	failed, read := conversationRef(m.ID, 1), contextlevel.Ref{Member: m.ID, Kind: contextlevel.KindWake, Wake: "wake-1"}
	for ref, inputs := range map[contextlevel.Ref][]contextlevel.Cause{failed: {contextlevel.CauseError, ""}, read: {"", contextlevel.CauseError}} {
		if err = db.Open(ctx, ref, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
			t.Fatal(err)
		}
		for _, cause := range inputs {
			if _, err = db.Lower(ctx, ref, contextlevel.Seen{Level: contextlevel.Outside, Method: "run.get", Cause: cause}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for ref, want := range map[contextlevel.Ref]contextlevel.Cause{failed: contextlevel.CauseError, read: ""} {
		if got, err := db.Current(ctx, ref); err != nil || got.Level != contextlevel.Outside || got.Cause != want {
			t.Errorf("context %s after a restart = %+v, %v; want outside, cause %q", ref.Kind, got, err, want)
		}
	}
}

func TestConversationContextSurvivesReopenAndEndsAtTheNextGeneration(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	first := conversationRef(m.ID, 1)
	if err := db.Open(ctx, first, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Lower(ctx, first, contextlevel.Seen{Level: contextlevel.Team, Method: "coord.messages.list"}); err != nil {
		t.Fatal(err)
	}
	if err := db.Open(ctx, first, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	if got, err := db.Current(ctx, first); err != nil || got.Level != contextlevel.Team {
		t.Fatalf("after a second Open of the same generation the context is %+v, %v; want it kept at team", got, err)
	}
	second := conversationRef(m.ID, 2)
	if err := db.Open(ctx, second, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	if got, err := db.Current(ctx, second); err != nil || got.Level != contextlevel.Server {
		t.Fatalf("the next generation opened at %+v, %v; want server", got, err)
	}
	var ended int
	if err := db.db.QueryRowContext(ctx, `SELECT count(*) FROM assistant_contexts WHERE member_id = ? AND generation = 1 AND ended_at IS NOT NULL`, m.ID).Scan(&ended); err != nil || ended != 1 {
		t.Fatalf("the earlier generation's context ended = %d, %v; want 1", ended, err)
	}
}

func TestWakeContextOpensOnceAndKeepsItsLevel(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	conv := conversationRef(m.ID, 1)
	if err := db.Open(ctx, conv, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	wake := contextlevel.Ref{Member: m.ID, Kind: contextlevel.KindWake, Wake: "wb-1"}
	if err := db.Open(ctx, wake, contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{"run-a"}, Method: "event:question", Ref: "run-a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Lower(ctx, wake, contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{"run-b"}, Method: "run.get"}); err != nil {
		t.Fatal(err)
	}
	if err := db.Open(ctx, wake, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatalf("a retried wake's Open = %v; want nil", err)
	}
	got, err := db.Current(ctx, wake)
	if err != nil || got.Level != contextlevel.Own || !got.Several || !slices.Equal(got.Trees, []domain.RunID{"run-a", "run-b"}) {
		t.Fatalf("a retried wake's context = %+v, %v; want its stored level and trees", got, err)
	}
	if got, err := db.Current(ctx, conv); err != nil || got.Level != contextlevel.Server {
		t.Fatalf("the conversation after a wake = %+v, %v; want it untouched", got, err)
	}
	other := contextlevel.Ref{Member: m.ID, Kind: contextlevel.KindWake, Wake: "wb-2"}
	if got, err := db.Current(ctx, other); err != nil || got.Level != contextlevel.Outside {
		t.Fatalf("another wake's context = %+v, %v; want none, outside", got, err)
	}
}

func TestLowerIsMonotonicUnderConcurrency(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	ref := conversationRef(m.ID, 1)
	if err := db.Open(ctx, ref, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	inputs := []contextlevel.Seen{
		{Level: contextlevel.Own, Trees: []domain.RunID{"run-a"}, Method: "run.get"},
		{Level: contextlevel.Own, Trees: []domain.RunID{"run-b"}, Method: "run.get"},
		{Level: contextlevel.Server, Method: "server.info"},
		{Level: contextlevel.Person, Method: "assistant.preferences"},
		{Level: contextlevel.Team, Method: "coord.messages.list"},
		{Level: contextlevel.Outside, Method: "terminal.history"},
	}
	var wg sync.WaitGroup
	for i := range 48 {
		wg.Go(func() {
			in := inputs[i%len(inputs)]
			got, err := db.Lower(ctx, ref, in)
			if err != nil {
				t.Errorf("Lower(%s): %v", in.Method, err)
				return
			}
			if got.Level > in.Level {
				t.Errorf("Lower(%s at %s) returned %s", in.Method, in.Level, got.Level)
			}
		})
	}
	wg.Wait()
	got, err := db.Current(ctx, ref)
	if err != nil || got.Level != contextlevel.Outside || got.ReadLevel != contextlevel.Outside {
		t.Fatalf("after concurrent lowers the context is %+v, %v; want outside", got, err)
	}

	ownOnly := conversationRef(m.ID, 2)
	if err := db.Open(ctx, ownOnly, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	for i := range 16 {
		wg.Go(func() {
			tree := domain.RunID("run-" + string(rune('a'+i)))
			if _, err := db.Lower(ctx, ownOnly, contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{tree}, Method: "run.get"}); err != nil {
				t.Errorf("Lower(%s): %v", tree, err)
			}
		})
	}
	wg.Wait()
	if got, err := db.Current(ctx, ownOnly); err != nil || len(got.Trees) != 16 || !got.Several {
		t.Fatalf("after 16 concurrent own reads the context keeps %d trees (%+v, %v); want all 16", len(got.Trees), got, err)
	}
}

func TestLowerOpenContextsOnAnOptionChange(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, b := mustCreateMember(t, db), mustCreateMember(t, db)
	old := conversationRef(a.ID, 1)
	cur := conversationRef(a.ID, 2)
	other := conversationRef(b.ID, 1)
	for _, r := range []contextlevel.Ref{old, cur, other} {
		if err := db.Open(ctx, r, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := db.LowerOpenContexts(ctx, contextlevel.Seen{Level: contextlevel.Outside, Method: "start"})
	if err != nil || n != 2 {
		t.Fatalf("LowerOpenContexts = %d, %v; want the 2 open contexts", n, err)
	}
	for _, r := range []contextlevel.Ref{cur, other} {
		if got, cerr := db.Current(ctx, r); cerr != nil || got.Level != contextlevel.Outside || got.ReadLevel != contextlevel.Outside {
			t.Fatalf("%+v after the option change = %+v, %v; want outside", r, got, cerr)
		}
	}
	if got, cerr := db.Current(ctx, old); cerr != nil || got.Level != contextlevel.Server {
		t.Fatalf("an ended context = %+v, %v; want it unchanged", got, cerr)
	}
	drops, err := db.Drops(ctx, cur)
	if err != nil || len(drops) == 0 || drops[len(drops)-1].Method != "start" || drops[len(drops)-1].Level != contextlevel.Outside {
		t.Fatalf("drops after the option change = %+v, %v; want outside by start", drops, err)
	}
	next := conversationRef(a.ID, 3)
	if err := db.Open(ctx, next, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	if got, err := db.Current(ctx, next); err != nil || got.Level != contextlevel.Server {
		t.Fatalf("New conversation after the change = %+v, %v; want its start level", got, err)
	}
}

func TestTreeRunsAndMarks(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	root := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	c, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: root.ID, RootRunID: root.ID, TreeKey: string(root.ID),
		WorkspaceID: w.ID, OwnerID: ada.ID, AccountID: ada.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: "p", Task: "t",
		IdempotencyKey: "k", RequestHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	child := &domain.Run{ID: c.RunID, WorkspaceID: w.ID, MemberID: ada.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued, Task: "t"}
	if err = db.CreateRunWithID(ctx, child); err != nil {
		t.Fatal(err)
	}
	if err = db.TransferRun(ctx, child.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	runs, err := db.TreeRuns(ctx, root.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []contextlevel.TreeRun{{ID: root.ID, Member: ada.ID}, {ID: child.ID, Member: bob.ID}}
	slices.SortFunc(runs, func(a, b contextlevel.TreeRun) int { return map[bool]int{true: -1, false: 1}[a.ID == root.ID] })
	if !slices.Equal(runs, want) {
		t.Fatalf("TreeRuns = %+v; want %+v (owners as they are now)", runs, want)
	}
	if runs, err := db.TreeRuns(ctx, "run-none"); err != nil || len(runs) != 0 {
		t.Fatalf("TreeRuns(unknown) = %+v, %v; want none", runs, err)
	}

	other := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	if marked, err := db.TreeMarked(ctx, other.ID); err != nil || marked {
		t.Fatalf("TreeMarked before any mark = %v, %v", marked, err)
	}
	at := time.Unix(1_800_000_000, 0).UTC()
	for range 2 {
		if err := db.MarkTree(ctx, other.ID, TreeMarkControl, bob.ID, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.MarkTree(ctx, other.ID, "visit", bob.ID, at); err == nil {
		t.Fatal("a mark of an unknown kind was stored")
	}
	if marked, err := db.TreeMarked(ctx, other.ID); err != nil || !marked {
		t.Fatalf("TreeMarked after a control mark = %v, %v", marked, err)
	}
}

func TestTreeMarkedWhenASessionChangesOwner(t *testing.T) {
	t.Parallel()
	path := templateDBPath(t)
	db, openErr := Open(path)
	if openErr != nil {
		t.Fatal(openErr)
	}
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	r := &contextlevel.Resolver{Trees: db}
	level := func(rn *domain.Run) contextlevel.Level {
		t.Helper()
		got, err := r.Runs(ctx, ada.ID, []*domain.Run{rn})
		if err != nil {
			t.Fatal(err)
		}
		return got.Level
	}
	given := mustCreateRun(t, db, w.ID, bob.ID, domain.RunRunning)
	if err := db.TransferRun(ctx, given.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	handed := mustCreateRun(t, db, w.ID, bob.ID, domain.RunRunning)
	if err := db.TransferRunWithHandoff(ctx, &HandoffOutbox{ID: "handoff-1", WorkspaceID: w.ID, RunID: handed.ID,
		ActorID: bob.ID, FromMemberID: bob.ID, ToMemberID: ada.ID}); err != nil {
		t.Fatal(err)
	}
	for _, rn := range []*domain.Run{given, handed} {
		if err := db.AdoptRun(ctx, rn.ID, ada.ID); err != nil {
			t.Fatal(err)
		}
		if l := level(rn); l != contextlevel.Team {
			t.Fatalf("a session bob handed to ada = %s; want team", l)
		}
	}
	root := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	c, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: root.ID, RootRunID: root.ID, TreeKey: string(root.ID),
		WorkspaceID: w.ID, OwnerID: ada.ID, AccountID: ada.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: "p", Task: "t",
		IdempotencyKey: "k", RequestHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	child := &domain.Run{ID: c.RunID, WorkspaceID: w.ID, MemberID: ada.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued, Task: "t"}
	if err = db.CreateRunWithID(ctx, child); err != nil {
		t.Fatal(err)
	}
	if l := level(root); l != contextlevel.Own {
		t.Fatalf("ada's tree before any transfer = %s; want own", l)
	}
	for _, to := range []domain.MemberID{bob.ID, ada.ID} {
		if err = db.TransferRun(ctx, child.ID, to); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	r.Trees = db
	if l := level(root); l != contextlevel.Team {
		t.Fatalf("after a restart, a tree whose child went to bob and back = %s; want team", l)
	}
	kept := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	if err := db.TransferRun(ctx, kept.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	if l := level(kept); l != contextlevel.Own {
		t.Fatalf("a session transferred to its own owner = %s; want own", l)
	}
}

func TestStaleConversationOpenIsRefused(t *testing.T) {
	t.Parallel()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	m := mustCreateMember(t, db)
	first, second := conversationRef(m.ID, 1), conversationRef(m.ID, 2)
	start := contextlevel.Seen{Level: contextlevel.Server, Method: "start"}
	for _, r := range []contextlevel.Ref{first, second} {
		if err = db.Open(ctx, r, start); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Open(ctx, first, start); !errors.Is(err, contextlevel.ErrStale) {
		t.Fatalf("Open of an earlier generation = %v; want ErrStale", err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if n, lerr := db.LowerOpenContexts(ctx, contextlevel.Seen{Level: contextlevel.Outside, Method: "start"}); lerr != nil || n != 1 {
		t.Fatalf("LowerOpenContexts = %d, %v; want generation 2 alone", n, lerr)
	}
	if got, cerr := db.Current(ctx, second); cerr != nil || got.Level != contextlevel.Outside || got.ReadLevel != contextlevel.Outside {
		t.Fatalf("generation 2 after the option change = %+v, %v; want outside", got, cerr)
	}
	if got, cerr := db.Current(ctx, first); cerr != nil || got.Level != contextlevel.Server {
		t.Fatalf("generation 1 = %+v, %v; want it ended and unchanged", got, cerr)
	}

	reset := mustCreateMember(t, db)
	for range 2 {
		if _, rerr := db.ResetAssistantSession(ctx, reset.ID); rerr != nil {
			t.Fatal(rerr)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if oerr := db.Open(ctx, conversationRef(reset.ID, 1), start); !errors.Is(oerr, contextlevel.ErrStale) {
		t.Fatalf("Open of generation 1 after a reset to 2 = %v; want ErrStale", oerr)
	}
	if oerr := db.Open(ctx, conversationRef(reset.ID, 2), start); oerr != nil {
		t.Fatalf("Open of the generation reset to = %v", oerr)
	}
}
