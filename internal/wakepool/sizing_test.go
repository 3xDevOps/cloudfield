package wakepool

import (
	"math"
	"testing"
)

func TestHeadroom(t *testing.T) {
	for _, tc := range []struct {
		name            string
		b               Budget
		free, protected int64
	}{
		{"two sleepers at half protect one floor", Budget{CapacityMillicores: 4000, FloorMillicores: 500, Sleepers: 2, AllowanceThousandths: 500}, 8, 1},
		{"one sleeper at a tenth protects a whole floor", Budget{CapacityMillicores: 4000, FloorMillicores: 500, Sleepers: 1, AllowanceThousandths: 100}, 8, 1},
		{"three sleepers at half round up once", Budget{CapacityMillicores: 4000, FloorMillicores: 500, Sleepers: 3, AllowanceThousandths: 500}, 8, 2},
		{"a full allowance protects each sleeper", Budget{CapacityMillicores: 4000, FloorMillicores: 500, Sleepers: 5, AllowanceThousandths: 1000}, 8, 5},
		{"no allowance protects nothing", Budget{CapacityMillicores: 4000, FloorMillicores: 500, Sleepers: 5}, 8, 0},
		{"no sleeper protects nothing", Budget{CapacityMillicores: 4000, FloorMillicores: 500, AllowanceThousandths: 1000}, 8, 0},
		{"free floors bound it", Budget{CapacityMillicores: 4000, FloorMillicores: 500, Awake: 4, InFlight: 2, Sleepers: 9, AllowanceThousandths: 1000}, 2, 2},
		{"host and member charges come off first", Budget{CapacityMillicores: 4000, HostMillicores: 1000, MemberMillicores: 750, FloorMillicores: 500, Sleepers: 9, AllowanceThousandths: 1000}, 4, 4},
		{"a part floor is not a floor", Budget{CapacityMillicores: 1999, FloorMillicores: 500}, 3, 0},
		{"more awake than floors leaves none", Budget{CapacityMillicores: 1000, FloorMillicores: 500, Awake: 5, Sleepers: 1, AllowanceThousandths: 1000}, 0, 0},
		{"charges over the machine leave none", Budget{CapacityMillicores: 1000, HostMillicores: 800, MemberMillicores: 800, FloorMillicores: 500}, 0, 0},
		{"the largest counts do not overflow", Budget{CapacityMillicores: math.MaxInt64, FloorMillicores: 1, Awake: math.MaxInt64 / 2, InFlight: math.MaxInt64 / 2, Sleepers: math.MaxInt64, AllowanceThousandths: 1000}, 1, 1},
		{"the largest sleeper count rounds up exactly", Budget{CapacityMillicores: math.MaxInt64, FloorMillicores: 1, Sleepers: math.MaxInt64, AllowanceThousandths: 999}, math.MaxInt64, 9214148664817921032},
	} {
		got, err := tc.b.Headroom()
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got.Free != tc.free || got.Protected != tc.protected {
			t.Errorf("%s: free %d protected %d, want %d and %d", tc.name, got.Free, got.Protected, tc.free, tc.protected)
		}
	}
}

func TestHeadroomRefusesBadFigures(t *testing.T) {
	ok := Budget{CapacityMillicores: 4000, FloorMillicores: 500}
	for name, change := range map[string]func(*Budget){
		"no floor":             func(b *Budget) { b.FloorMillicores = 0 },
		"negative capacity":    func(b *Budget) { b.CapacityMillicores = -1 },
		"negative host":        func(b *Budget) { b.HostMillicores = -1 },
		"negative member":      func(b *Budget) { b.MemberMillicores = -1 },
		"negative awake":       func(b *Budget) { b.Awake = -1 },
		"negative in flight":   func(b *Budget) { b.InFlight = -1 },
		"negative sleepers":    func(b *Budget) { b.Sleepers = -1 },
		"negative allowance":   func(b *Budget) { b.AllowanceThousandths = -1 },
		"allowance over whole": func(b *Budget) { b.AllowanceThousandths = 1001 },
		"awake sum overflows":  func(b *Budget) { b.Awake, b.InFlight = math.MaxInt64, 1 },
	} {
		b := ok
		change(&b)
		if _, err := b.Headroom(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
