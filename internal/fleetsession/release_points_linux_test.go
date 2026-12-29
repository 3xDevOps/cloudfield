package fleetsession_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workerpoint"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// flattened is a machine's disks whose one checkout flattens to image.
type flattened struct{ image []byte }

func (flattened) State() (name, target string) { return "var/lib/state", "/var/lib/state" }

func (f flattened) FlattenCheckout(_ context.Context, _ teamkey.Key, _ string, _ int64, _, dst string) (gitengine.FlatDisk, error) {
	if err := os.WriteFile(dst, f.image, 0o600); err != nil {
		return gitengine.FlatDisk{}, err
	}
	sum := sha256.Sum256(f.image)
	return gitengine.FlatDisk{Path: dst, Digest: hex.EncodeToString(sum[:]), Size: int64(len(f.image))}, nil
}

// TestAControllerStoresAStoppedVMAndTheWorkerReleasesIt runs the whole
// sequence between a controller and a worker in one process: the
// controller's caller, its durable store and its delivery records, and
// the worker's export and release over the machine's own removal. Only
// the engine and the link are stand-ins.
func TestAControllerStoresAStoppedVMAndTheWorkerReleasesIt(t *testing.T) {
	b := fleetsession.NewReleaseBench(t)
	ctx, epoch := b.Link()
	run := domain.RunID(fleetsession.ReleaseRun)

	// The controller's own records of the session and of its create.
	if err := os.MkdirAll(filepath.Join(b.Dir(), "controller"), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := storetest.OpenDurable(filepath.Join(b.Dir(), "controller", "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	objects, err := artifact.OpenLocal(filepath.Join(b.Dir(), "controller"))
	if err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "workspace", BaseBranch: "main"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	memberKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshKey, err := ssh.NewPublicKey(memberKey)
	if err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{
		DisplayName: "Member", PublicKey: string(bytes.TrimSpace(ssh.MarshalAuthorizedKey(sshKey))),
		Color: "#e6194b", Role: domain.RoleCollaborator,
	}
	if err = db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateRunWithID(ctx, &domain.Run{
		ID: run, WorkspaceID: ws.ID, MemberID: member.ID, Task: "release", Harness: "fake", Mode: domain.LaunchTUI,
		Status: domain.RunRunning, Machine: fleetsession.ReleaseWorker, VMGeneration: 2,
	}); err != nil {
		t.Fatal(err)
	}
	controller := b.Controller()
	admission := b.Admission()
	doc, err := placementv1.SignStatement(controller, placementv1.Statement{
		Version: placementv1.Version, Worker: fleetsession.ReleaseWorker, Team: fleetsession.ReleaseTeam, Epoch: admission.Epoch,
		Under: placementv1.UnderOrder, Seq: admission.Seq, Session: string(run), Kind: "session", Class: "standard", Generation: 2,
		Shape: placementv1.Shape{CPUMillis: 1000, MemoryBytes: 1 << 30}, EndBy: signed.At(b.Now().Add(time.Hour)),
		CreateID: fleetsession.ReleaseCreate, IssuedAt: signed.At(b.Now()), CreateBy: signed.At(b.Now().Add(time.Minute)),
	})
	if err != nil {
		t.Fatal(err)
	}
	statement, err := placementv1.OpenStatement(doc, controller.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}

	checkout := bytes.Repeat([]byte("flattened checkout\n"), 4096)
	exports, err := b.Residents().Exports(flattened{checkout}, b.Dir())
	if err != nil {
		t.Fatal(err)
	}
	recovery, err := workerrecovery.New(fleetsession.ReleaseTeam, db, objects, b.Dir())
	if err != nil {
		t.Fatal(err)
	}
	holds := 0
	points := workerpoint.Points{
		Recovery: recovery, Records: db,
		Reach: func(_ context.Context, worker string) (workerpoint.Worker, error) {
			if worker != fleetsession.ReleaseWorker {
				return nil, errors.New("another worker was reached for")
			}
			return exports, nil
		},
		Hold: func(context.Context, domain.RunID) (func(), error) {
			holds++
			return func() { holds-- }, nil
		},
		State: workerpoint.Mapping{Dir: "var/lib/state", Target: "/var/lib/state"},
		Now:   b.Now,
	}
	session := workerpoint.Session{
		Session:  workerrecovery.Session{Team: fleetsession.ReleaseTeam, Worker: fleetsession.ReleaseWorker, Run: run, Generation: 2},
		CreateID: fleetsession.ReleaseCreate, Epoch: epoch,
	}
	// The worker carries the first operation out and its answer is lost.
	var sent []workerrelease.Operation
	lose := true
	send := func(_ context.Context, op workerrelease.Operation) (workerrelease.Confirmation, error) {
		if holds != 1 {
			return workerrelease.Confirmation{}, errors.New("the operation was sent with the session not held")
		}
		sent = append(sent, op)
		got, sendErr := b.Residents().Release(ctx, op)
		if sendErr == nil && lose {
			lose = false
			return workerrelease.Confirmation{}, errors.New("the link closed")
		}
		return got, sendErr
	}
	// The controller reads the stopped VM for a point, which the release
	// then is of: its wake is the one the machine holds for the VM, and
	// its time the one the release stores the same disk at.
	point, err := points.Stopped(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	wake := point.Wake
	if wake == 0 || wake != b.Wake() {
		t.Fatalf("the point is of wake %d, and the machine holds %d for the VM", wake, b.Wake())
	}
	stored := func() workerpoint.Stored {
		t.Helper()
		kept, openErr := workerrelease.OpenDeliveries(filepath.Join(b.Dir(), "controller", "deliveries"), workerrelease.LocalDisk)
		if openErr != nil {
			t.Fatal(openErr)
		}
		return workerpoint.Stored{
			ID: "operation-1", At: point.At, Wake: wake, Readable: true, DB: db, Objects: objects, Kept: kept, Send: send,
			Admitted: workercapture.Admitted{Statement: statement, OrderRef: admission.GrantID, Admission: admission},
		}
	}

	if got, releaseErr := points.Release(ctx, session, stored()); !errors.Is(releaseErr, workerrelease.ErrUnconfirmed) {
		t.Fatalf("a release whose answer was lost: %+v, %v", got, releaseErr)
	}
	if held, recorded := b.Left(); held || recorded {
		t.Fatalf("the worker did not carry the operation out: VM held %v, generation recorded %v", held, recorded)
	}
	if len(sent) != 1 || len(sent[0].Request.Receipts) != 2 || sent[0].Epoch != epoch {
		t.Fatalf("the worker was sent %+v", sent)
	}
	// The release stored the disk at the point's own time: the session
	// still has that one point, under the same manifest.
	kept, err := db.StatePoints(ctx, run)
	if err != nil || len(kept) != 1 || kept[0].Manifest != point.Manifest || kept[0] != point || kept[0].Wake != sent[0].Wake {
		t.Fatalf("the controller's recovery points: %+v, %v, want the one read before the release, %+v", kept, err, point)
	}
	if parked, parkErr := db.HasParkedCheckouts(ctx, run); parkErr != nil || !parked {
		t.Fatalf("the controller holds no parked checkout: %v", parkErr)
	}
	asked := b.Asked()

	// The controller starts again and asks with the same ID. The VM is
	// gone, so nothing of it is read: the kept operation is sent again.
	got, err := points.Release(ctx, session, stored())
	if err != nil {
		t.Fatal(err)
	}
	digest, err := workerrelease.OperationDigest(sent[0])
	if err != nil || got != (workerrelease.Confirmation{ID: "operation-1", OperationDigest: digest}) {
		t.Fatalf("the answer %+v is not of the operation first sent: %v", got, err)
	}
	if len(sent) != 2 {
		t.Fatalf("the worker was sent %d operations", len(sent))
	}
	if again, digestErr := workerrelease.OperationDigest(sent[1]); digestErr != nil || again != digest {
		t.Fatalf("the operation sent again is another: %v", digestErr)
	}
	if calls := b.Asked(); !slices.Equal(calls, asked) {
		t.Errorf("the machine was asked %v for an answer it had given", calls[len(asked):])
	}
	if confirmed, confirmErr := stored().Kept.Confirmed(sent[0]); confirmErr != nil || confirmed != got {
		t.Fatalf("read back: %+v, %v", confirmed, confirmErr)
	}
	if n, pointsErr := db.StatePoints(ctx, run); pointsErr != nil || len(n) != 1 || n[0].Manifest != point.Manifest {
		t.Fatalf("the retry stored again: %+v, %v", n, pointsErr)
	}
	if sent[0].Wake != wake {
		t.Fatalf("the operation is of wake %d, and the work was done at %d", sent[0].Wake, wake)
	}

	// A caller whose work was done at another wake has no part in the
	// kept operation: nothing is sent and nothing is read.
	later := stored()
	later.Wake = wake + 1
	asked = b.Asked()
	if other, otherErr := points.Release(ctx, session, later); otherErr == nil || len(sent) != 2 || !slices.Equal(b.Asked(), asked) {
		t.Fatalf("a release at another wake under the kept ID = %+v, %v, after %d sends", other, otherErr, len(sent))
	}
	if holds != 0 {
		t.Errorf("the session is still held %d times", holds)
	}
}
