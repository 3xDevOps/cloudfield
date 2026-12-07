package gitengine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// reportedSnapshot is the run.diff payload of r's checkout as its VM reports
// it.
func (r *baseReceive) reportedSnapshot(t *testing.T) (tree string, data []byte) {
	t.Helper()
	tree = gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
	data, err := json.Marshal(events.RunDiffPayload{Tree: tree, Head: gitOutput(t, r.checkout, "rev-parse", "HEAD")})
	if err != nil {
		t.Fatal(err)
	}
	return tree, data
}

func (r *baseReceive) watch(t *testing.T) *vmWatch {
	t.Helper()
	return &vmWatch{e: r.e, run: baseRun, meta: r.meta, ctx: t.Context(), lastTree: gitOutput(t, r.checkout, "rev-parse", r.base+"^{tree}")}
}

// A record whose steps together take longer than one step's limit, each
// within it, records the snapshot.
func TestAVMRecordGivesEachStepItsOwnLimit(t *testing.T) {
	t.Parallel()
	r := newBaseReceive(t)
	useGitWrapper(t, r.e, filepath.Join(t.TempDir(), "git"), `case " $* " in *" --raw "*|*" update-ref --stdin "*) /bin/sleep 8 ;; esac`)
	w := r.watch(t)
	tree, data := r.reportedSnapshot(t)
	start := time.Now()
	if err := w.record(data); err != nil {
		t.Fatalf("a record of four 8 s steps = %v after %v, want the snapshot recorded", err, time.Since(start))
	}
	if took := time.Since(start); took <= snapshotTimeout || w.lastTree != tree {
		t.Fatalf("the record took %v and recorded %q, want over %v and %q", took, w.lastTree, snapshotTimeout, tree)
	}
}

// A guest lookup that never answers ends at the step's limit, not when the
// copy of the objects, which may run for as long as they keep arriving,
// would end.
func TestAStuckGuestLookupEndsAtItsStep(t *testing.T) {
	r := newBaseReceive(t)
	r.e.vmRecordStep = 500 * time.Millisecond
	r.e.cfg.VM = &VM{Guest: func(ctx context.Context, _ domain.RunID) (*guest.Git, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	w := r.watch(t)
	_, data := r.reportedSnapshot(t)
	recorded := make(chan error, 1)
	go func() { recorded <- w.record(data) }()
	select {
	case err := <-recorded:
		if err == nil {
			t.Fatal("a record whose guest lookup never answered recorded the snapshot")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a guest lookup that never answered still held the record after 10 s with a 500 ms step")
	}
}
