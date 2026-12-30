package scheduler

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A message that rode the command of a new sandbox's agent is recorded
// delivered when the server restarts before the build settled it, so the
// room, which sends again what a restart left queued, does not. The final
// report of the session that build reopened no longer stands either.
func TestTheBootMessageIsDeliveredOnceAcrossARestart(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	if _, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatal(err)
	}
	waitAwake(t, e.sched, ended.ID)
	e.sched.mu.Lock()
	sc := e.sched.runs[ended.ID].sidecar()
	e.sched.mu.Unlock()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	m := &store.RoomMessage{WorkspaceID: ended.WorkspaceID, RunID: ended.ID, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest, Body: "run the tests again", IdempotencyKey: "boot"}
	if _, err := e.db.CreateClaimedRoomMessage(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := e.db.TransitionRoomMessage(ctx, m.ID, store.RoomMessageSent, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.MarkRoomMessageAwaiting(ctx, m.ID, store.CauseSandbox); err != nil {
		t.Fatal(err)
	}
	report := &store.CoordReport{WorkspaceID: ended.WorkspaceID, RunID: ended.ID, Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "success-1"}
	if err := e.db.AppendCoordReport(ctx, report); err != nil {
		t.Fatal(err)
	}
	sc.Starting = &startIntent{Step: protocol.SandboxStepConversation, Agent: true, Boot: m.ID}
	sc.EndedBefore = endedAs(ended)
	if err := e.sched.writeSidecar(sc); err != nil {
		t.Fatal(err)
	}
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	t.Cleanup(func() { _ = s2.Close() })
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := e.db.GetRoomMessage(ctx, m.ID); err != nil || got.State != store.RoomMessageSent || got.AgentDelivery != store.AgentDelivered {
		t.Fatalf("after the restart the boot message is %+v, %v; want it sent and delivered", got, err)
	}
	if got, err := e.db.GetCoordReport(ctx, report.ID); err != nil || got.SupersededAt == nil {
		t.Fatalf("final report after the restart = %+v, %v; want it superseded", got, err)
	}
}

// A message riding the command of a new sandbox's agent, which the room no
// longer shows held, is held for the session's next sandbox again when the
// server restarts before that agent started.
func TestTheBootMessageIsHeldAgainAfterARestartBeforeTheAgentStarted(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	if _, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatal(err)
	}
	waitAwake(t, e.sched, ended.ID)
	e.sched.mu.Lock()
	sc := e.sched.runs[ended.ID].sidecar()
	e.sched.mu.Unlock()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	m := &store.RoomMessage{WorkspaceID: ended.WorkspaceID, RunID: ended.ID, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest, Body: "run the tests again", IdempotencyKey: "boot"}
	if _, err := e.db.CreateClaimedRoomMessage(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := e.db.TransitionRoomMessage(ctx, m.ID, store.RoomMessageSent, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.MarkRoomMessageAwaiting(ctx, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(e.git.checkoutPath(ended.ID), "early-write")
	if err := os.WriteFile(file, []byte("unsaved"), 0600); err != nil {
		t.Fatal(err)
	}
	sc.Starting = &startIntent{Step: protocol.SandboxStepStart, Boot: m.ID, Reopened: gitengine.Reopened{{Key: ended.ID, Path: e.git.checkoutPath(ended.ID), How: gitengine.ReopenAtTip}}}
	if err := e.sched.writeSidecar(sc); err != nil {
		t.Fatal(err)
	}
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	t.Cleanup(func() { _ = s2.Close() })
	ready := make(chan struct{})
	room, _ := roomSender(t, e, ended, func(cfg *collab.Config) {
		cfg.Inject, cfg.SteerQueued, cfg.Ready = s2.Inject, s2.SteerQueued, ready
		cfg.Reattached, cfg.Awaiting, cfg.TakeBackHeld = s2.Reattached, s2.Awaiting, s2.TakeBackHeld
	})
	t.Cleanup(func() { _ = room.Close() })
	// The room starts before the scheduler recovers, as the server starts them.
	if err := room.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	close(ready)
	waitFor(t, "the boot message held for the sandbox again", func() bool { return s2.Awaiting(ended.ID, m.ID) == store.CauseSandbox })
	waitCause(t, e, m.ID, store.CauseSandbox, store.AgentQueued)
	if data, err := os.ReadFile(file); err != nil || string(data) != "unsaved" {
		t.Fatalf("checkout after recovery = %q, %v", data, err)
	}
}

// The record names the message riding the agent's command by the time it
// says the agent started.
func TestTheRecordNamesTheBootMessageOnceTheAgentStarted(t *testing.T) {
	t.Parallel()
	e, run := bootEnv(t)
	_, post := heldRoom(t, e.testEnv, run)
	id := post("run the tests again")
	var during []byte
	e.git.watchHook = func(domain.RunID) { during, _ = os.ReadFile(e.sched.sidecarPath(run)) }
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	var sc sidecar
	if err := json.Unmarshal(during, &sc); err != nil || sc.Starting == nil || !sc.Starting.Agent || sc.Starting.Boot != id {
		t.Fatalf("record once the agent started = %+v, %v; want it to name the message riding the boot", sc.Starting, err)
	}
}
