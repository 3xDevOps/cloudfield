package server

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/localfleet"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/version"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

const (
	// joinedLifetime is the end every VM on a joined machine is made with.
	// The formats need one, and a team's own machine is to end none.
	joinedLifetime = 10 * 365 * 24 * time.Hour
	// joinedAdmitWait is how long a machine that dials as this server
	// starts waits for it, which is less than a refusal costs the machine.
	joinedAdmitWait = 5 * time.Second
)

// joinedMissing names the settings without which no session runs on a
// joined machine: its disks come from the VM runtime, and what it saves is
// kept by the two others.
func joinedMissing(cfg Config) []string {
	var missing []string
	if cfg.SessionRuntime != SessionRuntimeVM {
		missing = append(missing, "session-runtime")
	}
	if !cfg.DurableCommits {
		missing = append(missing, "durable-commits")
	}
	if !cfg.CarryGitWork {
		missing = append(missing, "carry-git-work")
	}
	return missing
}

// joinedFailed logs why sessions on joined machines did not start and is
// what a machine that joins is told. A server with no machine starts all
// the same: it is not held back by what only machines need.
func joinedFailed(err error) string {
	slog.Error("server: sessions on joined machines are off", "error", err)
	return "The main machine cannot run sessions on joined machines; its log says why."
}

// openJoined opens the server's own fleet service for the machines joined
// to it, and the worker sessions that run on them. What it asks of the
// server is read only once a machine calls or a session is launched, which
// is after New built it.
func (s *Server) openJoined(cfg Config) (*WorkerSessions, error) {
	path := HostKeyPath(cfg.DataDir)
	if !cfg.OperatorFirstOwner || !cfg.OperatorMembership {
		if _, err := sshd.LoadOrCreateHostKey(path); err != nil {
			return nil, err
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	parsed, err := ssh.ParseRawPrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("read the host key: %w", err)
	}
	key, ok := parsed.(*ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("the server's host key is no Ed25519 key")
	}
	build, err := fleetlink.BinarySHA256()
	if err != nil {
		return nil, fmt.Errorf("read this server's own binary: %w", err)
	}
	release := ""
	if selfupdate.ValidTag(version.Version) {
		release = version.Version
	}
	browser := cfg.BrowserImage
	if browser == DefaultBrowserImage {
		browser = ""
	}
	issuer, err := localfleet.Open(localfleet.Config{
		Dir: filepath.Join(cfg.DataDir, "workers", "issuer"), HostKey: *key, Build: build, Release: release, BrowserImage: browser, SessionImage: cfg.StandardImage,
		Machines: localfleet.Machines{
			List: s.joinedMachines,
			Remove: func(ctx context.Context, machine string) error {
				if removeErr := s.db.RemoveHost(ctx, domain.HostID(machine), "", time.Now()); !errors.Is(removeErr, store.ErrNotFound) {
					return removeErr
				}
				return nil
			},
			Placed: func(ctx context.Context, session string) (string, error) {
				return s.db.PlacedMachine(ctx, domain.RunID(session))
			},
			Measured: s.joinedMeasure,
			Linked:   func(machine string) error { return s.workers.linked(machine) },
			Here: func(ctx context.Context) (localfleet.Load, error) {
				l, hereErr := s.sched.Here(ctx)
				return localfleet.Load(l), hereErr
			},
		},
		Now: time.Now,
	})
	if err != nil {
		return nil, err
	}
	issuer.OnRenewed(func(machine, certificate string) {
		// A machine with no link open brings the certificate itself.
		if renewErr := s.workers.renew(machine, certificate); renewErr != nil {
			slog.Debug("server: a renewed machine certificate was put on no link", "machine", machine, "error", renewErr)
		}
	})
	s.issuer = issuer
	sessions := joinedSessions(issuer, build, cfg.Operator)
	sessions.Environment = s.environmentDigest
	return sessions, nil
}

// joinedSessions is the worker sessions of a server that is the fleet
// service of its own machines.
func joinedSessions(issuer *localfleet.Issuer, build string, policy *operator.Policy) *WorkerSessions {
	scope := issuer.Scope()
	return &WorkerSessions{
		Joined: true, Fleet: issuer,
		Anchor: issuer.Anchor(), Operator: scope.Operator, Cell: scope.Cell, Team: scope.Team, Epoch: int64(scope.Epoch),
		Reader: fleetlink.Endpoint{Pin: localfleet.Reader}, Source: issuer.Source,
		Selector: issuer, Holder: issuer, AdmitWait: joinedAdmitWait, MachineCertificate: issuer.Certificate,
		// The team's ceilings are applied to every session at its launch;
		// a pause must hold here too, for one that was launched before.
		Limits: func(context.Context, workerplacement.Scope, workerplacement.Request) error {
			return policy.CheckStart()
		},
		Mark: workerrelease.LocalDisk, StateDir: hostproto.StateDir, StateTarget: hostproto.StateTarget,
		Class: localfleet.Class, Lifetime: joinedLifetime,
		Build: &WorkerBuild{
			Artifact: build, Fleet: func(context.Context) (string, error) { return build, nil }, Current: issuer.Assigned,
			Worker: func(_ context.Context, worker string) (WorkerEvidence, error) {
				r, err := issuer.Report(worker)
				if err != nil {
					return WorkerEvidence{}, err
				}
				// A machine that runs this very binary has its state mapping.
				return WorkerEvidence{Build: r.BuildSHA256, StateDir: hostproto.StateDir, StateTarget: hostproto.StateTarget}, nil
			},
		},
	}
}

func (s *Server) joinedMachines(ctx context.Context) ([]localfleet.Machine, error) {
	hosts, err := s.db.ListHosts(ctx)
	if err != nil {
		return nil, err
	}
	machines := make([]localfleet.Machine, 0, len(hosts))
	for _, h := range hosts {
		m := localfleet.Machine{ID: string(h.ID), Name: h.Name, Mode: string(h.Mode), SessionCap: h.SessionCap, Gone: h.RemovedAt}
		if m.Gone == nil {
			m.Gone = h.LostAt
		}
		machines = append(machines, m)
	}
	return machines, nil
}

func (s *Server) joinedMeasure(machine string) (localfleet.Measure, bool) {
	if s.ssh == nil {
		return localfleet.Measure{}, false
	}
	r := s.ssh.HostState(domain.HostID(machine)).Report
	if r == nil {
		return localfleet.Measure{}, false
	}
	return localfleet.Measure{
		MemoryAvailable: r.MemAvailableBytes, MemoryFloor: r.MemFloorBytes, DiskFree: r.DiskFreeBytes, DiskFloor: r.DiskFloorBytes,
	}, true
}

// serveFleet is sshd.Config.HostFleet.
func (s *Server) serveFleet(ctx context.Context, host domain.HostID, key ed25519.PublicKey, conn net.Conn) {
	s.issuer.ServeConn(ctx, localfleet.Caller{Machine: string(host), Key: slices.Clone(key)}, conn)
}

// joinedPicker is the scheduler's Machines.
type joinedPicker struct{ issuer *localfleet.Issuer }

func (p joinedPicker) Pick(ctx context.Context, need scheduler.MachineNeed) (string, error) {
	return p.issuer.Pick(ctx, localfleet.Need(need))
}

func (p joinedPicker) Unpick(session string) { p.issuer.Unpick(session) }
