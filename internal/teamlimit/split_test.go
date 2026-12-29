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

func TestSplitDuringGrowth(t *testing.T) {
	total := Limits{8000, 64 << 30}
	current := Allocation{1, [2]Limits{{7500, 32 << 30}, {500, 32 << 30}}}
	p, err := NewSplitPlan(total, current)
	if err != nil {
		t.Fatal(err)
	}
	for i := int64(1); i <= 10; i++ {
		demand := [2]Demand{
			{Limits{500, 4 << 30}, Limits{500, 4 << 30}},
			{Limits{500, 4 << 30}, Limits{8000, 8<<30 + i<<26}},
		}
		next, err := p.Next(current, demand)
		if err != nil {
			t.Fatal(err)
		}
		for j, part := range next.Parts {
			peer := current.Parts[1-j]
			if part.CPUMilliCores+peer.CPUMilliCores > total.CPUMilliCores || part.MemoryBytes+peer.MemoryBytes > total.MemoryBytes {
				t.Fatalf("overlap between %+v and %+v", current, next)
			}
		}
		if i >= 2 && (next.Parts[1].CPUMilliCores != 7500 || next.Parts[1].MemoryBytes <= current.Parts[1].MemoryBytes) {
			t.Fatalf("capacity did not follow demand at step %d: %+v to %+v", i, current, next)
		}
		current = next
	}
}

func TestSplitMemoryReadback(t *testing.T) {
	const page = 4096
	settings := Settings{MemoryCap: true, GuardPercent: 90}
	for _, total := range []int64{1, page, 2*page - 1} {
		if _, err := Split(Limits{8000, total}, [2]Demand{}); err == nil {
			t.Fatalf("split %d bytes between two workers", total)
		}
	}
	if _, err := settings.PartShape(Limits{8000, 3 * page}, Limits{500, page + 1}, 500); err == nil {
		t.Fatal("accepted a partial page")
	}
	rounded, err := Split(Limits{8000, 4*page - 1}, [2]Demand{{Floor: Limits{500, page + 1}, Want: Limits{500, page + 1}}, {}})
	if err != nil || rounded[0].MemoryBytes != 2*page || rounded[1].MemoryBytes != page {
		t.Fatalf("rounded shares %+v, %v", rounded, err)
	}
	for _, wants := range [][2]int64{{8<<30 + page, 8 << 30}, {64 << 30, 0}} {
		parts, err := Split(Limits{8000, 64 << 30}, [2]Demand{{Want: Limits{4000, wants[0]}}, {Want: Limits{4000, wants[1]}}})
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range parts {
			if part.MemoryBytes < page || part.MemoryBytes%page != 0 {
				t.Errorf("cannot read back %d bytes in whole pages", part.MemoryBytes)
			}
			d, err := settings.Guard("taaaaaaaaaaaa", part, 0, nil)
			if err != nil || d.Over {
				t.Errorf("empty slice at %d bytes: %+v, %v", part.MemoryBytes, d, err)
			}
		}
	}
}

