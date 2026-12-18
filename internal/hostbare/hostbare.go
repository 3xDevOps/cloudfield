// Package hostbare is a host's bare VMs: VMs of an image alone, made for
// the primary that joined the host, each with an end the host enforces
// itself. It answers wire/worker/v1 on the host's link. The host creates
// one only for a placement grant signed with the key it pinned at its
// join, and writes the grant down before it acts.
package hostbare

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"syscall"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/vmkind"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
	"github.com/3xDevOps/cloudfield/wire/strict"
	workerv1 "github.com/3xDevOps/cloudfield/wire/worker/v1"
)

// Engine is the VM engine's part in a bare VM.
type Engine interface {
	CreateBare(ctx context.Context, key string, s vm.BareSpec) error
	Start(ctx context.Context, key string) error
	Destroy(ctx context.Context, key string) error
	State(ctx context.Context, key string) (vm.VM, error)
	List(ctx context.Context) ([]vm.VM, error)
}

// Process is one process in a VM, as the VM's helper holds it.
type Process interface {
	ReadAt(ctx context.Context, stderr bool, offset int64, max int) (start int64, data []byte, eof bool, err error)
	Write(ctx context.Context, b []byte) (int, error)
	CloseStdin(ctx context.Context) error
	Signal(ctx context.Context, sig syscall.Signal) error
	Status(ctx context.Context) (guest.State, error)
	Wait(ctx context.Context) (int, error)
}

// Guest is the helper of one VM.
type Guest interface {
	// Spawn starts a process. ErrProcessExists reports an id the VM has
	// used, and *guest.StartError a program that could not be executed.
	Spawn(ctx context.Context, spec guest.ProcessSpec) error
	Process(id string) Process
	Close() error
}

// ErrProcessExists is Spawn's error for a process id the VM has used.
var ErrProcessExists = errors.New("hostbare: the VM has used this process id")

// Pin is what the host pinned when it joined: who it is, whom it serves
// and the key whose grants it takes.
type Pin struct {
	// Worker is the id the primary knows this host by, and Controller the
	// primary's own.
	Worker, Controller string
	Team               string
	PlacementKey       ed25519.PublicKey
}

// Config is what a Service needs.
type Config struct {
	Engine Engine
	// Dial connects to the helper of the VM named key.
	Dial func(key string) (Guest, error)
	Pin  Pin
	// Epoch is the epoch the primary showed on the link a call came on.
	Epoch func(ctx context.Context) int64
	// Room refuses a VM of this much memory when the machine has no room.
	Room func(memoryBytes int64) error
	// Journal is the file the Service keeps its record in.
	Journal string
	Now     func() time.Time
}

// Service answers wire/worker/v1 and ends the VMs it made.
type Service struct {
	workerv1.UnimplementedVMsServer
	workerv1.UnimplementedProcessesServer
	cfg Config

	mu      sync.Mutex
	journal *journal
	guests  map[string]Guest
	// busy holds the ids a create or an end is working on.
	busy map[string]chan struct{}
}

// New reads the journal and settles what a stop of the host interrupted: a
// create that was written down and did not finish is ended, never made
// again and never reported as made.
func New(ctx context.Context, cfg Config) (*Service, error) {
	j, err := readJournal(cfg.Journal)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, journal: j, guests: map[string]Guest{}, busy: map[string]chan struct{}{}}
	for id, e := range j.VMs {
		if e.State != stateJournaled {
			continue
		}
		if err = s.remove(ctx, id); err != nil {
			return nil, fmt.Errorf("hostbare: remove bare VM %s, whose create did not finish: %w", id, err)
		}
	}
	if err = s.Sweep(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// key is the engine's name of the team's VM id.
func (s *Service) key(id string) string {
	bare, _ := vmkind.Of(vmkind.Bare)
	return bare.NamePrefix + s.cfg.Pin.Team + "-" + id
}

// lock waits for the id's turn.
func (s *Service) lock(ctx context.Context, id string) (func(), error) {
	for {
		s.mu.Lock()
		wait := s.busy[id]
		if wait == nil {
			done := make(chan struct{})
			s.busy[id] = done
			s.mu.Unlock()
			return func() {
				s.mu.Lock()
				delete(s.busy, id)
				s.mu.Unlock()
				close(done)
			}, nil
		}
		s.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, status.FromContextError(ctx.Err()).Err()
		}
	}
}

// save writes the journal as it is. Callers hold mu.
func (s *Service) save() error { return s.journal.write(s.cfg.Journal) }

