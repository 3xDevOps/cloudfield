package server

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	releasev1 "github.com/cloudfield-ai/cloudfield/wire/release/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestWorkerReleaseAndReturnOverSessionLinks(t *testing.T) {
	for _, op := range []string{"end", "pause", "destroy"} {
		t.Run(op, func(t *testing.T) { releaseOverLink(t, op) })
	}
}

func TestWorkerGitCaptureOverSessionLink(t *testing.T) {
	c := newRunningLinkCase(t)
	ctx, s := c.ctx, c.e.s
	const data = "state at the first wake"
	var exports, releases atomic.Int32
	send := sendState(s, func() string { return data })
	c.lost.set(func(l *linkEnd) {
		l.listed = []*hostpb.VMState{{RunId: c.id, Generation: 1, Booted: true, UnitActive: true, Wake: 1}}
	})
	if _, err := s.TimedReleaseTarget(ctx, c.run); err == nil {
		t.Fatal("capture enabled by default")
	}
	s.captureGitOnly = true
	i, err := s.TimedReleaseTarget(ctx, c.run)
	if err != nil {
		t.Fatal(err)
	}
	if s.TimedReleaseEnabled() || s.beforeRelease(ctx, workerrelease.Operation{}) == nil {
		t.Fatal("capture enabled removal")
	}
	c.lost.set(func(l *linkEnd) {
		l.release = func(nc ssh.NewChannel) {
			releases.Add(1)
			_ = nc.Reject(ssh.Prohibited, "capture only")
		}
		l.export = func(nc ssh.NewChannel, ask linkwire.ExportAsk) {
			if ask.Run != c.id || ask.Generation != 1 || ask.Create != i.CreateID || ask.Epoch != i.Epoch ||
				ask.Kind != int(fleetsession.ExportFrozen) || ask.Finish != 0 {
				t.Error("expected only a frozen state export")
				_ = nc.Reject(ssh.Prohibited, "unexpected export")
				return
			}
			if exports.Add(1) == 1 {
				ch, _, acceptErr := nc.Accept()
				if acceptErr == nil {
					_ = ch.Close()
				}
				return
			}
			send(nc, ask)
		}
	})
	var staged int
	stage := func(ctx context.Context, point artifact.Point) error {
		staged++
		if !s.lifecycle.Busy(c.run) || point.Run != c.run || point.Generation != 1 || point.Wake != 1 ||
			point.Live || point.Clean || point.Disk != sha256.Sum256([]byte(data)) || point.Size != int64(len(data)) {
			return errors.New("wrong frozen state")
		}
		return s.recovery.CheckState(ctx, point)
	}
	other := i
	other.CreateID += "-other"
	stale := i
	stale.Wake++
	stale.ID = timedReleaseID(stale.Run, stale.Generation, stale.Wake)
	for _, wrong := range []store.WorkerCaptureIntent{other, stale} {
		if s.CaptureWorkerGit(ctx, wrong, stage) == nil || exports.Load() != 0 {
			t.Fatal("accepted a different create or wake")
		}
	}
	if err = s.CaptureWorkerGit(ctx, i, stage); err == nil || staged != 0 || exports.Load() != 1 {
		t.Fatalf("interrupted export: %d stages, %d exports, %v", staged, exports.Load(), err)
	}
	if points, readErr := s.db.StatePoints(ctx, c.run); readErr != nil || len(points) != 0 {
		t.Fatalf("points after interrupted export: %d, %v", len(points), readErr)
	}
	if err = s.CaptureWorkerGit(ctx, i, stage); err != nil || staged != 1 || exports.Load() != 2 {
		t.Fatalf("retry: %d stages, %d exports, %v", staged, exports.Load(), err)
	}
	placement, err := s.db.WorkerPlacement(ctx, c.run)
	if err != nil || placement.State != store.WorkerPlaced || placement.Worker != i.Worker || placement.Generation != i.Generation {
		t.Fatalf("placement after capture: %+v, %v", placement, err)
	}
	if parked, readErr := s.db.HasParkedCheckouts(ctx, c.run); readErr != nil || parked || releases.Load() != 0 {
		t.Fatalf("parked %t, releases %d, %v", parked, releases.Load(), readErr)
	}
	if got := askStream(t, c.lostEnd, "after capture"); got != "coord:after capture" {
		t.Fatalf("original stream: %q", got)
	}
}

