package workercheck_test

import (
	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// A worker's readers are the fleet link's hooks.
var _ = func(w *workercheck.Worker) fleetlink.Options {
	return fleetlink.Options{
		ApplyPolicy: w.ApplyPolicy, ApplyAssignment: w.ApplyAssignment, RemoveTeam: w.RemoveTeam,
		ApplyDenyList: w.ApplyDenyList, StaleLimits: w.StaleLimits,
	}
}
