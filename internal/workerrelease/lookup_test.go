package workerrelease

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestDeliveredReadsAConfirmedOperationAndSendsNothing(t *testing.T) {
	dir := t.TempDir()
	op, inv := captured()
	d := open(t, dir)

	_, c, err := d.Delivered(op.ID)
	wantUnconfirmed(t, "an id nothing was kept under", c, err)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("an id nothing was kept under does not read as one: %v", err)
	}

	// An operation whose answer was lost stays waiting, and is not asked
	// again by a read.
	l := &link{answer: lost}
	c, err = d.Deliver(context.Background(), op, inv, l.send)
	wantUnconfirmed(t, "a lost answer", c, err)
	before := files(t, dir)
	read := func(name string) ([]byte, error) { return os.ReadFile(filepath.Join(dir, name)) }
	if pending, err := Pending(op.ID, read); err != nil || !reflect.DeepEqual(pending, op) {
		t.Fatalf("pending operation changed: %v", err)
	}
	swap := func(name string) ([]byte, error) {
		if filepath.Ext(name) == ".operation" {
			return os.ReadFile(d.path(op.ID, ".operation"))
		}
		return read(name)
	}
	if _, err := Pending("other", swap); err == nil {
		t.Fatal("read an operation under another id")
	}
	for _, reader := range []*Deliveries{d, open(t, dir)} {
		_, c, err = reader.Delivered(op.ID)
		wantUnconfirmed(t, "an operation with no answer", c, err)
	}
	if l.sends() != 1 || !slices.Equal(files(t, dir), before) {
		t.Fatalf("a read sent or kept something: %d sends, files %v, before %v", l.sends(), files(t, dir), before)
	}

	l.answer = nil
	c, err = d.Deliver(context.Background(), op, inv, l.send)
	wantConfirmed(t, "the answer", op, c, err)
	if _, err := Pending(op.ID, read); err == nil {
		t.Fatal("read a confirmed release as pending")
	}
	before = files(t, dir)
	for _, reader := range []*Deliveries{d, open(t, dir)} {
		kept, got, readErr := reader.Delivered(op.ID)
		wantConfirmed(t, "read by id", op, got, readErr)
		if !reflect.DeepEqual(kept, op) {
			t.Fatalf("read %+v, kept %+v", kept, op)
		}
	}
	if l.sends() != 2 || !slices.Equal(files(t, dir), before) {
		t.Fatalf("a read sent or kept something: %d sends, files %v, before %v", l.sends(), files(t, dir), before)
	}
}

func TestDeliveredConfirmsNothingFromDamagedRecords(t *testing.T) {
	op, inv := captured()
	other := op
	other.ID = "operation-2"
	for name, damage := range map[string]func(t *testing.T, d *Deliveries){
		"operation cut short": func(t *testing.T, d *Deliveries) {
			cut(t, d.path(op.ID, ".operation"))
		},
		"confirmation cut short": func(t *testing.T, d *Deliveries) {
			cut(t, d.path(op.ID, ".confirmation"))
		},
		"confirmation gone": func(t *testing.T, d *Deliveries) {
			if err := os.Remove(d.path(op.ID, ".confirmation")); err != nil {
				t.Fatal(err)
			}
		},
		"operation is another id's": func(t *testing.T, d *Deliveries) {
			copyRecord(t, d.path(other.ID, ".operation"), d.path(op.ID, ".operation"))
		},
		"confirmation is another operation's": func(t *testing.T, d *Deliveries) {
			copyRecord(t, d.path(other.ID, ".confirmation"), d.path(op.ID, ".confirmation"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			d := open(t, dir)
			l := &link{}
			for _, kept := range []Operation{op, other} {
				c, err := d.Deliver(context.Background(), kept, inv, l.send)
				wantConfirmed(t, "before the damage", kept, c, err)
			}
			damage(t, d)
			for _, reader := range []*Deliveries{d, open(t, dir)} {
				_, c, err := reader.Delivered(op.ID)
				wantUnconfirmed(t, "read by id", c, err)
				kept, c, err := reader.Delivered(other.ID)
				wantConfirmed(t, "the other operation", other, c, err)
				if !reflect.DeepEqual(kept, other) {
					t.Fatalf("read %+v, kept %+v", kept, other)
				}
			}
			if l.sends() != 2 {
				t.Fatalf("%d sends", l.sends())
			}
		})
	}
}

// copyRecord puts the bytes of the record at from in the place of the one
// at to.
func copyRecord(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err == nil {
		err = os.WriteFile(to, b, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}
