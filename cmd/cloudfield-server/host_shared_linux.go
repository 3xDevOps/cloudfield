package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostfreeze"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostprobe"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
)

// A build that supplies a loader must verify the profile against the fleet
// and its current revision. Addresses must repeat that check at each read.
var loadSharedWorker func(context.Context, string, *fleetlink.Joined) (sharedWorkerInput, error)

type sharedWorkerInput struct {
	Operator, CellID, WorkerID, CertificateDigest string
	AllocationSocket, AllocationRevision          string
	SettingsSeq                                   uint64
	Inventory                                     fleetlink.Endpoint
	InventoryTLS                                  tls.Certificate
	Addresses                                     func(context.Context) ([]netip.Addr, error)
	StateName, StateTarget, ProgramTarget         string
	SandboxImage, SandboxConfigID                 string
	FrozenRelease                                 bool
}

func hostSharedWorkerServe(ctx context.Context, dir string, opts fleetlink.Options, freezer *hostfreeze.Freezer) error {
	if loadSharedWorker == nil {
		return (workerParts{}).check()
	}
	joined, err := sharedEnrolment(dir)
	if err != nil {
		return err
	}
	snapshot := *joined
	input, err := loadSharedWorker(ctx, dir, &snapshot)
	if err != nil {
		return errors.New("host serve: shared worker profile unavailable")
	}
	parts, err := sharedWorkerParts(ctx, dir, joined, input)
	if err != nil {
		return err
	}
	return hostWorkerServe(ctx, dir, opts, freezer, parts)
}

func sharedEnrolment(dir string) (*fleetlink.Joined, error) {
	info, err := os.Lstat(hostlink.KeyPath(dir))
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("host serve: missing shared worker identity")
	}
	now := time.Now()
	_, j, cert, err := fleetlink.Enrolment(dir, now)
	if err != nil || now.Before(cert.IssuedAt.Time) || !now.Before(cert.NotAfter.Time) || !isSharedWorker(j) {
		return nil, errors.New("host serve: need a current shared worker enrolment")
	}
	if _, err = j.Client(); err != nil {
		return nil, errors.New("host serve: invalid shared worker fleet endpoint")
	}
	build, err := fleetlink.BinarySHA256()
	if err != nil || !strings.EqualFold(build, j.Settings.BuildSHA256) {
		return nil, errors.New("host serve: shared worker build differs from the fleet settings")
	}
	return j, nil
}

func isSharedWorker(j *fleetlink.Joined) bool {
	return j != nil && !j.OfServer && j.Settings.Profile == string(hostprobe.ProfileShared) &&
		j.Operator != "" && j.CellID != "" && fleet.ValidWorkerID(j.WorkerID) && j.MachineCertificate != ""
}

type sharedStartup struct {
	joined   fleetlink.Joined
	pin      *admissionReply
	basis    fleetsession.Basis
	configID string
	client   tls.Certificate
}

func (s *sharedStartup) matches(j *fleetlink.Joined) bool {
	old := &s.joined
	return isSharedWorker(j) && j.Operator == old.Operator && j.CellID == old.CellID && j.WorkerID == old.WorkerID &&
		j.Anchor == old.Anchor && j.URL == old.URL && j.Pin == old.Pin && j.MachineCertificate == old.MachineCertificate &&
		strings.EqualFold(j.Settings.BuildSHA256, old.Settings.BuildSHA256)
}

func sharedWorkerParts(ctx context.Context, dir string, j *fleetlink.Joined, in sharedWorkerInput) (workerParts, error) {
	if !isSharedWorker(j) || in.Operator != j.Operator || in.CellID != j.CellID || in.WorkerID != j.WorkerID ||
		in.CertificateDigest != inventoryv1.CertificateDigest(j.MachineCertificate) {
		return workerParts{}, errors.New("host serve: shared worker profile differs from the enrolment")
	}
	state := in.StateName == hostproto.StateDir && in.StateTarget == hostproto.StateTarget ||
		in.StateName == ".codex/vm-sqlite" && in.StateTarget == "/home/cloudfield/.codex/vm-sqlite"
	digest, ok := strings.CutPrefix(in.SandboxConfigID, "sha256:")
	_, err := name.ParseReference(in.SandboxImage)
	if !state || in.ProgramTarget != "/opt/cloudfield/program" || !in.FrozenRelease ||
		err != nil || !ok || !vmimage.ValidDigest(digest) || digest == strings.Repeat("0", 64) {
		return workerParts{}, errors.New("host serve: incomplete shared worker session profile")
	}
	inventory, err := in.Inventory.InventoryAs(in.InventoryTLS)
	if err != nil || in.Inventory.Dialer != nil || !validInventoryClient(in.InventoryTLS, time.Now()) {
		return workerParts{}, errors.New("host serve: invalid shared worker inventory credentials or endpoint")
	}
	addresses, err := in.protected(ctx)
	if err != nil {
		return workerParts{}, err
	}
	if !filepath.IsAbs(in.AllocationSocket) || filepath.Clean(in.AllocationSocket) != in.AllocationSocket {
		return workerParts{}, errors.New("host serve: need an absolute allocation socket path")
	}
	scope := admissionScope{1, j.Operator, j.CellID, j.WorkerID}
	reply, err := scope.read(ctx, in.AllocationSocket)
	if err != nil || reply.Revision != in.AllocationRevision || reply.Seq != in.SettingsSeq {
		return workerParts{}, errors.New("host serve: missing or mismatched shared worker allocation")
	}
	settings := teamslice.Settings(reply.Settings)
	if err = settings.Check(); err != nil {
		return workerParts{}, err
	}
	p := workerParts{
		shared: &sharedStartup{
			joined: *j, pin: &reply, client: in.InventoryTLS, configID: in.SandboxConfigID,
			basis: fleetsession.Basis{Revision: reply.Revision, SettingsSeq: reply.Seq, Settings: settings},
		},
		Slices: &settings, Inventory: inventory, Addresses: addresses,
		StateName: in.StateName, StateTarget: in.StateTarget, ProgramTarget: in.ProgramTarget,
		SandboxImage: in.SandboxImage, FrozenRelease: in.FrozenRelease,
	}
	source := localAdmission{Socket: in.AllocationSocket, Measure: func() (teamslice.Machine, error) {
		return sharedMachine(fleetlink.VMStore(dir))
	}}
	if err = p.bindAdmission(ctx, j, source); err != nil {
		return workerParts{}, err
	}
	return p, nil
}

