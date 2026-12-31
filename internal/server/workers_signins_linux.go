//go:build linux

package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
)

// signInGeneration is the one generation a sign-in's VM is ever made at:
// each attempt has a name of its own.
const signInGeneration = 1

// signInTries is how often one step of a start is asked in all where its
// answer is lost, signInAgain apart. Each asks the very same thing.
const (
	signInTries = 3
	signInAgain = time.Second
)

// signInRoutes is what the VM runtime gave to be told of sign-ins.
type signInRoutes struct {
	reach  func(name string, host domain.HostID, generation int64) runtime.ID
	forget func(name string)
}

// signInWorkers is a workerSessions that also runs sign-ins on workers. A
// server without WorkerSessions.SignIns has the workerSessions alone,
// which is no scheduler.WorkerSignIns.
type signInWorkers struct {
	*workerSessions
	*signIns
}

var _ interface {
	workerLinks
	scheduler.WorkerSignIns
} = signInWorkers{}

func newSignInWorkers(s *workerSessions, team, dir string) signInWorkers {
	return signInWorkers{workerSessions: s, signIns: &signIns{
		records: signInRecords(filepath.Join(dir, "sign-ins")), team: team, class: s.class,
		placer: s.placer, eligible: s.eligible, streams: s.routes, destroy: s.destroyAttempt,
		routes: s.signInRoutes.Load, now: time.Now, wait: signInAgain, starting: map[string]*signInStart{},
	}}
}

// signInPlacer is the part of *workerplacement.Placer a sign-in uses.
type signInPlacer interface {
	Select(ctx context.Context, want workerplacement.Want, spec *hostpb.HostSpec) (workerplacement.Reservation, error)
	Create(ctx context.Context, want workerplacement.Want, spec *hostpb.HostSpec) (*hostpb.CallReply, error)
	FirstBoot(ctx context.Context, session string, generation int64) (*hostpb.CallReply, error)
	Reservation(session string, generation int64) (workerplacement.Reservation, bool, error)
	Superseded(session string, generation int64) (workerplacement.Reservation, bool, error)
}

// signInStreams is the part of workerStreams a sign-in uses. Its removal
// asks End, which stops the home at every call: Released passes for a
// session it holds no route of, and so after a stop that failed.
type signInStreams interface {
	Serve(ctx context.Context, run string, generation int64, spec string, files *home.Config, ports map[uint32]string) error
	End(ctx context.Context, run string) error
}

// signIns runs the sign-ins of a team's members on its workers. Each
// attempt has a name of its own, written down with whose it is before
// anything is asked, and is made like a session's sandbox: held, checked,
// stated and booted by the placer, on a worker shown to run this server's
// build, with its home served from here.
type signIns struct {
	records  signInRecords
	team     string
	class    string
	placer   signInPlacer
	eligible func(ctx context.Context, worker string) error
	streams  signInStreams
	// destroy asks worker to remove the VM of the sign-in called name.
	destroy func(ctx context.Context, worker, name string) error
	// routes is what the VM runtime gave, nil before it did.
	routes func() *signInRoutes
	now    func() time.Time
	wait   time.Duration

	// mu orders the start of an attempt with its removal.
	mu       sync.Mutex
	starting map[string]*signInStart
}

