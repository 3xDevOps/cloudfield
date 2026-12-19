package twoteam

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	limitsv1 "github.com/3xDevOps/cloudfield/wire/limits/v1"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// retained checks what a removal kept of team under data. entries is the
// kept entries as the removal or teamslice.Quarantined names them: each a
// generation, a slash and the entry's name. want is every file kept, by
// its path from the entry's name on, with its bytes; its first path parts
// are all the names kept.
func retained(t *testing.T, data string, team teamkey.Key, entries []string, want map[string]string) {
	t.Helper()
	dir, err := teamslice.Dir(data, team)
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]string{}
	for _, entry := range entries {
		generation, name, ok := strings.Cut(entry, "/")
		if _, twice := kept[name]; !ok || generation == "" || name == "" || strings.Contains(name, "/") || twice {
			t.Errorf("kept entry %q of %v; want a generation, a slash and a name, each name once", entry, entries)
			continue
		}
		kept[name] = entry
	}
	names := map[string]bool{}
	for file, content := range want {
		name, _, _ := strings.Cut(file, "/")
		names[name] = true
		entry, ok := kept[name]
		if !ok {
			t.Errorf("%s was not kept: the removal kept %v", name, entries)
			continue
		}
		got, err := os.ReadFile(filepath.Join(dir, "quarantine", filepath.FromSlash(entry), filepath.FromSlash(strings.TrimPrefix(file, name))))
		if err != nil || string(got) != content {
			t.Errorf("%s kept as %s holds %q (%v), want %q", file, entry, got, err, content)
		}
	}
	if len(kept) != len(names) || len(entries) != len(names) {
		t.Errorf("the removal kept %v, want only %v", entries, slices.Sorted(maps.Keys(names)))
	}
}

var g8 = []ruleCase{
	{name: "one-order-removes-a-team", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		data := t.TempDir()
		dirA, _ := teamslice.Dir(data, b.a.team)
		dirB, _ := teamslice.Dir(data, b.b.team)
		for _, dir := range []string{dirA, dirB} {
			write(t, filepath.Join(dir, "carried", "disk"), "has a receipt")
			write(t, filepath.Join(dir, "uncarried", "disk"), "has no receipt")
		}
		write(t, filepath.Join(dirA, "stray"), "nobody has a record of it")

		if err := b.assign(b.order(b.a.team, workercheck.ActionWithdraw, 7, 2)); err != nil {
			t.Fatal(err)
		}
		if err := b.remove(b.removal("remove-a", b.a.team, 7, 2), start); err != nil || b.w.Current(la) {
			t.Fatalf("the order: %v, team A's link live %v; want it closed", err, b.w.Current(la))
		}
		if acts := b.e.done(); !slices.Equal(acts, []string{"removed " + b.a.team.String()}) {
			t.Errorf("the machine was asked for %v, want team A's units and slice removed", acts)
		}
		done, err := teamslice.RemoveTeam(data, b.a.team, func(entry string) bool { return entry == "carried" })
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(done.Deleted, []string{"carried"}) {
			t.Errorf("removal: %+v", done)
		}
		retained(t, data, b.a.team, done.Quarantined, map[string]string{
			"stray": "nobody has a record of it", "uncarried/disk": "has no receipt",
		})
		if listed, lErr := teamslice.Quarantined(data, b.a.team); lErr != nil || !sameSet(listed, done.Quarantined) {
			t.Errorf("quarantine lists %v (%v), the removal kept %v", listed, lErr, done.Quarantined)
		}
		left, err := os.ReadDir(dirA)
		if err != nil || len(left) != 1 || left[0].Name() != "quarantine" {
			t.Errorf("team A's folder holds %v (%v), want only its quarantine", left, err)
		}
		for _, entry := range []string{"carried", "uncarried"} {
			if _, err := os.Stat(filepath.Join(dirB, entry, "disk")); err != nil {
				t.Errorf("team B lost %s: %v", entry, err)
			}
		}
		if !b.w.Current(lb) {
			t.Error("team B's link closed")
		}
	}},
}

func settings() teamslice.Settings {
	return teamslice.Settings{
		SlotFloorMilliCores: 500, MemberVMFloorMilliCores: 100, FloorOversell: 1000, WakeAllowance: 1000,
		SlotMemBytes: 2 * gib, MemberVMMemBytes: gib / 2, PausedMemAllowance: 1000,
		MemFloor: 100, MemFloorMinBytes: 2 * gib, HostReserveMemBytes: 2 * gib,
		SandboxProtectedBytes: 4 * gib, DiskOperatorReserveBytes: 20 * gib, DiskPlaceStop: 700,
	}
}