type returnStreams struct {
	sessionStreams
	attempts int
}

func (s *returnStreams) Released(ctx context.Context, run domain.RunID, generation int64) error {
	s.attempts++
	if s.attempts <= 2 {
		return errors.New("route cleanup unavailable")
	}
	return s.sessionStreams.Released(ctx, run, generation)
}

func releaseOverLink(t *testing.T, mode string) {
	t.Helper()
	paused := mode == "pause"
	c := newRunningLinkCase(t)
	ctx, s := c.ctx, c.e.s
	r, err := s.made(c.id, 1)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := r.Statement()
	if !ok {
		t.Fatal("no create statement")
	}
	record := workercheck.VMRecord{
		Team: st.Team, Controller: st.Controller, Session: c.id, Generation: 1, Grant: st.CreateID,
		Admission: workercheck.Admission{Under: workercheck.UnderOrder, GrantID: r.OrderRef, Epoch: st.Epoch,
			Seq: st.Seq, CreateID: st.CreateID, CreatedAt: signed.At(time.Now())},
	}
	state := strings.Repeat("session state\n", 300)
	checkout := strings.Repeat("checkout\n", 500)
	inv := workerrelease.Inventory{
		Worker: "w0", Booted: true, Stopped: true, Wake: 4,
		Disk: sha256.Sum256([]byte(state)), Checkouts: []domain.RunID{c.run},
	}
	kept, err := workerrelease.OpenRemovals(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var parks, releases atomic.Int32
	c.lost.set(func(l *linkEnd) {
		l.listed = []*hostpb.VMState{{RunId: c.id, Generation: 1, Booted: true, UnitActive: paused, Exited: !paused, Wake: inv.Wake}}
		l.admitted[linkMade(c.id, 1)] = record.Admission
		l.export = func(nc ssh.NewChannel, ask linkwire.ExportAsk) {
			if ask.Run != c.id || ask.Generation != 1 || ask.Create != st.CreateID || ask.Finish != inv.Wake {
				_ = nc.Reject(ssh.Prohibited, "unknown export")
				return
			}
			ch, reqs, exportErr := nc.Accept()
			if exportErr != nil {
				return
			}
			defer func() { _ = ch.Close() }()
			go ssh.DiscardRequests(reqs)
			h := linkwire.ExportHeader{
				Kind: ask.Kind, Inventory: inv, Instance: "vm", Clean: true,
				StateName: s.state.Dir, StateTarget: s.state.Target, Size: int64(len(state)),
			}
			body := state
			if paused && ask.Kind != int(fleetsession.ExportQuiesced) {
				t.Error("unexpected export of paused VM")
				return
			}
			if ask.Kind == int(fleetsession.ExportParked) || ask.Kind == int(fleetsession.ExportQuiesced) {
				h.CheckoutSize, h.CheckoutDigest = int64(len(checkout)), sha256.Sum256([]byte(checkout))
				body += checkout
				switch parks.Add(1) {
				case 1:
					body = body[:len(body)-1]
				case 2:
					body = body[:len(body)-1] + "!"
				}
			}
			if linkwire.WriteFrame(ch, h) != nil {
				return
			}
			lines := bufio.NewReader(ch)
			answer, exportErr := linkwire.ReadExportLine(lines)
			if exportErr == nil && answer.Body {
				if _, exportErr = io.WriteString(ch, body); exportErr != nil || int64(len(body)) < h.Size+h.CheckoutSize {
					return
				}
				answer, exportErr = linkwire.ReadExportLine(lines)
			}
			if exportErr == nil && answer.OK {
				_, _ = ch.Write([]byte{linkwire.ExportEnded})
			}
		}
		l.release = func(nc ssh.NewChannel) {
			releases.Add(1)
			ch, reqs, releaseErr := nc.Accept()
			if releaseErr != nil {
				return
			}
			defer func() { _ = ch.Close() }()
			go ssh.DiscardRequests(reqs)
			var op workerrelease.Operation
			if releaseErr = linkwire.ReadFrame(ch, &op); releaseErr != nil {
				t.Error(releaseErr)
				return
			}
			confirmation, found, releaseErr := kept.Confirmed(op)
			if releaseErr != nil {
				t.Error(releaseErr)
				return
			}
			if found {
				_ = linkwire.WriteFrame(ch, linkwire.ReleaseAnswer{Confirmation: &confirmation})
				return
			}
			if releaseErr = workerrelease.Verify(record, op.Request, inv); releaseErr != nil {
				t.Error(releaseErr)
				return
			}
			if releaseErr = kept.Decide(op, "vm"); releaseErr != nil {
				t.Error(releaseErr)
				return
			}
			l.set(func(l *linkEnd) {
				l.listed, l.admitted, l.export = nil, nil, nil
				delete(l.made, linkMade(c.id, 1))
			})
			// The first reply is lost after the worker has removed the source.
			if _, releaseErr = kept.Removed(op); releaseErr != nil {
				t.Error(releaseErr)
			}
		}
	})
	end := func() error { return s.lifecycle.End(ctx, c.run) }
	want := releasev1.Capture{
		Operator: r.Operator, Cell: st.Cell, Team: st.Team, Controller: st.Controller, Epoch: st.Epoch,
		Run: c.id, Worker: "w0", Generation: 1, Wake: inv.Wake, CreateID: st.CreateID, OperationID: "end-" + c.id + "-1-4",
	}
	var checks []releasev1.Capture
	unavailable := errors.New("confirmation unavailable")
	confirm := func(_ context.Context, got releasev1.Capture) (releasev1.Capture, error) {
		if !s.lifecycle.Busy(c.run) || got.Challenge == ([32]byte{}) {
			t.Fatal("asked outside the session hold or without a challenge")
		}
		for _, previous := range checks {
			if got.Challenge == previous.Challenge {
				t.Fatal("reused a challenge")
			}
			previous.Challenge = got.Challenge
			if previous != got {
				t.Fatal("changed the capture on retry")
			}
		}
		checks = append(checks, got)
		switch len(checks) {
		case 1:
			return releasev1.Capture{}, nil
		case 2:
			return got, unavailable
		case 3:
			got.Wake++
		case 5:
			return checks[3], nil // Replay the answer from before the lost reply.
		}
		return got, nil
	}
	s.confirmRelease = confirm
	var staged, decisions int
	if mode == "destroy" {
		s.timedRelease = true
		destroy := func(worker domain.HostID, generation int64) error {
			reply, callErr := s.hosts().Call(ctx, worker, &hostpb.CallRequest{Op: "destroy", RunId: c.id, Generation: generation})
			if callErr == nil && reply.GetStatus() != hostcall.StatusDone {
				return fmt.Errorf("destroy: %s: %s", reply.GetStatus(), reply.GetError())
			}
			return callErr
		}
		end = func() error { return destroy("w0", 1) }
		now := time.Now().UTC()
		if _, err = s.db.UpdateRunStatus(ctx, c.run, domain.RunRunning, "", "", &now, nil); err != nil {
			t.Fatal(err)
		}
		if end() == nil {
			t.Fatal("destroyed a running session")
		}
		if _, err = s.db.FinishRunByMember(ctx, c.run, domain.RunAbandoned, "stopped", "", &now, &now); err != nil {
			t.Fatal(err)
		}
		s.confirmRelease = nil
		if end() == nil {
			t.Fatal("destroyed a sandbox without a confirmation source")
		}
		s.confirmRelease = confirm
		s.timedRelease = false
		if end() == nil {
			t.Fatal("destroyed a sandbox with worker releases disabled")
		}
		s.timedRelease = true
		if destroy("w1", 1) == nil || destroy("w0", 0) == nil || destroy("w0", 2) == nil {
			t.Fatal("accepted a different worker or generation")
		}
		if err = s.db.BeginWorkerRelease(ctx, c.run, 1, now); err != nil {
			t.Fatal(err)
		}
		req := &hostpb.CallRequest{Op: "destroy", RunId: c.id, Generation: 1}
		if reply, callErr := s.hosts().Call(ctx, "w0", req); callErr != nil || reply.GetStatus() != hostcall.StatusRefused {
			t.Fatalf("release without an ordinary stop: %v, %v", reply, callErr)
		}
		if err = s.db.CancelWorkerRelease(ctx, c.run, 1, now); err != nil {
			t.Fatal(err)
		}
		if calls, _ := c.lost.took(); calls != "create boot" || parks.Load() != 0 || releases.Load() != 0 || len(checks) != 0 {
			t.Fatalf("a refused destroy reached the worker: %q", calls)
		}
	}
	if paused {
		s.timedRelease = true
		intent, targetErr := s.TimedReleaseTarget(ctx, c.run)
		if targetErr != nil {
			t.Fatal(targetErr)
		}
		at := time.Now().UTC()
		if _, stopErr := s.ReleaseTimed(ctx, intent, at, nil, nil); stopErr == nil {
			t.Fatal("no decision supplied")
		}
		tree := artifact.Receipt{Run: c.run, Generation: 1, Wake: inv.Wake, At: at, Checkout: c.run, Kind: "tree", Manifest: artifact.Digest{1}, Size: 1}
		carry := tree
		carry.Kind, carry.Manifest = "carry", artifact.Digest{2}
		candidates := []artifact.Receipt{tree, carry}
		want.OperationID, want.Tree, want.Carry = intent.ID, tree.Manifest, carry.Manifest
		stage := func(ctx context.Context, cap artifact.Capture) error {
			if !s.lifecycle.Busy(c.run) || cap.Live || cap.Wake != inv.Wake || cap.Run != c.run || cap.Generation != 1 || !cap.At.Equal(at) {
				t.Fatalf("stage: %+v", cap)
			}
			staged++
			pause, status, readErr := s.db.WorkerCallStatus(ctx, c.run, 1)
			if readErr != nil || pause.Op != "pause" || status != store.HostOpDone {
				t.Fatalf("pause: %+v, %s, %v", pause, status, readErr)
			}
			want.PauseID, want.PauseSeq = pause.ID, pause.Seq
			return s.db.StageWorkerCapture(ctx, intent, cap, inv.Checkouts, candidates)
		}
		approve := func(ctx context.Context, op workerrelease.Operation, point artifact.Point, park artifact.Park) (artifact.Digest, error) {
			decisions++
			if !s.lifecycle.Busy(c.run) || op.Frozen == nil || op.Frozen.Instance != "vm" || op.Frozen.Checkout != park.Disk || point.Wake != inv.Wake || !point.At.Equal(at) {
				t.Fatal("different capture")
			}
			digest, digestErr := workerrelease.OperationDigest(op)
			if digestErr != nil {
				t.Fatal(digestErr)
			}
			switch decisions {
			case 1:
				return artifact.Digest{}, nil
			case 2:
				return digest, nil
			case 3:
				// Even complete receipts lack the decision binding them to this operation.
				receipts := append(candidates, op.Request.Receipts[0])
				if saveErr := s.db.RecordCapture(ctx, c.run, 1, inv.Wake, inv.Checkouts, inv.Disk, receipts); saveErr != nil {
					t.Fatal(saveErr)
				}
				return digest, nil
			}
			return digest, s.db.DecideWorkerCapture(ctx, intent, op.Request.Receipts[0], candidates, digest)
		}
		end = func() error {
			_, releaseErr := s.ReleaseTimed(ctx, intent, at, stage, approve)
			return releaseErr
		}
		s.confirmRelease = nil
		if end() == nil || staged != 0 {
			t.Fatal("started a timed release without a confirmation source")
		}
		s.confirmRelease = confirm
		for _, other := range []func(*store.WorkerCaptureIntent){
			func(x *store.WorkerCaptureIntent) { x.Worker = "w1" }, func(x *store.WorkerCaptureIntent) { x.Generation++ },
			func(x *store.WorkerCaptureIntent) { x.Wake++ }, func(x *store.WorkerCaptureIntent) { x.CreateID = "other" }, func(x *store.WorkerCaptureIntent) { x.Epoch++ },
		} {
			wrong := intent
			other(&wrong)
			wrong.ID = timedReleaseID(wrong.Run, wrong.Generation, wrong.Wake)
			if _, stopErr := s.ReleaseTimed(ctx, wrong, at, stage, approve); stopErr == nil || staged != 0 {
				t.Fatal("accepted a different placement")
			}
		}
	}
	for attempt := int32(1); attempt <= 2; attempt++ {
		err = end()
		if err == nil || parks.Load() != attempt || releases.Load() != 0 || len(checks) != 0 {
			t.Fatalf("attempt %d: %v, %d exports, %d releases", attempt, err, parks.Load(), releases.Load())
		}
	}
	if paused {
		for n := 1; n <= 3; n++ {
			if err = end(); err == nil || n == 3 && !errors.Is(err, store.ErrConflict) || decisions != n || releases.Load() != 0 || len(checks) != 0 {
				t.Fatalf("decision %d: %v, %d decisions, %d releases", n, err, decisions, releases.Load())
			}
		}
	}
	for n := 1; n <= 3; n++ {
		if err = end(); err == nil || n == 2 && !errors.Is(err, unavailable) || len(checks) != n || releases.Load() != 0 {
			t.Fatalf("confirmation %d: %v, %d checks, %d releases", n, err, len(checks), releases.Load())
		}
	}
	pending := checks[0]
	pending.Challenge = [32]byte{}
	got, err := InspectRelease(ctx, c.e.dir, pending.OperationID)
	if paused {
		// This link fixture has no scheduler to persist the removal decision.
		if !errors.Is(err, os.ErrNotExist) || got != (releasev1.Capture{}) {
			t.Fatalf("timed release without its sidecar: %v", err)
		}
	} else {
		if err != nil || got != pending {
			t.Fatalf("pending release did not match the live request: %v", err)
		}
		for _, path := range []string{"workers/reservations/*.json", fmt.Sprintf("artifacts/*/%x*", sha256.Sum256([]byte(state))), fmt.Sprintf("artifacts/*/%x*", sha256.Sum256([]byte(checkout)))} {
			files, globErr := filepath.Glob(filepath.Join(c.e.dir, path))
			if strings.HasPrefix(path, "workers/") {
				var matched []string
				for _, file := range files {
					b, readErr := os.ReadFile(file)
					saved, inspectErr := workerplacement.InspectReservation(filepath.Base(file), b)
					if readErr != nil || inspectErr != nil {
						t.Fatal(errors.Join(readErr, inspectErr))
					}
					if saved.Request.CreateID == pending.CreateID {
						matched = append(matched, file)
					}
				}
				files = matched
			}
			if globErr != nil || len(files) != 1 {
				t.Fatalf("locate %s: %v", path, globErr)
			}
			name := files[0]
			raw, readErr := os.ReadFile(name)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if err = os.WriteFile(name, append(raw, 0), 0o600); err != nil {
				t.Fatal(err)
			}
			if got, inspectErr := InspectRelease(ctx, c.e.dir, pending.OperationID); inspectErr == nil || got != (releasev1.Capture{}) {
				t.Fatalf("accepted a damaged %s", path)
			}
			if err = os.WriteFile(name, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err = end(); !errors.Is(err, workerrelease.ErrUnconfirmed) || releases.Load() != 1 || len(checks) != 4 {
		t.Fatalf("lost reply: %v, %d releases", err, releases.Load())
	}
	p, err := s.db.WorkerPlacement(ctx, c.run)
	if err != nil || p.State != store.WorkerReleasing || p.Worker != "w0" || p.Generation != 1 {
		t.Fatalf("before confirmation: %+v, %v", p, err)
	}
	if err = end(); err == nil || releases.Load() != 1 || len(checks) != 5 {
		t.Fatalf("replayed confirmation: %v, %d checks, %d releases", err, len(checks), releases.Load())
	}
	if mode == "destroy" {
		if s.FinishWorkerEnd(ctx, c.run, "w0", 1) == nil {
			t.Fatal("finished an unconfirmed return")
		}
		streams := &returnStreams{sessionStreams: s.streams}
		s.streams = streams
		for attempt := 1; attempt <= 2; attempt++ {
			if err = end(); err == nil || streams.attempts != attempt || releases.Load() != 2 {
				t.Fatalf("local cleanup %d: %v, %d attempts, %d releases", attempt, err, streams.attempts, releases.Load())
			}
		}
		if err = s.FinishWorkerEnd(ctx, c.run, "w0", 1); err != nil || streams.attempts != 3 {
			t.Fatalf("finish the confirmed return: %v, %d attempts", err, streams.attempts)
		}
	}
	if err = end(); err != nil || releases.Load() != 2 || parks.Load() != 3 || len(checks) != 6 {
		t.Fatalf("retry: %v, %d exports, %d releases", err, parks.Load(), releases.Load())
	}
	closesWithin(t, "the released session's stream", c.lostEnd)
	op, confirmation, err := s.kept.Delivered(want.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	want.OperationDigest, want.Challenge = confirmation.OperationDigest, checks[0].Challenge
	want.State, want.Park = op.Request.Receipts[0].Manifest, op.Request.Receipts[1].Manifest
	if checks[0] != want {
		t.Fatal("confirmation did not cover the delivered operation and capture")
	}
	if !paused {
		lab := returnLab{t: t, dir: c.e.dir, db: s.db, run: c.run}
		src, readErr := s.db.WorkerReturnOf(ctx, c.run)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if scope, checkErr := lab.saved(ctx, s.kept, src); checkErr != nil || scope != s.placing {
			t.Fatalf("confirmed return: %v", checkErr)
		}
		for name, change := range map[string]func(*store.WorkerReturn){
			"worker":     func(x *store.WorkerReturn) { x.Worker = "w1" },
			"generation": func(x *store.WorkerReturn) { x.Generation++ },
			"wake":       func(x *store.WorkerReturn) { x.Wake++ },
			"digest":     func(x *store.WorkerReturn) { x.Digest[0] ^= 1 },
			"operation":  func(x *store.WorkerReturn) { x.Operation += "-other" },
		} {
			wrong := src
			change(&wrong)
			if _, checkErr := lab.saved(ctx, s.kept, wrong); checkErr == nil {
				t.Errorf("accepted another %s", name)
			}
		}
	}
	if err = end(); err != nil || paused && (staged != 1 || decisions != 3+len(checks)) || releases.Load() != 2 || len(checks) != 6 {
		t.Fatalf("replay: %v, %d stages, %d decisions, %d checks", err, staged, decisions, len(checks))
	}
	if err = c.lost.client.Close(); err != nil {
		t.Fatal(err)
	}
	if mode == "destroy" {
		if reply, callErr := s.hosts().Call(ctx, "w1", &hostpb.CallRequest{Op: "destroy", RunId: c.id, Generation: 1}); callErr == nil && reply.GetStatus() == hostcall.StatusDone {
			t.Fatal("replayed a different worker's return")
		}
		if p, err = s.db.WorkerPlacement(ctx, c.run); err != nil || p.State != store.WorkerUnplaced || p.Generation != 1 {
			t.Fatalf("after destroy: %+v, %v", p, err)
		}
		return
	}
	w1 := "w1"
	c.e.site.selects.Store(&w1)
	if err = c.call("create", 2, c.specAt(2, "A=2")); err != nil {
		t.Fatal(err)
	}
	if paused && end() == nil {
		t.Fatal("accepted old intent after return")
	}
	calls, stages := c.taking.took()
	if calls != "create" || len(stages) != 1 || stages[0].Generation != 2 || stages[0].Run != c.id ||
		stages[0].State == nil || *stages[0].State != *linkwire.ImageOf(int64(len(state)), inv.Disk) ||
		stages[0].Park == nil || *stages[0].Park != *linkwire.ImageOf(int64(len(checkout)), sha256.Sum256([]byte(checkout))) {
		t.Fatalf("return on w1: calls %q, stages %+v", calls, stages)
	}
}
