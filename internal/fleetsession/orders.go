package fleetsession

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// orderRefusals are the checks' answers to a create they do not admit. Each
// is about the controller's own documents and team, so it is answered in
// the checks' words. Any other failure is this machine's own.
var orderRefusals = []error{
	workercheck.ErrNoStatements, workercheck.ErrDocument, workercheck.ErrStaleEpoch, workercheck.ErrStale,
	workercheck.ErrNoReference, workercheck.ErrGrant, workercheck.ErrGrantUsed, workercheck.ErrWithdrawn,
	workercheck.ErrOverLimits, workercheck.ErrHeld, workercheck.ErrReader, workercheck.ErrLimitsPending,
	workercheck.ErrDisplaced,
}

// Create makes a VM under the team's serve order without starting it.
// The worker passes the Host.Call request and the controller's signed
// create statement from the request metadata. A machine whose checks
// take no statements refuses every create.
//
// Nothing in req says who asks. The team and the controller are the
// link's, the statement is opened with the key of the link's certificate,
// and it names the session and the generation of req. The checks admit
// the create with the kind its name is of, the statement's class, the
// CPU and memory ceilings of req's own spec and the statement's end, so
// the VM that is made is the one they checked, and it ends then.
//
// The creates of one session of a team are carried out one at a time. A
// session that has a VM here, whole, half made or of another controller of
// its team, gets no other until that one is removed: the checks' record
// of it is not replaced, and it stays its controller's to call.
//
// The checks write the create down before anything is made. From then the
// generation is used, whatever becomes of the VM: a create that was
// refused, failed or cut short is not made again. Every later create
// under the same statement carries nothing out. With the same VM,
// whatever its call ID, it is answered what the first was, while the
// checks still take the statement. With another VM, or where this machine
// took no create under the statement, it is refused. This machine admits
// the start itself, as the call before req's: req's sequence is 2 or
// more. Just before the VM is made it asks again whether the create still
// stands, as stands does, and then whether the statement's time to start
// has passed.
func (r *Residents) Create(ctx context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	l, err := r.sessions.link(ctx)
	if err != nil {
		return nil, refused(err)
	}
	reply := &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused}
	run, generation, spec := req.GetRunId(), req.GetGeneration(), req.GetSpec()
	if req.GetOpId() == "" || req.GetOp() != "create" || req.GetSeq() < 2 {
		reply.Error = "a create under a serve order names its call, and is numbered after the admit this machine makes for it"
		return reply, nil
	}
	if err = r.teams.Takes(run, generation, spec); err != nil {
		reply.Error = err.Error()
		return reply, nil
	}
	shape := workercheck.Shape{CPUMillis: int64(math.Ceil(spec.GetCpuLimit() * 1000)), MemoryBytes: spec.GetMemoryLimitBytes()}
	if shape.CPUMillis < 1 || shape.MemoryBytes < 1 {
		reply.Error = "a VM made under a serve order has a CPU and a memory ceiling"
		return reply, nil
	}
	key, _ := base64.RawURLEncoding.DecodeString(l.Controller)
	s, err := placementv1.OpenStatement(statement, key)
	switch {
	case err != nil:
		reply.Error = fmt.Sprintf("%v: %v", workercheck.ErrDocument, err)
		return reply, nil
	case s.Session != run || s.Generation != generation:
		reply.Error = fmt.Sprintf("the create statement is for session %q generation %d, not this call's", s.Session, s.Generation)
		return reply, nil
	}
	kind, sandbox := vmkind.WorkerSandbox(run)
	switch {
	case sandbox:
		if s.Kind != string(kind) || kind == vmkind.Assistant && generation != 1 || !s.EndBy.After(s.CreateBy.Time) {
			reply.Error = "the sandbox create statement does not cover this VM"
			return reply, nil
		}
	case vmkind.IsSignIn(run):
		kind = vmkind.SignIn
		if row, _ := vmkind.Of(kind); s.EndBy.After(s.IssuedAt.Add(row.Lifetime)) {
			reply.Error = fmt.Sprintf("a sign-in's VM ends at most %s after its create was stated", row.Lifetime)
			return reply, nil
		}
	default:
		kind = vmkind.Session
	}
	admit, err := admitOf(spec)
	if err != nil {
		reply.Error = "the VM's spec cannot be read"
		return reply, nil
	}
	leave, err := r.turn(ctx, l.Team.String()+"/"+run)
	if err != nil {
		return nil, status.FromContextError(err).Err()
	}
	defer leave()
	done, err := r.during(l.Team)
	if err != nil {
		return nil, err
	}
	defer done()

	// A create the checks already hold is answered from the record, also
	// while this machine takes no new VM, and asks for no floor.
	settle := func(Outcome) {}
	record, err := r.sessions.worker.VM(l, run)
	switch {
	case err != nil && !errors.Is(err, workercheck.ErrNoSuchSession):
		return nil, refused(err)
	case err != nil || record.Grant != s.CreateID || record.Generation != generation:
		if err = r.sessions.MayStart(l.Team); err != nil {
			reply.Error = err.Error()
			return reply, nil
		}
		// Asked before the checks replace the session's record, which
		// they do for any later generation the team states.
		var has int64
		if has, err = r.teams.Made(ctx, run); err != nil {
			return nil, errUnread
		}
		if has != 0 {
			reply.Error = "the session has a VM on this machine, which is removed before another is made for it"
			return reply, nil
		}
		// Before the checks write the create down: a create the machine's
		// accounts give no floor uses no generation.
		var adds int64
		if adds, err = r.adds(l.Team, run); err != nil {
			return nil, errUnread
		}
		var noFloor *errNoFloor
		if settle, err = r.floor(l.Team, run, generation, wakepool.Start, s.CreateID, adds); errors.As(err, &noFloor) {
			reply.Error, reply.RefusedClass = noFloor.Error(), string(noFloor.class)
			return reply, nil
		} else if err != nil {
			return nil, errUntaken
		}
	}
	// What is not known to have failed leaves the floor held, for the
	// first boot or for whoever finds out what became of the create.
	became := OutcomePending
	defer func() { settle(became) }()
	created, err := r.sessions.worker.CreateUnderOrder(l, statement, workercheck.Request{
		Session: run, Kind: string(kind), Class: s.Class, Shape: shape, EndsAt: s.EndBy.Time, Call: admit,
	}, r.now())
	switch {
	case errors.Is(err, workercheck.ErrLinkClosed):
		became = OutcomeFailed
		return nil, refused(err)
	case slices.ContainsFunc(orderRefusals, func(refusal error) bool { return errors.Is(err, refusal) }):
		became = OutcomeFailed
		reply.Error = err.Error()
		if errors.Is(err, workercheck.ErrOverLimits) {
			reply.RefusedClass = string(hostcall.ClassTeam)
		}
		return reply, nil
	case err != nil:
		// The reason may name this machine's paths. The create may be
		// written down: asked again, it is answered as a repeat if it is.
		return nil, status.Error(codes.Unavailable, "this machine cannot record the create")
	}
	if record, err = r.sessions.worker.VM(l, run); err != nil && !errors.Is(err, workercheck.ErrNoSuchSession) {
		return nil, refused(err)
	}
	if err != nil || record.Grant != created.ID || record.Generation != generation || record.EndsAt.IsZero() {
		if err != nil && vmkind.WorkerAttempt(run) != "" {
			became = OutcomeFailed
		}
		reply.Error = fmt.Sprintf("the session's record on this machine is no longer of that create of generation %d", generation)
		return reply, nil
	}

	if created.Repeat {
		return r.answered(ctx, record, admit, reply)
	}

	admitted, err := r.teams.Call(ctx, &hostpb.CallRequest{
		OpId: orderCallID(record, admit), RunId: run, Generation: generation, Seq: req.GetSeq() - 1, Op: "admit",
	})
	if err != nil {
		return nil, errUntaken
	}
	if admitted.GetStatus() != hostcall.StatusDone {
		if made := outcome(admitted.GetStatus(), nil); made == OutcomeFailed {
			became = OutcomeFailed
		}
		if admitted.GetStatus() == hostcall.StatusRefused {
			r.refusedUnmade(ctx, l, record, admit)
		}
		relay(reply, admitted, generation)
		return reply, nil
	}
	// The time is read once stands has waited for all it asks.
	still := func() error {
		if gone := r.stands(l, record); gone != nil {
			return gone
		}
		if r.now().After(s.CreateBy.Add(signed.ClockTolerance)) {
			return errors.New("the create statement's time to start has passed")
		}
		return nil
	}
	answer, err := r.teams.Call(vm.EndingAt(hostvm.Guarded(hostvm.Stated(ctx, created.ID), still), record.EndsAt), &hostpb.CallRequest{
		OpId: orderCallID(record, "create"), RunId: run, Generation: generation, Seq: req.GetSeq(), Op: "create",
		Spec: spec, Reservation: admitted.GetReservation(),
	})
	if err != nil {
		return nil, errUntaken
	}
	// A VM that was made keeps its floor until its first boot.
	if outcome(answer.GetStatus(), nil) == OutcomeFailed {
		became = OutcomeFailed
	}
	if answer.GetStatus() == hostcall.StatusRefused {
		r.refusedUnmade(ctx, l, record, "create")
	}
	relay(reply, answer, generation)
	return reply, nil
}

