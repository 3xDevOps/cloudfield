package fleetsession

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hosttunnel"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// Residents answers a controller's Host calls on a machine of a fleet, for
// the VMs the worker's checks record as that controller's: those of its
// link's team that its link's controller made. It reads nothing of who
// calls from the request.
//
// An egress list is set for the generation the checks record and no
// other, and a list gives the controller's VMs of the recorded generation
// and reads nothing else of the machine. A session of another team, of the team's
// other controller and one nobody has are refused alike. A controller
// freezes nothing: it thaws its own team's VMs at the machine's fence,
// where the machine has one (Group).
//
// Call handles ordinary Host.Call requests. A controller can pause, resume
// or stop its own VM at the generation the checks and the machine both
// record, boot it again after a stop or ask for an earlier call's answer.
// Call refuses saves and requests without a call ID. For a sign-in VM
// the only operation is destroy, which no session VM accepts. A call on
// a VM the machine cannot read is neither carried out nor refused.
//
// The worker routes marked Host.Call requests to Create and FirstBoot
// under the team's serve order. Release and admission checks use separate
// guest streams.
type Residents struct {
	hostpb.UnimplementedHostServer
	sessions *Sessions
	teams    *hostvm.Teams
	now      func() time.Time

	mu sync.Mutex
	// outlets is how to open a stream on each link's connection, from
	// Linked until that connection's context ends.
	outlets map[*workercheck.Link]outlet
	// creating holds, for each session of a team with a create being
	// carried out, what closes when that create has ended.
	creating map[string]chan struct{}
	// removals is set by BindRemovals.
	removals *workerrelease.Removals
	// frozen is set by BindFrozenRelease.
	frozen *Exports
	// stages is set by BindStages.
	stages *stages
	// unstarted is set by DiscardUnstarted.
	unstarted bool
	// accounts is set by BindAccounts.
	accounts *Accounts
	// claims is set by BindClaims.
	claims func() ([]Staged, error)
}

// outlet opens a stream on one link's connection, which ends with ctx.
type outlet struct {
	ctx  context.Context
	open func(extra []byte) (ssh.Channel, error)
}

// Residents is the Host service over teams, which is hostvm.NewTeams with
// s.Team as its identity.
func (s *Sessions) Residents(teams *hostvm.Teams) *Residents {
	return &Residents{sessions: s, teams: teams, now: time.Now, outlets: map[*workercheck.Link]outlet{}, creating: map[string]chan struct{}{}}
}

var errNoSession = status.Error(codes.NotFound, "no such session")

// errUnread stands for the machine's own reason, which names its paths:
// they are no controller's to read.
var errUnread = status.Error(codes.Unavailable, "this machine cannot read one of the controller's VMs")

// refused is the answer to a call the session path does not take from
// ctx's link.
func refused(err error) error {
	return status.Errorf(codes.PermissionDenied, "this link speaks for no team: %v", err)
}

// taken is the calls a controller makes on its own VM: those that change
// a VM that exists and write none down. A boot starts only a VM that
// started before and is stopped; a save is the machine's own to make.
var taken = map[string]bool{"pause": true, "resume": true, "stop": true, "boot": true}

