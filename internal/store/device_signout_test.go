package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Sign-out and sign-in times only rise, survive reopening the database,
// and a device is signed out while the later of the two is the sign-out.
func TestDeviceSignOutAndSignIn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	m := edgeMemberWithIdentity(t, db, "42")
	dev := newDevice(t, m, "42", domain.DeviceRegistered)
	if err = db.RegisterDevice(ctx, dev); err != nil {
		t.Fatalf("RegisterDevice: %v", err)
	}
	if _, err = db.MarkDeviceSignedOut(ctx, testKey(t, ""), "github", "42", time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("MarkDeviceSignedOut of an unknown key = %v, want ErrNotFound", err)
	}
	for _, other := range [][2]string{{"github", "43"}, {"google", "42"}} {
		if _, err = db.MarkDeviceSignedOut(ctx, dev.Credential, other[0], other[1], time.Now()); !errors.Is(err, ErrNotFound) {
			t.Fatalf("MarkDeviceSignedOut naming %s %s = %v, want ErrNotFound", other[0], other[1], err)
		}
	}
	if got, gerr := db.GetDeviceByCredential(ctx, dev.Credential); gerr != nil || !got.SignedOutAt.IsZero() {
		t.Fatalf("device after sign-outs naming other accounts = %+v, %v; want untouched", got, gerr)
	}
	out := time.Now().UTC()
	earlier := out.Add(-time.Minute)
	if got, merr := db.MarkDeviceSignedOut(ctx, dev.Credential, "github", "42", out); merr != nil || got.ID != dev.ID || !got.SignedOutAt.Equal(out) || !got.SignedOut() {
		t.Fatalf("MarkDeviceSignedOut = %+v, %v; want signed out at %v", got, merr, out)
	}
	if got, merr := db.MarkDeviceSignedOut(ctx, dev.Credential, "github", "42", earlier); merr != nil || !got.SignedOutAt.Equal(out) {
		t.Fatalf("an earlier sign-out = %+v, %v; want the later one kept", got, merr)
	}
	if err = db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	db, err = Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	got, err := db.GetDeviceByCredential(ctx, dev.Credential)
	if err != nil || !got.SignedOutAt.Equal(out) || !got.SignedOut() || got.Status != domain.DeviceRegistered {
		t.Fatalf("device after reopening = %+v, %v; want registered and signed out at %v", got, err, out)
	}
	for _, issued := range []time.Time{earlier, out} {
		if err = db.TouchDevice(ctx, dev.ID, time.Now(), issued); !errors.Is(err, ErrConflict) {
			t.Fatalf("TouchDevice with a grant issued %v, signed out at %v = %v, want ErrConflict", issued, out, err)
		}
	}
	if got, err = db.GetDevice(ctx, dev.ID); err != nil || !got.SignedInAt.IsZero() || got.LastSeenAt != nil {
		t.Fatalf("device after refused grants = %+v, %v; want nothing recorded", got, err)
	}
	in := out.Add(time.Millisecond)
	if err = db.TouchDevice(ctx, dev.ID, time.Now(), in); err != nil {
		t.Fatalf("TouchDevice with a later grant: %v", err)
	}
	if err = db.TouchDevice(ctx, dev.ID, time.Now(), earlier); err != nil {
		t.Fatalf("TouchDevice with an older grant once signed in: %v", err)
	}
	if got, err = db.MarkDeviceSignedOut(ctx, dev.Credential, "github", "42", out); err != nil || got.SignedOut() || !got.SignedInAt.Equal(in) {
		t.Fatalf("a resent sign-out = %+v, %v; want signed in at %v", got, err, in)
	}
	if err = db.TouchDevice(ctx, "dev-none", time.Now(), in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("TouchDevice of an unknown device = %v, want ErrNotFound", err)
	}
}
