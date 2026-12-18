// Package workersample measures what a worker's machine, its team slices
// and its session VMs use, as one typed sample for whoever watches the
// machine.
//
// It reads only when asked: a Sampler runs no timer and no goroutine, and
// Observe is the one call that touches a source. It decides nothing. No
// limit, admission or readiness check reads a sample.
//
// A sample holds ids, states, counts, one time and amounts, and no other
// text. What Observe could not measure is absent from the sample and named
// in the gaps it returns beside it, which stay on the machine.
package workersample

import (
	"time"

	"github.com/3xDevOps/cloudfield/wire/signed"
)

const (
	// Version is the version of Sample.
	Version = 1
	// Window is the time a CPU amount is an average over.
	Window = 60 * time.Second
	// Interval is how often a watched machine is observed.
	Interval = 5 * time.Second
)

// State is where a session VM is.
type State string

const (
	// Awake is a VM that runs.
	Awake State = "awake"
	// Paused is a VM frozen in memory, which it still holds.
	Paused State = "paused"
	// Stopped is a VM that is off with its disk kept.
	Stopped State = "stopped"
)

// Sample is one observation of a worker. Its field order is its encoding.
type Sample struct {
	Version     int         `json:"version"`
	WorkerID    string      `json:"worker_id"`
	SampledAt   signed.Time `json:"sampled_at"`
	CPUWindowMS int         `json:"cpu_window_ms"`
	// Machine is the machine's capacity.
	Machine Amount `json:"machine"`
	// Reserve is what the machine's own work uses outside every team.
	Reserve Amount `json:"reserve"`
	// Free is what the machine reads as unused.
	Free  Amount `json:"free"`
	Teams []Team `json:"teams"`
}

// Team is one team's slice and its session VMs. Slice counts everything in
// the slice, so each VM below is inside it once.
type Team struct {
	TeamID string `json:"team_id"`
	Slice  Amount `json:"slice"`
	VMs    []VM   `json:"vms"`
}

// VM is one session VM. Its id is unique within its team only.
type VM struct {
	VMID string `json:"vm_id"`
	// State is one of Awake, Paused and Stopped.
	State string `json:"state"`
	// Helpers counts the sessions in the VM beside its first.
	Helpers *uint64 `json:"helpers,omitempty"`
	Use     Amount  `json:"use"`
}

// Amount is CPU, memory and disk. A nil field was not measured: zero is a
// measured zero.
type Amount struct {
	// CPUMillicores is thousandths of a CPU, averaged over Window.
	CPUMillicores *uint64 `json:"cpu_millicores,omitempty"`
	MemoryBytes   *uint64 `json:"memory_bytes,omitempty"`
	DiskBytes     *uint64 `json:"disk_bytes,omitempty"`
}
