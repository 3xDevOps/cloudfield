package twoteam

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// pressureEnv names the plan of a run on a worker. Without it nothing here
// reads a machine.
const pressureEnv = "AETHER_TWOTEAM_PRESSURE"

// pressurePlan is what whoever loads a worker tells the reading of it.
type pressurePlan struct {
	// Rule is G13 or G15.
	Rule string `json:"rule"`
	// CgroupRoot is where the worker's cgroup tree is mounted.
	CgroupRoot string      `json:"cgroup_root"`
	TeamA      teamkey.Key `json:"team_a"`
	TeamB      teamkey.Key `json:"team_b"`
	// Seconds is how long the machine is read, once every EveryMillis.
	Seconds     int `json:"seconds"`
	EveryMillis int `json:"every_ms"`

	// G13: the slot floor, the units of team B's awake slots, and two
	// files of echo times, one count of microseconds a line, read once
	// the readings end.
	FloorMilliCores int64    `json:"floor_millicores"`
	Slots           []string `json:"slots"`
	QuietEchoes     string   `json:"quiet_echoes"`
	StormEchoes     string   `json:"storm_echoes"`

	// G15: team B's entitlement, the share of team A's cap at which its
	// guard acts, the units of team A's awake sessions, and a file of the
	// worker's own counts for team B, read once the readings end.
	EntitledBytes uint64   `json:"entitled_bytes"`
	GuardPercent  int      `json:"guard_percent"`
	AwakeA        []string `json:"awake_a"`
	Counts        string   `json:"counts"`
}

func loadPlan(path string) (pressurePlan, error) {
	var p pressurePlan
	data, err := os.ReadFile(path)
	if err != nil {
		return p, err
	}
	if err := strict(data, &p); err != nil {
		return p, fmt.Errorf("%s: %w", path, err)
	}
	switch {
	case p.Rule != "G13" && p.Rule != "G15":
		return p, fmt.Errorf("%s: rule %q is neither G13 nor G15", path, p.Rule)
	case !p.TeamA.Valid() || !p.TeamB.Valid() || p.TeamA == p.TeamB:
		return p, fmt.Errorf("%s: team_a and team_b are two team keys", path)
	case p.CgroupRoot == "" || p.Seconds < 1 || p.EveryMillis < 1:
		return p, fmt.Errorf("%s: cgroup_root, seconds and every_ms are all needed", path)
	}
	return p, nil
}

// strict reads data as one JSON value with no name into does not have and
// nothing after it.
func strict(data []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("more than one value")
	}
	return nil
}

// readCounts reads the worker's counts for team B. Each of the four is
// written out as a number: one left out or null was not counted, and is
// never taken for zero.
func readCounts(path string) (*agentCounts, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var read struct {
		Freezes *int `json:"freezes"`
		Stops   *int `json:"stops"`
		Saves   *int `json:"saves"`
		Faults  *int `json:"operator_faults"`
	}
	if err := strict(data, &read); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if read.Freezes == nil || read.Stops == nil || read.Saves == nil || read.Faults == nil {
		return nil, fmt.Errorf("%s: freezes, stops, saves and operator_faults are each a number", path)
	}
	return &agentCounts{*read.Freezes, *read.Stops, *read.Saves, *read.Faults}, nil
}

