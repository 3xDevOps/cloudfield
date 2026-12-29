package sshd

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// heldRuns launches every session held for its owner, as the scheduler
// leaves a launch that must start as a carried session and cannot.
type heldRuns struct{ *fakeRuns }

const heldReason = domain.SandboxNotStartedReasonPrefix + domain.CarriedParentReasonPrefix +
	" and it cannot right now: GitHub Actions can write to the repository. Fix that in the repository's settings, or start a new session."

func (r heldRuns) LaunchWithOptions(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, opts domain.LaunchOptions) (*domain.Run, error) {
	run, err := r.fakeRuns.LaunchWithOptions(ctx, workspace, member, account, task, harness, mode, opts)
	if run != nil {
		run.Status, run.Activity, run.Reason = domain.RunNeedsAttention, domain.ActivityNeedsYou, heldReason
	}
	return run, err
}

func TestALaunchHeldForItsOwnerReturnsItWaiting(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.Runs = heldRuns{&fakeRuns{}} })
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodRunLaunch, protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Task: "say pong", Harness: "claude"})
	if perr != nil {
		t.Fatalf("held launch = %v, want its session", perr)
	}
	var res protocol.RunLaunchResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	got := res.Run
	if res.Waiting != nil || got.Status != string(domain.RunNeedsAttention) || got.Activity != string(domain.ActivityNeedsYou) || got.Reason != heldReason || got.StartedAt != nil {
		t.Fatalf("launch result %+v (waiting %+v), want the session needing its owner with the held reason and not started", got, res.Waiting)
	}
}
