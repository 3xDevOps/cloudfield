package server

import (
	"context"
	"encoding/hex"
	"os"
	"path/filepath"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	releasev1 "github.com/cloudfield-ai/cloudfield/wire/release/v1"
)

// VerifySessionCapture checks the session work and profile of a timed
// release on an immutable copy. Worker and disk checks are separate.
func VerifySessionCapture(ctx context.Context, dataDir string, c releasev1.Capture) error {
	return verifySessionCapture(ctx, dataDir, c, nil)
}

func verifySessionCapture(ctx context.Context, dataDir string, c releasev1.Capture, session *RecoverySession) error {
	if !guest.ValidCheckoutKey(c.Run) || c.Challenge != ([32]byte{}) || c.PauseID == "" || c.PauseSeq <= 0 || c.OperationDigest == ([32]byte{}) || c.Tree == ([32]byte{}) || c.Carry == ([32]byte{}) {
		return store.ErrConflict
	}
	root, err := OpenCutRoot(dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	db, closeDB, err := OpenCutDB(ctx, root)
	if err != nil {
		return err
	}
	defer closeDB()
	i := store.WorkerCaptureIntent{
		ID: c.OperationID, Team: c.Team, Controller: c.Controller, Worker: c.Worker, CreateID: c.CreateID,
		Run: domain.RunID(c.Run), Generation: c.Generation, Epoch: c.Epoch, Wake: c.Wake,
	}
	_, work, digest, err := db.WorkerCapture(ctx, i)
	if err != nil {
		return err
	}
	var tree, carry artifact.Digest
	for _, r := range work {
		switch r.Kind {
		case "tree":
			tree = r.Manifest
		case "carry":
			carry = r.Manifest
		}
	}
	if digest != c.OperationDigest || tree != c.Tree || carry != c.Carry {
		return store.ErrConflict
	}
	run, err := db.GetRun(ctx, i.Run)
	if err != nil {
		return err
	}
	if err = gitengine.VerifyCapturedCopy(ctx, run, work, func(rel string) (*os.File, error) {
		return OpenCutFile(root, rel)
	}); err != nil {
		return err
	}
	ref, previous, err := db.WorkerNativePair(ctx, i, c.OperationDigest)
	if err != nil {
		return err
	}
	if ref.Pin != c.Native || ref.Scope.Attempt != c.PauseSeq {
		return store.ErrConflict
	}
	if session != nil {
		if string(run.MemberID) != session.Publication.Member || hex.EncodeToString(ref.Scope.Image[:]) != session.Publication.Digest {
			return store.ErrConflict
		}
		if err = session.checkSelection(ctx, db); err != nil {
			return err
		}
	}
	open := func(rel string) (*os.File, error) { return OpenCutFile(root, filepath.Join("native", c.Run, rel)) }
	if previous != nil {
		if err = native.VerifyCopy(ctx, *previous, open); err != nil {
			return err
		}
	}
	return native.VerifyCopy(ctx, ref, open)
}
