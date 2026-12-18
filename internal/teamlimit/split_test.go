package teamlimit

import (
	"math"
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

func TestSplitReducesBeforeRaising(t *testing.T) {
	total := Limits{8000, 100}
	demand := [2]Demand{{Limits{500, 10}, Limits{8000, 10}}, {Limits{500, 90}, Limits{500, 90}}}
	start := [2]Limits{{500, 90}, {7500, 10}}
	reduced := [2]Limits{{500, 10}, {500, 10}}
	want := [2]Limits{{7500, 10}, {500, 90}}
	for _, now := range [][2]Limits{start, {reduced[0], start[1]}, {start[0], reduced[1]}, reduced, want} {
		got, err := NextSplit(total, demand, [2]*Limits{&now[0], &now[1]})
		expected := reduced
		if now == reduced || now == want {
			expected = want
		}
		if err != nil || got != expected {
			t.Fatalf("from %+v got %+v, %v; want %+v", now, got, err, expected)
		}
	}
	if _, err := NextSplit(total, demand, [2]*Limits{&reduced[0], nil}); err == nil {
		t.Fatal("raised without confirmation from both workers")
	}
}
