package scheduler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func frozenSelection(p store.FrozenWorker) (artifact.Digest, error) {
	b, err := json.Marshal(struct {
		Version int
		Worker  store.FrozenWorker
	}{1, p})
	if err != nil {
		return artifact.Digest{}, err
	}
	return sha256.Sum256(b), nil
}

// InspectFrozenWorker matches an immutable scheduler record with the same
// controller's database. The selection names recovery inputs, never a
// removal decision. The caller verifies the actual bytes before use.
func InspectFrozenWorker(ctx context.Context, db *store.DB, raw []byte, run domain.RunID) (store.FrozenWorker, artifact.Digest, error) {
	var none store.FrozenWorker
	var zero artifact.Digest
	var sc sidecar
	if err := json.Unmarshal(raw, &sc); err != nil {
		return none, zero, fmt.Errorf("scheduler: decode frozen worker record: %w", err)
	}
	b, err := json.Marshal(sc)
	end := sc.Ending
	if err != nil || !bytes.Equal(raw, b) || run == "" || sc.RunID != string(run) || sc.ContainerID == "" ||
		sc.ExitObserved || sc.DestroyPending || sc.TerminalMember != "" || sc.HelperHost != "" || len(sc.HelperLinks) != 0 ||
		sc.PauseUnconfirmed || sc.CaptureWaived || sc.EvidencePending || len(sc.PendingInputs) != 0 || sc.InputPublishPending || end == nil || !end.gitStaged() ||
		end.Kind != endKindEnding && end.Kind != endKindReleasing || end.Step != protocol.SandboxStepSave ||
		end.StartAfter || end.WorkerStopping || end.WorkerEnd != nil || end.Captured != nil || end.Park != nil {
		return none, zero, store.ErrConflict
	}
	g := end.WorkerGit
	if g.Intent.Run != run || g.Exited || g.Selection == zero || g.State == zero || g.At.IsZero() {
		return none, zero, store.ErrConflict
	}
	if t := end.Timed; t != nil && (end.Kind != endKindReleasing || t.Worker == nil ||
		t.Worker.Intent != g.Intent || !t.Worker.At.Equal(g.At) || sc.AsleepSince == nil ||
		!t.Asleep.Equal(*sc.AsleepSince) || t.Sandbox != sandboxInstance(&supervised{containerID: runtime.ID(sc.ContainerID)})) {
		return none, zero, store.ErrConflict
	}
	row, err := db.GetRun(ctx, run)
	if err != nil {
		return none, zero, err
	}
	if sc.WorkspaceID != string(row.WorkspaceID) || sc.AgentSessionID != row.HarnessSessionID || sc.Mode != row.Mode || row.Spare || len(row.Extras) != 0 {
		return none, zero, store.ErrConflict
	}
	proof, err := db.FrozenWorker(ctx, g.Intent, g.At, g.State)
	if err != nil {
		return none, zero, err
	}
	got, err := frozenSelection(proof)
	if err != nil || got != g.Selection {
		return none, zero, errors.Join(store.ErrConflict, err)
	}
	return proof, got, nil
}