func (r *Residents) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	l, err := r.sessions.link(ctx)
	if err != nil {
		return nil, refused(err)
	}
	reply := &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused}
	kind, sandbox := vmkind.WorkerSandbox(req.GetRunId())
	if sandbox && !r.teams.WorkerSandboxes() {
		reply.Error = "worker sandboxes are disabled"
		return reply, nil
	}
	if req.GetOp() == "destroy" {
		if kind == vmkind.Terminal {
			return r.removeTerminal(ctx, l, req)
		}
		if vmkind.WorkerAttempt(req.GetRunId()) != "" {
			return r.removeAttempt(ctx, l, req)
		}
	}
	// A call with no operation asks for the answer to an earlier one.
	if op := req.GetOp(); req.GetOpId() == "" || !taken[op] && op != "" {
		reply.Error = "this machine does not take that call on a VM from a team's controller yet"
		return reply, nil
	}
	// A boot waits the turn the session's exports and releases take, so
	// none reads or removes the VM while it starts. Where the machine
	// keeps accounts, every call that wakes a VM or puts it to sleep
	// takes it, so the accounts are told of each in the order it happened.
	if op := req.GetOp(); op == "boot" || op != "" && (sandbox || r.accounted() != nil) {
		leave, turnErr := r.turn(ctx, l.Team.String()+"/"+req.GetRunId())
		if turnErr != nil {
			return nil, status.FromContextError(turnErr).Err()
		}
		defer leave()
	}
	record, err := r.sessions.worker.VM(l, req.GetRunId())
	if errors.Is(err, workercheck.ErrNoSuchSession) {
		reply.Error = "no such session"
		return reply, nil
	}
	if err != nil {
		return nil, refused(err)
	}
	if sandbox && (!r.authorizedSandbox(l, record) || req.GetOp() == "boot") {
		reply.Error = "this sandbox cannot take that call"
		return reply, nil
	}
	if vmkind.WorkerAttempt(record.Session) != "" && req.GetOp() != "" {
		reply.Error = "this VM is started once and removed, and takes no other call"
		return reply, nil
	}
	// A VM this machine cannot read now may be one whose call it took: the
	// controller asks again, where a refusal would be its last answer.
	made, err := r.teams.Made(ctx, req.GetRunId())
	if err != nil {
		return nil, errUnread
	}
	if req.GetGeneration() < 1 || made != req.GetGeneration() || req.GetGeneration() != record.Generation {
		reply.Error = fmt.Sprintf("the session has no VM of generation %d on this machine", req.GetGeneration())
		return reply, nil
	}
	// Asking for an earlier answer is no operation on the VM.
	if req.GetOp() != "" {
		done, heldErr := r.during(l.Team)
		if heldErr != nil {
			return nil, heldErr
		}
		defer done()
	}
	if req.GetOp() == "boot" {
		ctx = hostvm.LaterBoot(ctx, record.Generation, func() error { return r.wakes(l, record) })
	}
	id := callID(record.Controller, req)
	settle := func(Outcome) {}
	if op := req.GetOp(); (op == "boot" || op == "resume") && r.accounted() != nil {
		// A wake this machine answered before asks for no floor again.
		earlier, askErr := r.teams.Call(ctx, &hostpb.CallRequest{OpId: id, RunId: req.GetRunId(), Generation: req.GetGeneration()})
		if askErr != nil {
			return nil, errUntaken
		}
		if !earlier.GetRepeat() {
			var noFloor *errNoFloor
			if settle, err = r.floor(l.Team, req.GetRunId(), req.GetGeneration(), wakepool.Wake, id, 0); errors.As(err, &noFloor) {
				reply.Error, reply.RefusedClass = noFloor.Error(), string(noFloor.class)
				return reply, nil
			} else if err != nil {
				return nil, errUntaken
			}
		}
	}
	answer, err := r.teams.Call(ctx, &hostpb.CallRequest{
		OpId: id, RunId: req.GetRunId(), Generation: req.GetGeneration(), Seq: req.GetSeq(), Op: req.GetOp(),
	})
	settle(outcome(answer.GetStatus(), err))
	if err != nil {
		return nil, errUntaken
	}
	// Not for an answer read again from the record: the session may have
	// woken since, and that wake's floor is not this call's to give up.
	if op := req.GetOp(); (op == "pause" || op == "stop") && answer.GetStatus() == hostcall.StatusDone && !answer.GetRepeat() {
		r.slept(l.Team, req.GetRunId(), req.GetGeneration())
	}
	reply.Status, reply.Repeat, reply.State, reply.RefusedClass = answer.GetStatus(), answer.GetRepeat(), answer.GetState(), answer.GetRefusedClass()
	// The machine's own words name its paths and its other VMs.
	switch {
	case hostcall.NeverReceived(answer):
		reply.Error = strings.ReplaceAll(answer.GetError(), id, req.GetOpId())
	case answer.GetStatus() == hostcall.StatusRefused:
		reply.Error = "this machine refused the call"
	case answer.GetStatus() == hostcall.StatusFailed:
		reply.Error = "this machine could not carry out the call"
	case answer.GetStatus() == hostcall.StatusInterrupted:
		reply.Error = "this machine stopped during the call, which may have run"
	}
	return reply, nil
}

// wakes is nil while the stopped VM the checks wrote down as record may
// start again for l's controller, asked at the moment it would: this
// machine starts a VM for the team, the record is the session's on l
// still, and the VM's end has not come. It asks for no order: a VM that
// exists is woken under a withdrawal too.
func (r *Residents) wakes(l *workercheck.Link, record workercheck.VMRecord) error {
	if err := r.sessions.MayStart(l.Team); err != nil {
		return err
	}
	held, err := r.sessions.worker.VM(l, record.Session)
	if err != nil || held.Grant != record.Grant || held.Generation != record.Generation {
		return errors.New("the session's record is no longer of this VM on its controller's link")
	}
	if !record.EndsAt.IsZero() && !r.now().Before(record.EndsAt) {
		return errors.New("the VM's end has come")
	}
	return nil
}

// callID names a call in the team's record of calls and answers by who
// made it and the VM it is on as well as its own ID, so that one ID from
// two controllers, or for two sessions or generations, is two calls and
// neither is answered with the other's answer.
func callID(controller string, req *hostpb.CallRequest) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %d %q", controller, req.GetRunId(), req.GetGeneration(), req.GetOpId()))
	return hex.EncodeToString(sum[:])
}

