package vm

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// A team's VM gets the value of a variable its spec names in SecretEnv at
// every start and in every new process, from its data disk: neither record
// file holds it. A VM of no team is kept as before.
func TestATeamsVMKeepsNamedValuesOnItsDataDisk(t *testing.T) {
	h := newTeamHarness(t)
	const key = teamA + "-run-a"
	for _, k := range []string{key, "run-a"} {
		spec := sessionSpec(k)
		spec.SecretEnv = []string{"TOKEN"}
		h.createStarted(k, spec)
	}
	holds := func(path string) bool {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return bytes.Contains(data, []byte("s3cret"))
	}
	e := h.engine
	if !holds(e.recordPath("run-a")) || !holds(e.path("run-a", recordFile)) || holds(e.path("run-a", dataDisk)) {
		t.Error("the VM of no team is not kept as before")
	}
	if holds(e.recordPath(key)) || holds(e.path(key, recordFile)) || !holds(e.path(key, dataDisk)) {
		t.Error("the team's VM does not keep the named value on its data disk alone")
	}
	state, err := (&Host{e: e}).State(t.Context(), key)
	if err != nil || !slices.Contains(state.Env, "TOKEN") || !slices.Contains(state.Env, "HOME=/root") {
		t.Errorf("state = %v, %v; want the named variable by name and the others whole", state.Env, err)
	}

	g := h.guest(key)
	started := func(when string) {
		t.Helper()
		if _, _, _, execErr := e.exec(t.Context(), key, []string{"true"}, ""); execErr != nil {
			t.Fatal(execErr)
		}
		specs := append(g.spawned(), g.boots[len(g.boots)-1].Main)
		for _, spec := range specs {
			if spec.ID != guest.MainID && !strings.HasPrefix(spec.ID, "exec") {
				continue
			}
			if !slices.Contains(spec.Env, "TOKEN=s3cret") || !slices.Contains(spec.Env, "HOME=/root") {
				t.Errorf("%s: process %s started without its whole environment", when, spec.ID)
			}
		}
	}
	started("first start")
	if err = e.stop(t.Context(), key, 0); err != nil {
		t.Fatal(err)
	}
	// A server that starts again knows only the files.
	e = h.newEngine(filepath.Dir(e.root))
	e.cfg.Teams, e.dial = h.engine.cfg.Teams, h.engine.dial
	if err = e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	started("cold start by a new server")

	if err = e.stop(t.Context(), key, 0); err != nil {
		t.Fatal(err)
	}
	// The guest writes the data disk. Whatever it leaves there, the VM
	// starts only on the bytes written when it was made.
	rec := mustLoad(t, e, key)
	written, err := os.ReadFile(rec.Data.Path)
	if err != nil {
		t.Fatal(err)
	}
	other := bytes.Replace(written, []byte("s3cret"), []byte("0ther!"), 1)
	noRecord := *rec
	noRecord.Named = nil
	for _, c := range []struct {
		name string
		disk []byte
		rec  *record
	}{
		{"another value of the same length", other, rec},
		{"a disk cut where the values were", written[:rec.Named.Offset], rec},
		{"an empty disk", nil, rec},
		{"a record that does not say where the values are", written, &noRecord},
	} {
		if err = errors.Join(os.WriteFile(rec.Data.Path, c.disk, 0o600), e.store(c.rec)); err != nil {
			t.Fatal(err)
		}
		boots := len(g.boots)
		if err = e.start(t.Context(), key); err == nil || len(g.boots) != boots || strings.Contains(err.Error(), "3cret") || strings.Contains(err.Error(), "0ther") {
			t.Errorf("%s: start = %v after %d boots; want a refusal that names no value, and no boot", c.name, err, len(g.boots)-boots)
		}
		if h.units.vmm(key) != nil {
			t.Errorf("%s: the refused start left the VM running", c.name)
		}
	}
	if err = errors.Join(os.WriteFile(rec.Data.Path, written, 0o600), e.store(rec)); err != nil {
		t.Fatal(err)
	}
	if err = e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	started("start on the disk as it was written")
}

