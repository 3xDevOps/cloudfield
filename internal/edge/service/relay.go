package edge

import (
	"context"
	"errors"
	"net/netip"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/edge/relay"
	edgestore "github.com/3xDevOps/cloudfield/internal/edge/store"
)

// RelayConfig is the configuration of the relay that serves beside s: the
// relay origins and signing key, with s as the relay's directory and egress
// store. budget is the monthly egress budget in bytes, 0 for none.
func (s *Service) RelayConfig(budget int64) relay.Config {
	d := relayDirectory{s}
	cfg := relay.Config{
		Origin:       s.pairs[0].relay,
		MoreOrigins:  s.moreRelayOrigins(),
		Notices:      s.notices,
		EdgeKey:      s.key,
		Directory:    d,
		Egress:       d,
		EgressBudget: budget,
		Command:      s.command,
	}
	if s.recordOrigins {
		cfg.Connectors = d
	}
	return cfg
}

// relayDirectory is the Service as relay.Directory and relay.EgressStore.
type relayDirectory struct{ s *Service }

func (d relayDirectory) Authenticate(ctx context.Context, token string) (edgeproto.Account, edgeproto.Device, error) {
	c, _, err := d.s.deviceByToken(ctx, token)
	return c.Account.Account, c.Device, err
}

// Admit and AdmitClaim record each admission, so that deleting the
// account reaches every server that may hold its identity.
func (d relayDirectory) Admit(ctx context.Context, serverID string, account edgeproto.Account) error {
	if err := d.Admitted(ctx, serverID, account); err != nil {
		return err
	}
	return d.s.store.RecordReach(ctx, serverID, account)
}

func (d relayDirectory) Admitted(ctx context.Context, serverID string, account edgeproto.Account) error {
	_, err := d.s.Admit(ctx, serverID, account)
	return err
}

func (d relayDirectory) Known(ctx context.Context, serverID string) error {
	_, err := d.s.store.Server(ctx, serverID)
	if errors.Is(err, edgestore.ErrNotFound) {
		return edgeproto.RefusalUnknownServer
	}
	return err
}

func (d relayDirectory) AdmitClaim(ctx context.Context, serverID string, account edgeproto.Account, addr netip.Addr) error {
	if err := d.s.AdmitClaim(ctx, serverID, account, addr); err != nil {
		return err
	}
	return d.s.store.RecordReach(ctx, serverID, account)
}

func (d relayDirectory) Enroll(ctx context.Context, serverID, name string, policy edgeproto.AccessPolicy, origin, agentVersion string, verified bool) (bool, time.Time, error) {
	state, signsSince, err := d.s.ServerConnected(ctx, serverID, name, policy, origin, agentVersion, verified)
	return state == edgeproto.StateClaimed, signsSince, err
}

func (d relayDirectory) Owner(ctx context.Context, serverID string) (*edgeproto.Account, error) {
	srv, err := d.s.store.Server(ctx, serverID)
	if errors.Is(err, edgestore.ErrNotFound) || err == nil && srv.Owner == nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &srv.Owner.Account, nil
}

func (d relayDirectory) RecordSigning(ctx context.Context, serverID string) (claimed, written bool, err error) {
	written, err = d.s.store.RecordSigning(ctx, serverID, d.s.now())
	if errors.Is(err, edgestore.ErrNotFound) {
		return false, false, nil
	}
	return err == nil, written, err
}

func (d relayDirectory) ReplaceDirectory(ctx context.Context, serverID string, entries []edgeproto.DirectoryEntry) error {
	return d.s.ReplaceDirectory(ctx, serverID, edgeproto.Directory{Entries: entries})
}

func (d relayDirectory) Unenroll(ctx context.Context, serverID string) error {
	return d.s.RemoveServer(ctx, serverID)
}

func (d relayDirectory) Remove(ctx context.Context, serverID string, owner edgeproto.Account) error {
	return d.s.RemoveOwnedServer(ctx, serverID, owner)
}

func (d relayDirectory) RecordClaim(ctx context.Context, serverID, name string, policy edgeproto.AccessPolicy, owner edgeproto.Account, origin, agentVersion string, signs bool) error {
	return d.s.RecordClaim(ctx, serverID, name, policy, owner, origin, agentVersion, signs)
}

func (d relayDirectory) ClaimedBy(ctx context.Context, serverID string, owner edgeproto.Principal) (bool, error) {
	return d.s.store.OwnedBy(ctx, serverID, owner)
}

func (d relayDirectory) ConnectorUsed(ctx context.Context, serverID, origin string) error {
	if !d.s.recording.Load() {
		return nil
	}
	return d.s.store.UseConnector(ctx, serverID, origin, d.s.now())
}

func (d relayDirectory) TransferOwner(ctx context.Context, serverID string, owner edgeproto.Principal) error {
	return d.s.TransferOwner(ctx, serverID, owner)
}

func (d relayDirectory) DropOwner(ctx context.Context, serverID string) error {
	return d.s.DropOwner(ctx, serverID)
}

func (d relayDirectory) PendingDeletions(ctx context.Context, serverID string) ([]edgeproto.AccountDeleted, error) {
	return d.s.store.PendingDeletions(ctx, serverID)
}

// ReplaceRetriedDirectory skips ReplaceDirectory's checks of the entries:
// a directory they refuse is never stored again.
func (d relayDirectory) ReplaceRetriedDirectory(ctx context.Context, serverID string, entries []edgeproto.DirectoryEntry, pushed time.Time) error {
	err := d.s.store.ReplaceRetriedDirectory(ctx, serverID, entries, pushed)
	if errors.Is(err, edgestore.ErrDeletionOwed) {
		return relay.ErrDeletionOwed
	}
	return directoryStored(serverID, err)
}

func (d relayDirectory) DeletionApplied(ctx context.Context, serverID string, del edgeproto.AccountDeleted) error {
	return d.s.store.DeletionApplied(ctx, serverID, del)
}

func (d relayDirectory) Egress(ctx context.Context, month string) (int64, error) {
	return d.s.store.Egress(ctx, month)
}

func (d relayDirectory) AddEgress(ctx context.Context, month string, n int64) error {
	return d.s.store.AddEgress(ctx, month, n)
}
