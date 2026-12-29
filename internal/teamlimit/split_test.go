package teamlimit

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestSplitLoadMoves(t *testing.T) {
	total := Limits{CPUMilliCores: 8000, MemoryBytes: 33 << 30}
	busy := Demand{Floor: Limits{500, 4 << 30}, Want: Limits{8000, 30 << 30}}
	quiet := Demand{Floor: Limits{500, 3 << 30}, Want: Limits{500, 3 << 30}}
	settings := Settings{CPUQuota: true, MemoryCap: true, GuardPercent: 90}
	for _, workers := range [][2]Demand{{busy, quiet}, {quiet, busy}, {busy, busy}, {quiet, quiet}} {
		parts, err := Split(total, workers)
		if err != nil {
			t.Fatal(err)
		}
		if parts[0].CPUMilliCores+parts[1].CPUMilliCores != 8000 || parts[0].MemoryBytes+parts[1].MemoryBytes != total.MemoryBytes {
			t.Fatalf("sum: %+v", parts)
		}
		for i, p := range parts {
			want := int64(4000)
			if workers[0] != workers[1] {
				if workers[i] == busy {
					want = 7500
				} else {
					want = 500
				}
			}
			shape, shapeErr := settings.PartShape(total, p, 500)
			if shapeErr != nil || shape.ReservedMilliCores != 500 || shape.CPUQuotaMilliCores != want || shape.MemoryMaxBytes < workers[i].Floor.MemoryBytes {
				t.Fatalf("workers %+v: %+v, %v", workers, shape, shapeErr)
			}
			off, offErr := (Settings{}).PartShape(total, p, 500)
			if offErr != nil || off.CPUQuotaMilliCores != 0 || off.MemoryMaxBytes != 0 || off.ReservedMilliCores != 500 {
				t.Fatalf("default %+v, %v", off, offErr)
			}
		}
	}
}

func TestSplitBoundaries(t *testing.T) {
	total := Limits{CPUMilliCores: 1000, MemoryBytes: 101}
	for a := int64(0); a <= 1000; a += 7 {
		workers := [2]Demand{{Limits{a, 1}, Limits{math.MaxInt64, math.MaxInt64}}, {Limits{0, 1}, Limits{0, 1}}}
		parts, err := Split(total, workers)
		if a > 990 {
			if err == nil {
				t.Fatalf("accepted floor %d without room for the other slice", a)
			}
			continue
		}
		if err != nil || parts[0] != (Limits{990, 100}) || parts[1] != (Limits{10, 1}) {
			t.Fatalf("floor %d: %+v, %v", a, parts, err)
		}
	}
	if parts, err := Split(Limits{}, [2]Demand{}); err != nil || parts != ([2]Limits{}) {
		t.Fatalf("unlimited: %+v, %v", parts, err)
	}
	for _, p := range []Limits{{0, 101}, {1000, 0}, {1010, 101}, {1000, 102}, {999, 100}, {490, 100}, {-1, 1}} {
		if _, err := (Settings{}).PartShape(total, p, 500); err == nil {
			t.Errorf("accepted invalid part %+v", p)
		}
	}
	for _, d := range []Demand{{Limits{510, 10}, Limits{510, 10}}, {Limits{500, 51}, Limits{500, 51}}, {Limits{500, 30}, Limits{499, 30}}, {Limits{-1, 0}, Limits{500, 50}}} {
		if _, err := Split(total, [2]Demand{d, d}); err == nil {
			t.Errorf("accepted demands %+v", d)
		}
	}
}

