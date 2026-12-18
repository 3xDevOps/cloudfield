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

// A socket's path holds 107 bytes: a team's VM whose longest socket path is
// exactly that is made, and one a byte longer is refused before anything
// of it is.
func TestATeamsVMWhoseSocketsHaveNoPathIsRefusedBeforeItIsMade(t *testing.T) {
	h := newTeamHarness(t, "teams")
	// A short data directory of the test's own: the harness makes its one
	// under TMPDIR, which may leave a socket no path at all.
	dataDir, err := os.MkdirTemp("/tmp", "vmt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	e := h.newEngine(dataDir)
	layout := *h.engine.cfg.Teams
	e.cfg.Teams = &layout
	// The folder of the teams and the run's name share what the data
	// directory, the team's folder and the socket's name leave of a path.
	left := sunPathMax - socketRoom - len(filepath.Join(dataDir, "d", teamA, "vm", "r")) + 1
	if left < 2 {
		t.Fatalf("the test's data directory %s leaves no path for a socket of a team's VM", dataDir)
	}
	run := min(left-1, 48)
	layout.Root = filepath.Join(dataDir, strings.Repeat("d", left-run))
	fits, over := teamA+"-"+strings.Repeat("r", run), teamA+"-"+strings.Repeat("r", run+1)
	longest := func(key string) int { return len(e.path(key, vsockSocket+"_4294967295")) }
	if longest(fits) != 107 || longest(over) != 108 {
		t.Fatalf("the test's longest socket paths are %d and %d bytes, want 107 and 108", longest(fits), longest(over))
	}
	_, err = e.create(t.Context(), over, sessionSpec(over), options{Kind: vmkind.Session})
	if err == nil || !strings.Contains(err.Error(), "the path of a socket") {
		t.Fatalf("create with a socket path of 108 bytes = %v", err)
	}
	if exists(t, layout.Root) {
		t.Error("the refused VM left files")
	}
	if _, err = e.create(t.Context(), fits, sessionSpec(fits), options{Kind: vmkind.Session}); err != nil {
		t.Fatalf("create with a socket path of 107 bytes = %v", err)
	}
}

// A team's folder and its folder of VMs are folders: nothing is made
// through a link there, which may lead where the list of VMs does not
// read, and the list says so instead of leaving a team's VMs out.
func TestNoTeamsVMIsMadeThroughALink(t *testing.T) {
	key := teamA + "-run-a"
	for name, folder := range map[string]string{
		"the team's folder":        filepath.Join("teams", teamA),
		"the team's folder of VMs": filepath.Join("teams", teamA, "vm"),
	} {
		h := newTeamHarness(t, "teams")
		dataDir := filepath.Dir(h.engine.root)
		target, link := filepath.Join(dataDir, "elsewhere"), filepath.Join(dataDir, folder)
		if err := errors.Join(os.MkdirAll(target, 0o700), os.MkdirAll(filepath.Dir(link), 0o700), os.Symlink(target, link)); err != nil {
			t.Fatal(err)
		}
		_, err := h.engine.create(t.Context(), key, sessionSpec(key), options{Kind: vmkind.Session})
		if err == nil || !strings.Contains(err.Error(), "is a symbolic link") {
			t.Errorf("%s is a link: create = %v", name, err)
		}
		if entries, readErr := os.ReadDir(target); readErr != nil || len(entries) != 0 {
			t.Errorf("%s is a link: the refused create left %d entries where it leads, %v", name, len(entries), readErr)
		}
		if keys, listErr := h.engine.folders(); listErr == nil || !strings.Contains(listErr.Error(), "is a symbolic link") {
			t.Errorf("%s is a link: folders = %v, %v", name, keys, listErr)
		}
		if vms, listErr := (&Host{e: h.engine}).List(t.Context()); listErr == nil {
			t.Errorf("%s is a link: the host listed %d VMs", name, len(vms))
		}
		// A machine that cannot list its VMs makes none: a new VM takes a
		// network no VM on the list has.
		other := teamB + "-run-a"
		if _, err = h.engine.create(t.Context(), other, sessionSpec(other), options{Kind: vmkind.Session}); err == nil || !strings.Contains(err.Error(), "is a symbolic link") {
			t.Errorf("%s is a link: create of another team's VM = %v", name, err)
		}
		if err = errors.Join(os.Remove(link), os.MkdirAll(link, 0o700)); err != nil {
			t.Fatal(err)
		}
		for _, made := range []string{key, other} {
			if _, err = h.engine.create(t.Context(), made, sessionSpec(made), options{Kind: vmkind.Session}); err != nil {
				t.Errorf("%s is a folder: create of %s = %v", name, made, err)
			}
		}
		if keys, listErr := h.engine.folders(); listErr != nil || !slices.Equal(keys, []string{key, other}) {
			t.Errorf("%s is a folder: folders = %v, %v", name, keys, listErr)
		}
	}
}

func TestATeamLayoutIsUnderTheDataDirectory(t *testing.T) {
	slice := func(teamkey.Key) string { return "" }
	cgroup := func(string, teamkey.Key) string { return "" }
	dataDir := filepath.Join(t.TempDir(), "data")
	for root, ok := range map[string]bool{
		"/data/teams": true, "/data/a/teams": true, "/data/vm2": true,
		// The machine's own VMs are in the data directory's vm folder: a
		// team's folder there would be listed as one of them.
		"/data/vm": false, "/data/vm/teams": false,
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

// The teams' folder and the folder of the machine's own VMs are reached
// through folders alone: a link below the data directory may lead one into
// the other, whatever the two are called.
func TestATeamLayoutIsNotReachedThroughALink(t *testing.T) {
	for name, c := range map[string]struct {
		folders []string
		// link is a link and the folder it leads to.
		link [2]string
		root string
		ok   bool
	}{
		"folders":                   {folders: []string{"vm", "teams"}, root: "teams", ok: true},
		"a folder above the teams'": {folders: []string{"vm", "a"}, root: "a/teams", ok: true},
		"nothing there yet":         {root: "a/teams", ok: true},
		"the teams' folder leads to the machine's VMs":                                {folders: []string{"vm"}, link: [2]string{"teams", "vm"}, root: "teams"},
		"the machine's VMs' folder leads to the teams'":                               {folders: []string{"teams"}, link: [2]string{"vm", "teams"}, root: "teams"},
		"a folder above the teams' that are not there yet leads to the machine's VMs": {folders: []string{"vm"}, link: [2]string{"a", "vm"}, root: "a/teams"},
		"a folder above the teams' leads elsewhere":                                   {folders: []string{"vm", "b"}, link: [2]string{"a", "b"}, root: "a/teams"},
	} {
		dataDir := filepath.Join(t.TempDir(), "data")
		for _, folder := range append([]string{""}, c.folders...) {
			if err := os.MkdirAll(filepath.Join(dataDir, folder), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if c.link[0] != "" {
			if err := os.Symlink(filepath.Join(dataDir, c.link[1]), filepath.Join(dataDir, c.link[0])); err != nil {
				t.Fatal(err)
			}
		}
		layout := &TeamLayout{
			Root:           filepath.Join(dataDir, c.root),
			Slice:          teamSlice,
			Cgroup:         func(string, teamkey.Key) string { return "" },
			SameFilesystem: disk.SameFilesystem,
		}
		err := layout.check(dataDir)
		if (err == nil) != c.ok || err != nil && !strings.Contains(err.Error(), "is a symbolic link") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A team layout is a host's: a server's runtime keeps no teams apart and
// takes none.
func TestAServersRuntimeTakesNoTeamLayout(t *testing.T) {
	if _, err := New(Config{Teams: &TeamLayout{}}); err == nil || !strings.Contains(err.Error(), "team layout") {
		t.Errorf("a runtime with a team layout: %v", err)
	}
	if _, err := New(Config{}); err == nil || strings.Contains(err.Error(), "team layout") {
		t.Errorf("a runtime with no team layout and nothing else: %v", err)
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
