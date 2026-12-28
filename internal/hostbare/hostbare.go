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
	"math"
	"strings"
	"sync"
	"syscall"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
	"github.com/cloudfield-ai/cloudfield/wire/strict"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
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
	// Room, when not nil, refuses a VM of this much memory when the
	// machine has no room, and otherwise holds its room until release.
	Room func(memoryBytes int64) (release func(), err error)
	// Guard, when not nil, marks a create as an operation the machine's
	// freeze waits for, until end is called, and refuses one while the
	// primary has not let the machine's VMs run. The create goes on with
	// the context it returns.
	Guard func(ctx context.Context) (guarded context.Context, end func(), err error)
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
	// busy holds the ids a create, an end or a sweep is working on.
	busy map[string]chan struct{}
}

// New reads the journal and settles what a stop of the host interrupted: a
// create that was written down and did not finish is ended, never made
// again and never reported as made, and so is a VM that is gone.
func New(ctx context.Context, cfg Config) (*Service, error) {
	j, err := readJournal(cfg.Journal)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, journal: j, guests: map[string]Guest{}, busy: map[string]chan struct{}{}}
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

// tryLock takes the id's turn, or returns what closes when the one that
// has it is done.
func (s *Service) tryLock(id string) (unlock func(), busy <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if wait := s.busy[id]; wait != nil {
		return nil, wait
	}
	done := make(chan struct{})
	s.busy[id] = done
	return func() {
		s.mu.Lock()
		delete(s.busy, id)
		s.mu.Unlock()
		close(done)
	}, nil
}