// Synthetic fixture v1. Both resources move, in opposite directions.
func TestSplitTransfer(t *testing.T) {
	total := Limits{8000, 100}
	start := Allocation{7, [2]Limits{{500, 90}, {7500, 10}}}
	demand := [2]Demand{{Limits{500, 10}, Limits{8000, 10}}, {Limits{500, 10}, Limits{500, 90}}}
	plan, err := NewSplitPlan(total, start)
	if err != nil {
		t.Fatal(err)
	}
	low, err := plan.Next(start, demand)
	if err != nil || low != (Allocation{8, [2]Limits{{500, 10}, {500, 10}}}) {
		t.Fatal(low, err)
	}
	for _, bad := range []Allocation{start, {7, low.Parts}, {8, [2]Limits{start.Parts[0], low.Parts[1]}}, {8, [2]Limits{low.Parts[0], start.Parts[1]}}, {9, low.Parts}, {}} {
		if _, err := plan.Next(bad, demand); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	high, err := plan.Next(low, demand)
	if err != nil || high != (Allocation{9, [2]Limits{{7500, 10}, {500, 90}}}) {
		t.Fatal(high, err)
	}
	if _, err := plan.Next(low, [2]Demand{}); err == nil {
		t.Fatal("reused release")
	}
	if got, err := plan.Next(high, demand); err != nil || got != high {
		t.Fatal(got, err)
	}
}

func TestSplitBaseline(t *testing.T) {
	for _, b := range []Limits{{7510, 10}, {7500, 11}, {0, 10}, {7500, 0}, {7499, 10}, {-10, 10}} {
		if _, err := NewSplitPlan(Limits{8000, 100}, Allocation{1, [2]Limits{{500, 90}, b}}); err == nil {
			t.Fatal(b)
		}
	}
	if _, err := NewSplitPlan(Limits{8000, math.MaxInt64}, Allocation{1, [2]Limits{{500, math.MaxInt64}, {500, 1}}}); err == nil {
		t.Fatal("memory overflow")
	}
}

func TestSplitRestart(t *testing.T) {
	dir := t.TempDir()
	j := SplitJournal{filepath.Join(dir, "pair"), "taaaaaaaaaaaa", [2]string{"a", "b"}, Limits{8000, 100}}
	other := j
	other.Team = "tbbbbbbbbbbbb"
	other.Path = filepath.Join(dir, "other")
	base := Allocation{7, [2]Limits{{500, 90}, {7500, 10}}}
	for _, journal := range []SplitJournal{j, other} {
		if err := journal.Start(base); err != nil {
			t.Fatal(err)
		}
	}
	reports := func(a Allocation) [2]SplitReading {
		return [2]SplitReading{{j.Team, "a", a.Revision, a.Parts[0]}, {j.Team, "b", a.Revision, a.Parts[1]}}
	}
	demand := [2]Demand{{Limits{500, 10}, Limits{8000, 10}}, {Limits{500, 10}, Limits{500, 90}}}
	low, err := j.Advance(reports(base), demand)
	if err != nil || low.Revision != 8 {
		t.Fatal(low, err)
	}
	restart := SplitJournal{j.Path, j.Team, j.Workers, j.Total}
	if err := restart.Start(base); err == nil {
		t.Fatal("replaced pending allocation")
	}
	pair := reports(low)
	revised := pair
	revised[0].Effective.MemoryBytes++
	foreign := pair
	foreign[1].Team = other.Team
	for _, bad := range [][2]SplitReading{reports(base), {pair[0], {}}, {pair[0], pair[0]}, {pair[0], reports(base)[1]}, revised, foreign} {
		if _, err := restart.Advance(bad, demand); err == nil {
			t.Fatal(bad)
		}
		if got, err := restart.Pending(); err != nil || got != low {
			t.Fatal(got, err)
		}
	}
	high, err := restart.Advance(pair, demand)
	if err != nil || high != (Allocation{9, [2]Limits{{7500, 10}, {500, 90}}}) {
		t.Fatal(high, err)
	}
	if _, err := j.Advance(pair, demand); err == nil {
		t.Fatal("duplicate release")
	}
	if got, err := j.Pending(); err != nil || got != high {
		t.Fatal(got, err)
	}
	if got, err := other.Pending(); err != nil || got != base {
		t.Fatal(got, err)
	}
}

func TestSplitJournalV1(t *testing.T) {
	j := SplitJournal{filepath.Join(t.TempDir(), "pair"), "taaaaaaaaaaaa", [2]string{"a", "b"}, Limits{8000, 100}}
	const fixture = `{"Version":1,"Team":"taaaaaaaaaaaa","Workers":["a","b"],"Total":{"CPUMilliCores":8000,"MemoryBytes":100},"Pending":{"Revision":7,"Parts":[{"CPUMilliCores":500,"MemoryBytes":90},{"CPUMilliCores":7500,"MemoryBytes":10}]}}`
	if _, err := j.Pending(); err == nil {
		t.Fatal("missing journal")
	}
	for _, data := range []string{fixture[:60], fixture} {
		if err := os.WriteFile(j.Path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := j.Pending()
		if data != fixture {
			if err == nil {
				t.Fatal("accepted truncated record")
			}
			continue
		}
		if err != nil || got.Revision != 7 {
			t.Fatal(got, err)
		}
	}
	j.Total.MemoryBytes++
	if _, err := j.Pending(); err == nil {
		t.Fatal("changed policy")
	}
}
