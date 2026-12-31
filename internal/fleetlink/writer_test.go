package fleetlink

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"testing"
	"time"

	provider "github.com/cloudfield-ai/cloudfield/wire/provider/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

type writerFixture struct {
	change     WriterChange
	enrolment  provider.Enrolment
	attachment provider.Attachment
	fence      provider.Fence
	disk       provider.Disk
	local      LocalVolume
	checks     WriterChecks
}

func writerFixtureFor(t *testing.T, dir, name string) *writerFixture {
	t.Helper()
	j, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	op := provider.Header{Version: 1, Operator: testOperator, OperationID: "move-2", DocumentSHA256: provider.Digest("move")}
	host := provider.Host{
		Provider: name, Account: "example", SiteID: "site-a", CellID: testCell, InstanceID: "node-b",
		LaunchID: "start-b", WorkerID: testWorker, EnrolmentDigest: provider.Digest(j.MachineCertificate), BootID: "boot-b",
		WorkerImageDigest: "sha256:" + provider.Digest("worker image"),
	}
	dst := provider.Writer{TeamID: "team-a", Host: host, VolumeID: "vol-1", WriterEpoch: 2}
	src := dst
	src.WriterEpoch = 1
	src.Host.InstanceID, src.Host.WorkerID = "node-a", "worker-a"
	src.Host.BootID, src.Host.LaunchID, src.Host.EnrolmentDigest = "boot-a", "start-a", provider.Digest("prior")
	disk := provider.Disk{Header: provider.Header{Version: 1, Operator: testOperator, OperationID: "create", DocumentSHA256: provider.Digest("create")},
		TeamID: dst.TeamID, Provider: name, Account: host.Account, SiteID: host.SiteID, CellID: testCell, CreationID: "first", VolumeID: dst.VolumeID, Encrypted: true, Retained: true, SingleAttach: true}
	now := time.Now().UTC()
	obs := provider.Observation{ObservedAt: now}
	diskDoc := mustSign(t, testKey(12), signed.ProviderDisk, disk)
	w := &writerFixture{
		change:     WriterChange{Operation: op, Prior: src, Destination: dst, Disk: disk, FenceRef: "hold-a"},
		enrolment:  provider.Enrolment{Header: op, Observation: obs, Host: host},
		disk:       disk,
		attachment: provider.Attachment{Header: op, Observation: obs, Writer: dst, DiskDigest: provider.Digest(diskDoc), DeviceIdentity: "serial-a", Exclusive: true},
		fence:      provider.Fence{Header: op, Observation: obs, Source: src, OffSince: now.Add(-15 * time.Minute), PowerOff: true, RestartPrevented: true, FenceRef: "hold-a", Detached: true},
		local:      LocalVolume{Host: host, VolumeID: dst.VolumeID, DeviceIdentity: "serial-a"},
	}
	key := func(n byte) ed25519.PublicKey { return testKey(n).Public().(ed25519.PublicKey) }
	w.checks = WriterChecks{
		Requester: key(10), EnrolmentKey: key(11), StorageKey: key(12), FenceKey: key(13),
		Current: func(context.Context) (WriterChange, error) { return w.change, nil },
		Local:   func(context.Context) (LocalVolume, error) { return w.local, nil },
		Observe: func(_ context.Context, _ provider.Header, nonce string) (WriterEvidence, error) {
			w.enrolment.Nonce, w.attachment.Nonce, w.fence.Nonce = nonce, nonce, nonce
			return WriterEvidence{
				Enrolment:  mustSign(t, testKey(11), signed.ProviderEnrolment, w.enrolment),
				Disk:       mustSign(t, testKey(12), signed.ProviderDisk, w.disk),
				Attachment: mustSign(t, testKey(12), signed.ProviderAttachment, w.attachment),
				Fence:      mustSign(t, testKey(13), signed.ProviderFence, w.fence),
			}, nil
		},
	}
	return w
}

