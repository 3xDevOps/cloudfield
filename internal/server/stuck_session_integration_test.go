//go:build integration

package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/children"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestIntegrationStuckSession holds one session's lifecycle lock with a
// pause its runtime never answers, then has the session's parent cancel it
// again and again, each call giving up. Another member must still launch
// and the parent's socket must still answer. The first cancel records the
// session's end at once, so the session shows it ending, and a later cancel
// succeeds at once rather than wait for the lock or start another end. Once
// the pause lets go, that end finishes though its caller gave up: the
// session ends once, as its parent stopped it, and its sandbox goes.
func TestIntegrationStuckSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	t.Setenv("CLOUDFIELD_FAKE_AGENT", "fake-agent {task}")
	e, srv := newCoordEnv(ctx, t, false)
	release := make(chan struct{})
	defer close(release)

	const (
		parentTask = "stuck parent task"
		childTask  = "stuck child task"
		otherTask  = "another member's task"
		// coordSlots is the coordination socket's connection cap for one session.
		coordSlots = 16
		gaveUp     = 2 * time.Second
		prompt     = 20 * time.Second
	)
	socketOf := func(run string) string { return filepath.Join(e.coordDir(run), coordtransport.SocketName) }
	e.e2e(t).script(parentTask, func(c *e2eContainer) {
		var receipt protocol.ChildReceipt
		if err := coordtransport.Call(ctx, socketOf(c.spec.CreationKey), protocol.MethodChildStart, protocol.ChildStartParams{
			Harness: "fake", Purpose: "stuck work", Task: childTask, IdempotencyKey: "stuck-1",
		}, &receipt); err != nil {
			c.output("agent-error: child start: " + err.Error() + "\r\n")
			return
		}
		c.output("child:" + receipt.RunID + "\r\n")
		<-release
	})
	e.e2e(t).script(childTask, func(*e2eContainer) { <-release })
	e.e2e(t).script(otherTask, func(*e2eContainer) { <-release })

	ctrl, client := srv.control(t, e.ada.key)
	enabled := true
	if err := ctrl.Call(protocol.MethodChildSettings, protocol.ChildSettingsParams{Enabled: &enabled}, nil); err != nil {
		t.Fatalf("child.settings: %v", err)
	}
	parent := e.launch(t, ctrl, parentTask, "fake")
	att := openAttach(t, client, parent.ID)
	childID := waitValue(t, att, "child:")
	waitRun(t, ctrl, childID, func(r protocol.Run) bool { return r.Status == string(domain.RunRunning) })

	paused, unstick := e.e2e(t).holdPause(childID)
	defer unstick()
	pauseCtrl, _ := srv.control(t, e.ada.key)
	pauseDone := make(chan error, 1)
	go func() {
		pauseDone <- pauseCtrl.Call(protocol.MethodRunPause, protocol.RunIDParams{RunID: childID}, nil)
	}()
	select {
	case <-paused:
	case <-time.After(prompt):
		t.Fatal("run.pause never reached the runtime")
	}

	var agents sync.WaitGroup
	for range coordSlots {
		agents.Go(func() {
			callCtx, stop := context.WithTimeout(ctx, gaveUp)
			defer stop()
			_ = coordtransport.Call(callCtx, socketOf(parent.ID), protocol.MethodChildCancel, protocol.ChildRunParams{RunID: childID}, nil)
		})
	}
	agents.Wait()

	boCtrl, _ := srv.control(t, e.bo.key)
	launched := make(chan error, 1)
	go func() {
		launched <- boCtrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
			WorkspaceID: string(e.ws.ID), Task: otherTask, Harness: "fake", Mode: string(domain.LaunchTUI),
		}, nil)
	}()
	select {
	case err := <-launched:
		if err != nil {
			t.Errorf("another member's run.launch: %v", err)
		}
	case <-time.After(prompt):
		t.Errorf("another member's run.launch did not answer within %v while session %s was stuck", prompt, childID)
	}

	statusCtx, stop := context.WithTimeout(ctx, prompt)
	err := coordtransport.Call(statusCtx, socketOf(parent.ID), protocol.MethodCoordStatus, nil, nil)
	stop()
	if err != nil {
		t.Errorf("the parent's coordination socket after its %d cancels gave up: %v", coordSlots, err)
	}

	if child := waitRun(t, ctrl, childID, func(protocol.Run) bool { return true }); child.Status != string(domain.RunRunning) ||
		child.Sandbox == nil || child.Sandbox.State != protocol.SandboxEnding {
		t.Errorf("session %s while its pause is stuck after the cancels = %s with sandbox %+v, want it running with its end recorded", childID, child.Status, child.Sandbox)
	}

	raw, err := json.Marshal(protocol.ChildRunParams{RunID: childID})
	if err != nil {
		t.Fatal(err)
	}
	subsessions := childrenOf(t, srv.srv)
	cancelled := make(chan error, 1)
	go func() {
		callCtx, stop := context.WithTimeout(ctx, gaveUp)
		defer stop()
		_, handleAgentErr := subsessions.HandleAgent(callCtx, domain.RunID(parent.ID), protocol.MethodChildCancel, raw)
		if handleAgentErr == nil {
			handleAgentErr = callCtx.Err()
		}
		cancelled <- handleAgentErr
	}()
	select {
	case cancelledErr := <-cancelled:
		if cancelledErr == nil || !strings.Contains(cancelledErr.Error(), "is still ending") {
			t.Errorf("child.cancel while the end waits for the pause = %v, want it told the end is still under way before its caller gives up after %v", cancelledErr, gaveUp)
		}
	case <-time.After(prompt):
		t.Errorf("child.cancel was still waiting for session %s %v after its caller gave up", childID, prompt-gaveUp)
	}

	unstick()
	select {
	case pauseDoneErr := <-pauseDone:
		if pauseDoneErr != nil {
			t.Fatalf("run.pause: %v", pauseDoneErr)
		}
	case <-time.After(prompt):
		t.Fatal("run.pause did not return once the runtime answered")
	}
	child := waitRun(t, ctrl, childID, func(r protocol.Run) bool {
		return domain.RunStatus(r.Status).Terminal() && r.Sandbox != nil && r.Sandbox.State == protocol.SandboxNone
	})
	if child.Status != string(domain.RunCompleted) || !strings.Contains(child.Reason, parent.ID) {
		t.Errorf("session %s after its end = %s (%q), want it completed as stopped by its parent %s", childID, child.Status, child.Reason, parent.ID)
	}
	waitDestroyed(ctx, t, srv.srv, domain.RunID(childID))
	kills := 0
	for after, more := uint64(0), true; more; {
		var page protocol.WorkspaceTimelineResult
		if err = ctrl.Call(protocol.MethodWorkspaceTimeline, protocol.WorkspaceTimelineParams{
			WorkspaceID: string(e.ws.ID), RunID: childID, Types: []string{string(events.TypeTimeline)}, AfterSeq: after,
		}, &page); err != nil {
			t.Fatalf("workspace.timeline: %v", err)
		}
		for _, ev := range page.Events {
			var entry events.TimelinePayload
			if json.Unmarshal(ev.Payload, &entry) == nil && entry.Kind == events.TimelineKill {
				kills++
			}
		}
		after, more = page.NextSeq, page.More
	}
	if kills != 1 {
		t.Errorf("session %s has %d kill entries on its timeline after %d cancels, want the one end its parent started", childID, kills, coordSlots+1)
	}
	assertNoAgentError(t, att)
}

func childrenOf(t *testing.T, srv *Server) *children.Service {
	t.Helper()
	for _, named := range srv.services {
		if svc, ok := named.svc.(*children.Service); ok {
			return svc
		}
	}
	t.Fatal("the server has no subsession service")
	return nil
}