func TestSplitWaitsForRoomBeforeAdmission(t *testing.T) {
	j := SplitJournal{filepath.Join(t.TempDir(), "pair"), "taaaaaaaaaaaa", [2]string{"a", "b"}, Limits{8000, 64 << 30}}
	base := Allocation{7, [2]Limits{{500, 32 << 30}, {7500, 32 << 30}}}
	if err := j.Start(base); err != nil {
		t.Fatal(err)
	}
	pair := [2]SplitReading{{j.Team, "a", 7, base.Parts[0]}, {j.Team, "b", 7, base.Parts[1]}}
	demand := [2]Demand{{Limits{500, 4 << 30}, Limits{8000, 4 << 30}}, {Limits{500, 4 << 30}, Limits{500, 60 << 30}}}
	early := demand
	early[0].Floor.CPUMilliCores = 1000
	if _, err := j.Advance(pair, early); err == nil {
		t.Error("accepted a CPU reservation ahead of its share")
	}
	if a, err := j.Pending(); err != nil || a != base {
		t.Fatalf("changed pending allocation: %+v, %v", a, err)
	}
	low, err := j.Advance(pair, demand)
	if err != nil {
		t.Fatal(err)
	}
	for i, part := range low.Parts {
		if _, err := (Settings{CPUQuota: true}).PartShape(j.Total, part, demand[i].Floor.CPUMilliCores); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSplitRelievesMemoryPressure(t *testing.T) {
	j := SplitJournal{filepath.Join(t.TempDir(), "pair"), "taaaaaaaaaaaa", [2]string{"a", "b"}, Limits{8000, 64 << 30}}
	base := Allocation{1, [2]Limits{{4000, 32 << 30}, {4000, 32 << 30}}}
	if err := j.Start(base); err != nil {
		t.Fatal(err)
	}
	settings := Settings{MemoryCap: true, GuardPercent: 90}
	check := func(a Allocation, over bool) {
		t.Helper()
		guard, err := settings.Guard(j.Team, a.Parts[0], 30<<30, nil)
		if err != nil || guard.Over != over {
			t.Fatalf("allocation %+v: guard %+v, %v", a, guard, err)
		}
	}
	check(base, true)
	demand := [2]Demand{{Limits{4000, 34 << 30}, Limits{4000, 40 << 30}}, {Limits{4000, 4 << 30}, Limits{4000, 4 << 30}}}
	next := func(a Allocation) Allocation {
		t.Helper()
		readings := [2]SplitReading{{j.Team, "a", a.Revision, a.Parts[0]}, {j.Team, "b", a.Revision, a.Parts[1]}}
		result, err := j.Advance(readings, demand)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	low := next(base)
	if low.Parts[0] != base.Parts[0] || low.Parts[1].MemoryBytes >= base.Parts[1].MemoryBytes {
		t.Fatalf("wanted only the peer to reduce: %+v", low)
	}
	check(low, true)
	high := next(low)
	if high.Parts[0].MemoryBytes != 50<<30 || high.Parts[1] != low.Parts[1] {
		t.Fatalf("wanted the confirmed room: %+v", high)
	}
	check(high, false)
}

func TestSplitBoundaries(t *testing.T) {
	total := Limits{CPUMilliCores: 1000, MemoryBytes: 101 * memoryStep}
	for a := int64(0); a <= 1000; a += 7 {
		workers := [2]Demand{{Limits{a, memoryStep}, Limits{math.MaxInt64, math.MaxInt64}}, {Limits{0, memoryStep}, Limits{0, memoryStep}}}
		parts, err := Split(total, workers)
		if a > 990 {
			if err == nil {
				t.Fatalf("accepted floor %d without room for the other slice", a)
			}
			continue
		}
		if err != nil || parts[0] != (Limits{990, 100 * memoryStep}) || parts[1] != (Limits{10, memoryStep}) {
			t.Fatalf("floor %d: %+v, %v", a, parts, err)
		}
	}
	if parts, err := Split(Limits{}, [2]Demand{}); err != nil || parts != ([2]Limits{}) {
		t.Fatalf("unlimited: %+v, %v", parts, err)
	}
	for _, p := range []Limits{{0, 101 * memoryStep}, {1000, 0}, {1010, 101 * memoryStep}, {1000, 102 * memoryStep}, {999, 100 * memoryStep}, {490, 100 * memoryStep}, {-1, memoryStep}} {
		if _, err := (Settings{}).PartShape(total, p, 500); err == nil {
			t.Errorf("accepted invalid part %+v", p)
		}
	}
	for _, d := range []Demand{{Limits{510, 10 * memoryStep}, Limits{510, 10 * memoryStep}}, {Limits{500, 51 * memoryStep}, Limits{500, 51 * memoryStep}}, {Limits{500, 30 * memoryStep}, Limits{499, 30 * memoryStep}}, {Limits{-1, 0}, Limits{500, 50 * memoryStep}}} {
		if _, err := Split(total, [2]Demand{d, d}); err == nil {
			t.Errorf("accepted demands %+v", d)
		}
	}
}

// Synthetic fixture v1. Both resources move, in opposite directions.
func TestSplitTransfer(t *testing.T) {
	total := Limits{8000, 100 * memoryStep}
	start := Allocation{7, [2]Limits{{500, 90 * memoryStep}, {7500, 10 * memoryStep}}}
	demand := [2]Demand{{Limits{500, 10 * memoryStep}, Limits{8000, 10 * memoryStep}}, {Limits{500, 10 * memoryStep}, Limits{500, 90 * memoryStep}}}
	plan, err := NewSplitPlan(total, start)
	if err != nil {
		t.Fatal(err)
	}
	low, err := plan.Next(start, demand)
	if err != nil || low != (Allocation{8, [2]Limits{{500, 10 * memoryStep}, {500, 10 * memoryStep}}}) {
		t.Fatal(low, err)
	}
	for _, bad := range []Allocation{start, {7, low.Parts}, {8, [2]Limits{start.Parts[0], low.Parts[1]}}, {8, [2]Limits{low.Parts[0], start.Parts[1]}}, {9, low.Parts}, {}} {
		if _, err = plan.Next(bad, demand); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	high, err := plan.Next(low, demand)
	if err != nil || high != (Allocation{9, [2]Limits{{7500, 10 * memoryStep}, {500, 90 * memoryStep}}}) {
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
	for _, b := range []Limits{{7510, 10 * memoryStep}, {7500, 11 * memoryStep}, {0, 10 * memoryStep}, {7500, 0}, {7499, 10 * memoryStep}, {-10, 10 * memoryStep}} {
		if _, err := NewSplitPlan(Limits{8000, 100 * memoryStep}, Allocation{1, [2]Limits{{500, 90 * memoryStep}, b}}); err == nil {
			t.Fatal(b)
		}
	}
	if _, err := NewSplitPlan(Limits{8000, math.MaxInt64}, Allocation{1, [2]Limits{{500, math.MaxInt64 - memoryStep + 1}, {500, memoryStep}}}); err == nil {
		t.Fatal("memory overflow")
	}
}

func TestSplitRestart(t *testing.T) {
	dir := t.TempDir()
	j := SplitJournal{filepath.Join(dir, "pair"), "taaaaaaaaaaaa", [2]string{"a", "b"}, Limits{8000, 100 * memoryStep}}
	other := j
	other.Team = "tbbbbbbbbbbbb"
	other.Path = filepath.Join(dir, "other")
	base := Allocation{7, [2]Limits{{500, 90 * memoryStep}, {7500, 10 * memoryStep}}}
	for _, journal := range []SplitJournal{j, other} {
		if err := journal.Start(base); err != nil {
			t.Fatal(err)
		}
	}
	reports := func(a Allocation) [2]SplitReading {
		return [2]SplitReading{{j.Team, "a", a.Revision, a.Parts[0]}, {j.Team, "b", a.Revision, a.Parts[1]}}
	}
	demand := [2]Demand{{Limits{500, 10 * memoryStep}, Limits{8000, 10 * memoryStep}}, {Limits{500, 10 * memoryStep}, Limits{500, 90 * memoryStep}}}
	low, err := j.Advance(reports(base), demand)
	if err != nil || low.Revision != 8 {
		t.Fatal(low, err)
	}
	restart := SplitJournal{j.Path, j.Team, j.Workers, j.Total}
	if err = restart.Start(base); err == nil {
		t.Fatal("replaced pending allocation")
	}
	pair := reports(low)
	revised := pair
	revised[0].Effective.MemoryBytes++
	foreign := pair
	foreign[1].Team = other.Team
	for _, bad := range [][2]SplitReading{reports(base), {pair[0], {}}, {pair[0], pair[0]}, {pair[0], reports(base)[1]}, revised, foreign} {
		if _, err = restart.Advance(bad, demand); err == nil {
			t.Fatal(bad)
		}
		if got, readErr := restart.Pending(); readErr != nil || got != low {
			t.Fatal(got, readErr)
		}
	}
	high, err := restart.Advance(pair, demand)
	if err != nil || high != (Allocation{9, [2]Limits{{7500, 10 * memoryStep}, {500, 90 * memoryStep}}}) {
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
	j := SplitJournal{filepath.Join(t.TempDir(), "pair"), "taaaaaaaaaaaa", [2]string{"a", "b"}, Limits{8000, 100 * memoryStep}}
	const fixture = `{"Version":1,"Team":"taaaaaaaaaaaa","Workers":["a","b"],"Total":{"CPUMilliCores":8000,"MemoryBytes":409600},"Pending":{"Revision":7,"Parts":[{"CPUMilliCores":500,"MemoryBytes":368640},{"CPUMilliCores":7500,"MemoryBytes":40960}]}}`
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
