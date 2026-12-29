package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

var budgetT0 = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)

func TestBudgetChargeIsOncePerRef(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	c := BudgetCharge{Member: m.ID, Kind: BudgetWake, Ref: "wkb-1", At: budgetT0}
	for i := range 2 {
		charged, used, err := db.ChargeBudget(ctx, c, 100)
		if err != nil || !charged || used != 1 {
			t.Fatalf("charge %d = %v, %d, %v; want charged, 1 used", i, charged, used, err)
		}
	}
	use, err := db.BudgetUse(ctx, m.ID, budgetT0)
	if err != nil || use.Wakes != 1 {
		t.Fatalf("use = %+v, %v; want one wake", use, err)
	}
}

func TestBudgetRefusesChargePastLimitInWindow(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	for i := range 100 {
		c := BudgetCharge{Member: m.ID, Kind: BudgetWake, Ref: fmt.Sprintf("wkb-%d", i), At: budgetT0.Add(time.Duration(i) * time.Minute)}
		if charged, _, err := db.ChargeBudget(ctx, c, 100); err != nil || !charged {
			t.Fatalf("charge %d = %v, %v", i, charged, err)
		}
	}
	charged, used, err := db.ChargeBudget(ctx, BudgetCharge{Member: m.ID, Kind: BudgetWake, Ref: "wkb-101", At: budgetT0.Add(2 * time.Hour)}, 100)
	if err != nil || charged || used != 100 {
		t.Fatalf("101st charge = %v, %d, %v; want refused with 100 used", charged, used, err)
	}
	if _, _, err := db.ChargeBudget(ctx, BudgetCharge{Member: m.ID, Kind: BudgetWake, Ref: "x", At: budgetT0}, 0); err == nil || err.Error() != "store: budget limit must be at least 1, not 0" {
		t.Fatalf("zero limit = %v; want the limit refused", err)
	}
}

func TestBudgetWindowFreesAfter24Hours(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	if charged, _, err := db.ChargeBudget(ctx, BudgetCharge{Member: m.ID, Kind: BudgetWake, Ref: "a", At: budgetT0}, 1); err != nil || !charged {
		t.Fatalf("first = %v, %v", charged, err)
	}
	if charged, _, err := db.ChargeBudget(ctx, BudgetCharge{Member: m.ID, Kind: BudgetWake, Ref: "b", At: budgetT0.Add(BudgetWindow - time.Second)}, 1); err != nil || charged {
		t.Fatalf("inside the window = %v, %v; want refused", charged, err)
	}
	use, err := db.BudgetUse(ctx, m.ID, budgetT0.Add(time.Hour))
	if err != nil || use.WakeFrees == nil || !use.WakeFrees.Equal(budgetT0.Add(BudgetWindow)) {
		t.Fatalf("use = %+v, %v; want the oldest wake to free at %v", use, err, budgetT0.Add(BudgetWindow))
	}
	if charged, used, err := db.ChargeBudget(ctx, BudgetCharge{Member: m.ID, Kind: BudgetWake, Ref: "b", At: budgetT0.Add(BudgetWindow)}, 1); err != nil || !charged || used != 1 {
		t.Fatalf("after 24 hours = %v, %d, %v; want charged", charged, used, err)
	}
}

func TestAnswerBudgetCountsPerSessionTree(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	for i := range 24 {
		c := BudgetCharge{Member: m.ID, Kind: BudgetAnswer, Ref: fmt.Sprintf("question:a%d", i), TreeRoot: "run-a", At: budgetT0}
		if charged, _, err := db.ChargeBudget(ctx, c, 24); err != nil || !charged {
			t.Fatalf("answer %d in tree A = %v, %v", i, charged, err)
		}
	}
	if charged, used, err := db.ChargeBudget(ctx, BudgetCharge{Member: m.ID, Kind: BudgetAnswer, Ref: "question:a24", TreeRoot: "run-a", At: budgetT0}, 24); err != nil || charged || used != 24 {
		t.Fatalf("25th in tree A = %v, %d, %v; want refused", charged, used, err)
	}
	if charged, used, err := db.ChargeBudget(ctx, BudgetCharge{Member: m.ID, Kind: BudgetAnswer, Ref: "question:b0", TreeRoot: "run-b", At: budgetT0}, 24); err != nil || !charged || used != 1 {
		t.Fatalf("first in tree B = %v, %d, %v; want charged", charged, used, err)
	}
	use, err := db.BudgetUse(ctx, m.ID, budgetT0)
	if err != nil || use.Answers["run-a"] != 24 || use.Answers["run-b"] != 1 {
		t.Fatalf("use = %+v, %v; want 24 in A and 1 in B", use, err)
	}
}

