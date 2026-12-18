package twoteam

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
)

// held is one entry of a team's folder on a machine, and what the machine
// knows of it.
type held struct {
	name  string
	bytes int
	kind  teamslice.DiskKind
	// awake marks a sandbox in use: it is never offered for reclaim.
	awake   bool
	receipt bool
}

// shortDisk is a data directory where both teams hold entries of the same
// names, and the machine a spare of its own.
type shortDisk struct {
	t    *testing.T
	data string
	of   map[teamkey.Key][]held
}

func newShortDisk(t *testing.T) *shortDisk {
	t.Helper()
	d := &shortDisk{t: t, data: t.TempDir(), of: map[teamkey.Key][]held{
		teamA: {
			{name: "cache", bytes: 4000, kind: teamslice.CacheCopy},
			{name: "asleep", bytes: 6000, kind: teamslice.SleepingSandbox, receipt: true},
			{name: "unsent", bytes: 9000, kind: teamslice.SleepingSandbox},
			{name: "awake", bytes: 5000, kind: teamslice.SleepingSandbox, awake: true},
		},
		teamB: {
			{name: "cache", bytes: 3000, kind: teamslice.CacheCopy},
			{name: "asleep", bytes: 2000, kind: teamslice.SleepingSandbox, receipt: true},
			{name: "awake", bytes: 1000, kind: teamslice.SleepingSandbox, awake: true},
		},
	}}
	d.write(filepath.Join(d.data, "spare"), 7000)
	for team, entries := range d.of {
		dir, err := teamslice.Dir(d.data, team)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			d.write(filepath.Join(dir, e.name, "disk.img"), e.bytes-100)
			d.write(filepath.Join(dir, e.name, "layers", "0"), 100)
		}
	}
	return d
}

func (d *shortDisk) write(path string, size int) {
	d.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		d.t.Fatal(err)
	}
}

// sizes is what team holds now, as the machine measures it.
func (d *shortDisk) sizes(team teamkey.Key) map[string]int64 {
	d.t.Helper()
	sizes, uncounted, err := teamslice.Account(d.data, team)
	if err != nil || uncounted {
		d.t.Fatalf("measuring %s: %v, uncounted %v", team, err, uncounted)
	}
	return sizes
}

// reading is the machine's one reading of its disk: each team's measured
// use against protected, and every entry that is there and not awake, at
// its measured size.
func (d *shortDisk) reading(protected map[teamkey.Key]int64) ([]teamslice.DiskItem, []teamslice.TeamDisk) {
	d.t.Helper()
	var items []teamslice.DiskItem
	if spare, err := os.Stat(filepath.Join(d.data, "spare")); err == nil {
		items = append(items, teamslice.DiskItem{Kind: teamslice.OwnBytes, ID: "spare", Bytes: spare.Size()})
	}
	var teams []teamslice.TeamDisk
	for _, team := range []teamkey.Key{teamA, teamB} {
		sizes := d.sizes(team)
		var used int64
		for _, size := range sizes {
			used += size
		}
		teams = append(teams, teamslice.TeamDisk{Key: team, UsedBytes: used, ProtectedBytes: protected[team]})
		for _, e := range d.of[team] {
			if size, there := sizes[e.name]; there && !e.awake {
				items = append(items, teamslice.DiskItem{Team: team, Kind: e.kind, ID: e.name, Bytes: size, MemberHeldBytes: size, Receipt: e.receipt})
			}
		}
	}
	return items, teams
}

// take carries out every step of the order on the folders.
func (d *shortDisk) take(steps []teamslice.DiskStep) {
	d.t.Helper()
	for _, s := range steps {
		if s.Kind != teamslice.Reclaim {
			continue
		}
		path := filepath.Join(d.data, s.Item.ID)
		if s.Item.Kind != teamslice.OwnBytes {
			dir, err := teamslice.Dir(d.data, s.Item.Team)
			if err != nil {
				d.t.Fatal(err)
			}
			path = filepath.Join(dir, s.Item.ID)
		}
		if err := os.RemoveAll(path); err != nil {
			d.t.Fatal(err)
		}
	}
}

func diskSteps(steps []teamslice.DiskStep) []string {
	var out []string
	for _, s := range steps {
		switch s.Kind {
		case teamslice.Reclaim:
			out = append(out, "take "+filepath.Join(s.Item.Team.String(), s.Item.ID))
		case teamslice.PauseWriters:
			out = append(out, "pause "+s.Team.String())
		case teamslice.OverOwnReserve:
			out = append(out, "over own reserve")
		}
	}
	return out
}