// lock waits for the id's turn.
func (s *Service) lock(ctx context.Context, id string) (func(), error) {
	for {
		unlock, wait := s.tryLock(id)
		if wait == nil {
			return unlock, nil
		}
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
// the id's lock. The entry is ending while the VM goes, so that no call
// reaches for a helper the next VM of the same name could answer.
func (s *Service) remove(ctx context.Context, id string) error {
	key := s.key(id)
	s.mu.Lock()
	if e := s.journal.VMs[id]; e != nil && e.State != stateEnded {
		e.State = stateEnding
	}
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

// Sweep ends every bare VM whose end has passed, whose VM is gone or whose
// create or end did not finish, removes a bare VM the journal does not
// know, and forgets ended entries whose grants can no longer pass. It
// needs no link.
func (s *Service) Sweep(ctx context.Context) error {
	now := s.cfg.Now()
	s.mu.Lock()
	forgot := false
	for id, e := range s.journal.VMs {
		if e.State == stateEnded && now.After(e.GrantUntil) {
			delete(s.journal.VMs, id)
			forgot = true
		}
	}
	var err error
	if forgot {
		err = s.save()
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	vms, err := s.cfg.Engine.List(ctx)
	if err != nil {
		return fmt.Errorf("hostbare: list VMs: %w", err)
	}
	ids := map[string]bool{}
	for _, v := range vms {
		id, ours := strings.CutPrefix(v.Key, s.key(""))
		// What a destroy that stopped half way left has no kind, and is
		// known by its name.
		if v.Kind != vmkind.Bare && (!v.Partial || !ours) {
			continue
		}
		if ours {
			ids[id] = true
			continue
		}
		slog.Warn("hostbare: removing a bare VM that is not this team's", "vm", v.Key)
		if err = s.cfg.Engine.Destroy(ctx, v.Key); err != nil && !errors.Is(err, runtime.ErrNotFound) {
			return fmt.Errorf("hostbare: remove bare VM %s: %w", v.Key, err)
		}
	}
	s.mu.Lock()
	for id, e := range s.journal.VMs {
		if e.State != stateEnded {
			ids[id] = true
		}
	}
	s.mu.Unlock()
	for id := range ids {
		if err = s.settle(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// settle ends the id's VM if it is over and removes a VM the journal does
// not hold. What it decides on is read under the id's lock: the list a
// sweep began with may be of a VM that was since ended and made again. An
// id a create or an end is working on is left to the next sweep.
func (s *Service) settle(ctx context.Context, id string) error {
	unlock, busy := s.tryLock(id)
	if busy != nil {
		return nil
	}
	defer unlock()
	key := s.key(id)
	v, err := s.cfg.Engine.State(ctx, key)
	gone := errors.Is(err, runtime.ErrNotFound)
	if err != nil && !gone {
		return fmt.Errorf("hostbare: look at bare VM %s: %w", key, err)
	}
	s.mu.Lock()
	e := s.journal.VMs[id]
	held := e != nil && e.State != stateEnded
	// A VM that stopped by itself, that systemd ended, or of which a
	// destroy left only a part, is over.
	over := held && (e.State != stateCreated || !s.cfg.Now().Before(e.EndsAt) || gone || v.Partial || v.Booted && (!v.UnitActive || v.Exited))
	s.mu.Unlock()
	switch {
	case over:
		if err = s.remove(ctx, id); err != nil {
			return fmt.Errorf("hostbare: remove bare VM %s, which is over: %w", key, err)
		}
	case !held && !gone:
		slog.Warn("hostbare: removing a bare VM the journal does not know", "vm", key)
		if err = s.cfg.Engine.Destroy(ctx, key); err != nil && !errors.Is(err, runtime.ErrNotFound) {
			return fmt.Errorf("hostbare: remove bare VM %s: %w", key, err)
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
	if e.State == stateEnding || !now.Before(e.EndsAt) {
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
	lifetime := time.Duration(spec.GetLifetimeSeconds()) * time.Second
	s.mu.Lock()
	old := s.journal.VMs[id]
	var held entry
	if old != nil {
		held = *old
	}
	floor, generation := s.journal.Epoch, s.journal.Generations[id]
	s.mu.Unlock()
	if old != nil && held.GrantID == grant.GrantID {
		if held.Request != sum || held.State != stateCreated {
			return nil, status.Error(codes.PermissionDenied, "placement grant: it was used before, for another request or for a VM that has ended")
		}
		return &workerv1.CreateReply{Vm: s.message(id, &held, now), Repeat: true}, nil
	}
	if generation == math.MaxInt64 {
		return nil, status.Errorf(codes.PermissionDenied, "placement grant: VM %s has had the highest generation there is, and takes no other", id)
	}
	if grant.Epoch != epoch {
		return nil, status.Errorf(codes.PermissionDenied, "placement grant: it is of epoch %d and this link's controller showed %d", grant.Epoch, epoch)
	}
	err = grant.Check(placementv1.Create{
		Worker: s.cfg.Pin.Worker, Team: s.cfg.Pin.Team, Controller: s.cfg.Pin.Controller, MinEpoch: floor,
		Session: id, Kind: placementv1.KindBare, MinGeneration: generation + 1,
		Shape:  placementv1.Shape{CPUMillis: int64(spec.GetCpuMillis()), MemoryBytes: spec.GetMemoryBytes()},
		EndsAt: now.Add(lifetime),
	}, now)
	if err != nil {
		return nil, status.Error(codes.PermissionDenied, err.Error())
	}
	if old != nil && held.State != stateEnded {
		return nil, status.Errorf(codes.AlreadyExists, "VM %s exists", id)
	}
	if s.cfg.Guard != nil {
		guarded, end, guardErr := s.cfg.Guard(ctx)
		if guardErr != nil {
			return nil, status.Errorf(codes.FailedPrecondition, "create VM %s: %v", id, guardErr)
		}
		defer end()
		ctx = guarded
	}
	if s.cfg.Room != nil {
		release, roomErr := s.cfg.Room(spec.GetMemoryBytes())
		if roomErr != nil {
			return nil, status.Error(codes.ResourceExhausted, roomErr.Error())
		}
		defer release()
	}

	// From here the grant is spent, whatever becomes of the VM. The
	// lifetime runs from the boot, however long the image takes, and never
	// past the grant's end.
	e := &entry{
		Generation: grant.Generation, GrantID: grant.GrantID, Request: sum, Controller: grant.Controller, Image: spec.GetImage(),
		EndsAt: grant.EndBy.Time, GrantUntil: grant.CreateBy.Add(2 * signed.ClockTolerance), State: stateJournaled,
	}
	s.mu.Lock()
	s.journal.Epoch = max(s.journal.Epoch, grant.Epoch)
	s.journal.Generations[id] = grant.Generation
	s.journal.VMs[id] = e
	err = s.save()
	s.mu.Unlock()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	key := s.key(id)
	err = s.cfg.Engine.CreateBare(ctx, key, vm.BareSpec{
		Image: spec.GetImage(), CPUMillis: int64(spec.GetCpuMillis()), MemoryBytes: spec.GetMemoryBytes(), EndsAt: e.EndsAt, Lifetime: lifetime,
	})
	if err == nil {
		err = s.cfg.Engine.Start(ctx, key)
	}
	var booted vm.VM
	if err == nil {
		booted, err = s.cfg.Engine.State(ctx, key)
	}
	// Making and booting the VM took time: it is answered for as of now.
	now = s.cfg.Now()
	if err == nil && !now.Before(booted.EndsAt) {
		err = fmt.Errorf("it ended at %s, before it was up", booted.EndsAt.UTC().Format(time.RFC3339))
	}
	if err != nil {
		// The caller may be gone; the VM must go all the same.
		if removeErr := s.remove(context.WithoutCancel(ctx), id); removeErr != nil {
			slog.Error("hostbare: remove a bare VM whose create failed", "vm", key, "error", removeErr)
		}
		return nil, status.Errorf(codes.Unavailable, "create VM %s: %v", id, err)
	}
	s.mu.Lock()
	e.State, e.EndsAt = stateCreated, booted.EndsAt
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
		// A VM whose create has not finished is not yet one.
		if (e.State == stateCreated || e.State == stateEnding) && e.Controller == s.cfg.Pin.Controller {
			reply.Vms = append(reply.Vms, s.message(id, e, now))
		}
	}
	return reply, nil
}