// refusedUnmade has the checks write down that the machine refused the
// create they hold as record before it made a VM, once the team's record
// of calls and answers holds a refusal as its answer to op, that create's
// own admit or create: the machine refuses either before it makes
// anything, and makes nothing under that create afterwards. A failure, a
// call the machine stopped during, and a refusal the record does not hold
// are not written down. The checks keep the admit's name with the create
// (workercheck.Request.Call), written before the machine is asked, so a
// discard finds the refusal too where this machine stopped before it
// wrote it down. The session's turn is held.
func (r *Residents) refusedUnmade(ctx context.Context, l *workercheck.Link, record workercheck.VMRecord, op string) {
	answer, err := r.teams.Call(context.WithoutCancel(ctx), &hostpb.CallRequest{OpId: orderCallID(record, op), RunId: record.Session, Generation: record.Generation})
	if err != nil || !answer.GetRepeat() || answer.GetStatus() != hostcall.StatusRefused {
		return
	}
	if err = r.sessions.worker.Unmade(l, record.Session, record.Generation, record.Grant); err != nil {
		slog.Warn("fleet sessions: a create the machine refused is not written down as having made nothing, and what was staged for it stays held", "team", l.Team, "session", record.Session, "generation", record.Generation, "error", err)
	}
}

// FirstBoot handles a Host.Call marked for first boot. The VM must belong
// to the controller of ctx's link at the generation the checks and the
// machine both record. Its create under the team's serve order must have
// completed with an end time and the VM must never have started. FirstBoot
// rechecks the create just before starting the VM. After a refused or
// interrupted boot, a retry can start the VM only if it is still as made.
func (r *Residents) FirstBoot(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	l, err := r.sessions.link(ctx)
	if err != nil {
		return nil, refused(err)
	}
	reply := &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused}
	if req.GetOpId() == "" || req.GetOp() != "boot" {
		reply.Error = "a first boot names its call, and is a boot"
		return reply, nil
	}
	// Keep a retry from checking a new policy between the first call's
	// reservation and its journal entry. A sign-in also shares its turn
	// with removal.
	accounts := r.accounted()
	shared := accounts != nil && accounts.holdSettings != nil
	_, sandbox := vmkind.WorkerSandbox(req.GetRunId())
	if shared || sandbox || vmkind.IsSignIn(req.GetRunId()) {
		leave, turnErr := r.turn(ctx, l.Team.String()+"/"+req.GetRunId())
		if turnErr != nil {
			return nil, status.FromContextError(turnErr).Err()
		}
		defer leave()
	}
	record, refusal, err := r.madeUnderOrder(ctx, l, req.GetRunId(), req.GetGeneration())
	if err != nil {
		return nil, err
	}
	if refusal != "" {
		reply.Error = refusal
		return reply, nil
	}
	done, err := r.during(l.Team)
	if err != nil {
		return nil, err
	}
	defer done()
	id := callID(record.Controller, req)
	if shared {
		// Ask about this boot only, without advancing the sequence of a
		// call the runner has not taken yet.
		prior, lookupErr := r.teams.Call(ctx, &hostpb.CallRequest{OpId: id, RunId: record.Session, Generation: record.Generation})
		if lookupErr != nil || prior.GetStatus() == hostcall.StatusRunning {
			return nil, errUntaken
		}
		if prior.GetRepeat() {
			relay(reply, prior, record.Generation)
			return reply, nil
		}
	}
	// The floor its create was given: the same attempt, asked again.
	settle, err := r.floor(l.Team, record.Session, record.Generation, wakepool.Start, record.Grant, 0)
	var noFloor *errNoFloor
	if errors.As(err, &noFloor) {
		reply.Error, reply.RefusedClass = noFloor.Error(), string(noFloor.class)
		return reply, nil
	} else if err != nil {
		return nil, errUntaken
	}
	ctx = hostvm.FirstBoot(ctx, record.Generation, record.EndsAt, func() error { return r.stands(l, record) })
	answer, err := r.teams.Call(ctx, &hostpb.CallRequest{
		OpId: id, RunId: req.GetRunId(), Generation: req.GetGeneration(), Seq: req.GetSeq(), Op: "boot",
	})
	// A first boot that did not start the VM leaves it as it was made,
	// with its floor.
	if err == nil && answer.GetStatus() == hostcall.StatusDone {
		settle(OutcomeUp)
	}
	if err != nil {
		return nil, errUntaken
	}
	relay(reply, answer, record.Generation)
	return reply, nil
}