var g16 = []ruleCase{
	{name: "full-team-gives-and-neighbour-keeps", run: func(t *testing.T) {
		d := newShortDisk(t)
		before := d.sizes(teamB)
		if want := map[string]int64{"cache": 3000, "asleep": 2000, "awake": 1000}; !maps.Equal(before, want) {
			t.Fatalf("control: team B measured as %v, want %v", before, want)
		}
		// Team A holds three times its protected bytes; team B holds its
		// protected bytes to the byte.
		protected := map[teamkey.Key]int64{teamA: 8000, teamB: 6000}
		steps := teamslice.DiskOrder(d.reading(protected))
		want := []string{"take spare", "take taaaaaaaaaaaa/cache", "take taaaaaaaaaaaa/asleep", "pause taaaaaaaaaaaa"}
		if got := diskSteps(steps); !slices.Equal(got, want) {
			t.Fatalf("the order of loss is %q, want %q", got, want)
		}
		d.take(steps)
		if after := d.sizes(teamB); !maps.Equal(after, before) {
			t.Errorf("team B holds %v after team A gave; it held %v", after, before)
		}
		if after, want := d.sizes(teamA), map[string]int64{"unsent": 9000, "awake": 5000}; !maps.Equal(after, want) {
			t.Errorf("team A holds %v after it gave, want %v", after, want)
		}
		if _, err := os.Stat(filepath.Join(d.data, "spare")); !os.IsNotExist(err) {
			t.Errorf("the machine's own spare stayed: %v", err)
		}

		// One byte past its protected bytes team B gives too, under the
		// same names: the order tells the teams apart by what each holds,
		// not by what an entry is called. It gives only until it is inside
		// again: its cache covers the byte, so its sleeping sandbox stays
		// and its writers run on.
		d = newShortDisk(t)
		protected[teamB] = 5999
		steps = teamslice.DiskOrder(d.reading(protected))
		want = append(want, "take tbbbbbbbbbbbb/cache")
		if got := diskSteps(steps); !slices.Equal(got, want) {
			t.Fatalf("with team B a byte over, the order is %q, want %q", got, want)
		}
		d.take(steps)
		if after, want := d.sizes(teamB), map[string]int64{"asleep": 2000, "awake": 1000}; !maps.Equal(after, want) {
			t.Errorf("team B a byte over holds %v after it gave, want %v", after, want)
		}
		if got := diskSteps(teamslice.DiskOrder(d.reading(protected))); !slices.Equal(got, []string{"pause taaaaaaaaaaaa"}) {
			t.Errorf("a second reading, with team B inside again: %q, want nothing of team B", got)
		}

		// How far team B gives follows how far over it is. Team A is inside
		// here, so every step past the spare is team B's.
		for name, c := range map[string]struct {
			protectedB int64
			want       []string
			left       map[string]int64
		}{
			"at its protected bytes once the cache went": {3000, []string{"take tbbbbbbbbbbbb/cache"}, map[string]int64{"asleep": 2000, "awake": 1000}},
			"a byte over once the cache went":            {2999, []string{"take tbbbbbbbbbbbb/cache", "take tbbbbbbbbbbbb/asleep"}, map[string]int64{"awake": 1000}},
			"still over with all given":                  {999, []string{"take tbbbbbbbbbbbb/cache", "take tbbbbbbbbbbbb/asleep", "pause tbbbbbbbbbbbb"}, map[string]int64{"awake": 1000}},
		} {
			d = newShortDisk(t)
			steps = teamslice.DiskOrder(d.reading(map[teamkey.Key]int64{teamA: 24000, teamB: c.protectedB}))
			if got := diskSteps(steps); !slices.Equal(got, append([]string{"take spare"}, c.want...)) {
				t.Errorf("team B %s: the order is %q, want the spare and %q", name, got, c.want)
			}
			d.take(steps)
			if after := d.sizes(teamB); !maps.Equal(after, c.left) {
				t.Errorf("team B %s: it holds %v after it gave, want %v", name, after, c.left)
			}
		}

		// With both teams inside, the machine is short by its own doing
		// and no team gives anything.
		d = newShortDisk(t)
		steps = teamslice.DiskOrder(d.reading(map[teamkey.Key]int64{teamA: 24000, teamB: 6000}))
		if got, want := diskSteps(steps), []string{"take spare", "over own reserve"}; !slices.Equal(got, want) {
			t.Errorf("with both teams inside, the order is %q, want %q", got, want)
		}
	}},
	{name: "no-release-without-a-receipt", run: func(t *testing.T) {
		d := newShortDisk(t)
		protected := map[teamkey.Key]int64{teamA: 8000, teamB: 6000}
		// The sandbox whose work is not confirmed durable is the largest
		// thing team A holds, and the team is still over after giving all
		// else.
		steps := teamslice.DiskOrder(d.reading(protected))
		d.take(steps)
		left := d.sizes(teamA)
		if left["unsent"] != 9000 || left["unsent"]+left["awake"] <= protected[teamA] {
			t.Fatalf("team A holds %v after giving, want its unconfirmed sandbox whole and the team still over %d", left, protected[teamA])
		}
		if got := diskSteps(teamslice.DiskOrder(d.reading(protected))); !slices.Equal(got, []string{"pause taaaaaaaaaaaa"}) {
			t.Errorf("a second reading, with team A still over: %q, want only its writers paused", got)
		}

		// Control: once its work is confirmed, the same sandbox goes.
		d = newShortDisk(t)
		d.of[teamA][2].receipt = true
		steps = teamslice.DiskOrder(d.reading(protected))
		want := []string{"take spare", "take taaaaaaaaaaaa/cache", "take taaaaaaaaaaaa/unsent", "take taaaaaaaaaaaa/asleep"}
		if got := diskSteps(steps); !slices.Equal(got, want) {
			t.Fatalf("control: with a receipt, the order is %q, want %q", got, want)
		}
		d.take(steps)
		if after, want := d.sizes(teamA), map[string]int64{"awake": 5000}; !maps.Equal(after, want) {
			t.Errorf("control: team A holds %v, want %v", after, want)
		}
	}},
	{name: "full-team-on-a-short-worker", pending: needsWorker},
}