// echoes reads a file of echo times. No file named is no echo read; a
// named file that cannot be read is an error.
func echoes(path string) ([]time.Duration, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []time.Duration
	for _, field := range strings.Fields(string(data)) {
		usec, err := strconv.ParseUint(field, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		out = append(out, time.Duration(usec)*time.Microsecond)
	}
	return out, nil
}

// judge reads r against the plan's rule, with the files the plan names.
func (p pressurePlan) judge(r readings) (verdict, error) {
	if p.Rule == "G13" {
		quiet, errQuiet := echoes(p.QuietEchoes)
		storm, errStorm := echoes(p.StormEchoes)
		return judgeCPU(r, p.FloorMilliCores, p.Slots, quiet, storm), errors.Join(errQuiet, errStorm)
	}
	var counts *agentCounts
	if p.Counts != "" {
		var err error
		if counts, err = readCounts(p.Counts); err != nil {
			return verdict{}, err
		}
	}
	return judgeMemory(r, p.EntitledBytes, p.GuardPercent, p.AwakeA, counts), nil
}

// TestPressureOnAWorker reads a worker that someone else has put under the
// load of G13's or G15's test line, and fails unless the readings show the
// line. It starts no load and no VM.
func TestPressureOnAWorker(t *testing.T) {
	path := os.Getenv(pressureEnv)
	if path == "" {
		t.Skip("reads a worker while it is under load: " + pressureEnv + " names the plan of the run")
	}
	p, err := loadPlan(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := observe(t.Context(), p.CgroupRoot, p.TeamA, p.TeamB, time.Duration(p.EveryMillis)*time.Millisecond, time.Duration(p.Seconds)*time.Second)
	if err != nil {
		t.Fatalf("after %d readings: %v", len(r), err)
	}
	v, err := p.judge(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %d readings over %s", p.Rule, len(r), r[len(r)-1].at-r[0].at)
	for _, line := range v.read {
		t.Log(line)
	}
	for _, line := range v.lacking {
		t.Errorf("not shown, for lack of %s", line)
	}
	for _, line := range v.against {
		t.Errorf("against the line: %s", line)
	}
}

func TestPressurePlan(t *testing.T) {
	dir := t.TempDir()
	file := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	const head = `{"cgroup_root": "/sys/fs/cgroup", "team_a": "taaaaaaaaaaaa", "team_b": "tbbbbbbbbbbbb", "seconds": 120, "every_ms": 1000, `

	plan := func(name, rest string) pressurePlan {
		t.Helper()
		p, err := loadPlan(file(name, head+rest))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	quiet, loud := file("quiet", "10000\n12000\n"), file("loud", "20000\n62000\n")
	cpu := plan("cpu.json", `"rule": "G13", "floor_millicores": 500, "slots": ["b1.service", "b2.service"], "quiet_echoes": "`+quiet+`", "storm_echoes": "`+loud+`"}`)
	held := storm(t, 90, map[string]int64{"b1.service": 500, "b2.service": 475}, 30)
	if v, err := cpu.judge(held); err != nil || !v.shown() {
		t.Errorf("control: a plan for G13 over readings that show it: %+v, %v", v, err)
	}
	cpu.StormEchoes = ""
	if v, err := cpu.judge(held); err != nil || len(v.lacking) != 1 || len(v.against) != 0 {
		t.Errorf("a plan that names no echoes under load: %+v, %v", v, err)
	}
	cpu.StormEchoes = file("bad", "20ms\n")
	if _, err := cpu.judge(held); err == nil {
		t.Error("echo times that are no counts were read")
	}
	cpu.StormEchoes = filepath.Join(dir, "absent")
	if _, err := cpu.judge(held); err == nil {
		t.Error("a named file of echo times that is not there was taken for none")
	}

	memory := plan("memory.json", `"rule": "G15", "entitled_bytes": 160, "guard_percent": 90, "awake_a": ["a1.service"], "counts": "`+
		file("counts", `{"freezes": 0, "stops": 0, "saves": 0, "operator_faults": 0}`)+`"}`)
	squeezed := squeeze(t, 90, nil)
	if v, err := memory.judge(squeezed); err != nil || !v.shown() {
		t.Errorf("control: a plan for G15 over readings that show it: %+v, %v", v, err)
	}
	memory.Counts = file("fault", `{"freezes": 0, "stops": 0, "saves": 0, "operator_faults": 1}`)
	if v, err := memory.judge(squeezed); err != nil || len(v.against) != 1 {
		t.Errorf("a recorded operator fault: %+v, %v", v, err)
	}
	memory.Counts = file("other", `{"freezes": 0, "thaws": 0}`)
	if _, err := memory.judge(squeezed); err == nil {
		t.Error("counts with a name nobody asked for were read")
	}
	for what, counts := range map[string]string{
		"no count at all":                 `{}`,
		"null":                            `null`,
		"three of the four":               `{"freezes": 0, "stops": 0, "saves": 0}`,
		"one that is null":                `{"freezes": 0, "stops": 0, "saves": 0, "operator_faults": null}`,
		"a second object after the first": `{"freezes": 0, "stops": 0, "saves": 0, "operator_faults": 0} {"stops": 1}`,
	} {
		memory.Counts = file("partial", counts)
		if v, err := memory.judge(squeezed); err == nil {
			t.Errorf("counts that are %s were read: %+v", what, v)
		}
	}
	memory.Counts = ""
	if v, err := memory.judge(squeezed); err != nil || len(v.lacking) != 1 || len(v.against) != 0 {
		t.Errorf("a plan that names no counts: %+v, %v", v, err)
	}

	for what, plan := range map[string]string{
		"another rule":        head + `"rule": "G14"}`,
		"a second object":     head + `"rule": "G13"} {"rule": "G15"}`,
		"a name nobody reads": head + `"rule": "G13", "floor": 500}`,
		"one team twice":      strings.Replace(head, "tbbbbbbbbbbbb", "taaaaaaaaaaaa", 1) + `"rule": "G13"}`,
		"no team key":         strings.Replace(head, "tbbbbbbbbbbbb", "team-b", 1) + `"rule": "G13"}`,
		"no length":           strings.Replace(head, `"seconds": 120`, `"seconds": 0`, 1) + `"rule": "G15"}`,
	} {
		if _, err := loadPlan(file("plan.json", plan)); err == nil {
			t.Errorf("a plan with %s was taken", what)
		}
	}
}
