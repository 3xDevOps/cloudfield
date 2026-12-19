package vm

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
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

// No helper starts in a team's VM: a helper's environment is kept in the
// VM's record, and the record files of a team's VM stay as they were.
func TestNoHelperStartsInATeamsVM(t *testing.T) {
	h := newTeamHarness(t)
	const key = teamA + "-run-a"
	spec := sessionSpec(key)
	spec.SecretEnv = []string{"TOKEN"}
	h.createStarted(key, spec)
	r := &Runtime{vms: h.engine}
	if !r.TeamHost(key) || r.TeamHost("run-a") {
		t.Fatalf("a team's VM reads as one = %v, a VM of no team = %v", r.TeamHost(key), r.TeamHost("run-a"))
	}
	files := func() [2][]byte {
		t.Helper()
		var out [2][]byte
		for i, path := range []string{h.engine.recordPath(key), h.engine.path(key, recordFile)} {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			out[i] = data
		}
		return out
	}
	before := files()
	id := HelperID(key, guest.HelperRef{Run: "run-b", Incarnation: "life"})
	err := r.StartHelperMain(t.Context(), id, runtime.ExecSpec{Argv: []string{"wait"}, Env: []string{"TOKEN=s3cret"}, Cols: 80, Rows: 24})
	if err == nil || !strings.Contains(err.Error(), "is a team's VM") {
		t.Fatalf("a helper's main process in a team's VM: %v, want it refused as a team's", err)
	}
	if after := files(); !bytes.Equal(after[0], before[0]) || !bytes.Equal(after[1], before[1]) {
		t.Fatal("a record file of the team's VM changed")
	}
	if kept, keptErr := r.HelperEnvKept(id); keptErr != nil || kept {
		t.Fatalf("the helper's environment is kept = %v, %v; want none", kept, keptErr)
	}
}
