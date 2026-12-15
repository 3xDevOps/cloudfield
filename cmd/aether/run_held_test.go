package main

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestALaunchHeldForItsOwnerPrintsItsReason(t *testing.T) {
	held := domain.SandboxNotStartedReasonPrefix + domain.CarriedParentReasonPrefix +
		" and it cannot right now: GitHub Actions can write to the repository. Fix that in the repository's settings, or start a new session."
	run := protocol.Run{ID: "run_held", Status: string(domain.RunNeedsAttention), Activity: string(domain.ActivityNeedsYou), Reason: held}
	if got, want := launchedLine(run), "session run_held Needs you: "+held; got != want {
		t.Fatalf("launch line %q, want %q", got, want)
	}
	started := protocol.Run{ID: "run_new", Status: string(domain.RunRunning), Activity: string(domain.ActivityWorking)}
	if got, want := launchedLine(started), "session run_new running"; got != want {
		t.Fatalf("launch line %q, want %q", got, want)
	}
}