// madeUnderOrder is the checks' record of the VM that l's controller has
// of generation of run, where a first boot may start it: the checks and
// the machine both record that generation, admitted under a serve order
// with an end, and the team's record of calls and answers holds that its
// create was answered as made. Anything else is answered as a refusal in
// words, and what cannot be read as an error. It is what a first boot
// requires and what Made answers on, so the two agree.
func (r *Residents) madeUnderOrder(ctx context.Context, l *workercheck.Link, run string, generation int64) (workercheck.VMRecord, string, error) {
	record, err := r.sessions.worker.VM(l, run)
	if errors.Is(err, workercheck.ErrNoSuchSession) {
		return record, "no such session", nil
	}
	if err != nil {
		return record, "", refused(err)
	}
	made, err := r.teams.Made(ctx, run)
	if err != nil {
		return record, "", errUnread
	}
	switch {
	case generation < 1 || made != generation || generation != record.Generation:
		return record, fmt.Sprintf("the session has no VM of generation %d on this machine", generation), nil
	case record.Admission.Under != workercheck.UnderOrder || record.EndsAt.IsZero():
		return record, "the session's VM was not made under a serve order, to end at a time this machine recorded", nil
	case !r.authorizedSandbox(l, record):
		return record, "this link cannot start that sandbox", nil
	}
	// A call with no operation asks for the answer to an earlier one.
	create, err := r.teams.Call(ctx, &hostpb.CallRequest{OpId: orderCallID(record, "create"), RunId: record.Session, Generation: record.Generation})
	if err != nil {
		return record, "", errUntaken
	}
	if !create.GetRepeat() || create.GetStatus() != hostcall.StatusDone {
		return record, "the session's VM is not one that a create under a serve order was answered as made", nil
	}
	return record, "", nil
}

