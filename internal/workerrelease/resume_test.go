package workerrelease

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestAStoredOperationReadsBackAsItWasKept(t *testing.T) {
	op, _ := captured()
	// A stored time comes back in UTC, as the same instant.
	op.Request.Receipts[1].At = op.Request.Receipts[1].At.In(time.FixedZone("east", 3600))
	b, err := operationBytes(op)
	if err != nil {
		t.Fatal(err)
	}
	got, err := operationOf(b)
	if err != nil {
		t.Fatal(err)
	}
	if operationDigest(t, got) != operationDigest(t, op) {
		t.Fatalf("read back as another operation: %+v", got)
	}
	want, _ := captured()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("read back %+v, want %+v", got, want)
	}

	for n := range len(b) {
		if _, err = operationOf(b[:n]); err == nil {
			t.Fatalf("the first %d of %d bytes read as an operation", n, len(b))
		}
	}
	if _, err = operationOf(append(bytes.Clone(b), 0)); err == nil {
		t.Fatal("bytes after the operation were read past")
	}
	inventory, _ := InventoryDigest(Inventory{Worker: "worker-1"})
	if _, err = operationOf(append([]byte(inventoryDomain), inventory[:]...)); err == nil {
		t.Fatal("another record read as an operation")
	}
}

func TestResumeSendsTheKeptOperationAgainUntilItIsConfirmed(t *testing.T) {
	dir := t.TempDir()
	op, inv := captured()
	l := &link{answer: lost}
	c, err := open(t, dir).Deliver(context.Background(), op, inv, l.send)
	wantUnconfirmed(t, "the first process", c, err)

	// A new process holds the id alone.
	second := open(t, dir)
	_, c, err = second.Resume(context.Background(), op.ID, l.send)
	wantUnconfirmed(t, "resume on a lost answer", c, err)
	l.answer = func(got Operation) (Confirmation, error) {
		answer, answerErr := confirm(got)
		answer.OperationDigest[0] ^= 1
		return answer, answerErr
	}
	_, c, err = second.Resume(context.Background(), op.ID, l.send)
	wantUnconfirmed(t, "resume on another operation's answer", c, err)
	c, err = second.Confirmed(op)
	wantUnconfirmed(t, "before the matching answer", c, err)

	l.answer = nil
	kept, c, err := second.Resume(context.Background(), op.ID, l.send)
	wantConfirmed(t, "resume", op, c, err)
	if !reflect.DeepEqual(kept, op) {
		t.Fatalf("resumed %+v, kept %+v", kept, op)
	}
	if !reflect.DeepEqual(l.got, []Operation{op, op, op, op}) {
		t.Fatalf("the worker was sent %+v", l.got)
	}

	third := open(t, dir)
	kept, c, err = third.Resume(context.Background(), op.ID, l.send)
	wantConfirmed(t, "resume once confirmed", op, c, err)
	if !reflect.DeepEqual(kept, op) || l.sends() != 4 {
		t.Fatalf("resumed %+v with %d sends", kept, l.sends())
	}
	c, err = third.Confirmed(op)
	wantConfirmed(t, "read back", op, c, err)
}

func TestResumeSendsNothingItDidNotKeepWhole(t *testing.T) {
	dir := t.TempDir()
	d := open(t, dir)
	op, inv := captured()
	l := &link{}
	_, c, err := d.Resume(context.Background(), op.ID, l.send)
	wantUnconfirmed(t, "an id nothing was kept under", c, err)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("an id nothing was kept under does not read as one: %v", err)
	}
	_, c, err = d.Resume(context.Background(), op.ID, nil)
	wantUnconfirmed(t, "no way to send", c, err)

	l.answer = lost
	_, _ = d.Deliver(context.Background(), op, inv, l.send)
	l.answer = nil

	// An operation kept under another id's name is not that id's.
	other := op
	other.ID = "operation-2"
	b, err := operationBytes(op)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(d.path(other.ID, ".operation"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	_, c, err = open(t, dir).Resume(context.Background(), other.ID, l.send)
	wantUnconfirmed(t, "an operation under another id's name", c, err)

	cut(t, d.path(op.ID, ".operation"))
	_, c, err = open(t, dir).Resume(context.Background(), op.ID, l.send)
	wantUnconfirmed(t, "a cut operation", c, err)
	if l.sends() != 1 {
		t.Fatalf("%d sends", l.sends())
	}
}
