package main

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestALaunchHeldForItsOwnerPrintsItsReason(t *testing.T) {
	held := domain.SandboxNotStartedReasonPrefix + domain.CarriedParentReasonPrefix +
		" and it cannot right now: GitHub Actions can write to the repository. Fix that in the repository's settings, or start a new session."
	for _, tc := range []struct {
		run  protocol.Run
		want string
	}{
		{protocol.Run{ID: "run_held", Status: string(domain.RunNeedsAttention), Activity: string(domain.ActivityNeedsYou), Reason: held}, "session run_held Needs you: " + held},
		{protocol.Run{ID: "run_new", Status: string(domain.RunRunning), Activity: string(domain.ActivityWorking)}, "session run_new running"},
		{protocol.Run{ID: "run_asks", Status: string(domain.RunNeedsAttention), Activity: string(domain.ActivityNeedsYou), Reason: "agent asked a question"}, "session run_asks needs-attention"},
	} {
		if got := launchedLine(tc.run); got != tc.want {
			t.Fatalf("launch line %q, want %q", got, tc.want)
		}
	}
}