var errUntaken = status.Error(codes.Unavailable, "this machine cannot take the call")

func (r *Residents) authorizedSandbox(l *workercheck.Link, record workercheck.VMRecord) bool {
	kind, sandbox := vmkind.WorkerSandbox(record.Session)
	if !sandbox {
		return true
	}
	a := record.Admission
	return r.teams.WorkerSandboxes() && string(kind) == record.Kind && !record.Unmade &&
		a.Under == workercheck.UnderOrder && a.CreateID != "" && a.CreateID == record.Grant &&
		(kind != vmkind.Assistant || record.Generation == 1) && r.now().Before(record.EndsAt) && r.assigned(l, a)
}

func (r *Residents) assigned(l *workercheck.Link, under workercheck.Admission) bool {
	return slices.ContainsFunc(r.sessions.worker.DialTargets(), func(t workercheck.DialTarget) bool {
		return t.Team == l.Team && !t.Withdrawn && t.Ref == under.GrantID && t.Seq == under.Seq && t.Epoch == under.Epoch && t.Epoch == l.Epoch
	})
}

// stands is nil while the create the checks wrote down as record may still
// make or first start its VM, asked at the moment it would: this machine
// takes a new VM for the team, the operator's documents refuse the team
// no new create, the record is the session's on l still, the order it was
// admitted under is the one this machine holds for the team, an
// assignment at the link's epoch, and the VM's end has not come.
func (r *Residents) stands(l *workercheck.Link, record workercheck.VMRecord) error {
	if err := r.sessions.MayStart(l.Team); err != nil {
		return err
	}
	if err := r.sessions.worker.Standing(l); err != nil {
		return err
	}
	held, err := r.sessions.worker.VM(l, record.Session)
	if err != nil || held.Grant != record.Grant || held.Generation != record.Generation {
		return errors.New("the session's record is no longer of this create on its controller's link")
	}
	if !r.assigned(l, record.Admission) {
		return errors.New("the team's serve order is not the one the create was admitted under")
	}
	if !r.now().Before(record.EndsAt) {
		return errors.New("the VM's end has come")
	}
	return nil
}

