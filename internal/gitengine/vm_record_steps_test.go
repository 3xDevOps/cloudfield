package gitengine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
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

// tricklingGuest is packingGuest whose object copy starts a valid pack of
// one large blob and then sends one byte of it every 100 ms, never a gap
// the copy's no-progress timer would end.
type tricklingGuest struct{ packingGuest }

func (tricklingGuest) Objects(_ *guestpb.ObjectsRequest, stream grpc.ServerStreamingServer[guestpb.Chunk]) error {
	// Pack v2 of one object: a 65,535-byte blob, zlib with one stored block.
	head := []byte{'P', 'A', 'C', 'K', 0, 0, 0, 2, 0, 0, 0, 1, 0xbf, 0xff, 0x1f, 0x78, 0x01, 0x00, 0xff, 0xff, 0x00, 0x00}
	if err := stream.Send(&guestpb.Chunk{Data: head}); err != nil {
		return err
	}
	for {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case <-time.After(100 * time.Millisecond):
		}
		if err := stream.Send(&guestpb.Chunk{Data: []byte{'x'}}); err != nil {
			return err
		}
	}
}

// A copy that keeps making progress still ends at the record's total, the
// time the guest gives its own snapshot attempt.
func TestATricklingCopyEndsAtTheSnapshotTotal(t *testing.T) {
	r := newBaseReceiveServing(t, func(checkout string) guestpb.GitServer {
		return tricklingGuest{packingGuest{checkout: checkout}}
	})
	r.e.vmSnapshot = time.Second
	w := r.watch(t)
	_, data := r.reportedSnapshot(t)
	recorded := make(chan error, 1)
	go func() { recorded <- w.record(data) }()
	select {
	case err := <-recorded:
		if err == nil {
			t.Fatal("a copy that never finished recorded the snapshot")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("a trickling copy still held the record after 15 s with a 1 s total")
	}
}