var g14 = []ruleCase{
	{name: "full-machine-refuses-with-class", run: func(t *testing.T) {
		b := newBench(t)
		// 4 cores hold 8 awake sessions at half a core each.
		m := teamslice.Machine{PhysicalCores: 4, MemoryBytes: 256 * gib, DiskBytes: 1024 * gib, Inodes: 1 << 20}
		teams := func(awakeB int64) []teamslice.Team {
			return []teamslice.Team{
				{Key: b.a.team, PartMilli: 4000, Awake: 4, Sandboxes: 4},
				{Key: b.b.team, PartMilli: 5000, Awake: awakeB, Sandboxes: awakeB},
			}
		}
		if err := teamslice.Admit(m, teams(4), settings()); err != nil {
			t.Fatalf("control: a machine exactly full: %v", err)
		}
		// One more, with a grant the worker would take.
		l := b.link(b.b)
		if _, err := b.w.Create(l, b.grant(b.b, "one-more", nil), req("one-more"), start); err != nil {
			t.Fatalf("control: the grant itself is valid: %v", err)
		}
		err := teamslice.Admit(m, teams(5), settings())
		var refusal *teamslice.Refused
		if !errors.As(err, &refusal) || refusal.Class != teamslice.ClassCPU {
			t.Fatalf("one more on a full machine: %v, want a refusal of class cpu", err)
		}
		report, err := b.w.Report(l, false, refusal)
		if err != nil || report.Room || report.Reason != teamslice.ClassCPU {
			t.Errorf("the report: %+v, %v", report, err)
		}
	}},
}

var g17 = []ruleCase{
	{name: "create-over-the-limits", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		b.create(la, b.a, "before")
		// The operator lowers team A's limits. The controller still holds a
		// grant for the old shape: it cannot raise what the worker read.
		lower := func(d *limitsv1.Document) { d.Limits.VCPUs, d.Limits.MemoryBytes = 2, 4*gib }
		if err := b.policy(signed.Limits, b.limitsOf(b.a.team, 2, lower)); err != nil {
			t.Fatal(err)
		}
		if got := b.e.limits[b.a.team]; got.VCPUs != 2 || got.MemoryBytes != 4*gib || b.e.limits[b.b.team].VCPUs != 8 {
			t.Errorf("the machine holds team A to %+v and team B to %+v; want A lowered and B as it was", got, b.e.limits[b.b.team])
		}
		if acts := b.e.done(); !slices.Equal(acts, []string{"limits " + b.a.team.String()}) {
			t.Errorf("the machine was asked for %v, want team A's limits only", acts)
		}
		_, err := b.w.Create(la, b.grant(b.a, "s1", nil), req("s1"), start)
		refused(t, "a granted shape over the lowered limits", err, workercheck.ErrOverLimits)
		for what, change := range map[string]func(*workercheck.Shape){
			"cpu":    func(s *workercheck.Shape) { s.CPUMillis = 2001 },
			"memory": func(s *workercheck.Shape) { s.MemoryBytes = 4*gib + 1 },
		} {
			shape := workercheck.Shape{CPUMillis: 2000, MemoryBytes: 4 * gib}
			change(&shape)
			_, err = b.w.Create(la, b.grant(b.a, "s1", func(g *placementv1.Grant) { g.Shape = shape }), req("s1"), start)
			refused(t, "a granted shape just over the lowered limits: "+what, err, workercheck.ErrOverLimits)
		}
		at := func(g *placementv1.Grant) { g.Shape = workercheck.Shape{CPUMillis: 2000, MemoryBytes: 4 * gib} }
		if _, err = b.w.Create(la, b.grant(b.a, "s1", at), req("s1"), start); err != nil {
			t.Errorf("control: a shape at the lowered limits: %v", err)
		}
		// What ran before the limits fell still answers, and team B is
		// held to its own.
		if _, err = b.w.VM(la, "before"); err != nil {
			t.Errorf("the sandbox made before the limits fell: %v", err)
		}
		b.create(lb, b.b, "b1")
		if teamslice.Weight(4000) > teamslice.Weight(4001) || teamslice.Weight(1<<40) > 10000 {
			t.Error("a slice's weight is not bounded by its reservation")
		}
	}},
	{name: "wake-every-slot", pending: needsWorker},
}