// remove destroys the id's VM and marks its entry ended. The caller holds
// the id's lock, or is New.
func (s *Service) remove(ctx context.Context, id string) error {
	key := s.key(id)
	s.mu.Lock()
	g := s.guests[key]
	delete(s.guests, key)
	s.mu.Unlock()
	if g != nil {
		_ = g.Close()
	}
	if err := s.cfg.Engine.Destroy(ctx, key); err != nil && !errors.Is(err, runtime.ErrNotFound) {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.journal.VMs[id]; e != nil && e.State != stateEnded {
		e.State = stateEnded
		return s.save()
	}
	return nil
}

// Sweep ends every bare VM whose end has passed or whose VM is gone,
// removes a bare VM the journal does not know, and forgets ended entries
// whose grants can no longer pass. It needs no link.
func (s *Service) Sweep(ctx context.Context) error {
	now := s.cfg.Now()
	s.mu.Lock()
	var due []string
	forgot := false
	for id, e := range s.journal.VMs {
		switch {
		case e.State == stateEnded && now.After(e.GrantUntil):
			delete(s.journal.VMs, id)
			forgot = true
		case e.State == stateCreated && !now.Before(e.EndsAt):
			due = append(due, id)
		}
	}
	var err error
	if forgot {
		err = s.save()
	}
	known := map[string]bool{}
	for id, e := range s.journal.VMs {
		if e.State != stateEnded {
			known[s.key(id)] = true
		}
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	vms, err := s.cfg.Engine.List(ctx)
	if err != nil {
		return fmt.Errorf("hostbare: list VMs: %w", err)
	}
	for _, v := range vms {
		if v.Kind == vmkind.Bare && !known[v.Key] {
			slog.Warn("hostbare: removing a bare VM the journal does not know", "vm", v.Key)
			if err = s.cfg.Engine.Destroy(ctx, v.Key); err != nil && !errors.Is(err, runtime.ErrNotFound) {
				return fmt.Errorf("hostbare: remove bare VM %s: %w", v.Key, err)
			}
		}
		// A VM that stopped by itself, or that systemd ended, is over.
		if v.Kind == vmkind.Bare && known[v.Key] && v.Booted && (!v.UnitActive || v.Exited) {
			s.mu.Lock()
			for id := range s.journal.VMs {
				if s.key(id) == v.Key {
					due = append(due, id)
				}
			}
			s.mu.Unlock()
		}
	}
	for _, id := range due {
		unlock, err := s.lock(ctx, id)
		if err != nil {
			return err
		}
		err = s.remove(ctx, id)
		unlock()
		if err != nil {
			return fmt.Errorf("hostbare: remove bare VM %s past its end: %w", id, err)
		}
	}
	return nil
}

// Run sweeps every interval until ctx ends.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
				slog.Error("hostbare: sweep", "error", err)
			}
		}
	}
}

// link refuses a call on a link whose primary showed no epoch, or one
// below the highest this host has seen.
func (s *Service) link(ctx context.Context) (int64, error) {
	epoch := s.cfg.Epoch(ctx)
	s.mu.Lock()
	floor := s.journal.Epoch
	s.mu.Unlock()
	if epoch < 1 || epoch < floor {
		return 0, status.Errorf(codes.FailedPrecondition, "this link's controller showed epoch %d and this machine has seen %d", epoch, floor)
	}
	return epoch, nil
}

func (s *Service) Describe(ctx context.Context, req *workerv1.DescribeRequest) (*workerv1.DescribeReply, error) {
	if err := strict.Check(req); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err := workerv1.Compatible(req.GetVersion(), req.GetMinVersion()); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if _, err := s.link(ctx); err != nil {
		return nil, err
	}
	return &workerv1.DescribeReply{
		Version: workerv1.Version, MinVersion: workerv1.MinVersion, Team: s.cfg.Pin.Team,
		Kinds: []workerv1.Kind{workerv1.Kind_KIND_BARE}, MaxLifetimeSeconds: workerv1.MaxLifetimeSeconds,
	}, nil
}

