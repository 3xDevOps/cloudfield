// Package stoplog times the steps of a server stop, so the journal names
// the step a slow stop waited in.
package stoplog

import (
	"log/slog"
	"time"
)

// Slow is how long a step may take before it is logged as a warning.
const Slow = 3 * time.Second

// Step runs one step of a stop and logs how long it took. A step still
// running after Slow is logged then, with what it waits on, so a stop that
// is killed in that step has named it.
func Step(name, waitsOn string, fn func() error) error {
	start := time.Now()
	waiting := time.AfterFunc(Slow, func() {
		slog.Warn("stop: still in a step", "step", name, "waits_on", waitsOn, "after", Slow)
	})
	err := fn()
	took := time.Since(start).Round(time.Millisecond)
	if waiting.Stop() {
		slog.Info("stop: step done", "step", name, "took", took)
	} else {
		slog.Warn("stop: slow step done", "step", name, "took", took, "waits_on", waitsOn)
	}
	return err
}