// signInStart is a start under way: cancel ends it, and done closes once
// it asks nothing more.
type signInStart struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// StartSignIn is scheduler.WorkerSignIns. The VM ends at expires, and at
// most the kind's lifetime from now, on its worker's own clock.
func (s *signIns) StartSignIn(ctx context.Context, member domain.MemberID, attempt domain.LoginID, spec runtime.Spec, expires time.Time) (runtime.ID, error) {
	routes := s.routes()
	if routes == nil {
		return "", errors.New("server: the VM runtime reaches no sign-in")
	}
	hs, files, err := vm.SignInSpec(spec)
	if err != nil {
		return "", err
	}
	sum, err := workerplacement.SpecSum(hs)
	if err != nil {
		return "", err
	}
	id := make([]byte, 16)
	if _, err = rand.Read(id); err != nil {
		return "", err
	}
	name, begun := hex.EncodeToString(id), s.now()
	kind, _ := vmkind.Of(vmkind.SignIn)
	end := begun.Add(kind.Lifetime)
	if expires.Before(end) {
		end = expires
	}
	ctx, ended, err := s.begin(ctx, signInRecord{Name: name, Team: s.team, Member: member, Attempt: attempt, Key: spec.CreationKey, Begun: begun, End: end})
	if err != nil {
		return "", err
	}
	defer ended()

	want := workerplacement.Want{Session: name, Generation: signInGeneration, Kind: vmkind.SignIn, Class: s.class, EndBy: end}
	var worker string
	if err = s.again(ctx, func() error {
		r, selectErr := s.placer.Select(ctx, want, hs)
		worker = r.Worker
		return selectErr
	}); err != nil {
		return "", err
	}
	if err = s.eligible(ctx, worker); err != nil {
		return "", err
	}
	if err = s.again(ctx, func() error {
		reply, createErr := s.placer.Create(ctx, want, hs)
		return errors.Join(createErr, answered("create", reply))
	}); err != nil {
		return "", err
	}
	if err = s.streams.Serve(ctx, name, signInGeneration, sum, files, nil); err != nil {
		return "", err
	}
	// Asked again: the create may have taken long.
	if err = s.eligible(ctx, worker); err != nil {
		return "", err
	}
	if err = s.again(ctx, func() error {
		reply, bootErr := s.placer.FirstBoot(ctx, name, signInGeneration)
		return errors.Join(bootErr, answered("first boot", reply))
	}); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	return routes.reach(name, domain.HostID(worker), signInGeneration), nil
}

// answered is nil for a reply that says its call was done, and for none,
// which came with an error of its own.
func answered(call string, reply *hostpb.CallReply) error {
	if reply == nil || reply.GetStatus() == hostcall.StatusDone {
		return nil
	}
	return fmt.Errorf("server: the %s of a sign-in's VM was %s: %s", call, reply.GetStatus(), reply.GetError())
}

// again asks ask until it is answered, at most signInTries times.
func (s *signIns) again(ctx context.Context, ask func() error) error {
	for tries := 1; ; tries++ {
		err := ask()
		if err == nil || tries == signInTries || !errors.Is(err, workerplacement.ErrUnanswered) && status.Code(err) != codes.Unavailable {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(s.wait):
		}
	}
}

// begin writes r down and has a removal of it end the start under the
// returned ctx, until ended is called.
func (s *signIns) begin(ctx context.Context, r signInRecord) (starting context.Context, ended func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.records.put(r); err != nil {
		return nil, nil, err
	}
	starting, cancel := context.WithCancel(ctx)
	start := &signInStart{cancel: cancel, done: make(chan struct{})}
	s.starting[r.Name] = start
	return starting, func() {
		cancel()
		s.mu.Lock()
		delete(s.starting, r.Name)
		s.mu.Unlock()
		close(start.done)
	}, nil
}

// RemoveSignIn is scheduler.WorkerSignIns. What is written down of the
// attempts says which VMs there may be, also after a restart.
func (s *signIns) RemoveSignIn(ctx context.Context, member domain.MemberID, attempt domain.LoginID, creationKey string) error {
	records, err := s.records.all()
	if err != nil {
		return err
	}
	var failed []error
	for _, r := range records {
		if r.Team == s.team && r.Member == member && r.Key == creationKey && (attempt == "" || r.Attempt == attempt) {
			failed = append(failed, s.remove(ctx, r))
		}
	}
	return errors.Join(failed...)
}