func digest(req *workerv1.CreateRequest) (string, error) {
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func (s *Service) message(id string, e *entry, now time.Time) *workerv1.VM {
	state := workerv1.VMState_VM_STATE_RUNNING
	if !now.Before(e.EndsAt) {
		state = workerv1.VMState_VM_STATE_ENDED
	}
	return &workerv1.VM{
		VmId: id, Team: s.cfg.Pin.Team, Kind: workerv1.Kind_KIND_BARE, Image: e.Image, State: state,
		EndsAtUnix: e.EndsAt.Unix(), Generation: e.Generation,
	}
}

func (s *Service) Create(ctx context.Context, req *workerv1.CreateRequest) (*workerv1.CreateReply, error) {
	if err := strict.Check(req); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	id, spec := req.GetVmId(), req.GetSpec()
	if err := workerv1.CheckID(id); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err := workerv1.CheckSpec(spec); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if spec.GetKind() != workerv1.Kind_KIND_BARE {
		return nil, status.Errorf(codes.InvalidArgument, "this worker serves no VM of kind %s", spec.GetKind())
	}
	epoch, err := s.link(ctx)
	if err != nil {
		return nil, err
	}
	grant, err := placementv1.Open(req.GetGrant(), s.cfg.Pin.PlacementKey)
	if err != nil {
		return nil, status.Error(codes.PermissionDenied, err.Error())
	}
	sum, err := digest(req)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	unlock, err := s.lock(ctx, id)
	if err != nil {
		return nil, err
	}
	defer unlock()

	now := s.cfg.Now()
	ends := now.Add(time.Duration(spec.GetLifetimeSeconds()) * time.Second).Truncate(time.Second)
	s.mu.Lock()
	old := s.journal.VMs[id]
	var held entry
	if old != nil {
		held = *old
	}
	floor := s.journal.Epoch
	s.mu.Unlock()
	if old != nil && held.GrantID == grant.GrantID {
		if held.Request != sum || held.State != stateCreated {
			return nil, status.Error(codes.PermissionDenied, "placement grant: it was used before, for another request or for a VM that has ended")
		}
		return &workerv1.CreateReply{Vm: s.message(id, &held, now), Repeat: true}, nil
	}
	if grant.Epoch != epoch {
		return nil, status.Errorf(codes.PermissionDenied, "placement grant: it is of epoch %d and this link's controller showed %d", grant.Epoch, epoch)
	}
	err = grant.Check(placementv1.Create{
		Worker: s.cfg.Pin.Worker, Team: s.cfg.Pin.Team, Controller: s.cfg.Pin.Controller, MinEpoch: floor,
		Session: id, Kind: placementv1.KindBare, MinGeneration: held.Generation + 1,
		Shape:  placementv1.Shape{CPUMillis: int64(spec.GetCpuMillis()), MemoryBytes: spec.GetMemoryBytes()},
		EndsAt: ends,
	}, now)
	if err != nil {
		return nil, status.Error(codes.PermissionDenied, err.Error())
	}
	if old != nil && held.State != stateEnded {
		return nil, status.Errorf(codes.AlreadyExists, "VM %s exists", id)
	}
	if s.cfg.Room != nil {
		if err = s.cfg.Room(spec.GetMemoryBytes()); err != nil {
			return nil, status.Error(codes.ResourceExhausted, err.Error())
		}
	}

	// From here the grant is spent, whatever becomes of the VM.
	e := &entry{
		Generation: grant.Generation, GrantID: grant.GrantID, Request: sum, Controller: grant.Controller, Image: spec.GetImage(),
		EndsAt: ends, GrantUntil: grant.CreateBy.Add(2 * signed.ClockTolerance), State: stateJournaled,
	}
	s.mu.Lock()
	s.journal.Epoch = max(s.journal.Epoch, grant.Epoch)
	s.journal.VMs[id] = e
	err = s.save()
	s.mu.Unlock()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	key := s.key(id)
	err = s.cfg.Engine.CreateBare(ctx, key, vm.BareSpec{Image: spec.GetImage(), CPUMillis: int64(spec.GetCpuMillis()), MemoryBytes: spec.GetMemoryBytes(), EndsAt: ends})
	if err == nil {
		err = s.cfg.Engine.Start(ctx, key)
	}
	if err != nil {
		// The caller may be gone; the VM must go all the same.
		if removeErr := s.remove(context.WithoutCancel(ctx), id); removeErr != nil {
			slog.Error("hostbare: remove a bare VM whose create failed", "vm", key, "error", removeErr)
		}
		return nil, status.Errorf(codes.Unavailable, "create VM %s: %v", id, err)
	}
	s.mu.Lock()
	e.State = stateCreated
	err = s.save()
	created := *e
	s.mu.Unlock()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &workerv1.CreateReply{Vm: s.message(id, &created, now)}, nil
}

func (s *Service) End(ctx context.Context, req *workerv1.EndRequest) (*workerv1.EndReply, error) {
	if err := strict.Check(req); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	id := req.GetVmId()
	if err := workerv1.CheckID(id); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if req.GetGeneration() < 1 {
		return nil, status.Errorf(codes.InvalidArgument, "generation is %d: an end names the generation it ends, at least 1", req.GetGeneration())
	}
	if _, err := s.link(ctx); err != nil {
		return nil, err
	}
	unlock, err := s.lock(ctx, id)
	if err != nil {
		return nil, err
	}
	defer unlock()
	// Read under the id's lock, which a create holds too: the VM that is
	// removed below is the one whose generation was compared here.
	s.mu.Lock()
	e := s.journal.VMs[id]
	existed := e != nil && e.State != stateEnded && e.Controller == s.cfg.Pin.Controller && e.Generation == req.GetGeneration()
	s.mu.Unlock()
	if !existed {
		return &workerv1.EndReply{}, nil
	}
	if err = s.remove(context.WithoutCancel(ctx), id); err != nil {
		return nil, status.Errorf(codes.Unavailable, "end VM %s: %v", id, err)
	}
	return &workerv1.EndReply{Existed: true}, nil
}

func (s *Service) List(ctx context.Context, req *workerv1.ListRequest) (*workerv1.ListReply, error) {
	if err := strict.Check(req); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if _, err := s.link(ctx); err != nil {
		return nil, err
	}
	now := s.cfg.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	reply := &workerv1.ListReply{}
	for id, e := range s.journal.VMs {
		if e.State != stateEnded && e.Controller == s.cfg.Pin.Controller {
			reply.Vms = append(reply.Vms, s.message(id, e, now))
		}
	}
	return reply, nil
}