var g18 = []ruleCase{
	{name: "calls", run: func(t *testing.T) {
		b := newBench(t)
		lim, err := workercheck.NewLimiter(workercheck.Rates{CallsPerSecond: 10, CallBurst: 20, Streams: 2, StagedBytesPerSecond: 100, StagedBurst: 1000})
		if err != nil {
			t.Fatal(err)
		}
		// Team A calls in a tight loop for 10 s. Team B calls twice a
		// second.
		var tookA, refusedA, refusedB int
		for ms := 0; ms < 10_000; ms++ {
			now := start.Add(time.Duration(ms) * time.Millisecond)
			if lim.Call(b.a.team, now) {
				tookA++
			} else {
				refusedA++
			}
			if ms%500 == 0 && !lim.Call(b.b.team, now) {
				refusedB++
			}
		}
		if refusedA == 0 || tookA > 20+10*10 {
			t.Errorf("control: team A's tight loop got %d calls in 10 s and %d refusals, want at most 120", tookA, refusedA)
		}
		if refusedB != 0 {
			t.Errorf("team B was refused %d calls while team A looped", refusedB)
		}
	}},
	{name: "streams", run: func(t *testing.T) {
		b := newBench(t)
		lim, _ := workercheck.NewLimiter(workercheck.Rates{CallsPerSecond: 1, CallBurst: 1, Streams: 2, StagedBytesPerSecond: 1, StagedBurst: 1})
		closeA, ok1 := lim.OpenStream(b.a.team)
		_, ok2 := lim.OpenStream(b.a.team)
		_, ok3 := lim.OpenStream(b.a.team)
		if !ok1 || !ok2 || ok3 {
			t.Fatalf("team A's streams: %v %v %v, want two and a refusal", ok1, ok2, ok3)
		}
		if _, ok := lim.OpenStream(b.b.team); !ok {
			t.Error("team B's stream was refused while team A held its two")
		}
		closeA()
		closeA()
		_, ok4 := lim.OpenStream(b.a.team)
		_, ok5 := lim.OpenStream(b.a.team)
		if !ok4 || ok5 {
			t.Errorf("after one of team A's streams closed: %v %v, want one more and a refusal", ok4, ok5)
		}
	}},
	{name: "staged-bytes", run: func(t *testing.T) {
		b := newBench(t)
		lim, _ := workercheck.NewLimiter(workercheck.Rates{CallsPerSecond: 1, CallBurst: 1, Streams: 1, StagedBytesPerSecond: 100, StagedBurst: 1000})
		if !lim.Stage(b.a.team, 1000, start) || lim.Stage(b.a.team, 1, start) {
			t.Fatal("team A staged past its burst")
		}
		if lim.Stage(b.a.team, -1, start) || lim.Stage(b.a.team, 1001, start.Add(time.Hour)) {
			t.Error("a negative size, or a piece larger than the burst, was staged")
		}
		if !lim.Stage(b.b.team, 1000, start) {
			t.Error("team B could not stage while team A's bucket was empty")
		}
		later := start.Add(time.Hour)
		if !lim.Stage(b.a.team, 1000, later) {
			t.Fatal("an hour did not refill team A's bucket")
		}
		if lim.Stage(b.a.team, 501, later.Add(5*time.Second)) || !lim.Stage(b.a.team, 500, later.Add(5*time.Second)) {
			t.Error("5 s refilled team A's bucket by other than 500 bytes")
		}
	}},
	{name: "disk-and-network-per-vm", pending: needsWorker},
}

var g27 = []ruleCase{
	{name: "data-directory-inventory", run: func(t *testing.T) {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "worker.key"), "-----BEGIN OPENSSH PRIVATE KEY-----\nits own\n-----END OPENSSH PRIVATE KEY-----\n")
		write(t, filepath.Join(dir, "operator.pub"), "ssh-ed25519 AAAA operator\n")
		write(t, filepath.Join(dir, "teams", "taaaaaaaaaaaa", "state.json"), "{}")
		found, err := workercheck.SignerInventory(dir, "worker.key")
		if err != nil || len(found) != 0 {
			t.Fatalf("control: a worker with only its own key: %v, %v", found, err)
		}
		// The key's first line lies across the end of the first block read.
		planted := filepath.Join("teams", "taaaaaaaaaaaa", "placement.pem")
		write(t, filepath.Join(dir, planted), string(make([]byte, 64<<10-16))+"-----BEGIN PRIVATE KEY-----\nsigns grants\n")
		found, err = workercheck.SignerInventory(dir, "worker.key")
		if err != nil || !slices.Equal(found, []string{planted}) {
			t.Errorf("a planted signing key: %v, %v", found, err)
		}
		found, err = workercheck.SignerInventory(dir)
		if err != nil || len(found) != 2 {
			t.Errorf("with no key named as its own: %v, %v; want both", found, err)
		}
	}},
	{name: "worker-image-inventory", pending: "the worker image is built outside this repository's tests"},
}