// turn waits for the turn of a create of the session of a team that key
// names, and returns what gives the turn up. It ends with ctx.
func (r *Residents) turn(ctx context.Context, key string) (leave func(), err error) {
	for {
		r.mu.Lock()
		earlier := r.creating[key]
		if earlier == nil {
			done := make(chan struct{})
			r.creating[key] = done
			r.mu.Unlock()
			return func() {
				r.mu.Lock()
				delete(r.creating, key)
				r.mu.Unlock()
				close(done)
			}, nil
		}
		r.mu.Unlock()
		select {
		case <-earlier:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// admitOf names the admit of a create of the VM that spec asks for, as
// orderCallID takes it. The name is of the whole spec, so the admit the
// team's record holds under it is of this VM, and of no other that the
// same statement is sent with.
func admitOf(spec *hostpb.HostSpec) (string, error) {
	body, err := proto.MarshalOptions{Deterministic: true}.Marshal(spec)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return "admit " + hex.EncodeToString(sum[:]), nil
}

// answered answers a create the checks held before its call came, the one
// they wrote down as record, from the team's record of calls and answers.
// It carries nothing out: a call with no operation asks for the answer to
// an earlier one. admit is admitOf the call's spec. Where the record holds
// no admit of that name, the statement was first sent with another VM, or
// this machine stopped before it took the create, and the call is
// refused.
func (r *Residents) answered(ctx context.Context, record workercheck.VMRecord, admit string, reply *hostpb.CallReply) (*hostpb.CallReply, error) {
	for _, op := range []string{admit, "create"} {
		answer, err := r.teams.Call(ctx, &hostpb.CallRequest{OpId: orderCallID(record, op), RunId: record.Session, Generation: record.Generation})
		if err != nil {
			return nil, errUntaken
		}
		if op == admit && !answer.GetRepeat() {
			reply.Error = "the create statement is used, and this machine took no create of this VM under it"
			return reply, nil
		}
		relay(reply, answer, record.Generation)
		if answer.GetStatus() != hostcall.StatusDone {
			break
		}
	}
	return reply, nil
}

// orderCallID names, in the team's record of calls and answers, the one
// admit or create this machine makes for the create the checks wrote down
// as record. It is of the statement's create ID and not of a call's, so a
// statement makes a VM at most once however often it is sent.
func orderCallID(record workercheck.VMRecord, op string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %d %q %q", record.Controller, record.Session, record.Generation, record.Grant, op))
	return hex.EncodeToString(sum[:])
}

// relay answers reply as the machine answered a call made for it, with the
// class of a want of room and none of the machine's own words: they name
// its paths and its other VMs. The state of a VM of another generation
// than the call's is not given.
func relay(reply, answer *hostpb.CallReply, generation int64) {
	reply.Status, reply.Repeat, reply.RefusedClass = answer.GetStatus(), answer.GetRepeat(), answer.GetRefusedClass()
	if answer.GetState().GetGeneration() == generation {
		reply.State = answer.GetState()
	}
	switch answer.GetStatus() {
	case hostcall.StatusRefused:
		reply.Error = "this machine refused the call"
	case hostcall.StatusFailed:
		reply.Error = "this machine could not carry out the call"
	case hostcall.StatusInterrupted:
		reply.Error = "this machine stopped during the call, which may have run"
	}
}
