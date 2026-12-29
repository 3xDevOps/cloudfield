package vm

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// A VM a server made before the pinned mark gets it on its login files at
// its next cold start, where no guest handle of them is alive, and not when
// an updated server reattaches to it, wakes it or restores it.
func TestOnlyAColdStartMarksAnOlderVMsLoginFiles(t *testing.T) {
	h := newHarness(t)
	memberHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(memberHome, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memberHome, ".claude/.credentials.json"), []byte(`{"made":"up"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := sessionSpec("run-a")
	spec.Mounts = []runtime.Mount{
		{HostPath: memberHome, ContainerPath: "/root"},
		{HostPath: memberHome, Subpath: ".claude/.credentials.json", ContainerPath: "/root/.claude/.credentials.json"},
		{HostPath: memberHome, Subpath: ".claude", ContainerPath: "/root/.config/claude", ReadOnly: true},
	}
	h.createStarted("run-a", spec)
	e := h.newEngine(h.engine.cfg.DataDir)
	e.cfg.PinnedLogin = func(m runtime.Mount) bool { return m.Subpath == ".claude/.credentials.json" }
	starts := func() int {
		h.units.mu.Lock()
		defer h.units.mu.Unlock()
		return len(h.units.started)
	}
	check := func(when string, marked bool) {
		t.Helper()
		rec, err := e.load("run-a")
		if err != nil {
			t.Fatal(err)
		}
		want := []runtime.MountKind{"", "", ""}
		if marked {
			want[1] = runtime.MountPinned
		}
		var kinds []runtime.MountKind
		for _, m := range rec.Mounts {
			kinds = append(kinds, m.Kind)
		}
		if !slices.Equal(kinds, want) {
			t.Fatalf("%s: the record's mount kinds are %q, want %q", when, kinds, want)
		}
		// A restored guest runs on the mounts of the boot it was saved from.
		h.units.mu.Lock()
		var boot string
		for _, c := range h.units.started {
			if args := strings.Join(c.launch.Args, " "); !strings.Contains(args, "--restore") {
				boot = args
			}
		}
		h.units.mu.Unlock()
		if strings.Contains(boot, ",pinned") != marked {
			t.Fatalf("%s: the guest booted with %q, want the mark %v", when, boot, marked)
		}
	}

	before := starts()
	if err := e.start(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if starts() != before {
		t.Fatal("a reattach started the VM again")
	}
	check("reattach", false)
	if err := e.pause(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := e.resume(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	check("wake", false)
	if err := e.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := e.restore(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	check("restore", false)
	if err := e.stop(t.Context(), "run-a", 0); err != nil {
		t.Fatal(err)
	}
	if err := e.start(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	check("cold start", true)
	if err := e.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := e.restore(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	check("restore after the cold start", true)
}
