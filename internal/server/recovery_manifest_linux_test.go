package server

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	providerv1 "github.com/cloudfield-ai/cloudfield/wire/provider/v1"
	releasev1 "github.com/cloudfield-ai/cloudfield/wire/release/v1"
)

func recoveryCapture(r workerplacement.Reservation) releasev1.Capture {
	q := r.Request
	return releasev1.Capture{
		Operator: r.Operator, Cell: q.Cell, Team: q.Team, Controller: q.Controller, Worker: r.Worker,
		Run: q.Session, Generation: q.Generation, Epoch: q.Epoch, CreateID: q.CreateID, Wake: 4,
		OperationID: timedReleaseID(domain.RunID(q.Session), q.Generation, 4), PauseID: "pause", PauseSeq: 3,
		OperationDigest: [32]byte{1}, State: [32]byte{2}, Park: [32]byte{3}, Tree: [32]byte{4},
		Carry: [32]byte{5}, Native: [32]byte{6}, Challenge: [32]byte{7},
	}
}

func recoveryMove(provider string) providerv1.Cutover {
	sum := providerv1.Digest
	prior := providerv1.Writer{TeamID: "team", VolumeID: "disk", WriterEpoch: 6, Host: providerv1.Host{
		Provider: provider, Account: "account", SiteID: "site", CellID: "cell", InstanceID: "a", LaunchID: "launch-a",
		WorkerID: "worker-a", BootID: "boot-a", EnrolmentDigest: sum("a"), WorkerImageDigest: "sha256:" + sum("host"),
	}}
	next := prior
	next.WriterEpoch++
	next.Host.InstanceID, next.Host.LaunchID, next.Host.WorkerID, next.Host.BootID, next.Host.EnrolmentDigest = "b", "launch-b", "worker-b", "boot-b", sum("b")
	return providerv1.Cutover{
		Header: providerv1.Header{Version: 1, Operator: "operator", OperationID: "move", DocumentSHA256: sum("authorization")},
		TeamID: prior.TeamID, Prior: prior, Destination: next, FenceDigest: sum("fence"), AttachmentDigest: sum("attachment"),
		UsageMappingSHA256: sum("mapping"), CommittedAt: time.Unix(100, 0).UTC(),
	}
}

func TestRecoveryManifest(t *testing.T) {
	ctx := t.Context()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	session := func(run string) RecoverySession {
		r := workerplacement.Reservation{Operator: "operator", Worker: "worker", Request: workerplacement.Request{
			Cell: "cell", Team: "team", Controller: "controller", Epoch: 3, CreateID: "create-" + run, Session: run, Generation: 7,
		}}
		owner := draft.Owner{Cluster: "cluster", Team: "team", Member: run}
		return RecoverySession{Capture: recoveryCapture(r), Edit: "edit-" + run,
			Pin: draft.Request{Owner: owner, Version: 1, Session: run, Action: "pin", Operation: "pin-" + run, Draft: "draft-" + run, Expected: 2},
			Publication: draft.Result{Owner: owner, Draft: "draft-" + run,
				Operation: "pin-" + run, Status: "pinned", Generation: 2, Version: 1, Digest: providerv1.Digest("image")},
			Program: vmimage.ProgramVersion{Team: "team", Member: run, Version: 1, Generation: 2, Size: 7, Digest: providerv1.Digest("program")}}
	}
	a, b := session("one"), session("two")
	for _, provider := range []string{"first", "second"} {
		move := recoveryMove(provider)
		digest := func(rows ...RecoverySession) string {
			t.Helper()
			got, err := RecoveryManifestDigest(move.Operator, move.Prior, rows)
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		move.RecoveryManifestDigest = digest(a, b)
		doc, err := providerv1.Sign(private, move)
		if err != nil {
			t.Fatal(err)
		}
		retry := a
		retry.Capture.Challenge[0]++
		reordered := []RecoverySession{b, retry}
		if digest(reordered...) != move.RecoveryManifestDigest || reordered[0] != b || reordered[1] != retry {
			t.Fatal("digest depends on order or attempt, or changed input")
		}
		foreign := b
		foreign.Capture.Team = "other"
		for _, rows := range [][]RecoverySession{nil, {a, a}, {a, foreign}} {
			if _, err := RecoveryManifestDigest(move.Operator, move.Prior, rows); err == nil {
				t.Fatal("accepted inconsistent inventory")
			}
		}
		verify := func(rows ...RecoverySession) error {
			return VerifyRecoveryManifest(ctx, doc, public, move.Header, move.Prior, move.Destination, rows,
				map[string]RecoveryCopy{"one": {}, "two": {}})
		}
		if !errors.Is(verify(a, b), os.ErrNotExist) {
			t.Fatal("did not reach the copy reader")
		}
		for _, change := range []func(*RecoverySession){
			func(v *RecoverySession) { v.Capture.Native[0]++ },
			func(v *RecoverySession) { v.Capture.Tree[0]++ },
			func(v *RecoverySession) { v.Capture.Carry[0]++ },
			func(v *RecoverySession) { v.Capture.Epoch++ },
			func(v *RecoverySession) { v.Capture.PauseSeq++ },
			func(v *RecoverySession) { v.Edit = "different" },
			func(v *RecoverySession) { v.Pin.AuthorizationRevision++ },
			func(v *RecoverySession) { v.Publication.Digest = providerv1.Digest("new") },
			func(v *RecoverySession) { v.Program.Digest = providerv1.Digest("other") },
			func(v *RecoverySession) { v.Program.Generation++; v.Publication.Generation++ },
		} {
			changed := a
			change(&changed)
			if !errors.Is(verify(changed, b), store.ErrConflict) {
				t.Fatal("accepted changed inventory")
			}
		}
		if !errors.Is(verify(a), store.ErrConflict) {
			t.Fatal("accepted a partial inventory")
		}
	}
	cut := RecoveryCopy{DataDir: t.TempDir(), Image: "image", Program: "program"}
	for _, rel := range []string{cut.Image, cut.Program} {
		if err := os.WriteFile(filepath.Join(cut.DataDir, rel), []byte(rel), 0400); err != nil {
			t.Fatal(err)
		}
	}
	if err := cut.checkDisks(ctx, a); err != nil {
		t.Fatal(err)
	}
	cut.Program = cut.Image
	if cut.checkDisks(ctx, a) == nil {
		t.Fatal("accepted a different program")
	}
}
