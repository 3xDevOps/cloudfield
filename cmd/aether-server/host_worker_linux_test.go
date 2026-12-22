package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
)

// A machine that joined a fleet takes no team's orders unless both
// switches are set to 1.
func TestWorkerSessionsAreOffUnlessSwitchedOn(t *testing.T) {
	for _, c := range []struct {
		preview, sessions string
		want              bool
	}{
		{"", "", false}, {"1", "", false}, {"", "1", false}, {"1", "0", false}, {"1", "true", false}, {"0", "1", false}, {"1", "1", true},
	} {
		t.Setenv(workerPreviewEnv, c.preview)
		t.Setenv(workerSessionsEnv, c.sessions)
		if got := workerSessions(); got != c.want {
			t.Errorf("with %s=%q and %s=%q the session path is on: %v, want %v", workerPreviewEnv, c.preview, workerSessionsEnv, c.sessions, got, c.want)
		}
	}
}

// Switched on with a part missing, the machine serves nothing and says
// which parts it lacks. It makes nothing under its data directory, and
// takes no order: the fleet link is never served.
func TestAWorkerThatLacksAPartServesNoSession(t *testing.T) {
	t.Parallel()
	dir := fleetWorker(t)
	before, err := os.ReadDir(filepath.Join(dir, "host"))
	if err != nil {
		t.Fatal(err)
	}
	served := false
	opts := fleetlink.Options{VMs: func(context.Context) (int, error) {
		served = true
		return 0, nil
	}}
	err = hostWorkerServe(t.Context(), dir, opts, nil, workerParts{})
	if err == nil {
		t.Fatal("a machine with none of its parts served sessions")
	}
	for _, want := range []string{
		workerSessionsEnv, "what holds a team to its limits", "what freezes a team that lost its controller", "what carries a controller's calls",
		"where the fleet service takes its inventory", "the directory a session's state disk holds",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if served {
		t.Error("the machine's fleet link was served")
	}
	after, err := os.ReadDir(filepath.Join(dir, "host"))
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Errorf("the refusal left %d entries in the machine's host directory, and there were %d", len(after), len(before))
	}
	for _, made := range []string{"teams", "vm"} {
		if _, statErr := os.Stat(filepath.Join(dir, made)); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("the refusal made %s under the data directory: %v", made, statErr)
		}
	}
}

// The VMs a worker counts are those its engine lists and those being
// made, each once.
func TestAWorkerCountsEachVMOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const listed, both, starting = "taaaaaaaaaaaa-run-1", "taaaaaaaaaaaa-run-2", "tbbbbbbbbbbbb-run-1"
	for _, key := range []string{both, starting} {
		leave, err := fleetlink.Admit(dir, key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(leave)
	}
	list := func(context.Context) ([]vm.VM, error) { return []vm.VM{{Key: listed}, {Key: both}}, nil }
	if n, err := workerVMs(t.Context(), dir, list); err != nil || n != 3 {
		t.Errorf("the worker counts %d VMs, %v; want 3", n, err)
	}
	unread := errors.New("the engine cannot list its VMs")
	if _, err := workerVMs(t.Context(), dir, func(context.Context) ([]vm.VM, error) { return nil, unread }); !errors.Is(err, unread) {
		t.Errorf("a list the engine could not make was counted: %v", err)
	}
}

// A drain is not over on a machine where any team has made a VM call.
func TestAWorkerThatTookATeamsCallsHasNotShownItsReleases(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := workerNeverHeld(dir); err != nil {
		t.Fatalf("a machine no team has called: %v", err)
	}
	journal := filepath.Join(dir, "teams", "taaaaaaaaaaaa", "host", "journal.jsonl")
	if err := os.MkdirAll(filepath.Dir(journal), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := workerNeverHeld(dir); err == nil || !strings.Contains(err.Error(), journal) {
		t.Errorf("a machine one team has called: %v", err)
	}
}