// Admitted is the admission this machine stored when it first accepted
// the create of generation of the link's own session, with the time on
// this machine's clock then: the checks' own record, never rewritten, so
// it is answered the same after a restart and on a later link of the same
// controller. It is answered for a generation that stands, was replaced or
// was removed, until the checks settled it. A session of another team, of
// the team's other controller and a generation this machine has no record
// of are refused alike, and so is a generation whose create this machine
// refused before it made a VM. The worker answers this request on the
// admission stream.
func (r *Residents) Admitted(ctx context.Context, run string, generation int64) (workercheck.Admission, error) {
	l, err := r.sessions.link(ctx)
	if err != nil {
		return workercheck.Admission{}, refused(err)
	}
	admission, err := r.sessions.worker.Admitted(l, run, generation)
	switch {
	case errors.Is(err, workercheck.ErrNoSuchSession):
		return workercheck.Admission{}, errNoSession
	case errors.Is(err, workercheck.ErrNoReference):
		return workercheck.Admission{}, status.Error(codes.FailedPrecondition, "this machine stored no admission for that generation")
	case errors.Is(err, workercheck.ErrUnmade):
		return workercheck.Admission{}, status.Error(codes.FailedPrecondition, "this machine refused that generation's create before it made a VM")
	case err != nil:
		return workercheck.Admission{}, refused(err)
	}
	return admission, nil
}

// Made returns the admission only when first boot would accept the
// create. A listed VM can survive a crash before the worker records
// that the create finished.
func (r *Residents) Made(ctx context.Context, run string, generation int64) (workercheck.Admission, error) {
	l, err := r.sessions.link(ctx)
	if err != nil {
		return workercheck.Admission{}, refused(err)
	}
	if _, refusal, err := r.madeUnderOrder(ctx, l, run, generation); err != nil {
		return workercheck.Admission{}, err
	} else if refusal != "" {
		return workercheck.Admission{}, status.Error(codes.FailedPrecondition, refusal)
	}
	return r.Admitted(ctx, run, generation)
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
	reply, err := r.teams.Egress(ctx, req)
	if status.Code(err) == codes.Unavailable {
		return nil, errUnread
	}
	return reply, err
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
		return nil, errUnread
	}
	return &hostpb.ListReply{Vms: vms}, nil
}

// Guests is the VMs a controller may open a stream into on l, for the
// hosttunnel.Host of l's connection alone: its own, at the generation both
// the worker's checks and the machine record. vsock is vm.Host.VsockPath.
// A session of another team, of the team's other controller and one
// nobody has are refused alike, and no answer carries a path of the
// machine. A stream that is open ends with the connection, which the
// link's shut closes.
func (r *Residents) Guests(l *workercheck.Link, vsock func(key string) (string, error)) hosttunnel.VMs {
	return guests{residents: r, link: l, vsock: vsock}
}

type guests struct {
	residents *Residents
	link      *workercheck.Link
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
	case record.Kind == string(vmkind.Terminal) || !r.authorizedSandbox(l, record):
		return "", errors.New("no such sandbox")
	}
	key, err := r.teams.VMKey(ctx, run, generation)
	if err != nil {
		return "", fmt.Errorf("the session has no VM of generation %d on this machine", generation)
	}
	return key, nil
}

var errUnreachable = errors.New("this machine cannot reach the session's VM")

func (g guests) Vsock(run string, generation int64) (string, error) {
	return g.path(context.Background(), run, generation)
}

// own is Residents.own for g's link within ctx's time. The link is g's
// whatever ctx carries.
func (g guests) own(ctx context.Context, run string, generation int64) (string, error) {
	return g.residents.own(WithLink(ctx, g.link), run, generation)
}

// path is Vsock within ctx's time.
func (g guests) path(ctx context.Context, run string, generation int64) (string, error) {
	key, err := g.own(ctx, run, generation)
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
// ended, while the stream connected is not reached. Both are asked within
// ctx's time, and no stream is returned once that ended.
func (g guests) DialGuest(ctx context.Context, run string, generation int64, port uint32) (net.Conn, error) {
	path, err := g.path(ctx, run, generation)
	if err != nil {
		return nil, err
	}
	conn, err := guest.DialVsock(ctx, path, port)
	if err != nil {
		return nil, errUnreachable
	}
	if _, err = g.own(ctx, run, generation); err == nil && ctx.Err() != nil {
		err = errUnreachable
	}
	if err != nil {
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
	if f := r.sessions.fenced(); f != nil && !f.Forwarding(s.team) {
		return nil, nil, errors.New("the team's VMs are held on this machine")
	}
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