// remove ends r's start, if one is under way, and forgets r once no
// worker has or will have a VM of it. Only the worker's own answer says
// so: that one is out of reach, or lists nothing, does not. A sign-in
// whose create never left has no VM, and its worker is not asked.
func (s *signIns) remove(ctx context.Context, r signInRecord) error {
	s.mu.Lock()
	start := s.starting[r.Name]
	s.mu.Unlock()
	if start != nil {
		start.cancel()
		select {
		case <-start.done:
		case <-ctx.Done():
			return fmt.Errorf("server: the start of sign-in %s has not ended: %w", r.Attempt, ctx.Err())
		}
	}
	placed, ok, err := s.placer.Reservation(r.Name, signInGeneration)
	if errors.Is(err, workerplacement.ErrSuperseded) {
		placed, ok, err = s.placer.Superseded(r.Name, signInGeneration)
	}
	if err != nil {
		return fmt.Errorf("server: find the worker of sign-in %s: %w", r.Attempt, err)
	}
	if ok && placed.Create.State != "" {
		if err = s.destroy(ctx, placed.Worker, r.Name); err != nil {
			return fmt.Errorf("server: remove sign-in %s from worker %s: %w", r.Attempt, placed.Worker, err)
		}
	}
	// The home is served until the VM is gone, so its last writes land.
	if err = s.streams.End(ctx, r.Name); err != nil {
		return err
	}
	if routes := s.routes(); routes != nil {
		routes.forget(r.Name)
	}
	return s.records.drop(r.Name)
}

// destroyAttempt asks worker, on the link it has open now, to remove the VM
// of the attempt called name. It is asked anew each time: a worker that
// removed it before, or never made it, answers the same.
func (s *workerSessions) destroyAttempt(ctx context.Context, worker, name string) error {
	conn, _, err := s.reach(ctx, worker)
	if err != nil {
		return err
	}
	id := make([]byte, 16)
	if _, err = rand.Read(id); err != nil {
		return err
	}
	req := &hostpb.CallRequest{OpId: hex.EncodeToString(id), RunId: name, Generation: signInGeneration, Op: "destroy"}
	reply, err := conn.Call(ctx, req)
	if linkwire.IsTeamHeld(err) {
		if err = conn.Thaw(ctx); err == nil {
			reply, err = conn.Call(ctx, req)
		}
	}
	switch {
	case err != nil:
		return err
	case reply.GetOpId() != req.GetOpId():
		return errors.New("its answer is to another call")
	}
	if vmkind.WorkerAttempt(name) == vmkind.Assistant {
		return assistantAnswer("removal", reply, nil)
	}
	return answered("removal", reply)
}

// signInRecord is one attempt as it is written down before anything is
// asked for it: the name of its VM and whose it is. It holds nothing of
// the login or of the VM's environment.
type signInRecord struct {
	Name    string          `json:"name"`
	Team    string          `json:"team"`
	Member  domain.MemberID `json:"member"`
	Attempt domain.LoginID  `json:"attempt"`
	Key     string          `json:"creation_key"`
	Begun   time.Time       `json:"begun"`
	End     time.Time       `json:"end"`
}

// signInRecords is the directory of the attempts that may have a VM, a
// file each.
type signInRecords string

const signInSuffix = ".json"

func (d signInRecords) put(r signInRecord) error {
	data, err := json.Marshal(r)
	if err == nil {
		err = selfupdate.WriteFileAtomic(filepath.Join(string(d), r.Name+signInSuffix), data)
	}
	if err != nil {
		return fmt.Errorf("server: write sign-in %s down: %w", r.Attempt, err)
	}
	return nil
}

func (d signInRecords) drop(name string) error {
	if err := os.Remove(filepath.Join(string(d), name+signInSuffix)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("server: forget a sign-in on a worker: %w", err)
	}
	return nil
}

// all is every attempt written down. One that cannot be read is an error:
// whose VM it may name is not known.
func (d signInRecords) all() ([]signInRecord, error) {
	entries, err := os.ReadDir(string(d))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("server: the sign-ins on workers: %w", err)
	}
	var records []signInRecord
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), signInSuffix)
		if !ok || !vmkind.IsSignIn(name) {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(string(d), entry.Name()))
		if errors.Is(readErr, fs.ErrNotExist) {
			continue
		}
		var r signInRecord
		if readErr == nil {
			readErr = json.Unmarshal(data, &r)
		}
		if readErr == nil && r.Name != name {
			readErr = fmt.Errorf("it names %q", r.Name)
		}
		if readErr != nil {
			return nil, fmt.Errorf("server: the sign-in written down as %s: %w", entry.Name(), readErr)
		}
		records = append(records, r)
	}
	return records, nil
}
