package sshd_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linktest"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/teamend"
	"github.com/cloudfield-ai/cloudfield/internal/sshd/workerlink"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestWorkerReleaseLookup(t *testing.T) {
	dir := t.TempDir()
	kept, err := workerrelease.OpenRemovals(dir)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	var proxy *linktest.Proxy
	stalled := make(chan struct{})
	guest := func(nc ssh.NewChannel) {
		if string(nc.ExtraData()) != linkwire.LookupReleaseStream {
			t.Errorf("unexpected stream %q", nc.ExtraData())
			_ = nc.Reject(ssh.Prohibited, "unknown stream")
			return
		}
		n := requests.Add(1)
		ch, reqs, readErr := nc.Accept()
		if readErr != nil {
			return
		}
		defer func() { _ = ch.Close() }()
		go ssh.DiscardRequests(reqs)
		var op workerrelease.Operation
		if linkwire.ReadFrame(ch, &op) != nil {
			return
		}
		reader, readErr := workerrelease.OpenRemovals(dir)
		if readErr != nil {
			t.Error(readErr)
			return
		}
		c, found, readErr := reader.Confirmed(op)
		if readErr != nil || !found {
			_ = linkwire.WriteFrame(ch, linkwire.ReleaseAnswer{Refused: true})
			return
		}
		answer := linkwire.ReleaseAnswer{Confirmation: &c}
		switch n {
		case 2:
			return // lose the reply
		case 3:
			c.ID += "-other"
		case 4:
			c.OperationDigest[0] ^= 1
		case 5:
			answer.Refused = true
		case 9:
			proxy.SetDrop(true)
			close(stalled)
		}
		_ = linkwire.WriteFrame(ch, answer)
	}
	links, scope, row, client := newWorkerBedVia(t, nil, guest, &residentBed{}, func(addr string) string {
		proxy = linktest.New(t, addr)
		return proxy.Addr()
	})
	defer func() { _ = client.Close() }()
	defer proxy.SetDrop(false)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	resident := workerlink.Resident{Links: links, Scope: scope, Worker: row.Worker}
	op := workerrelease.Operation{
		ID: "release-2", Epoch: 2, Wake: 5, InventoryDigest: artifact.Digest{7},
		Request: workerrelease.Request{
			Worker: row.Worker, Team: scope.Team, Controller: scope.ControllerKey,
			CreateID: "create-1", Run: "run-1", Generation: 2,
			Admission: workercheck.Admission{Under: workercheck.UnderOrder, Epoch: 2,
				GrantID: "order-1", Seq: 1, CreateID: "create-1", CreatedAt: signed.At(time.Now())},
			Receipts: []artifact.Receipt{{Kind: "state"}, {Kind: "tree"}, {Kind: "carry"}},
		},
	}
	unknown := func(op workerrelease.Operation) {
		t.Helper()
		got, lookupErr := resident.LookupRelease(ctx, op)
		if lookupErr == nil || errors.Is(lookupErr, workerlink.ErrReleaseRefused) || got != (workerrelease.Confirmation{}) {
			t.Fatalf("lookup = %+v, %v, want unknown", got, lookupErr)
		}
	}
	for _, change := range []func(*workerrelease.Operation){
		func(o *workerrelease.Operation) { o.Request.Team += "b" },
		func(o *workerrelease.Operation) { o.Request.Controller += "b" },
		func(o *workerrelease.Operation) { o.Request.Worker += "b" },
		func(o *workerrelease.Operation) { o.Epoch = 3 },
		func(o *workerrelease.Operation) { o.Epoch = 4 },
		func(o *workerrelease.Operation) { o.InventoryDigest = artifact.Digest{} },
	} {
		other := op
		change(&other)
		unknown(other)
	}
	resident.Blocks = true
	unknown(op)
	resident.Blocks = false
	if requests.Load() != 0 {
		t.Fatal("sent a request outside the lookup scope")
	}
	if err = kept.Decide(op, "vm-1"); err != nil {
		t.Fatal(err)
	}
	unknown(op)
	want, err := kept.Removed(op)
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		unknown(op)
	}
	other := op
	other.Wake++
	unknown(other)
	for range 2 {
		if got, lookupErr := resident.LookupRelease(ctx, op); lookupErr != nil || got != want {
			t.Fatalf("lookup = %+v, %v, want %+v", got, lookupErr, want)
		}
	}
	call, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() {
		got, lookupErr := resident.LookupRelease(call, op)
		if got != (workerrelease.Confirmation{}) {
			lookupErr = errors.New("unexpected confirmation")
		}
		done <- lookupErr
	}()
	select {
	case <-stalled:
		stop()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case lookupErr := <-done:
		if !errors.Is(lookupErr, context.Canceled) {
			t.Fatalf("canceled lookup: %v", lookupErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("lookup waited for its peer after cancellation")
	}
	proxy.SetDrop(false)
	if _, err = resident.List(ctx); err != nil {
		t.Fatalf("control after canceled lookup: %v", err)
	}
	link, _, err := links.ForResident(scope, row.Worker)
	if err != nil {
		t.Fatal(err)
	}
	links.Close(link)
	unknown(op)
	if requests.Load() != 9 {
		t.Fatalf("got %d lookup streams, want 9", requests.Load())
	}
}

func TestWorkerReleaseLookupDefault(t *testing.T) {
	var enabled atomic.Bool
	residents := new(fleetsession.Sessions).Residents(nil)
	links, scope, row, client := newWorkerBed(t, nil, func(nc ssh.NewChannel) {
		streams := teamend.Streams{Residents: residents, ReleaseLookup: enabled.Load()}
		streams.Tunnel(&workercheck.Link{}).Guest(t.Context(), nc)
	}, &residentBed{})
	defer func() { _ = client.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	link, _, err := links.ForResident(scope, row.Worker)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := link.Conn.OpenGuest(ctx, []byte(linkwire.LookupReleaseStream))
	if err == nil {
		_ = ch.Close()
		t.Fatal("lookup was enabled")
	}
	var refused *ssh.OpenChannelError
	if !errors.As(err, &refused) || refused.Reason != ssh.Prohibited {
		t.Fatalf("open lookup: %v", err)
	}
	enabled.Store(true)
	ch, err = link.Conn.OpenGuest(ctx, []byte(linkwire.LookupReleaseStream))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ch.Close() }()
	defer context.AfterFunc(ctx, func() { _ = ch.Close() })()
	if err = linkwire.WriteFrame(ch, workerrelease.Operation{}); err != nil {
		t.Fatal(err)
	}
	var answer linkwire.ReleaseAnswer
	if err = linkwire.ReadFrame(ch, &answer); err != nil || !answer.Refused || answer.Confirmation != nil {
		t.Fatalf("lookup without a journal = %+v, %v", answer, err)
	}
}