func TestLiveCountIsLaunchedRunsStillLive(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	ws := mustCreateWorkspace(t, db)
	old := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	ending := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	for i, r := range []struct {
		run *domain.Run
		at  time.Time
	}{{old, budgetT0.Add(-72 * time.Hour)}, {ending, budgetT0}} {
		if charged, _, err := db.ChargeBudget(ctx, BudgetCharge{Member: m.ID, Kind: BudgetLaunch, Ref: string(r.run.ID), At: r.at}, 6); err != nil || !charged {
			t.Fatalf("launch %d = %v, %v", i, charged, err)
		}
	}
	use, err := db.BudgetUse(ctx, m.ID, budgetT0)
	if err != nil || use.Live != 2 || use.Launches != 1 {
		t.Fatalf("use = %+v, %v; want 2 live, 1 launch in the window", use, err)
	}
	if _, err = db.UpdateRunStatus(ctx, ending.ID, domain.RunCompleted, "closed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	use, err = db.BudgetUse(ctx, m.ID, budgetT0)
	if err != nil || use.Live != 1 {
		t.Fatalf("use after one ended = %+v, %v; want 1 live", use, err)
	}
}

func TestPruneKeepsLaunchChargesOfLiveRuns(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	ws := mustCreateWorkspace(t, db)
	live := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	ended := mustCreateRun(t, db, ws.ID, m.ID, domain.RunCompleted)
	old := budgetT0.Add(-72 * time.Hour)
	for _, c := range []BudgetCharge{
		{Member: m.ID, Kind: BudgetLaunch, Ref: string(live.ID), At: old},
		{Member: m.ID, Kind: BudgetLaunch, Ref: string(ended.ID), At: old},
		{Member: m.ID, Kind: BudgetWake, Ref: "wkb-old", At: old},
		{Member: m.ID, Kind: BudgetWake, Ref: "wkb-new", At: budgetT0},
	} {
		if _, _, err := db.ChargeBudget(ctx, c, 100); err != nil {
			t.Fatal(err)
		}
	}
	n, err := db.PruneBudgetCharges(ctx, budgetT0.Add(-BudgetWindow))
	if err != nil || n != 2 {
		t.Fatalf("prune = %d, %v; want the ended launch and the old wake", n, err)
	}
	use, err := db.BudgetUse(ctx, m.ID, budgetT0)
	if err != nil || use.Live != 1 || use.Wakes != 1 {
		t.Fatalf("use = %+v, %v; want the live launch and the new wake kept", use, err)
	}
}

func TestBudgetNoticeSentOncePerDay(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	for _, c := range []struct {
		at   time.Time
		want bool
	}{
		{budgetT0, true},
		{budgetT0.Add(time.Hour), false},
		{budgetT0.Add(BudgetWindow - time.Second), false},
		{budgetT0.Add(BudgetWindow), true},
		{budgetT0.Add(BudgetWindow + time.Hour), false},
	} {
		got, err := db.NoteOnce(ctx, m.ID, "budget:wake:warn", c.at)
		if err != nil || got != c.want {
			t.Fatalf("NoteOnce at %v = %v, %v; want %v", c.at, got, err, c.want)
		}
	}
	if got, err := db.NoteOnce(ctx, m.ID, "budget:wake:over", budgetT0.Add(time.Hour)); err != nil || !got {
		t.Fatalf("another topic = %v, %v; want sent", got, err)
	}
	if _, err := db.NoteOnce(ctx, "mem-missing", "budget:wake:warn", budgetT0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown member = %v; want ErrNotFound", err)
	}
}

// A charge of a kind the budget does not count is refused, even at a full
// limit, and a stored one fails the read instead of vanishing from it.
func TestBudgetRefusesAnUnknownKind(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	if charged, _, err := db.ChargeBudget(ctx, BudgetCharge{Member: m.ID, Kind: BudgetWake, Ref: "wkb-1", At: budgetT0}, 1); err != nil || !charged {
		t.Fatalf("wake charge = %v, %v", charged, err)
	}
	if charged, _, err := db.ChargeBudget(ctx, BudgetCharge{Member: m.ID, Kind: "nap", Ref: "wkb-2", At: budgetT0}, 1); err == nil || charged {
		t.Fatalf("unknown kind at a full limit = %v, %v; want refused with an error", charged, err)
	}
	if _, err := db.db.ExecContext(ctx, `INSERT INTO assistant_budget_charges (member_id, kind, ref, at) VALUES (?, 'nap', 'wkb-3', ?)`,
		m.ID, budgetT0.UnixNano()); err != nil {
		t.Fatal(err)
	}
	if use, err := db.BudgetUse(ctx, m.ID, budgetT0); err == nil {
		t.Fatalf("use with an unknown charge = %+v; want an error", use)
	}
}
