package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// The local service verifies the allocation. The worker measures its own
// capacity and checks the settings against what it has put in force.
type localAdmission struct {
	Socket  string
	Measure func() (teamslice.Machine, error)
	Pinned  *admissionReply
}

type admissionScope struct {
	Version  int    `json:"version"`
	Operator string `json:"operator"`
	Cell     string `json:"cell_id"`
	Worker   string `json:"worker_id"`
}

type admissionReply struct {
	admissionScope
	Revision string `json:"revision"`
	Seq      uint64 `json:"settings_seq"`
	Settings struct {
		SlotFloorMilliCores      int64 `json:"slot_floor_milli_cores"`
		MemberVMFloorMilliCores  int64 `json:"member_vm_floor_milli_cores"`
		FloorOversell            int64 `json:"floor_oversell"`
		WakeAllowance            int64 `json:"wake_allowance"`
		HostReserveMilliCores    int64 `json:"host_reserve_milli_cores"`
		SlotMemBytes             int64 `json:"slot_mem_bytes"`
		MemberVMMemBytes         int64 `json:"member_vm_mem_bytes"`
		PausedMemAllowance       int64 `json:"paused_mem_allowance"`
		MemFloor                 int64 `json:"mem_floor"`
		MemFloorMinBytes         int64 `json:"mem_floor_min_bytes"`
		HostReserveMemBytes      int64 `json:"host_reserve_mem_bytes"`
		SandboxProtectedBytes    int64 `json:"sandbox_protected_bytes"`
		DiskOperatorReserveBytes int64 `json:"disk_operator_reserve_bytes"`
		DiskPlaceStop            int64 `json:"disk_place_stop"`
	} `json:"settings"`
	Shares []admissionShare `json:"shares"`
}

type admissionShare struct {
	Team     teamkey.Key `json:"team"`
	Part     int64       `json:"part_milli"`
	Revision string      `json:"revision"`
}

func (p *workerParts) bindAdmission(ctx context.Context, joined *fleetlink.Joined, source localAdmission) error {
	scope := admissionScope{1, joined.Operator, joined.CellID, joined.WorkerID}
	if p.Own || p.Basis != nil || p.Share != nil || p.Project != nil || source.Measure == nil || !filepath.IsAbs(source.Socket) ||
		scope.Operator == "" || scope.Cell == "" || scope.Worker == "" {
		return errors.New("host serve: the machine needs one complete source of team allocations")
	}
	// Accounts holds its lock from Basis through the last Share. All teams
	// must be counted from that one answer, even if the allocation changes.
	var shares map[teamkey.Key]fleetsession.Share
	p.Basis = func() (fleetsession.Basis, error) {
		shares = nil
		reply, err := scope.read(ctx, source.Socket)
		if err != nil {
			return fleetsession.Basis{}, fmt.Errorf("host serve: read team allocations: %w", err)
		}
		if pin := source.Pinned; pin != nil && (reply.Revision != pin.Revision || reply.Seq != pin.Seq ||
			reply.Settings != pin.Settings || !slices.Equal(reply.Shares, pin.Shares)) {
			return fleetsession.Basis{}, errors.New("host serve: team allocation changed since startup")
		}
		latest := make(map[teamkey.Key]fleetsession.Share, len(reply.Shares))
		for _, row := range reply.Shares {
			latest[row.Team] = fleetsession.Share{PartMilli: row.Part, Revision: row.Revision}
		}
		machine, err := source.Measure()
		if err != nil {
			return fleetsession.Basis{}, err
		}
		shares = latest
		return fleetsession.Basis{Revision: reply.Revision, SettingsSeq: reply.Seq, Machine: machine, Settings: teamslice.Settings(reply.Settings)}, nil
	}
	p.Share = func(team teamkey.Key) (fleetsession.Share, bool, error) {
		share, ok := shares[team]
		return share, ok, nil
	}
	p.Project = countSessionsOnce
	return nil
}

const allocationLimit = 1 << 20

func (s admissionScope) read(ctx context.Context, path string) (admissionReply, error) {
	var reply admissionReply
	for _, name := range []string{filepath.Dir(path), path} {
		info, err := os.Lstat(name)
		if err != nil {
			return reply, err
		}
		if info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0077 != 0 ||
			(name == path && info.Mode().Type() != os.ModeSocket) || (name != path && !info.IsDir()) {
			return reply, errors.New("allocation socket and directory must be private to this service")
		}
	}
	ctx, cancel := fleetlink.WithCensusTimeout(ctx)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return reply, err
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		return reply, err
	}
	var peer *unix.Ucred
	var credErr error
	if err = raw.Control(func(fd uintptr) { peer, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil {
		return reply, err
	}
	if credErr != nil {
		return reply, credErr
	}
	if peer.Uid != uint32(os.Geteuid()) {
		return reply, errors.New("allocation service runs as another user")
	}
	if err = json.NewEncoder(conn).Encode(s); err != nil {
		return reply, err
	}
	line, err := bufio.NewReader(io.LimitReader(conn, allocationLimit)).ReadBytes('\n')
	if err != nil {
		return reply, fmt.Errorf("read complete allocation: %w", err)
	}
	if err = signed.Decode(line[:len(line)-1], &reply); err != nil {
		return reply, err
	}
	if reply.admissionScope != s || reply.Revision == "" || reply.Seq == 0 || reply.Shares == nil {
		return reply, errors.New("incomplete allocation or wrong machine")
	}
	slices.SortFunc(reply.Shares, func(a, b admissionShare) int { return strings.Compare(string(a.Team), string(b.Team)) })
	for n, row := range reply.Shares {
		if !row.Team.Valid() || row.Team == teamkey.Local || row.Part < 0 || row.Revision != reply.Revision ||
			n > 0 && reply.Shares[n-1].Team == row.Team {
			return reply, errors.New("host serve: invalid team allocation for this revision")
		}
	}
	return reply, ctx.Err()
}
