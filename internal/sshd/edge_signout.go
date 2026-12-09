package sshd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// EdgeDeviceSignedOut handles the edge's notice that account signed out
// the device with deviceKey at at, by the edge's clock. Unless a grant
// issued later already admitted the device, the device is now signed out
// and its connections close: it authenticates on no direct or tailnet
// connection, and on a relayed one only with a grant issued after at. A
// key no device registered through account has changes nothing and is
// not an error.
func (s *Server) EdgeDeviceSignedOut(ctx context.Context, deviceKey string, account edgeproto.Account, at time.Time) error {
	ids, err := s.identityStore()
	if err != nil {
		return err
	}
	key, err := edgeproto.ParseDeviceKey(deviceKey)
	if err != nil {
		return fmt.Errorf("sshd: edge device signed out: %w", err)
	}
	dev, err := ids.MarkDeviceSignedOut(ctx, edgeproto.DeviceKeyLine(key), account.Provider, account.Subject, at)
	if errors.Is(err, store.ErrNotFound) {
		slog.Info("sshd: edge device signed out; no device of that account has that key", "key", fingerprintOf(deviceKey),
			"provider", account.Provider, "subject", account.Subject)
		return nil
	}
	if err != nil {
		return fmt.Errorf("sshd: edge device signed out: %w", err)
	}
	if !dev.SignedOut() {
		slog.Info("sshd: edge device sign-out predates the grant that last admitted it", "member", dev.Member, "device", dev.ID,
			"signed_out_at", dev.SignedOutAt, "signed_in_at", dev.SignedInAt)
		return nil
	}
	s.closeConns(func(id connIdentity) bool { return id.device == dev.ID })
	slog.Info("sshd: edge device signed out; closed its connections", "member", dev.Member, "device", dev.ID,
		"signed_out_at", dev.SignedOutAt)
	return nil
}

// claimSignIn records a claim grant for the claiming device before the
// claim spends its code, and refuses a grant issued at or before the
// device's sign-out. A device not registered yet, or registered through
// another account, is left to claimDevice.
func claimSignIn(ctx context.Context, ids store.IdentityStore, grant edgeproto.Grant, keyLine string) error {
	dev, err := ids.GetDeviceByCredential(ctx, keyLine)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("sshd: claim: %w", err)
	}
	if dev.Provider != grant.Account.Provider || dev.Subject != grant.Account.Subject {
		return nil
	}
	err = ids.TouchDevice(ctx, dev.ID, time.Now().UTC(), grant.IssuedAt)
	if errors.Is(err, store.ErrConflict) {
		return refusal(errors.New("sshd: claim: device signed out at the edge before the grant was issued"),
			&edgeproto.Refused{Kind: edgeproto.RefusedClaimDeviceRevoked, Device: dev.Label, Fingerprint: fingerprintOf(dev.Credential)})
	}
	if err != nil {
		return fmt.Errorf("sshd: claim: %w", err)
	}
	return nil
}