func validInventoryClient(pair tls.Certificate, now time.Time) bool {
	key, ok := pair.PrivateKey.(crypto.Signer)
	if !ok || len(pair.Certificate) == 0 {
		return false
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) ||
		!slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageClientAuth) {
		return false
	}
	pub, err := x509.MarshalPKIXPublicKey(key.Public())
	return err == nil && bytes.Equal(pub, leaf.RawSubjectPublicKeyInfo)
}

func (in sharedWorkerInput) protected(ctx context.Context) (func() ([]netip.Addr, error), error) {
	u, err := url.Parse(in.Inventory.URL)
	if err != nil || u.ForceQuery || strings.HasSuffix(u.Host, ":") || in.Addresses == nil {
		return nil, errors.New("host serve: need a protected inventory origin")
	}
	ip, err := netip.ParseAddr(u.Hostname())
	port, portErr := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || u.Port() != "" && (portErr != nil || port == 0) {
		return nil, errors.New("host serve: need an inventory IP address and valid port")
	}
	read := func() ([]netip.Addr, error) {
		list, readErr := in.Addresses(ctx)
		if readErr != nil {
			return nil, errors.New("host serve: cannot verify shared worker addresses")
		}
		list = slices.Clone(list)
		for i, a := range list {
			a = a.Unmap()
			if !a.IsValid() || a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() {
				return nil, errors.New("host serve: invalid shared worker address")
			}
			list[i] = a
		}
		slices.SortFunc(list, netip.Addr.Compare)
		return slices.Compact(list), ctx.Err()
	}
	initial, err := read()
	if err != nil || !slices.Contains(initial, ip.Unmap()) {
		return nil, errors.New("host serve: inventory service missing from protected addresses")
	}
	return func() ([]netip.Addr, error) {
		current, err := read()
		if err != nil || !slices.Equal(initial, current) {
			return nil, errors.New("host serve: protected addresses changed during startup")
		}
		return current, nil
	}, nil
}

// Settling can take arbitrarily long. Recheck the inputs after installing
// the network rules and before lifting the freeze on the parent slice.
func (p workerParts) liftShared(ctx context.Context, dir string, images *vmimage.Store, sessions *fleetsession.Sessions, lift func(context.Context) error) error {
	if err := checkWorkerSandbox(images, p.SandboxImage, p.shared.configID); err != nil {
		return err
	}
	if _, err := p.Basis(); err != nil {
		return err
	}
	if _, err := p.Addresses(); err != nil {
		return err
	}
	j, err := sharedEnrolment(dir)
	if err != nil || !p.shared.matches(j) || !validInventoryClient(p.shared.client, time.Now()) {
		return errors.New("host serve: shared worker identity changed during startup")
	}
	if err = sessions.CheckSettings(p.shared.basis); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = lift(ctx); err != nil {
		return err
	}
	// No team link is open yet. From now on each reservation uses the
	// current allocation and holds the signed settings for that sequence.
	p.shared.pin = nil
	return nil
}

func sharedMachine(store string) (teamslice.Machine, error) {
	cores, physical := scheduler.HostCores()
	memory, _, err := sysstats.HostMemory("/proc")
	if err != nil || memory == 0 || memory > math.MaxInt64 || !physical || cores <= 0 {
		return teamslice.Machine{}, errors.New("host serve: cannot measure worker memory and physical cores")
	}
	var fs unix.Statfs_t
	if err = unix.Statfs(store, &fs); err != nil {
		return teamslice.Machine{}, fmt.Errorf("host serve: measure worker storage: %w", err)
	}
	unit := fs.Frsize
	if unit == 0 {
		unit = fs.Bsize
	}
	if unit <= 0 || fs.Blocks == 0 || fs.Blocks > math.MaxInt64/uint64(unit) || fs.Bavail > fs.Blocks ||
		fs.Files == 0 || fs.Files > math.MaxInt64 || fs.Ffree > fs.Files {
		return teamslice.Machine{}, errors.New("host serve: invalid worker storage capacity")
	}
	return teamslice.Machine{
		PhysicalCores: int64(cores), MemoryBytes: int64(memory),
		DiskBytes: int64(fs.Blocks * uint64(unit)), DiskUsedBytes: int64((fs.Blocks - fs.Bavail) * uint64(unit)),
		Inodes: int64(fs.Files), InodesUsed: int64(fs.Files - fs.Ffree),
	}, nil
}
