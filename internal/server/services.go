package server

import (
	"context"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/evidence"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/memory"
	"github.com/cloudfield-ai/cloudfield/internal/overlap"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Service is a long-lived background component owned by the server. Start
// returns once setup is done - its context bounds setup, not the
// service's lifetime. Close is idempotent and safe before Start ran.
type Service interface {
	Start(ctx context.Context) error
	Close() error
}

// Deps is what a service builder wires itself from. SSH points at the
// sshd config still under assembly, so a builder attaches its
// handler-facing seam to SSH.Services before sshd.New consumes it.
type Deps struct {
	Config  Config
	DataDir string
	Store   store.Store
	// Spares is Store reading spare sessions too, which no member can
	// see: for a session's lookups of itself, and for the operator's
	// pages, which account for every sandbox and file.
	Spares store.Store
	Bus    events.Bus
	Events events.EventLog
	Radar  *overlap.Index
	Runs   *scheduler.Scheduler
	// Ledger is the data filesystem's ledger.
	Ledger  *disk.Ledger
	Runtime runtime.Runtime
	Git     *gitengine.Engine
	PTY     *ptyhost.Host
	SSH     *sshd.Config
	// SSHServer is the server sshd.New builds from SSH, for a service to
	// call once started.
	SSHServer func() *sshd.Server

	// Control is the one process-wide controller lease table. It is shared
	// by SSH and local attaches and by the room service.
	Control *control.Service
	// Evidence is the one durable evidence service shared by lifecycle hooks,
	// room handoffs, and SSH/local evidence reads.
	Evidence   *evidence.Service
	Workspaces *workspaceDeletion
	Assistant  *assistant.Service
	// Memory is team memory, built before the scheduler.
	Memory *memory.Service
	// MemberEvents records members' events; one recorder for every service.
	MemberEvents *memberevent.Recorder
}

type serviceBuilder struct {
	name  string
	build func(Deps) (Service, error)
}

var serviceBuilders []serviceBuilder

// registerService adds a background service builder, mirroring the way
// sshd registers control methods: a feature wires itself from an init in
// its own file instead of editing New, Run, and Close. A builder that
// only attaches a seam to Deps.SSH.Services returns a nil Service.
func registerService(name string, build func(Deps) (Service, error)) {
	if name == "" || build == nil {
		panic("server: registerService requires a name and builder")
	}
	for _, b := range serviceBuilders {
		if b.name == name {
			panic("server: duplicate service: " + name)
		}
	}
	serviceBuilders = append(serviceBuilders, serviceBuilder{name: name, build: build})
}

// namedService pairs a built service with the name it registered under,
// so start and shutdown errors say which one failed.
type namedService struct {
	name string
	svc  Service
}

func (s *Server) buildServices(d Deps) error {
	d.Radar = overlap.NewIndex(d.Bus, d.Store, d.Events)
	for _, b := range serviceBuilders {
		svc, err := b.build(d)
		if err != nil {
			return fmt.Errorf("server: build service %s: %w", b.name, err)
		}
		if svc != nil {
			s.services = append(s.services, namedService{name: b.name, svc: svc})
		}
	}
	return nil
}

func (s *Server) startServices(ctx context.Context) error {
	for _, n := range s.services {
		if err := n.svc.Start(ctx); err != nil {
			return fmt.Errorf("server: start service %s: %w", n.name, err)
		}
	}
	return nil
}

// memberEvents is d.MemberEvents, or else a recorder on d.Store when it
// keeps member events; nil when it does not.
func (d Deps) memberEvents() *memberevent.Recorder {
	if d.MemberEvents != nil {
		return d.MemberEvents
	}
	if es, ok := d.Store.(memberevent.Store); ok {
		return memberevent.New(es)
	}
	return nil
}
