package fleetsession

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hosttunnel"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// Residents answers a controller's Host calls on a machine of a fleet, for
// the VMs the worker's checks record as that controller's: those of its
// link's team that its link's controller made. It reads nothing of who
// calls from the request.
//
// An egress list is set for the generation the checks record and no
// other, and a list gives the controller's VMs of the recorded generation
// and reads nothing else of the machine. A session of another team, of the team's
// other controller and one nobody has are refused alike. The machine's
// group is not one controller's to freeze, thaw or read.
//
// A controller pauses, resumes and stops its own VM of the
// generation the checks and the machine both record, and is answered a
// repeat of its own call alone. A call with no ID, a save, and a call that
// makes or removes a VM are not taken: Create makes one. Where Parts lets
// statements create, a boot starts the VM a create made, once; no other
// call starts a VM.
type Residents struct {
	hostpb.UnimplementedHostServer
	sessions *Sessions
	teams    *hostvm.Teams

	mu sync.Mutex
	// outlets is how to open a stream on each link's connection, from
	// Linked until that connection's context ends.
	outlets map[*workercheck.Link]outlet

	creating sessionLocks
}

// outlet opens a stream on one link's connection, which ends with ctx.
type outlet struct {
	ctx  context.Context
	open func(extra []byte) (ssh.Channel, error)
}

// Residents is the Host service over teams, which is hostvm.NewTeams with
// s.Team as its identity.
func (s *Sessions) Residents(teams *hostvm.Teams) *Residents {
	return &Residents{sessions: s, teams: teams, outlets: map[*workercheck.Link]outlet{}}
}

var errNoSession = status.Error(codes.NotFound, "no such session")

// refused is the answer to a call the session path does not take from
// ctx's link.
func refused(err error) error {
	return status.Errorf(codes.PermissionDenied, "this link speaks for no team: %v", err)
}

// taken is the calls a controller makes on its own VM: those that change
// a VM that exists, start none and write none down. A save is the
// machine's own to make.
var taken = map[string]bool{"pause": true, "resume": true, "stop": true}

func (r *Residents) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	l, err := r.sessions.link(ctx)
	if err != nil {
		return nil, refused(err)
	}
	reply := &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused}
	// A call with no operation asks for the answer to an earlier one.
	op := req.GetOp()
	first := op == "boot" && r.sessions.statements
	if req.GetOpId() == "" || !taken[op] && op != "" && !first {
		reply.Error = "this machine does not take that call on a VM from a team's controller yet"
		return reply, nil
	}
	record, err := r.sessions.worker.VM(l, req.GetRunId())
	if errors.Is(err, workercheck.ErrNoSuchSession) {
		reply.Error = "no such session"
		return reply, nil
	}
	if err != nil {
		return nil, refused(err)
	}
	if _, err = r.teams.VMKey(ctx, req.GetRunId(), req.GetGeneration()); err != nil || req.GetGeneration() != record.Generation {
		reply.Error = fmt.Sprintf("the session has no VM of generation %d on this machine", req.GetGeneration())
		return reply, nil
	}
	if first {
		return r.boot(ctx, l, record, req, reply)
	}
	id := callID("call", record.Controller, req.GetRunId(), req.GetGeneration(), req.GetOpId())
	answer, err := r.teams.Call(ctx, &hostpb.CallRequest{
		OpId: id, RunId: req.GetRunId(), Generation: req.GetGeneration(), Seq: req.GetSeq(), Op: req.GetOp(),
	})
	if err != nil {
		return nil, status.Error(codes.Unavailable, "this machine cannot take the call")
	}
	return relayed(reply, answer, id), nil
}

