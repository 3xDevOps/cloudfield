package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	releasev1 "github.com/cloudfield-ai/cloudfield/wire/release/v1"
)

func (s *workerSessions) beforeRelease(ctx context.Context, op workerrelease.Operation) error {
	if s.confirmRelease == nil {
		if op.Frozen != nil || s.timedRelease {
			return errors.New("server: no recovery confirmation for worker release")
		}
		return nil
	}
	want, err := s.releaseCapture(ctx, op)
	if err != nil {
		return err
	}
	if _, err = rand.Read(want.Challenge[:]); err != nil {
		return fmt.Errorf("server: prepare release confirmation: %w", err)
	}
	got, err := s.confirmRelease(ctx, want)
	if err != nil {
		return fmt.Errorf("server: confirm worker recovery copies: %w", err)
	}
	if got != want {
		return errors.New("server: recovery confirmation does not match the worker release")
	}
	// Making the independent copy can take time. Check the decision and
	// recovery references again before reaching the worker.
	current, err := s.releaseCapture(ctx, op)
	if err != nil {
		return err
	}
	current.Challenge = want.Challenge
	if current != want {
		return store.ErrConflict
	}
	return ctx.Err()
}

func (s *workerSessions) releaseCapture(ctx context.Context, op workerrelease.Operation) (releasev1.Capture, error) {
	var none releasev1.Capture
	q := op.Request
	if q.Team != s.placing.Team || q.Controller != s.placing.Controller || op.Epoch != s.placing.Epoch {
		return none, store.ErrConflict
	}
	p, err := s.db.WorkerPlacement(ctx, q.Run)
	if err != nil {
		return none, err
	}
	if p.State != store.WorkerReleasing || p.Generation != q.Generation || p.Worker != q.Worker {
		return none, store.ErrConflict
	}
	point, park, err := workercapture.Stored(ctx, s.db, op)
	if err != nil {
		return none, err
	}
	digest, err := workerrelease.OperationDigest(op)
	if err != nil {
		return none, err
	}
	c := releasev1.Capture{
		Operator: s.placing.Operator, Cell: s.placing.Cell, Team: q.Team, Controller: q.Controller,
		Run: string(q.Run), Worker: q.Worker, CreateID: q.CreateID, Generation: q.Generation,
		Epoch: op.Epoch, Wake: op.Wake, OperationID: op.ID, OperationDigest: digest,
		State: point.Manifest, Park: park.Manifest,
	}
	if op.Frozen == nil {
		return c, nil
	}
	i := store.WorkerCaptureIntent{
		ID: op.ID, Team: q.Team, Controller: q.Controller, Worker: q.Worker, CreateID: q.CreateID,
		Run: q.Run, Generation: q.Generation, Epoch: op.Epoch, Wake: op.Wake,
	}
	// The operation binds the state and parked checkout. Only the
	// committed capture binds the accompanying Git work.
	frozen, work, decided, err := s.db.WorkerCapture(ctx, i)
	if err != nil {
		return none, err
	}
	if !s.TimedReleaseEnabled() || decided != digest || !frozen.At.Equal(point.At) {
		return none, store.ErrConflict
	}
	for _, receipt := range work {
		switch receipt.Kind {
		case "tree":
			c.Tree = receipt.Manifest
		case "carry":
			c.Carry = receipt.Manifest
		}
	}
	pause, state, err := s.db.WorkerCallStatus(ctx, q.Run, q.Generation)
	if err != nil {
		return none, err
	}
	if pause.Op != "pause" || state != store.HostOpDone || pause.ID == "" || pause.Seq < 1 {
		return none, store.ErrConflict
	}
	ref, nativeErr := s.db.WorkerNative(ctx, i, digest)
	if nativeErr != nil && (!errors.Is(nativeErr, store.ErrNotFound) || s.native != nil) {
		return none, nativeErr
	}
	c.Native = ref.Pin
	if s.native != nil {
		if err = s.native.CheckWorkerNative(ctx, i, point, digest); err != nil {
			return none, err
		}
	}
	c.PauseID, c.PauseSeq = pause.ID, pause.Seq
	return c, nil
}
