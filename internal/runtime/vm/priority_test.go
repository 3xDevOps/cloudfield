package vm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func (h *harness) cpuWeight(key string) string {
	h.t.Helper()
	data, err := os.ReadFile(filepath.Join(h.units.cgroups, runtime.SessionSlice, unitName(key), "cpu.weight"))
	if err != nil {
		h.t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

// awaitLowered waits for run-a's unit to have the weight of every other.
func (h *harness) awaitLowered(when string) {
	h.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); h.cpuWeight("run-a") != "100"; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			h.t.Fatalf("%s the unit's cpu.weight is %s, want 100", when, h.cpuWeight("run-a"))
		}
	}
}

// A session VM's unit starts, and wakes, at the raised CPU weight and
// keeps it until its start is reported done; a terminal's VM never has it.
func TestASessionVMRunsAheadForCPUFromItsStartUntilTheStartIsDone(t *testing.T) {
	h := newHarness(t)
	vms := &Runtime{vms: h.engine}
	id := h.createStarted("run-a", sessionSpec("run-a"))
	if got := h.cpuWeight("run-a"); got != "1000" {
		t.Fatalf("a started session VM's cpu.weight is %s, want 1000", got)
	}
	vms.EndStartPriority(id)
	h.awaitLowered("after its start was done")

	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.restore(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if got := h.cpuWeight("run-a"); got != "1000" {
		t.Fatalf("a woken session VM's cpu.weight is %s, want 1000", got)
	}
	vms.EndStartPriority(id)
	h.awaitLowered("after its wake was done")

	h.startTerminal()
	if got := h.cpuWeight("terminal-m1"); got != "100" {
		t.Errorf("a terminal VM's cpu.weight is %s, want 100", got)
	}
}

// A start nobody reports done, as one that hangs, loses its CPU weight at
// the limit.
func TestAStartNobodyReportsDoneLosesItsCPUWeightAtTheLimit(t *testing.T) {
	h := newHarness(t)
	h.engine.startPriorityLimit = 50 * time.Millisecond
	h.createStarted("run-a", sessionSpec("run-a"))
	h.awaitLowered("past the limit")
}

// A server that stops before a start is done leaves the VM at the raised
// weight; the next server lowers it, and leaves a VM it is starting itself.
func TestTheNextServerLowersTheCPUWeightAStoppedServerLeftRaised(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	h.engine = h.newEngine(filepath.Dir(h.engine.root))
	h.createStarted("run-b", sessionSpec("run-b"))
	h.engine.settle(t.Context())
	h.awaitLowered("after the next server started")
	if got := h.cpuWeight("run-b"); got != "1000" {
		t.Errorf("the VM the next server is starting has cpu.weight %s, want 1000", got)
	}
}

// A spare session's VM starts with the weight of every other: nobody waits
// for it, and it starts right after the launch it follows. Once a member
// has claimed it, its wake is one a person waits for.
func TestASpareSessionVMStartsAtTheCPUWeightOfTheOthersUntilItIsClaimed(t *testing.T) {
	h := newHarness(t)
	spec := sessionSpec("run-a")
	spec.CacheUnpublished = true
	h.createStarted("run-a", spec)
	if got := h.cpuWeight("run-a"); got != "100" {
		t.Fatalf("a started spare's cpu.weight is %s, want 100", got)
	}
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.restore(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if got := h.cpuWeight("run-a"); got != "100" {
		t.Fatalf("a woken spare's cpu.weight is %s, want 100", got)
	}

	if err := h.engine.publishCache("run-a"); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.restore(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if got := h.cpuWeight("run-a"); got != "1000" {
		t.Errorf("a claimed spare's cpu.weight after a wake is %s, want 1000", got)
	}
}
