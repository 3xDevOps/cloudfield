package fleetsession

import (
	"context"
	"errors"
	"fmt"
	"net"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hosttunnel"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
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
// group is not one controller's to freeze, thaw or read, and no call that
// makes, starts or changes a VM is taken yet.
type Residents struct {
	hostpb.UnimplementedHostServer
	sessions *Sessions
	teams    *hostvm.Teams
}

// Residents is the Host service over teams, which is hostvm.NewTeams with
// s.Team as its identity.
func (s *Sessions) Residents(teams *hostvm.Teams) *Residents {
	return &Residents{sessions: s, teams: teams}
}

var errNoSession = status.Error(codes.NotFound, "no such session")

// refused is the answer to a call the session path does not take from
// ctx's link.
func refused(err error) error {
	return status.Errorf(codes.PermissionDenied, "this link speaks for no team: %v", err)
}

func (r *Residents) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	if _, err := r.sessions.Team(ctx); err != nil {
		return nil, refused(err)
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused, Error: "this machine takes no call on a VM from a team's controller yet"}, nil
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
// may reach it.
func (g guests) own(run string, generation int64) (string, error) {
	l, err := g.residents.sessions.link(g.ctx)
	if err != nil {
		return "", fmt.Errorf("this link speaks for no team: %w", err)
	}
	record, err := g.residents.sessions.worker.VM(l, run)
	switch {
	case errors.Is(err, workercheck.ErrNoSuchSession):
		return "", errors.New("no such session")
	case err != nil:
		return "", fmt.Errorf("this link speaks for no team: %w", err)
	case generation != record.Generation:
		return "", fmt.Errorf("the session is at generation %d here, not %d", record.Generation, generation)
	}
	key, err := g.residents.teams.VMKey(g.ctx, run, generation)
	if err != nil {
		return "", fmt.Errorf("the session has no VM of generation %d on this machine", generation)
	}
	return key, nil
}

var errUnreachable = errors.New("this machine cannot reach the session's VM")

func (g guests) Vsock(run string, generation int64) (string, error) {
	key, err := g.own(run, generation)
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
	if _, err = g.own(run, generation); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}