func TestAutomaticWriter(t *testing.T) {
	fleet := newFakeFleet(t)
	fleet.settings.Profile = "control"
	dir := joinTest(t, fleet)
	for _, name := range []string{"aws", "fixture"} {
		t.Run(name, func(t *testing.T) {
			w := writerFixtureFor(t, dir, name)
			other := w.change.Operation
			other.OperationID = "another"
			if err := w.checks.CheckAutomatic(t.Context(), dir, other); err == nil {
				t.Fatal("expected the pending operation")
			}
			observe := w.checks.Observe
			var first WriterEvidence
			var previous string
			w.checks.Observe = func(ctx context.Context, h provider.Header, nonce string) (WriterEvidence, error) {
				first, _ = observe(ctx, h, nonce)
				previous = nonce
				return first, io.ErrUnexpectedEOF
			}
			if err := w.checks.CheckAutomatic(t.Context(), dir, w.change.Operation); !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("lost reply: %v", err)
			}
			w.checks.Observe = func(_ context.Context, h provider.Header, nonce string) (WriterEvidence, error) {
				if nonce == previous || h != w.change.Operation {
					t.Fatal("repeated challenge")
				}
				return first, nil
			}
			if err := w.checks.CheckAutomatic(t.Context(), dir, w.change.Operation); err == nil {
				t.Fatal("expected a fresh observation")
			}
			w.checks.Observe = observe
			if err := w.checks.CheckAutomatic(t.Context(), dir, w.change.Operation); err != nil {
				t.Fatal(err)
			}
		})
	}
	for name, edit := range map[string]func(*writerFixture){
		"local site":     func(w *writerFixture) { w.local.Host.SiteID = "other" },
		"local account":  func(w *writerFixture) { w.local.Host.Account = "other" },
		"current writer": func(w *writerFixture) { w.change.Prior.WriterEpoch++ },
		"writer changed": func(w *writerFixture) {
			w.checks.Local = func(context.Context) (LocalVolume, error) {
				w.change.Destination.WriterEpoch++
				return w.local, nil
			}
		},
		"requester":     func(w *writerFixture) { w.checks.Requester = w.checks.FenceKey },
		"observer":      func(w *writerFixture) { w.checks.FenceKey = testKey(14).Public().(ed25519.PublicKey) },
		"site":          func(w *writerFixture) { w.enrolment.Host.SiteID = "site-b" },
		"account":       func(w *writerFixture) { w.change.Disk.Account = "other" },
		"disk":          func(w *writerFixture) { w.disk.VolumeID = "other" },
		"creation":      func(w *writerFixture) { w.disk.CreationID = "second" },
		"retention":     func(w *writerFixture) { w.disk.Retained = false; w.change.Disk = w.disk },
		"encryption":    func(w *writerFixture) { w.disk.Encrypted = false; w.change.Disk = w.disk },
		"single attach": func(w *writerFixture) { w.disk.SingleAttach = false; w.change.Disk = w.disk },
		"writer":        func(w *writerFixture) { w.attachment.Writer = w.change.Prior },
		"attachment":    func(w *writerFixture) { w.attachment.Exclusive = false },
		"device":        func(w *writerFixture) { w.local.DeviceIdentity = "serial-b" },
		"volume":        func(w *writerFixture) { w.local.VolumeID = "other" },
		"boot":          func(w *writerFixture) { w.local.Host.BootID = "another" },
		"image":         func(w *writerFixture) { w.local.Host.WorkerImageDigest = "sha256:" + provider.Digest("another") },
		"local certificate": func(w *writerFixture) {
			w.change.Destination.Host.EnrolmentDigest = provider.Digest("another certificate")
			w.enrolment.Host = w.change.Destination.Host
			w.attachment.Writer = w.change.Destination
			w.local.Host = w.change.Destination.Host
		},
		"reference":  func(w *writerFixture) { w.attachment.DiskDigest = provider.Digest("other") },
		"operation":  func(w *writerFixture) { w.fence.OperationID = "move-3" },
		"source":     func(w *writerFixture) { w.fence.Source.Host.LaunchID = "other" },
		"power":      func(w *writerFixture) { w.fence.PowerOff = false },
		"restart":    func(w *writerFixture) { w.fence.RestartPrevented = false },
		"detach":     func(w *writerFixture) { w.fence.Detached = false },
		"hold":       func(w *writerFixture) { w.fence.FenceRef = "other" },
		"interval":   func(w *writerFixture) { w.fence.OffSince = w.fence.OffSince.Add(time.Nanosecond) },
		"time":       func(w *writerFixture) { w.attachment.ObservedAt = w.attachment.ObservedAt.Add(-time.Minute) },
		"incomplete": func(w *writerFixture) { w.checks.Local = nil },
	} {
		t.Run(name, func(t *testing.T) {
			w := writerFixtureFor(t, dir, "fixture")
			edit(w)
			if err := w.checks.CheckAutomatic(t.Context(), dir, w.change.Operation); err == nil {
				t.Fatal("expected a consistent writer change")
			}
		})
	}
}
