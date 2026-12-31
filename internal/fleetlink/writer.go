package fleetlink

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostprobe"
	provider "github.com/cloudfield-ai/cloudfield/wire/provider/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// WriterChange comes from the current writer journal and the authorized
// pending operation. Disk keeps the original creation authorization.
type WriterChange struct {
	Operation          provider.Header
	Prior, Destination provider.Writer
	Disk               provider.Disk
	FenceRef           string
}

type WriterChallenges struct{ Enrolment, Attachment, Fence string }
type WriterEvidence struct{ Enrolment, Disk, Attachment, Fence string }

// LocalVolume is read from this boot and the actual device, independently
// of the attachment observer.
type LocalVolume struct {
	BootID, WorkerImageDigest, VolumeID, DeviceIdentity string
}

// WriterChecks is configured by the worker. Requester is the authenticated
// initiator's key. The fence issuer must be under independent control.
// Current reads the live approval and current writer from the authority.
type WriterChecks struct {
	Requester, EnrolmentKey, StorageKey, FenceKey ed25519.PublicKey
	Current                                       func(context.Context) (WriterChange, error)
	Observe                                       func(context.Context, WriterChallenges) (WriterEvidence, error)
	Local                                         func(context.Context) (LocalVolume, error)
}

func writerNonce() string {
	var n [32]byte
	rand.Read(n[:])
	return base64.RawURLEncoding.EncodeToString(n[:])
}

// CheckAutomatic verifies a pending change on its destination. It never
// changes the writer, mounts a volume or authorizes key release.
func (v WriterChecks) CheckAutomatic(ctx context.Context, dataDir string) error {
	if v.Current == nil || v.Observe == nil || v.Local == nil {
		return errors.New("fleet: need independent writer checks")
	}
	keys := []ed25519.PublicKey{v.Requester, v.EnrolmentKey, v.StorageKey, v.FenceKey}
	for i, key := range keys {
		if err := signed.CheckKey(key); err != nil {
			return fmt.Errorf("fleet: writer authority: %w", err)
		}
		for _, other := range keys[:i] {
			if key.Equal(other) {
				return errors.New("fleet: expected separate writer authorities")
			}
		}
	}
	change, err := v.Current(ctx)
	if err != nil {
		return fmt.Errorf("fleet: current writer: %w", err)
	}
	dest, disk := change.Destination, change.Disk
	host := dest.Host
	if !dest.Follows(change.Prior) || disk.Operator != change.Operation.Operator || disk.TeamID != dest.TeamID ||
		disk.Provider != host.Provider || disk.Account != host.Account || disk.SiteID != host.SiteID ||
		disk.CellID != host.CellID || disk.VolumeID != dest.VolumeID {
		return errors.New("fleet: unexpected retained volume or writer")
	}
	started := time.Now()
	q := WriterChallenges{Enrolment: writerNonce(), Attachment: writerNonce(), Fence: writerNonce()}
	evidence, err := v.Observe(ctx, q)
	if err != nil {
		return fmt.Errorf("fleet: observe writer: %w", err)
	}
	e, err := provider.Open[provider.Enrolment](evidence.Enrolment, v.EnrolmentKey, change.Operation)
	if err != nil || e.Host != host {
		return errors.New("fleet: unexpected host enrolment")
	}
	d, err := provider.Open[provider.Disk](evidence.Disk, v.StorageKey, disk.Header)
	if err != nil || d != disk {
		return errors.New("fleet: unexpected disk creation")
	}
	a, err := provider.Open[provider.Attachment](evidence.Attachment, v.StorageKey, change.Operation)
	if err != nil || a.Writer != dest || a.DiskDigest != provider.Digest(evidence.Disk) {
		return errors.New("fleet: unexpected volume attachment")
	}
	f, err := provider.Open[provider.Fence](evidence.Fence, v.FenceKey, change.Operation)
	if err != nil || f.Source != change.Prior || f.FenceRef != change.FenceRef {
		return errors.New("fleet: unexpected source fence")
	}
	local, err := v.Local(ctx)
	if err != nil {
		return fmt.Errorf("fleet: inspect local volume: %w", err)
	}
	if local.BootID != host.BootID || local.WorkerImageDigest != host.WorkerImageDigest ||
		local.VolumeID != dest.VolumeID || local.DeviceIdentity != a.DeviceIdentity {
		return errors.New("fleet: local boot or device differs from the attachment")
	}
	current, err := v.Current(ctx)
	if err != nil {
		return fmt.Errorf("fleet: confirm writer: %w", err)
	}
	if current != change {
		return errors.New("fleet: writer change no longer current")
	}
	info, err := os.Lstat(hostlink.KeyPath(dataDir))
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("fleet: missing local worker identity")
	}
	key, joined, cert, err := Enrolment(dataDir, time.Now())
	if err != nil {
		return fmt.Errorf("fleet: verify local enrolment: %w", err)
	}
	now := time.Now()
	if joined.OfServer || joined.Settings.Profile != string(hostprobe.ProfileControl) ||
		key.Public().(ed25519.PublicKey).Equal(v.FenceKey) || cert.Operator != change.Operation.Operator ||
		cert.CellID != host.CellID || cert.WorkerID != host.WorkerID || provider.Digest(joined.MachineCertificate) != host.EnrolmentDigest ||
		now.Before(cert.IssuedAt.Time) || !now.Before(cert.NotAfter.Time) {
		return errors.New("fleet: unexpected local enrolment")
	}
	if now.Sub(started) > signed.ClockTolerance || e.Check(q.Enrolment, now) != nil || a.Check(q.Attachment, now) != nil ||
		f.CheckAutomatic(q.Fence, now) != nil {
		return errors.New("fleet: need current evidence for automatic writer change")
	}
	return ctx.Err()
}
