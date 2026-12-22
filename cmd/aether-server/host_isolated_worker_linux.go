//go:build isolatedworker

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/netip"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/fleetsession"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/sysstats"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
	"github.com/3xDevOps/cloudfield/internal/wakepool"
	inventoryv1 "github.com/3xDevOps/cloudfield/wire/inventory/v1"
)

// The launcher verifies these inputs for one enrolment. Share reads the
// signed allocation at Revision. CheckAddresses checks the independent
// current head against the set returned by Addresses, including retirements.
type workerInputs struct {
	Enrolment              inventoryv1.Enrolment
	BuildSHA256            string
	StateName, StateTarget string
	Revision               string
	Settings               teamslice.Settings
	Share                  func(teamkey.Key) (fleetsession.Share, bool, error)
	Addresses              func() ([]netip.Addr, error)
	CheckAddresses         func(context.Context) error
	Placement              fleetlink.Endpoint
	Certificate            tls.Certificate
}

func hostIsolatedWorkerServe(ctx context.Context, dir string, in workerInputs) error {
	if !workerSessions() {
		return errors.New("host serve: worker sessions are disabled")
	}
	return hostFleetServeWith(ctx, dir, func() (workerParts, error) {
		_, joined, _, err := fleetlink.Enrolment(dir, time.Now())
		if err != nil {
			return workerParts{}, err
		}
		build, err := fleetlink.BinarySHA256()
		if err != nil {
			return workerParts{}, err
		}
		return in.parts(dir, joined, build)
	})
}

func (in workerInputs) parts(dir string, joined *fleetlink.Joined, build string) (workerParts, error) {
	current := inventoryv1.Enrolment{
		Operator: joined.Operator, Cell: joined.CellID, Worker: joined.WorkerID,
		Certificate: inventoryv1.CertificateDigest(joined.MachineCertificate),
	}
	switch {
	case current.Operator == "" || current.Cell == "" || current.Worker == "" || joined.MachineCertificate == "" || current != in.Enrolment:
		return workerParts{}, errors.New("host serve: the worker inputs belong to another enrolment")
	case build == "" || !strings.EqualFold(build, in.BuildSHA256) || !strings.EqualFold(build, joined.Settings.BuildSHA256):
		return workerParts{}, errors.New("host serve: the running build must match both the observed build and the fleet settings")
	case in.Revision == "":
		return workerParts{}, errors.New("host serve: the worker has no allocation revision")
	case !workerStatePaths(in.StateName, in.StateTarget):
		return workerParts{}, errors.New("host serve: invalid session state directory")
	}
	fleet, err := workerServiceAddress(joined.Endpoint)
	if err != nil {
		return workerParts{}, err
	}
	placement, err := workerServiceAddress(in.Placement)
	if err != nil {
		return workerParts{}, err
	}
	if placement.Addr() != fleet.Addr() || placement.Port() == fleet.Port() || in.Placement.Pin == joined.Pin {
		return workerParts{}, errors.New("host serve: placement needs its own port and pin on the fleet machine")
	}
	inventory, err := in.Placement.InventoryAs(in.Certificate)
	if err != nil {
		return workerParts{}, err
	}
	parts := workerParts{
		Joined: joined, Slices: &in.Settings, Share: in.Share, Project: projectWorkerCounts,
		Basis: func() (fleetsession.Basis, error) {
			m, err := workerCapacity(fleetlink.VMStore(dir))
			return fleetsession.Basis{Revision: in.Revision, Settings: in.Settings, Machine: m}, err
		},
		Addresses: in.Addresses, CheckAddresses: in.CheckAddresses, Inventory: inventory,
		StateName: in.StateName, StateTarget: in.StateTarget,
	}
	if err := parts.check(); err != nil {
		return workerParts{}, err
	}
	return parts, nil
}

// InFlight includes uncertain attempts. Only admission reserves those
// floors. CPU weight follows the sessions that are up now.
func projectWorkerCounts(team teamslice.Team, floors wakepool.TeamUse) (admission, weight teamslice.Team, err error) {
	if !team.Key.Valid() || team.PartMilli < 0 || team.MemberVMs < 0 || team.Sandboxes < 0 {
		return admission, weight, errors.New("worker accounting: invalid team or allocation")
	}
	if team.Awake != floors.Awake {
		return admission, weight, fmt.Errorf("worker accounting: %d sessions awake but %d awake floors", team.Awake, floors.Awake)
	}
	// The placement calculation converts the session count to thousandths.
	remaining := int64(math.MaxInt64 / 1000)
	for _, n := range []int64{team.Awake, floors.InFlight, team.Paused, team.Stopped} {
		if n < 0 || n > remaining {
			return admission, weight, errors.New("worker accounting: session counts out of range")
		}
		remaining -= n
	}
	admission, weight = team, team
	admission.Awake += floors.InFlight
	weight.Paused, weight.Stopped = 0, 0
	return admission, weight, nil
}

func workerStatePaths(name, target string) bool {
	return fs.ValidPath(name) && name != "." && !strings.ContainsRune(name, 0) &&
		filepath.IsAbs(target) && target != "/" && filepath.Clean(target) == target && !strings.ContainsRune(target, 0)
}

func workerServiceAddress(e fleetlink.Endpoint) (netip.AddrPort, error) {
	if _, err := e.Client(); err != nil {
		return netip.AddrPort{}, errors.New("host serve: invalid service origin or public key pin")
	}
	addr, err := netip.ParseAddrPort(strings.TrimPrefix(e.URL, "https://"))
	if err != nil || !addr.Addr().Is4() || !addr.Addr().IsPrivate() || addr.Port() == 0 || strings.ContainsAny(e.Pin, "\r\n") {
		return netip.AddrPort{}, errors.New("host serve: each service needs a pinned HTTPS origin with a private IPv4 address and port")
	}
	return addr, nil
}

func workerCapacity(store string) (teamslice.Machine, error) {
	cores, physical := scheduler.HostCores()
	if !physical || cores < 1 {
		return teamslice.Machine{}, errors.New("host serve: cannot measure physical cores")
	}
	memory, _, err := sysstats.HostMemory("/proc")
	if err != nil {
		return teamslice.Machine{}, err
	}
	var st unix.Statfs_t
	if err := unix.Statfs(store, &st); err != nil {
		return teamslice.Machine{}, fmt.Errorf("host serve: statfs %s: %w", store, err)
	}
	unit := st.Frsize
	if unit <= 0 {
		unit = st.Bsize
	}
	if memory == 0 || memory > math.MaxInt64 || unit <= 0 || st.Blocks == 0 || st.Blocks > math.MaxInt64/uint64(unit) ||
		st.Bavail > st.Bfree || st.Bfree > st.Blocks || st.Files == 0 || st.Files > math.MaxInt64 || st.Ffree > st.Files {
		return teamslice.Machine{}, errors.New("host serve: invalid memory, disk or inode measurement")
	}
	used := st.Blocks - st.Bfree
	return teamslice.Machine{
		PhysicalCores: int64(cores), MemoryBytes: int64(memory),
		DiskBytes: int64(used+st.Bavail) * int64(unit), DiskUsedBytes: int64(used) * int64(unit),
		Inodes: int64(st.Files), InodesUsed: int64(st.Files - st.Ffree),
	}, nil
}