// boot starts record's VM for the controller that made it under a create
// statement, as that VM's first start. A boot asked again is answered
// from the machine's record and nothing is checked or started for it.
//
// The machine starts the VM only if it finished the create the checks
// record, and only while, at the boot's turn on the machine, the checks
// still record that create for the link's controller, the end they gave
// the VM has not come, the serve order they hold for the team is the one
// the VM was made under, and the machine may start a VM for the team. The
// machine itself starts no VM that has started before, was not made to
// end when the checks say it does, is held or has no room.
func (r *Residents) boot(ctx context.Context, l *workercheck.Link, record workercheck.VMRecord, req *hostpb.CallRequest, reply *hostpb.CallReply) (*hostpb.CallReply, error) {
	run, generation := req.GetRunId(), req.GetGeneration()
	if record.Kind != kindSession || record.Admission.Under != workercheck.UnderOrder {
		reply.Error = "this machine does not start that VM for a team's controller"
		return reply, nil
	}
	unavailable := status.Error(codes.Unavailable, "this machine cannot take the call")
	defer r.creating.lock(l.Team.String() + "/" + run)()
	id := callID("call", record.Controller, run, generation, req.GetOpId())
	// Asked with no operation, the machine reads its answer to a call and
	// begins nothing.
	asked, err := r.teams.Call(ctx, &hostpb.CallRequest{OpId: id, RunId: run, Generation: generation})
	if err != nil {
		return nil, unavailable
	}
	if asked.GetRepeat() {
		return relayed(reply, asked, id), nil
	}
	created, err := r.teams.Call(ctx, &hostpb.CallRequest{
		OpId: callID("create", record.Controller, run, generation, record.Grant), RunId: run, Generation: generation,
	})
	if err != nil {
		return nil, unavailable
	}
	if !created.GetRepeat() || created.GetStatus() != hostcall.StatusDone {
		reply.Error = "this machine has no VM it finished making for the session"
		return reply, nil
	}
	may := func() error {
		current, vmErr := r.sessions.worker.VM(l, run)
		made := current.Admission
		switch {
		case vmErr != nil || current.Generation != generation || current.Grant != record.Grant || !current.EndsAt.Equal(record.EndsAt):
			return errors.New("the checks no longer record the VM's create")
		case current.EndsAt.IsZero() || !time.Now().Before(current.EndsAt):
			return errors.New("the VM's end has come")
		case !slices.ContainsFunc(r.sessions.worker.DialTargets(), func(t workercheck.DialTarget) bool {
			return t.Team == l.Team && !t.Withdrawn && t.Epoch == l.Epoch && t.Epoch == made.Epoch && t.Seq == made.Seq && t.Ref == made.GrantID
		}):
			return errors.New("the team's serve order is not the one the VM was made under")
		}
		if mayErr := r.sessions.MayStart(l.Team); mayErr != nil {
			return mayErr
		}
		// Reading the order and the machine's readiness may have waited.
		if !time.Now().Before(current.EndsAt) {
			return errors.New("the VM's end has come")
		}
		return nil
	}
	answer, err := r.teams.Call(hostvm.FirstBoot(ctx, generation, record.EndsAt, may), &hostpb.CallRequest{
		OpId: id, RunId: run, Generation: generation, Seq: req.GetSeq(), Op: "boot",
	})
	if err != nil {
		return nil, unavailable
	}
	return relayed(reply, answer, id), nil
}

// relayed is reply with the machine's answer to the call it recorded as
// id, in words that name none of its paths and none of its other VMs.
func relayed(reply, answer *hostpb.CallReply, id string) *hostpb.CallReply {
	reply.Status, reply.Repeat, reply.State = answer.GetStatus(), answer.GetRepeat(), answer.GetState()
	if hostcall.Class(answer.GetRefusedClass()).Valid() && answer.GetStatus() == hostcall.StatusRefused {
		reply.RefusedClass = answer.GetRefusedClass()
	}
	switch {
	case hostcall.NeverReceived(answer):
		reply.Error = strings.ReplaceAll(answer.GetError(), id, reply.GetOpId())
	case answer.GetStatus() == hostcall.StatusRefused:
		reply.Error = "this machine refused the call"
	case answer.GetStatus() == hostcall.StatusFailed:
		reply.Error = "this machine could not carry out the call"
	case answer.GetStatus() == hostcall.StatusInterrupted:
		reply.Error = "this machine stopped during the call, which may have run"
	}
	return reply
}

// callID names a call in the team's record of calls and answers by what
// it is for, who made it and the VM it is on as well as its own ID, so
// that one ID from two controllers, or for two sessions or generations,
// is two calls and neither is answered with the other's answer.
func callID(what, controller, run string, generation int64, id string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %q %d %q", what, controller, run, generation, id))
	return hex.EncodeToString(sum[:])
}

func (r *Residents) Egress(ctx context.Context, req *hostpb.EgressRequest) (*hostpb.EgressReply, error) {
	l, err := r.sessions.link(ctx)
	if err != nil {
		return nil, refused(err)
	}
	record, err := r.sessions.worker.VM(l, req.GetRunId())
	switch {
	case errors.Is(err, workercheck.ErrNoSuchSession):
		return nil, errNoSession
	case err != nil:
		return nil, refused(err)
	case req.GetGeneration() != record.Generation:
		return nil, status.Errorf(codes.FailedPrecondition, "the session is at generation %d here, not %d", record.Generation, req.GetGeneration())
	}
	return r.teams.Egress(ctx, req)
}

func (r *Residents) List(ctx context.Context, _ *hostpb.ListRequest) (*hostpb.ListReply, error) {
	l, err := r.sessions.link(ctx)
	if err != nil {
		return nil, refused(err)
	}
	records, err := r.sessions.worker.List(l)
	if err != nil {
		return nil, refused(err)
	}
	generations := map[string]int64{}
	for _, record := range records {
		generations[record.Session] = record.Generation
	}
	vms, err := r.teams.Sessions(ctx, generations)
	if err != nil {
		// The machine's reason names its own paths, which are no
		// controller's to read.
		return nil, status.Error(codes.Unavailable, "this machine cannot read one of the controller's VMs")
	}
	return &hostpb.ListReply{Vms: vms}, nil
}

