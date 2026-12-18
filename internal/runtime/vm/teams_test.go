package vm

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/vmkind"
)

const (
	teamA = "taaaaaaaaaaaa"
	teamB = "tbbbbbbbbbbbb"
)

func teamSlice(team teamkey.Key) string { return "aether-t-" + string(team) + ".slice" }

// newTeamHarness is a harness whose engine keeps teams apart under root,
// below its data directory.
func newTeamHarness(t *testing.T, root string) *harness {
	t.Helper()
	h := newHarness(t)
	dataDir := filepath.Dir(h.engine.root)
	teams := filepath.Join(dataDir, root)
	h.engine.cfg.Teams = &TeamLayout{
		Root:           teams,
		Slice:          teamSlice,
		SameFilesystem: disk.SameFilesystem,
		Cgroup: func(cgroupRoot string, team teamkey.Key) string {
			return filepath.Join(cgroupRoot, runtime.SessionSlice, "aether-t.slice", teamSlice(team))
		},
	}
	h.engine.dial = func(vsock string) (helper, error) {
		dir := filepath.Dir(vsock)
		if rel, err := filepath.Rel(teams, dir); err == nil && !strings.HasPrefix(rel, "..") {
			return h.guest(strings.Split(rel, string(filepath.Separator))[0] + "-" + filepath.Base(dir)), nil
		}
		return h.guest(filepath.Base(dir)), nil
	}
	return h
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

func sliceOf(call startCall) string {
	for _, p := range call.properties {
		if slice, ok := strings.CutPrefix(p, "Slice="); ok {
			return slice
		}
	}
	return ""
}

func TestATeamsVMIsKeptUnderItsTeam(t *testing.T) {
	h := newTeamHarness(t, "teams")
	host := &Host{e: h.engine}
	dataDir := filepath.Dir(h.engine.root)
	keys := []string{"run-a", teamA + "-run-a", teamB + "-run-a"}
	for _, key := range keys {
		h.createStarted(key, sessionSpec(key))
	}
	for _, team := range []string{teamA, teamB} {
		vms := filepath.Join(dataDir, "teams", team, "vm")
		for _, path := range []string{
			filepath.Join(vms, "run-a", recordFile), filepath.Join(vms, "run-a", launchFile),
			filepath.Join(vms, "run-a", apiSocket), filepath.Join(vms, recordsDir, "run-a.json"),
		} {
			if !exists(t, path) {
				t.Errorf("%s is missing", path)
			}
		}
		if exists(t, filepath.Join(h.engine.root, team+"-run-a")) || exists(t, filepath.Join(h.engine.root, recordsDir, team+"-run-a.json")) {
			t.Errorf("team %s has files among the machine's own VMs", team)
		}
	}
	if !exists(t, filepath.Join(h.engine.root, "run-a", recordFile)) || !exists(t, filepath.Join(h.engine.root, recordsDir, "run-a.json")) {
		t.Error("the VM of no team moved")
	}

	h.units.mu.Lock()
	started := slices.Clone(h.units.started)
	h.units.mu.Unlock()
	want := []string{"", teamSlice(teamA), teamSlice(teamB)}
	ids := map[int]bool{}
	for i, call := range started {
		if call.name != unitName(keys[i]) || sliceOf(call) != want[i] {
			t.Errorf("unit %d = %s in %q, want %s in %q", i, call.name, sliceOf(call), unitName(keys[i]), want[i])
		}
		if dir := h.engine.dir(keys[i]); call.argv[len(call.argv)-1] != dir {
			t.Errorf("monitor of %s runs in %s, want %s", keys[i], call.argv[len(call.argv)-1], dir)
		}
		ids[mustLoad(t, h.engine, keys[i]).UnitID] = true
	}
	if len(ids) != len(keys) {
		t.Errorf("unit ids = %v, want one per VM", ids)
	}

	listed := func(e *engine) []string {
		t.Helper()
		vms, err := (&Host{e: e}).List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, vm := range vms {
			if vm.Partial || !vm.UnitActive {
				t.Errorf("listed %+v", vm)
			}
			got = append(got, vm.Key)
		}
		return got
	}
	if got := listed(h.engine); !slices.Equal(got, keys) {
		t.Errorf("list = %v, want %v", got, keys)
	}
	if got, err := h.engine.keys(); err != nil || !slices.Equal(got, keys) {
		t.Errorf("keys = %v, %v", got, err)
	}

	// The unit's control group is in the team's slice, not beside the
	// machine's own VMs.
	if frozen, err := host.Freeze(teamA + "-run-a"); err != nil || !frozen {
		t.Fatalf("freeze = %v, %v", frozen, err)
	}
	freezer := filepath.Join(h.units.cgroups, runtime.SessionSlice, "aether-t.slice", teamSlice(teamA), unitName(teamA+"-run-a"), "cgroup.freeze")
	if data, err := os.ReadFile(freezer); err != nil || strings.TrimSpace(string(data)) != "1" {
		t.Errorf("%s = %q, %v", freezer, data, err)
	}
	if err := host.Thaw(teamA + "-run-a"); err != nil {
		t.Fatal(err)
	}

	after := h.newEngine(dataDir)
	after.cfg.Teams, after.dial = h.engine.cfg.Teams, h.engine.dial
	if got := listed(after); !slices.Equal(got, keys) {
		t.Errorf("list after a restart = %v, want %v", got, keys)
	}

	if err := host.Destroy(t.Context(), teamA+"-run-a"); err != nil {
		t.Fatal(err)
	}
	if exists(t, filepath.Join(dataDir, "teams", teamA, "vm", "run-a")) || exists(t, filepath.Join(dataDir, "teams", teamA, "vm", recordsDir, "run-a.json")) {
		t.Error("the destroyed VM left files")
	}
	if got := listed(h.engine); !slices.Equal(got, []string{"run-a", teamB + "-run-a"}) {
		t.Errorf("list after a destroy = %v", got)
	}
}

func TestWithoutATeamLayoutAKeyIsPlacedAsBefore(t *testing.T) {
	h := newHarness(t)
	key := teamA + "-run-a"
	h.createStarted(key, sessionSpec(key))
	if !exists(t, filepath.Join(h.engine.root, key, recordFile)) || !exists(t, filepath.Join(h.engine.root, recordsDir, key+".json")) {
		t.Error("the VM is not among the machine's own")
	}
	if exists(t, filepath.Join(filepath.Dir(h.engine.root), "teams")) {
		t.Error("a teams folder was made")
	}
	if call := h.units.last(); sliceOf(call) != "" {
		t.Errorf("unit started in %q", sliceOf(call))
	}
	if !exists(t, filepath.Join(h.units.cgroups, runtime.SessionSlice, unitName(key))) {
		t.Error("the unit is not in the sessions' slice")
	}
}

func TestOnlyAFolderWhereItsKeyIsKeptIsAVM(t *testing.T) {
	h := newTeamHarness(t, "teams")
	dataDir := filepath.Dir(h.engine.root)
	for _, dir := range []string{
		filepath.Join(h.engine.root, teamA+"-run-x"),
		filepath.Join(dataDir, "teams", "not-a-team", "vm", "run-x"),
		filepath.Join(dataDir, "teams", teamA, "vm", recordsDir),
		filepath.Join(dataDir, "teams", teamA, "host"),
		filepath.Join(dataDir, "teams", teamB, "vm", "run-p"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	got, err := h.engine.folders()
	if err != nil || !slices.Equal(got, []string{teamB + "-run-p"}) {
		t.Errorf("folders = %v, %v", got, err)
	}
}

func TestATeamsVMWhoseSocketsHaveNoPathIsRefusedBeforeItIsMade(t *testing.T) {
	deep := filepath.Join("teams", strings.Repeat("d", 30))
	h := newTeamHarness(t, deep)
	key := teamA + "-" + strings.Repeat("r", 40)
	_, err := h.engine.create(t.Context(), key, sessionSpec(key), options{})
	if err == nil || !strings.Contains(err.Error(), "the path of a socket") {
		t.Fatalf("create = %v", err)
	}
	if exists(t, filepath.Join(filepath.Dir(h.engine.root), "teams")) {
		t.Error("the refused VM left files")
	}
	short := teamA + "-r"
	if n := len(h.engine.dir(short)) + 1 + socketRoom; n > sunPathMax {
		t.Fatalf("the test's short key needs %d bytes", n)
	}
	h.createStarted(short, sessionSpec(short))
}

func TestATeamLayoutIsUnderTheDataDirectory(t *testing.T) {
	slice := func(teamkey.Key) string { return "" }
	cgroup := func(string, teamkey.Key) string { return "" }
	dataDir := filepath.Join(t.TempDir(), "data")
	for root, ok := range map[string]bool{
		"/data/teams": true, "/data/a/teams": true,
		"/data": false, "/": false, "/srv/teams": false, "/data/../srv": false, "/database": false,
	} {
		root = filepath.Join(filepath.Dir(dataDir), root)
		same := func(string, string) (bool, error) { return true, nil }
		err := (&TeamLayout{Root: root, Slice: slice, Cgroup: cgroup, SameFilesystem: same}).check(dataDir)
		if (err == nil) != ok {
			t.Errorf("layout at %s: %v", root, err)
		}
	}
	if err := (&TeamLayout{Root: "/data/teams", Slice: slice, Cgroup: cgroup}).check("/data"); err == nil {
		t.Error("a layout that tells no filesystem from another passed")
	}
	if err := (*TeamLayout)(nil).check("/data"); err != nil {
		t.Errorf("no layout: %v", err)
	}
}

func TestAUnitRunsInTheSessionsSliceUnlessItNamesOne(t *testing.T) {
	plain := runArgs("u.service", []string{"m"}, []string{"CPUWeight=1"})
	if !slices.Contains(plain, "--slice="+runtime.SessionSlice) {
		t.Errorf("args = %v", plain)
	}
	team := runArgs("u.service", []string{"m"}, []string{"Slice=" + teamSlice(teamA)})
	if slices.ContainsFunc(team, func(a string) bool { return strings.HasPrefix(a, "--slice") }) || !slices.Contains(team, "--property=Slice="+teamSlice(teamA)) {
		t.Errorf("args = %v", team)
	}
}

// devices stands in for the machine's mounts: each path is on the device
// of the longest of these folders that holds it.
type devices map[string]int

func (d devices) same(a, b string) (bool, error) {
	of := func(path string) int {
		best, dev := -1, 0
		for mount, n := range d {
			if rel, err := filepath.Rel(mount, path); err == nil && !strings.HasPrefix(rel, "..") && len(mount) > best {
				best, dev = len(mount), n
			}
		}
		return dev
	}
	if of(a) < 0 || of(b) < 0 {
		return true, errors.New("stat failed")
	}
	return of(a) == of(b), nil
}

// The machine has one disk budget and one image store, of the data
// directory's filesystem: a team's VM is made nowhere else.
func TestATeamsVMIsMadeOnlyOnTheDataDirectorysFilesystem(t *testing.T) {
	key := teamA + "-run-a"
	for name, c := range map[string]struct {
		mounts func(dataDir string) devices
		start  bool
		create bool
	}{
		"one filesystem":                   {func(string) devices { return nil }, true, true},
		"the teams on their own":           {func(d string) devices { return devices{filepath.Join(d, "teams"): 1} }, false, false},
		"the machine's VMs on their own":   {func(d string) devices { return devices{filepath.Join(d, "vm"): 1} }, false, false},
		"one team on its own":              {func(d string) devices { return devices{filepath.Join(d, "teams", teamA): 1} }, true, false},
		"one team's VMs on their own":      {func(d string) devices { return devices{filepath.Join(d, "teams", teamA, "vm"): 1} }, true, false},
		"one VM on its own":                {func(d string) devices { return devices{filepath.Join(d, "teams", teamA, "vm", "run-a"): 1} }, true, false},
		"a filesystem that cannot be told": {func(d string) devices { return devices{filepath.Join(d, "teams", teamA): -1} }, true, false},
	} {
		h := newTeamHarness(t, "teams")
		dataDir := filepath.Dir(h.engine.root)
		mounts := c.mounts(dataDir)
		for mount := range mounts {
			if err := os.MkdirAll(mount, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(h.engine.root, 0o700); err != nil {
			t.Fatal(err)
		}
		h.engine.cfg.Teams.SameFilesystem = mounts.same
		if err := h.engine.cfg.Teams.check(dataDir); (err == nil) != c.start {
			t.Errorf("%s: the engine starts: %v", name, err)
		}
		_, err := h.engine.create(t.Context(), key, sessionSpec(key), options{Kind: vmkind.Session})
		if (err == nil) != c.create {
			t.Errorf("%s: create = %v", name, err)
		}
		if err != nil && exists(t, filepath.Join(dataDir, "teams", teamA, "vm", recordsDir)) {
			t.Errorf("%s: the refused VM left a record", name)
		}
		// A VM of no team is placed as on a machine with no layout.
		if _, err := h.engine.create(t.Context(), "run-a", sessionSpec("run-a"), options{Kind: vmkind.Session}); err != nil {
			t.Errorf("%s: create of a VM of no team = %v", name, err)
		}
	}
}
