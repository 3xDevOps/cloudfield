package server

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerlifecycle"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestWorkerReleaseAndReturnOverSessionLinks(t *testing.T) {
	t.Run("end", func(t *testing.T) { releaseOverLink(t, false) })
	t.Run("pause", func(t *testing.T) { releaseOverLink(t, true) })
}

func releaseOverLink(t *testing.T, paused bool) {
	t.Helper()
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
	var staged, decisions int
	if paused {
		intent := workerlifecycle.StoppedRelease{Worker: "w0", Generation: 1, Wake: inv.Wake, CreateID: st.CreateID, Epoch: s.placing.Epoch, At: time.Now().UTC()}
		end = func() error {
			_, releaseErr := s.lifecycle.ReleaseStopped(ctx, c.run, intent)
			return releaseErr
		}
		if end() == nil {
			t.Fatal("no decision supplied")
		}
		var work artifact.Capture
		intent.Stage = func(ctx context.Context, cap artifact.Capture) error {
			if !s.lifecycle.Busy(c.run) || cap.Live || cap.Wake != inv.Wake || cap.Run != c.run || cap.Generation != 1 {
				t.Fatalf("stage: %+v", cap)
			}
			staged++
			work = cap
			return nil
		}
		intent.Approve = func(ctx context.Context, op workerrelease.Operation, point artifact.Point, park artifact.Park) (artifact.Digest, error) {
			decisions++
			if !s.lifecycle.Busy(c.run) || op.Frozen == nil || op.Frozen.Instance != "vm" || op.Frozen.Checkout != park.Disk || point.Wake != work.Wake || !point.At.Equal(work.At) {
				t.Fatal("different capture")
			}
			if decisions == 1 {
				return artifact.Digest{}, nil
			}
			if decisions == 2 {
				return workerrelease.OperationDigest(op)
			}
			tree := artifact.Receipt{Run: c.run, Generation: 1, Wake: work.Wake, At: work.At, Checkout: c.run, Kind: "tree", Manifest: artifact.Digest{1}, Size: 1}
			carry := tree
			carry.Kind, carry.Manifest = "carry", artifact.Digest{2}
			if saveErr := s.db.RecordCapture(ctx, c.run, 1, work.Wake, inv.Checkouts, inv.Disk, []artifact.Receipt{tree, carry, op.Request.Receipts[0]}); saveErr != nil {
				t.Fatal(saveErr)
			}
			return workerrelease.OperationDigest(op)
		}
		for _, other := range []func(*workerlifecycle.StoppedRelease){
			func(x *workerlifecycle.StoppedRelease) { x.Worker = "w1" }, func(x *workerlifecycle.StoppedRelease) { x.Generation++ },
			func(x *workerlifecycle.StoppedRelease) { x.Wake++ }, func(x *workerlifecycle.StoppedRelease) { x.CreateID = "other" }, func(x *workerlifecycle.StoppedRelease) { x.Epoch++ },
		} {
			wrong := intent
			other(&wrong)
			if _, stopErr := s.lifecycle.ReleaseStopped(ctx, c.run, wrong); stopErr == nil || staged != 0 {
				t.Fatal("accepted a different placement")
			}
		}
	}
	for attempt := int32(1); attempt <= 2; attempt++ {
		err = end()
		if err == nil || parks.Load() != attempt || releases.Load() != 0 {
			t.Fatalf("attempt %d: %v, %d exports, %d releases", attempt, err, parks.Load(), releases.Load())
		}
	}
	if paused {
		for n := 1; n <= 2; n++ {
			if err = end(); err == nil || decisions != n || releases.Load() != 0 {
				t.Fatalf("decision %d: %v, %d decisions, %d releases", n, err, decisions, releases.Load())
			}
		}
	}
	if err = end(); !errors.Is(err, workerrelease.ErrUnconfirmed) || releases.Load() != 1 {
		t.Fatalf("lost reply: %v, %d releases", err, releases.Load())
	}
	p, err := s.db.WorkerPlacement(ctx, c.run)
	if err != nil || p.State != store.WorkerReleasing || p.Worker != "w0" || p.Generation != 1 {
		t.Fatalf("before confirmation: %+v, %v", p, err)
	}
	if err = end(); err != nil || releases.Load() != 2 || parks.Load() != 3 {
		t.Fatalf("retry: %v, %d exports, %d releases", err, parks.Load(), releases.Load())
	}
	closesWithin(t, "the released session's stream", c.lostEnd)
	if paused {
		if err = end(); err != nil || staged != 1 || decisions != 4 || releases.Load() != 2 {
			t.Fatalf("replay: %v, %d stages, %d decisions", err, staged, decisions)
		}
	}
	if err = c.lost.client.Close(); err != nil {
		t.Fatal(err)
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
