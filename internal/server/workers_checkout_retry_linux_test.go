//go:build linux

package server

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestReservedCheckoutRetryBeforeCreate(t *testing.T) {
	c := newFirstCreateCase(t)
	s, id := c.e.s, string(c.run)
	d, err := s.packs.at(id, 1)
	if err != nil {
		t.Fatal(err)
	}
	record, ok, err := s.packs.read(d)
	if err != nil || !ok {
		t.Fatalf("checkout record: %v, %v", ok, err)
	}
	record.Target, record.UID, record.GID = "/work", 1000, 1000
	if err = s.packs.write(d, record); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(d, packRecordFile)); err != nil {
		t.Fatal(err)
	}
	hosts := s.hosts().(workerHosts)
	for range 2 {
		if _, err = hosts.Checkout(t.Context(), id, 1); !errors.Is(err, workerplacement.ErrReserved) {
			t.Fatalf("reserved checkout: %v", err)
		}
		if unnamed, readErr := s.unnamedCheckout(id, 1); readErr != nil || unnamed {
			t.Fatalf("unnamed checkout: %v, %v", unnamed, readErr)
		}
		if _, err = os.Stat(filepath.Join(d, record.File)); err != nil {
			t.Fatal(err)
		}
		if _, err = s.first(t.Context(), c.run, c.reserved, true); err == nil {
			t.Fatal("prepared a discard without a checkout")
		}
		closed := c.reserved
		closed.Closed = true
		if err = s.unstage(t.Context(), c.run, closed); err == nil {
			t.Fatal("accepted a discard without a checkout record")
		}
	}
	if err = s.packs.write(d, record); err != nil {
		t.Fatal(err)
	}
	if _, err = hosts.Checkout(t.Context(), id, 1); err != nil {
		t.Fatal(err)
	}
	f, err := s.first(t.Context(), c.run, c.reserved, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.keep(t, c.reserved, func(r *workerplacement.Reservation) {
		r.Create.State = hostcall.StatusDone
		r.Boot.State = hostcall.StatusDone
	})
	if err = f.Check(t.Context()); err == nil {
		t.Fatal("discard passed after first boot")
	}
	if _, err = os.Stat(filepath.Join(d, record.File)); err != nil {
		t.Fatal(err)
	}
}

func TestReservedCheckoutNamesOnlyTheSelectedSpec(t *testing.T) {
	c := newFirstCreateCase(t)
	s, id := c.e.s, string(c.run)
	hosts := s.hosts().(workerHosts)
	checkout, err := hosts.Checkout(t.Context(), id, 1)
	if err != nil {
		t.Fatal(err)
	}
	checkout.Target, checkout.Uid, checkout.Gid = "/work", 1000, 1000
	req := &hostpb.CallRequest{OpId: "op", Op: "create", RunId: id, Generation: 1, Spec: &hostpb.HostSpec{Image: "another", CpuLimit: 1.5, MemoryLimitBytes: 2 << 30, Checkouts: []*hostpb.CheckoutStage{checkout}}}
	if _, err = hosts.Call(t.Context(), "", req); !errors.Is(err, vm.ErrGivenUp) {
		t.Fatalf("different spec: %v", err)
	}
	if p := c.placement(t); p.State != store.WorkerUnplaced || p.Generation != 1 {
		t.Fatalf("placement after retry: %+v", p)
	}
	unnamed, err := s.unnamedCheckout(id, 1)
	if err != nil || !unnamed {
		t.Fatalf("unnamed checkout: %v, %v", unnamed, err)
	}
	if err = c.create(2); err == nil || errors.Is(err, workerplacement.ErrReserved) {
		t.Fatalf("next create: %v", err)
	}
	next, ok, err := s.placer.Reservation(id, 2)
	if err != nil || !ok || next.Request.CreateID == c.reserved.Request.CreateID {
		t.Fatalf("next reservation: %v, %v", ok, err)
	}
}

func TestReservedCheckoutDiscardSelection(t *testing.T) {
	c := newFirstCreateCase(t)
	s, id := c.e.s, string(c.run)
	if err := s.packs.drop(id, 1); err != nil {
		t.Fatal(err)
	}
	if err := c.create(1); err == nil || errors.Is(err, workerplacement.ErrReserved) {
		t.Fatalf("original create without pack: %v", err)
	}
	f, err := s.first(t.Context(), c.run, c.reserved, true)
	if err != nil {
		t.Fatal(err)
	}
	if f.Create != c.reserved.Request.CreateID || f.Generation != 1 || f.Order.Worker != c.reserved.Worker {
		t.Fatal("discard does not match the selection")
	}
}

func TestReservedCheckoutCompletedCreate(t *testing.T) {
	c := newFirstCreateCase(t)
	s, id := c.e.s, string(c.run)
	if err := s.packs.drop(id, 1); err != nil {
		t.Fatal(err)
	}
	if err := c.create(1); err == nil || errors.Is(err, workerplacement.ErrReserved) {
		t.Fatalf("initial create: %v", err)
	}
	checkout, err := s.packs.named(id, 1)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	c.keep(t, c.reserved, func(r *workerplacement.Reservation) {
		r.Request.IssuedAt = signed.At(now.Add(-2 * time.Minute))
		r.Request.CreateBy = signed.At(now.Add(-time.Minute))
		r.Create.State = hostcall.StatusDone
	})
	req := &hostpb.CallRequest{OpId: "op", Op: "create", RunId: id, Generation: 1, Spec: &hostpb.HostSpec{Image: "another", CpuLimit: 1.5, MemoryLimitBytes: 2 << 30, Checkouts: []*hostpb.CheckoutStage{checkout}}}
	if _, err = s.hosts().(workerHosts).Call(t.Context(), "", req); err != nil {
		t.Fatal(err)
	}
	if p := c.placement(t); p.State != store.WorkerPlaced || p.Worker != c.reserved.Worker || p.Generation != 1 {
		t.Fatalf("placement after retry: %+v", p)
	}
}