// A helper in a team's VM gets the value of a variable the VM's spec names
// in SecretEnv, and neither record file ever holds it: the record keeps
// the name alone for a value that is the VM's own, and refuses a helper
// whose secret variable has another value or none in the VM. A variable
// the VM's spec named that is no secret of the helper keeps the helper's
// own value.
func TestAHelperInATeamsVMGetsNamedValuesNoRecordHolds(t *testing.T) {
	h := newTeamHarness(t)
	const key = teamA + "-run-a"
	spec := sessionSpec(key)
	spec.Env["GOCACHE"] = "0wn-c4che"
	spec.SecretEnv = []string{"GOCACHE", "TOKEN"}
	h.createStarted(key, spec)
	r := &Runtime{vms: h.engine}
	files := func() [2][]byte {
		t.Helper()
		var out [2][]byte
		for i, path := range []string{h.engine.recordPath(key), h.engine.path(key, recordFile)} {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(data, []byte("s3cret")) || bytes.Contains(data, []byte("0wn-c4che")) || bytes.Contains(data, []byte("0ther-v4lue")) {
				t.Fatalf("%s holds a value of a named variable", path)
			}
			out[i] = data
		}
		return out
	}
	before := files()
	ref := guest.HelperRef{Run: "run-b", Incarnation: "life"}
	id := HelperID(key, ref)
	start := func(env, secret []string) error {
		return r.StartHelperMain(t.Context(), id, runtime.ExecSpec{Argv: []string{"wait"}, Env: env, Cols: 80, Rows: 24}, secret)
	}
	for _, c := range []struct {
		what, name  string
		env, secret []string
	}{
		{"a value that is not the VM's", "TOKEN", []string{"TOKEN=0ther-v4lue"}, []string{"TOKEN"}},
		{"a secret variable the VM keeps no value of", "ADDED", []string{"TOKEN=s3cret", "ADDED=0ther-v4lue"}, []string{"ADDED", "TOKEN"}},
	} {
		for how, err := range map[string]error{"asked": r.HelperValues(key, c.env, c.secret), "started": start(c.env, c.secret)} {
			if err == nil || !strings.Contains(err.Error(), c.name) || strings.Contains(err.Error(), "0ther") || strings.Contains(err.Error(), "s3cret") {
				t.Fatalf("%s, %s: %v; want a refusal that names %s and no value", c.what, how, err, c.name)
			}
		}
		if after := files(); !bytes.Equal(after[0], before[0]) || !bytes.Equal(after[1], before[1]) {
			t.Fatalf("%s: a record file of the team's VM changed", c.what)
		}
		if kept, err := r.HelperEnvKept(id); err != nil || kept {
			t.Fatalf("%s: the helper's environment is kept = %v, %v; want none", c.what, kept, err)
		}
	}

	// GOCACHE was a secret when the VM was made and is none of the helper's:
	// the helper's value is a plain one.
	env := []string{"CLOUDFIELD_RUN_ID=run-b", "TOKEN=s3cret", "GOCACHE=/cache/go-build"}
	if err := r.HelperValues(key, env, []string{"TOKEN"}); err != nil {
		t.Fatal(err)
	}
	if after := files(); !bytes.Equal(after[0], before[0]) || !bytes.Equal(after[1], before[1]) {
		t.Fatal("asking changed a record file of the team's VM")
	}
	if err := start(env, []string{"TOKEN"}); err != nil {
		t.Fatal(err)
	}
	// A cleanup leaves a helper whose environment is not kept.
	if kept, err := r.HelperEnvKept(id); err != nil || !kept {
		t.Fatalf("the placed helper's environment is kept = %v, %v; want kept", kept, err)
	}
	files()
	if rec := mustLoad(t, h.engine, key); !slices.Equal(rec.HelperEnv["run-b"], []string{"CLOUDFIELD_RUN_ID=run-b", "TOKEN", "GOCACHE=/cache/go-build"}) {
		t.Fatalf("the record keeps %v for the helper, want its secret variable by name and the plain one whole", rec.HelperEnv["run-b"])
	}
	whole := func(when, pid string) {
		t.Helper()
		for _, p := range h.guest(key).spawned() {
			if p.ID == pid || pid == "" && slices.Contains(p.Argv, "keeper") {
				if !slices.Contains(p.Env, "TOKEN=s3cret") || !slices.Contains(p.Env, "CLOUDFIELD_RUN_ID=run-b") || !slices.Contains(p.Env, "GOCACHE=/cache/go-build") || slices.Contains(p.Env, "GOCACHE=0wn-c4che") {
					t.Fatalf("%s: the helper's process started with %v, want its whole environment", when, p.Env)
				}
				return
			}
		}
		t.Fatalf("%s: the guest started no process of the helper", when)
	}
	whole("its main process", helperMainID(ref))
	// A server that starts again knows only the files.
	later := h.newEngine(filepath.Dir(h.engine.root))
	later.cfg.Teams, later.dial = h.engine.cfg.Teams, h.engine.dial
	r = &Runtime{vms: later}
	if _, err := r.StartExecPipe(t.Context(), id, runtime.ExecSpec{Argv: []string{"keeper"}, User: "0", CreationKey: "acp-1"}); err != nil {
		t.Fatal(err)
	}
	whole("a process a later server starts", "")
	if err := r.ForgetHelper(id); err != nil {
		t.Fatal(err)
	}
	files()
	if kept, err := r.HelperEnvKept(id); err != nil || kept {
		t.Fatalf("a forgotten helper's environment is kept = %v, %v; want it gone", kept, err)
	}
}

