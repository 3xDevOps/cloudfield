package shadow_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/shadow"
)

type condition struct {
	name    string
	version int
	levels  []int
	verdict shadow.Verdict
	needs   []string
	calls   int
}

func (c *condition) Name() string  { return c.name }
func (c *condition) Version() int  { return c.version }
func (c *condition) Levels() []int { return c.levels }

func (c *condition) DryRun(_ context.Context, _ shadow.Call, f shadow.Facts, _ int) (shadow.Verdict, string, error) {
	c.calls++
	if f.Lacks(c.needs...) {
		return shadow.VerdictUnknown, "the record lacks a fact this condition reads", nil
	}
	return c.verdict, "test condition", nil
}

func openFloor(context.Context, shadow.Call, shadow.Facts) (bool, string) { return false, "" }

func (e *env) recordOne(t *testing.T) string {
	t.Helper()
	e.rec.Rand = draws(false)
	c := e.answer(e.q("q-1"), "a")
	c.Facts = shadow.Facts{"question_version": json.RawMessage(`1`)}
	id, err := e.rec.Record(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestDryRunVerdictIsVersionedWithItsCondition(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	id := e.recordOne(t)
	v1 := &condition{name: "answer.questions", version: 1, levels: []int{1, 2}, verdict: shadow.VerdictCard}
	if err := shadow.Fill(ctx, e.db, []shadow.Condition{v1}, openFloor); err != nil {
		t.Fatal(err)
	}
	if err := shadow.Fill(ctx, e.db, []shadow.Condition{v1}, openFloor); err != nil {
		t.Fatal(err)
	}
	if v1.calls != 2 {
		t.Fatalf("a second Fill dry-ran again: %d dry runs, want 2 (one per level)", v1.calls)
	}
	v2 := &condition{name: "answer.questions", version: 2, levels: []int{1, 2}, verdict: shadow.VerdictPass}
	if err := shadow.Fill(ctx, e.db, []shadow.Condition{v2}, openFloor); err != nil {
		t.Fatal(err)
	}
	got, err := e.db.Verdicts(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("verdicts = %+v; want two per version, the old kept", got)
	}
	for _, v := range got {
		want := map[int]shadow.Verdict{1: shadow.VerdictCard, 2: shadow.VerdictPass}[v.ConditionVersion]
		if v.Verdict != want {
			t.Fatalf("version %d level %d = %s; want %s", v.ConditionVersion, v.Level, v.Verdict, want)
		}
	}
	if err := shadow.Fill(ctx, e.db, []shadow.Condition{&condition{name: "x", version: 0, levels: []int{1}}}, openFloor); err == nil {
		t.Fatal("a condition of version 0 was filled")
	}
}

func TestFloorRefusedCallIsNeverRecordedAsPass(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	id := e.recordOne(t)
	pass := &condition{name: "answer.questions", version: 1, levels: []int{3}, verdict: shadow.VerdictPass}
	floor := func(context.Context, shadow.Call, shadow.Facts) (bool, string) { return true, "for a person only" }
	if err := shadow.Fill(ctx, e.db, []shadow.Condition{pass}, floor); err != nil {
		t.Fatal(err)
	}
	got, err := e.db.Verdicts(ctx, id)
	if err != nil || len(got) != 1 || got[0].Verdict != shadow.VerdictRefuse || !got[0].FloorRefused || got[0].Reason != "for a person only" {
		t.Fatalf("verdicts = %+v, %v; want refuse by the floor", got, err)
	}
	if pass.calls != 0 {
		t.Fatal("the condition ran on a call the floor refused")
	}
	now := time.Now().UTC()
	if perr := e.db.PutVerdict(ctx, shadow.VerdictRow{CallID: id, Level: 1, Condition: "c", ConditionVersion: 1,
		Verdict: shadow.VerdictRefuse, FloorRefused: true, At: now}); perr != nil {
		t.Fatalf("a floor-refused refuse = %v; want it stored", perr)
	}
	err = e.db.PutVerdict(ctx, shadow.VerdictRow{CallID: id, Level: 2, Condition: "c", ConditionVersion: 1,
		Verdict: shadow.VerdictPass, FloorRefused: true, At: now})
	if err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Fatalf("a floor-refused pass = %v; want the store's constraint to refuse it", err)
	}
}

func TestConditionsNeverRunWithoutTheFloor(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	id := e.recordOne(t)
	pass := &condition{name: "answer.questions", version: 1, levels: []int{3}, verdict: shadow.VerdictPass}
	if err := shadow.Fill(ctx, e.db, []shadow.Condition{pass}, nil); err == nil {
		t.Fatal("conditions were filled with no floor")
	}
	floor := func(context.Context, shadow.Call, shadow.Facts) (bool, string) { return true, "for a person only" }
	if err := shadow.Fill(ctx, e.db, []shadow.Condition{pass}, floor); err != nil {
		t.Fatal(err)
	}
	got, err := e.db.Verdicts(ctx, id)
	if err != nil || len(got) != 1 || got[0].Verdict != shadow.VerdictRefuse || !got[0].FloorRefused {
		t.Fatalf("verdicts = %+v, %v; want only the floor's refusal", got, err)
	}
}

func TestConditionMissingAFactRecordsUnknown(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	id := e.recordOne(t)
	cond := &condition{name: "answer.questions", version: 1, levels: []int{1}, verdict: shadow.VerdictPass, needs: []string{"grant_ceiling"}}
	if err := shadow.Fill(ctx, e.db, []shadow.Condition{cond}, openFloor); err != nil {
		t.Fatal(err)
	}
	got, err := e.db.Verdicts(ctx, id)
	if err != nil || len(got) != 1 || got[0].Verdict != shadow.VerdictUnknown {
		t.Fatalf("verdicts = %+v, %v; want unknown", got, err)
	}
}
