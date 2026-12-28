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

	resourcesv1 "github.com/cloudfield-ai/cloudfield/wire/resources/v1"
)

const (
	// Version is the version of Sample.
	Version = resourcesv1.Version
	// Window is the time a CPU amount is an average over.
	Window = resourcesv1.CPUWindowMS * time.Millisecond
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

type Sample = resourcesv1.Sample
type Team = resourcesv1.Team
type VM = resourcesv1.VM
type Amount = resourcesv1.Amount
