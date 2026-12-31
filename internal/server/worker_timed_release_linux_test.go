package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	releasev1 "github.com/cloudfield-ai/cloudfield/wire/release/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func unexpectedConfirmation(context.Context, releasev1.Capture) (releasev1.Capture, error) {
	return releasev1.Capture{}, errors.New("unexpected release")
}

func TestWorkerTimedReleaseUsesThePlacedGuest(t *testing.T) {
	c := newRunningLinkCase(t)
	ctx, s := c.ctx, c.e.s
	for _, off := range []*workerSessions{s, {timedRelease: true}, {timedRelease: true, joined: true, confirmRelease: unexpectedConfirmation}} {
		if off.TimedReleaseEnabled() {
			t.Fatal("timed release enabled by default or on a joined machine")
		}
		if _, err := off.TimedReleaseTarget(ctx, c.run); err == nil {
			t.Fatal("selected a disabled target")
		}
		if _, err := off.ReleaseTimed(ctx, store.WorkerCaptureIntent{}, time.Now(), nil, nil); err == nil {
			t.Fatal("accepted a disabled release")
		}
	}
	s.timedRelease, s.confirmRelease = true, unexpectedConfirmation
	list := func(rows ...*hostpb.VMState) {
		c.lost.set(func(l *linkEnd) { l.listed = rows })
	}
	up := &hostpb.VMState{RunId: c.id, Generation: 1, Wake: 4, Booted: true, UnitActive: true}
	for _, bad := range [][]*hostpb.VMState{
		nil, {up, up},
		{{RunId: c.id, Generation: 2, Wake: 4, Booted: true, UnitActive: true}},
		{{RunId: c.id, Generation: 1, Booted: true, UnitActive: true}},
		{{RunId: c.id, Generation: 1, Wake: 4, Booted: true, UnitActive: true, Exited: true}},
		{{RunId: c.id, Generation: 1, Wake: 4, Booted: true, UnitActive: true, Frozen: true}},
	} {
		list(bad...)
		if _, err := s.TimedReleaseTarget(ctx, c.run); err == nil {
			t.Fatalf("selected a sandbox from %v", bad)
		}
	}
	list(&hostpb.VMState{RunId: "other"}, up)
	i, err := s.TimedReleaseTarget(ctx, c.run)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.made(c.id, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := store.WorkerCaptureIntent{
		ID: "stopped-" + c.id + "-1-4", Run: c.run, Generation: 1, Wake: 4, Worker: "w0", CreateID: r.Request.CreateID,
		Team: s.placing.Team, Controller: s.placing.Controller, Epoch: s.placing.Epoch,
	}
	if i != want {
		t.Fatal("target does not match the controller's create and the worker's wake")
	}
	at := time.Now().UTC()
	failed := errors.New("capture failed")
	stage := func(_ context.Context, got artifact.Capture) error {
		if !s.lifecycle.Busy(c.run) || got.Run != c.run || got.Wake != 4 || got.Generation != 1 || got.At != at {
			t.Fatal("staged outside the session hold or for another guest")
		}
		return failed
	}
	approve := func(context.Context, workerrelease.Operation, artifact.Point, artifact.Park) (artifact.Digest, error) {
		t.Fatal("asked for removal after a failed capture")
		return artifact.Digest{}, failed
	}
	for _, change := range []func(*store.WorkerCaptureIntent){
		func(i *store.WorkerCaptureIntent) { i.ID += "-other" },
		func(i *store.WorkerCaptureIntent) { i.Team += "-other" },
		func(i *store.WorkerCaptureIntent) { i.Controller += "-other" },
		func(i *store.WorkerCaptureIntent) { i.Epoch++ },
	} {
		other := i
		change(&other)
		if _, releaseErr := s.ReleaseTimed(ctx, other, at, stage, approve); releaseErr == nil || errors.Is(releaseErr, failed) {
			t.Fatal("staged under the wrong controller or operation")
		}
	}
	if _, err = s.ReleaseTimed(ctx, i, at, stage, approve); !errors.Is(err, failed) {
		t.Fatalf("failed stage: %v", err)
	}
	if calls, _ := c.lost.took(); calls != "create boot pause resume" {
		t.Fatalf("worker calls: %s", calls)
	}
	if err = s.db.BeginWorkerRelease(ctx, c.run, 1, at); err != nil {
		t.Fatal(err)
	}
	if _, err = s.TimedReleaseTarget(ctx, c.run); err == nil {
		t.Fatal("selected a new target while a release was in progress")
	}
}

func TestWorkerTimedReleaseChecksAnEarlierAdmissionOnTheCurrentLink(t *testing.T) {
	c := newRunningLinkCase(t)
	ctx, s := c.ctx, c.e.s
	s.timedRelease, s.confirmRelease = true, unexpectedConfirmation
	r, err := s.made(c.id, 1)
	if err != nil {
		t.Fatal(err)
	}
	c.lost.set(func(l *linkEnd) {
		l.listed = []*hostpb.VMState{{RunId: c.id, Generation: 1, Wake: 3, Booted: true, UnitActive: true, Paused: true}}
	})
	c.keep(t, r, func(old *workerplacement.Reservation) { old.Request.Epoch-- })
	if _, err = s.TimedReleaseTarget(ctx, c.run); err == nil {
		t.Fatal("accepted an earlier epoch without the worker's record")
	}
	c.lost.set(func(l *linkEnd) {
		l.admitted[linkMade(c.id, 1)] = workercheck.Admission{
			Under: workercheck.UnderOrder, GrantID: r.OrderRef, Epoch: r.Request.Epoch - 1,
			Seq: r.Seq, CreateID: r.Request.CreateID, CreatedAt: signed.At(time.Now()),
		}
	})
	i, err := s.TimedReleaseTarget(ctx, c.run)
	if err != nil || i.Epoch != s.placing.Epoch || i.CreateID != r.Request.CreateID || i.Wake != 3 {
		t.Fatalf("target for the earlier admission: %v", err)
	}
	c.lost.set(func(l *linkEnd) { l.listed[0].Paused = false })
	if _, err = s.TimedReleaseTarget(ctx, c.run); err == nil {
		t.Fatal("selected an earlier epoch's guest that cannot be paused")
	}
}