// A team's VM whose data disk no longer holds the values written when it
// was made, or has none, starts no process in a helper: the error is
// runtime.ErrValuesChanged, names no value, and the guest is not asked. A
// disk that cannot be opened for another reason is not known to have
// changed.
func TestAHelperGetsNoProcessOnceItsVMsValuesChanged(t *testing.T) {
	h := newTeamHarness(t)
	const key = teamA + "-run-a"
	spec := sessionSpec(key)
	spec.SecretEnv = []string{"TOKEN"}
	h.createStarted(key, spec)
	r := &Runtime{vms: h.engine}
	id := HelperID(key, guest.HelperRef{Run: "run-b", Incarnation: "life"})
	if err := r.StartHelperMain(t.Context(), id, runtime.ExecSpec{Argv: []string{"wait"}, Env: []string{"TOKEN=s3cret"}, Cols: 80, Rows: 24}, []string{"TOKEN"}); err != nil {
		t.Fatal(err)
	}
	rec := mustLoad(t, h.engine, key)
	written, err := os.ReadFile(rec.Data.Path)
	if err != nil {
		t.Fatal(err)
	}
	disk := rec.Data.Path
	for _, c := range []struct {
		name    string
		put     func() error
		changed bool
	}{
		{"another value of the same length", func() error {
			return os.WriteFile(disk, bytes.Replace(written, []byte("s3cret"), []byte("0ther!"), 1), 0o600)
		}, true},
		{"a disk cut where the values were", func() error { return os.WriteFile(disk, written[:rec.Named.Offset], 0o600) }, true},
		{"no file", func() error { return os.Remove(disk) }, true},
		// A link is never followed, so the open fails with the file there.
		{"a link in the file's place", func() error { return os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), disk) }, false},
	} {
		if err = c.put(); err != nil {
			t.Fatal(err)
		}
		spawned := len(h.guest(key).spawned())
		_, _, _, err = r.Exec(t.Context(), id, []string{"true"}, "")
		if err == nil || errors.Is(err, runtime.ErrValuesChanged) != c.changed || strings.Contains(err.Error(), "3cret") || strings.Contains(err.Error(), "0ther") {
			t.Errorf("%s: exec in the helper = %v; want a refusal with no value that is runtime.ErrValuesChanged: %v", c.name, err, c.changed)
		}
		if got := len(h.guest(key).spawned()) - spawned; got != 0 {
			t.Errorf("%s: the guest was asked to start %d processes, want none", c.name, got)
		}
	}
}

// The record of a VM of no team keeps a helper's environment whole, as
// before.
func TestAHelpersEnvironmentIsKeptWholeInAVMOfNoTeam(t *testing.T) {
	h := newTeamHarness(t)
	spec := sessionSpec("run-a")
	spec.SecretEnv = []string{"TOKEN"}
	h.createStarted("run-a", spec)
	r := &Runtime{vms: h.engine}
	fields := func() map[string]json.RawMessage {
		t.Helper()
		data, err := os.ReadFile(h.engine.recordPath("run-a"))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]json.RawMessage
		if err = json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := fields()
	env := []string{"TOKEN=0ther-v4lue", "ADDED=0ther-v4lue"}
	if err := r.HelperValues("run-a", env, []string{"ADDED", "TOKEN"}); err != nil {
		t.Fatal(err)
	}
	id := HelperID("run-a", guest.HelperRef{Run: "run-b", Incarnation: "life"})
	if err := r.StartHelperMain(t.Context(), id, runtime.ExecSpec{Argv: []string{"wait"}, Env: env, Cols: 80, Rows: 24}, []string{"ADDED", "TOKEN"}); err != nil {
		t.Fatal(err)
	}
	after := fields()
	var got bytes.Buffer
	if err := json.Compact(&got, after["helper_env"]); err != nil || got.String() != `{"run-b":["TOKEN=0ther-v4lue","ADDED=0ther-v4lue"]}` {
		t.Fatalf("the record of a VM of no team keeps %s for the helper (%v), want its environment whole", after["helper_env"], err)
	}
	delete(after, "helper_env")
	if !maps.EqualFunc(before, after, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) }) {
		t.Fatalf("placing a helper changed the record of a VM of no team beyond the helper's environment: %s, was %s", after, before)
	}
}
