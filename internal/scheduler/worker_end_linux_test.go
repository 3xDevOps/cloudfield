package scheduler

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestWorkerEndAfterRestart(t *testing.T) {
	ctx, f := t.Context(), newWorkerCapture(t)
	s, run := f.s, f.run.ID
	rt := newFakeRuntime()
	rt.containers["vm"] = &fakeContainer{spec: runtime.Spec{CreationKey: string(run)}}
	s.cfg.Store, s.cfg.WorkerSessions, s.cfg.Runtime = f.db, &timedWorkerLink{}, rt
	s.superCtx, s.acp = ctx, newACPDriver(s)
	r, err := f.db.GetRun(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	end := &endIntent{Kind: endKindEnding, Outcome: domain.RunAbandoned, Step: protocol.SandboxStepRemove}
	entry := s.entryFromSidecar(r, sidecar{ContainerID: "vm", Ending: end})
	s.runs[run] = entry
	if err := s.writeEndOnce(ctx, entry); err != nil {
		t.Fatal(err)
	}
	sc, err := s.readSidecar(run)
	if err != nil || sc.Ending == nil || sc.Ending.WorkerEnd == nil || *sc.Ending.WorkerEnd != (workerEnd{Worker: "worker", Generation: 1}) {
		t.Fatalf("recorded worker end: %v", err)
	}
	// Restore the row as it was between persisting the intent and
	// committing the final status.
	if err := f.db.UpdateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	delete(s.runs, run)
	recovery := workerRecovery{s: s, run: run}
	if err := recovery.try(ctx, nil); err != nil {
		t.Fatal(err)
	}
	entry = s.runs[run]
	if entry == nil || entry.status != domain.RunRunning || entry.end == nil {
		t.Fatal("lost the pending transition")
	}
	if err := s.writeEndOnce(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if row, err := f.db.GetRun(ctx, run); err != nil || row.Status != domain.RunAbandoned || row.FinishedAt == nil {
		t.Fatalf("finish the recorded end: %v", err)
	}
	delete(s.runs, run)
	now := time.Now().UTC()
	if err := f.db.BeginWorkerRelease(ctx, run, 1, now); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*sidecar){
		func(sc *sidecar) { sc.Ending.WorkerEnd = nil },
		func(sc *sidecar) { sc.Ending.WorkerEnd.Generation++ },
		func(sc *sidecar) { sc.Ending.WorkerEnd.Worker = "another" },
		func(sc *sidecar) { sc.ContainerID = "another" },
		func(sc *sidecar) { sc.Ending.Kind = endKindReleasing },
		func(sc *sidecar) { sc.Ending.Outcome = domain.RunRunning },
	} {
		other := entry.sidecar()
		copied, target := *sc.Ending, *sc.Ending.WorkerEnd
		other.Ending, copied.WorkerEnd = &copied, &target
		change(&other)
		if err := s.writeSidecar(other); err != nil {
			t.Fatal(err)
		}
		s.cleanupTerminalSidecars(ctx)
		if s.runs[run] != nil {
			t.Fatal("adopted a different end")
		}
		if other.Ending.WorkerEnd != nil {
			if got, _, err := s.reconcileRetainedSidecarForDelete(ctx, run); err == nil || got != nil {
				t.Fatal("retried a different end")
			}
		}
	}
	// A relabel writes the new outcome to the sidecar first.
	sc.Ending.Outcome = domain.RunMerged
	if err := s.writeSidecar(sc); err != nil {
		t.Fatal(err)
	}
	s.cleanupTerminalSidecars(ctx)
	if got := s.runs[run]; got == nil || got.containerID != "vm" || got.end == nil || got.end.Step != protocol.SandboxStepRemove {
		t.Fatal("did not resume the pending removal")
	}
	if err := s.writeEndOnce(ctx, s.runs[run]); err != nil {
		t.Fatal(err)
	}
	if row, err := f.db.GetRun(ctx, run); err != nil || row.Status != domain.RunMerged {
		t.Fatalf("finish the recorded relabel: %v", err)
	}
	if _, err := s.resumeFresh(ctx, run, r.MemberID, nil, false, func() {}); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("resume during removal: %v", err)
	}
	delete(s.runs, run)
	src := store.WorkerReturn{Worker: "worker", Generation: 1, Wake: 4, Digest: [32]byte{1}, Operation: fmt.Sprintf("end-%s-1-4", run)}
	if err := f.db.UnplaceReleasedRun(ctx, run, src, now); err != nil {
		t.Fatal(err)
	}
	s.cleanupTerminalSidecars(ctx)
	if got := s.runs[run]; got == nil || got.containerID != "" || !got.gone {
		t.Fatal("the recorded return still names a sandbox to remove")
	}
}