func (r *Residents) Group(ctx context.Context, _ *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	if _, err := r.sessions.Team(ctx); err != nil {
		return nil, refused(err)
	}
	return nil, status.Error(codes.Unimplemented, "this machine's VMs are no one controller's to freeze, thaw or read as a group")
}

// Guests is the VMs a controller may open a stream into on l, for the
// hosttunnel.Host of l's connection alone: its own, at the generation both
// the worker's checks and the machine record. vsock is vm.Host.VsockPath.
// A session of another team, of the team's other controller and one
// nobody has are refused alike, and no answer carries a path of the
// machine. A stream that is open ends with the connection, which the
// link's shut closes.
func (r *Residents) Guests(l *workercheck.Link, vsock func(key string) (string, error)) hosttunnel.VMs {
	return guests{residents: r, ctx: WithLink(context.Background(), l), vsock: vsock}
}

type guests struct {
	residents *Residents
	ctx       context.Context
	vsock     func(key string) (string, error)
}

// own is the engine's key of the VM of run at generation, while the link
// of ctx may reach it: the worker's checks record the session as the
// link's team's and controller's at that generation, and so does the
// machine.
func (r *Residents) own(ctx context.Context, run string, generation int64) (string, error) {
	l, err := r.sessions.link(ctx)
	if err != nil {
		return "", fmt.Errorf("this link speaks for no team: %w", err)
	}
	record, err := r.sessions.worker.VM(l, run)
	switch {
	case errors.Is(err, workercheck.ErrNoSuchSession):
		return "", errors.New("no such session")
	case err != nil:
		return "", fmt.Errorf("this link speaks for no team: %w", err)
	case generation != record.Generation:
		return "", fmt.Errorf("the session is at generation %d here, not %d", record.Generation, generation)
	}
	key, err := r.teams.VMKey(ctx, run, generation)
	if err != nil {
		return "", fmt.Errorf("the session has no VM of generation %d on this machine", generation)
	}
	return key, nil
}

var errUnreachable = errors.New("this machine cannot reach the session's VM")

func (g guests) Vsock(run string, generation int64) (string, error) {
	key, err := g.residents.own(g.ctx, run, generation)
	if err != nil {
		return "", err
	}
	path, err := g.vsock(key)
	if err != nil {
		return "", errUnreachable
	}
	return path, nil
}

// DialGuest connects to port in the link's own VM of run at generation.
// The device's path outlasts the VM, so what the link may reach is asked
// again once the device answered: a VM that was replaced, or a link that
// ended, while the stream connected is not reached.
func (g guests) DialGuest(ctx context.Context, run string, generation int64, port uint32) (net.Conn, error) {
	path, err := g.Vsock(run, generation)
	if err != nil {
		return nil, err
	}
	conn, err := guest.DialVsock(ctx, path, port)
	if err != nil {
		return nil, errUnreachable
	}
	if _, err = g.residents.own(g.ctx, run, generation); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// Linked takes the way to open streams on l's connection until ctx ends,
// which it does when the connection is shut. A VM's streams go out on it
// only while the worker's checks hold l open.
func (r *Residents) Linked(ctx context.Context, l *workercheck.Link, open func(extra []byte) (ssh.Channel, error)) {
	r.mu.Lock()
	r.outlets[l] = outlet{ctx: ctx, open: open}
	r.mu.Unlock()
	context.AfterFunc(ctx, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.outlets, l)
	})
}

// Streams is the VMs of team for the hosttunnel.Host that listens for the
// connections team's VMs make to this machine. team is what this machine
// itself made the VM for: no controller names it. A connection of a VM
// goes out on a link of the controller the worker's checks record for its
// session, at the generation they and the machine record, and on no
// other: with none it is closed. Nothing opens a stream into a VM on it.
func (r *Residents) Streams(team teamkey.Key) hosttunnel.VMs {
	return streams{residents: r, team: team}
}

type streams struct {
	residents *Residents
	team      teamkey.Key
}

func (streams) Vsock(string, int64) (string, error) {
	return "", errors.New("no stream opens into a VM here")
}

// OpenStream opens the stream on a link of the VM's own controller. What
// that link may reach is asked before the stream is opened and again once
// it is: a VM that was replaced, or a link that ended, meanwhile gets no
// stream.
func (s streams) OpenStream(run string, generation int64, extra []byte) (ssh.Channel, context.Context, error) {
	r := s.residents
	r.mu.Lock()
	outlets := maps.Clone(r.outlets)
	r.mu.Unlock()
	for l, out := range outlets {
		ctx := WithLink(out.ctx, l)
		if l.Team != s.team || out.ctx.Err() != nil {
			continue
		}
		if _, err := r.own(ctx, run, generation); err != nil {
			continue
		}
		ch, err := out.open(extra)
		if err != nil {
			continue
		}
		if _, err = r.own(ctx, run, generation); err != nil || out.ctx.Err() != nil {
			_ = ch.Close()
			continue
		}
		return ch, out.ctx, nil
	}
	return nil, nil, errors.New("the session's controller has no link to this machine")
}
