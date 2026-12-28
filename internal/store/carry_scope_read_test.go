package store

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// zebraHits are the sessions an agent's search for "zebra" finds with f;
// the current list finds as many, and the other lists read with f too.
func zebraHits(t *testing.T, db *DB, f RunFilter) []domain.RunID {
	t.Helper()
	const word = "zebra"
	ctx := context.Background()
	runs, err := db.SearchRuns(ctx, f, []string{word}, 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	var ids []domain.RunID
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	f.Query = word
	current, err := db.ListCurrentRuns(ctx, f, false, nil)
	if err != nil {
		t.Fatalf("current list: %v", err)
	}
	if len(current) != len(ids) {
		t.Fatalf("the current list holds %d sessions for %q, the search %d", len(current), word, len(ids))
	}
	if _, err = db.ListFinishedRuns(ctx, f, false, nil, 10); err != nil {
		t.Fatalf("finished list: %v", err)
	}
	if _, err = db.ListEndedUnopened(ctx, f, time.Now().Add(-time.Hour)); err != nil {
		t.Fatalf("ended list: %v", err)
	}
	return ids
}

// TestAnAgentsSearchOfAStoreThatCarriesNothingNamesNoCarryTable: while no
// session is carried, an agent's search and lists name no carry table or
// runs.carried_writer, which this test renames, and find every word.
func TestAnAgentsSearchOfAStoreThatCarriesNothingNamesNoCarryTable(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada, bo := mustCreateMember(t, db), mustCreateTeammate(t, db)
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	if err := db.SetRunTitle(context.Background(), run.ID, "zebra notes"); err != nil {
		t.Fatal(err)
	}
	if !db.CarriesNothing() || db.InCarryScope(run.ID) {
		t.Fatal("a store with no carried session holds one in its carry scope")
	}
	hideCarryTables(t, db)
	if got := zebraHits(t, db, RunFilter{Searcher: bo.ID}); len(got) != 1 || got[0] != run.ID {
		t.Fatalf("search hits %v, want %s", got, run.ID)
	}
}

// TestASessionCarriedAfterAReadIsHiddenOnTheNextRead: the scope of an
// agent's search is read on each call, so the search after a session's
// tree is carried no longer finds its title for another member's agent.
func TestASessionCarriedAfterAReadIsHiddenOnTheNextRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada, bo := mustCreateMember(t, db), mustCreateTeammate(t, db)
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	if err := db.SetRunTitle(ctx, run.ID, "zebra notes"); err != nil {
		t.Fatal(err)
	}
	agent := RunFilter{Searcher: bo.ID}
	if got := zebraHits(t, db, agent); len(got) != 1 {
		t.Fatalf("first search hits %v, want the session", got)
	}
	if _, err := db.SetCarriedTree(ctx, CarryWrite{Member: ada.ID, Run: run.ID, To: CarriedCarried, Source: CarrySourcePerson,
		Device: "dev-test", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if db.CarriesNothing() || !db.InCarryScope(run.ID) {
		t.Fatal("the carried session is not in the carry scope")
	}
	if got := zebraHits(t, db, agent); len(got) != 0 {
		t.Fatalf("another member's agent finds the carried session's title: %v", got)
	}
	if got := zebraHits(t, db, RunFilter{Searcher: ada.ID}); len(got) != 1 {
		t.Fatalf("the owner's agent search hits %v, want the session", got)
	}
}

// TestTheCarryScopeIsReadAtOpen: a store opened again holds in its carry
// scope, before its first read, every tree with a mark, taken over
// included, each session that started a sandbox confined, and each carried
// writer, so its reads hide what they hid before.
func TestTheCarryScopeIsReadAtOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ws := mustCreateWorkspace(t, db)
	ada, bo := mustCreateMember(t, db), mustCreateTeammate(t, db)
	carried := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	taken := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	confined := mustCreateRun(t, db, ws.ID, bo.ID, domain.RunRunning)
	ordinary := mustCreateRun(t, db, ws.ID, bo.ID, domain.RunRunning)
	if err = db.SetRunTitle(ctx, carried.ID, "zebra notes"); err != nil {
		t.Fatal(err)
	}
	for _, run := range []domain.RunID{carried.ID, taken.ID} {
		if _, err = db.SetCarriedTree(ctx, CarryWrite{Member: ada.ID, Run: run, To: CarriedCarried, Source: CarrySourcePerson,
			Device: "dev-test", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.SetCarriedTree(ctx, CarryWrite{Member: ada.ID, Run: taken.ID, To: CarriedTakenOver, Source: CarrySourcePerson,
		Device: "dev-test", Version: 1, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err = db.RecordCarrySandbox(ctx, CarrySandbox{RunID: confined.ID, Sandbox: "sb-test", Confined: true, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if db.CarriesNothing() {
		t.Fatal("the store opened again carries nothing")
	}
	for what, run := range map[string]domain.RunID{"the carried root": carried.ID, "the taken-over root": taken.ID, "the confined session": confined.ID} {
		if !db.InCarryScope(run) {
			t.Errorf("%s is not in the carry scope read at open", what)
		}
	}
	if db.InCarryScope(ordinary.ID) {
		t.Error("an ordinary session is in the carry scope read at open")
	}
	if got := zebraHits(t, db, RunFilter{Searcher: bo.ID}); len(got) != 0 {
		t.Fatalf("after the store opened again another member's agent finds the carried title: %v", got)
	}
}
